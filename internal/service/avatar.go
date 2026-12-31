package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image/jpeg"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/cool0707/leaf-base/internal/store"
)

// アップロードされたファイルは、データディレクトリの uploads/{用途}/{持ち主のID}/{ファイルのID}.{拡張子} に置く。
// 名前はすべてこちらで付け、元のファイル名は使わない。差し替えるたびに名前が変わるので、ブラウザーに長くキャッシュさせてよい。
const uploadsDir = "uploads"

const maxAvatarSide = 1024 // 画面側では、これより小さく縮めてから送る

func avatarPath(userID, file string) string {
	return filepath.Join(uploadsDir, "avatars", userID, file)
}

// SetAvatarColor は、画像がないときの丸いアイコンの背景色を本人が変える。空なら標準の色。
func (s *Service) SetAvatarColor(ctx context.Context, a Actor, color string) error {
	color = strings.ToLower(color)
	if color != "" && !colorPattern.MatchString(color) {
		return invalid("色の形式が正しくありません")
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE users SET avatar_color = ?, updated_at = ? WHERE id = ?", color, store.Now(), a.ID)
		return err
	})
}

// SetAvatar は本人のプロフィール画像(JPEG)を差し替える。
func (s *Service) SetAvatar(ctx context.Context, a Actor, data []byte) error {
	// 小さなファイルでも展開すると巨大になり得るので、大きさを先に確かめる
	c, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return invalid("画像を読み取れません")
	}
	if c.Width > maxAvatarSide || c.Height > maxAvatarSide {
		return invalid("画像は縦横%dピクセル以内にしてください", maxAvatarSide)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return invalid("画像を読み取れません")
	}
	var clean bytes.Buffer // 撮影場所などの付加情報や、画像以外のデータを残さないよう、作り直して保存する
	if err := jpeg.Encode(&clean, img, &jpeg.Options{Quality: 90}); err != nil {
		return err
	}

	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	file := newID() + ".jpg"
	path := filepath.Join(s.opts.DataDir, avatarPath(a.ID, file))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := writeFile(path, clean.Bytes()); err != nil {
		return errors.Join(err, removeIfExists(path))
	}
	if err := s.replaceAvatar(ctx, a.ID, file); err != nil {
		return errors.Join(err, removeIfExists(path))
	}
	return nil
}

// DeleteAvatar は本人のプロフィール画像を消し、頭文字の表示に戻す。
func (s *Service) DeleteAvatar(ctx context.Context, a Actor) error {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	return s.replaceAvatar(ctx, a.ID, "")
}

// replaceAvatar は使う画像を切り替え、前の画像を消す。uploadMu を取ってから呼ぶ。
func (s *Service) replaceAvatar(ctx context.Context, userID, file string) error {
	var old string
	err := s.core.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT avatar_file FROM users WHERE id = ?", userID).Scan(&old); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE users SET avatar_file = ?, updated_at = ? WHERE id = ?", file, store.Now(), userID)
		return err
	})
	if err != nil || old == "" {
		return err
	}
	if err := removeIfExists(filepath.Join(s.opts.DataDir, avatarPath(userID, old))); err != nil {
		slog.Warn("前のプロフィール画像を消せませんでした", "error", err) // 切り替えは済んでいるので失敗にはしない
	}
	return nil
}

// Avatar は使用中のプロフィール画像を返す。パスは、受け取った名前ではなくDBの値から作る。
func (s *Service) Avatar(ctx context.Context, userID, file string) ([]byte, error) {
	var id, current string
	err := s.core.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT id, avatar_file FROM users WHERE id = ? AND avatar_file = ? AND avatar_file <> ''", userID, file).Scan(&id, &current)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notFound("画像")
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(s.opts.DataDir, avatarPath(id, current)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notFound("画像")
	}
	return data, err
}

func writeFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
