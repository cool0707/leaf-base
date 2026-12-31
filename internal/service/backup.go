package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

var backupName = regexp.MustCompile(`^\d{8}T\d{6}Z$`)

type Backup struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// CreateBackup は管理者による手動バックアップ。
func (s *Service) CreateBackup(ctx context.Context, a Actor) (string, error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return "", err
	}
	return s.backup(ctx)
}

func (s *Service) backup(ctx context.Context) (string, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	name := time.Now().UTC().Format("20060102T150405Z")
	final := filepath.Join(s.backupDir(), name)
	if _, err := os.Stat(final); err == nil {
		return "", fail(CodeConflict, "直前にバックアップを作成しています")
	}
	tmp := final + ".tmp" // 完成するまで別名にし、途中で落ちたものを正常なバックアップと取り違えないようにする
	defer os.RemoveAll(tmp)
	s.mu.RLock()
	apps := maps.Clone(s.apps)
	s.mu.RUnlock()
	// core を最後に取る。アプリ側から参照されるユーザーが、必ず core 側に含まれるようにするため
	for id, db := range apps {
		dst := filepath.Join(tmp, appPath(id))
		if err := db.BackupTo(ctx, dst); err != nil {
			if _, gone := s.app(id); gone != nil { // 取得中にアプリやブランチが削除された
				os.Remove(dst)
				continue
			}
			return "", err
		}
	}
	if err := s.backupCore(ctx, tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	if dst := s.opts.BackupCopyTo; dst != "" {
		if err := copyBackup(final, filepath.Join(dst, name)); err != nil {
			return "", fmt.Errorf("バックアップ %s の複製に失敗しました: %w", name, err)
		}
		if err := pruneBackups(dst, s.opts.BackupKeep); err != nil {
			return "", err
		}
	}
	return name, pruneBackups(s.backupDir(), s.opts.BackupKeep)
}

// backupCore は core.db と、そこから参照されるアップロード済みのファイルを取る。
func (s *Service) backupCore(ctx context.Context, dst string) error {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	if err := s.core.BackupTo(ctx, filepath.Join(dst, "core.db")); err != nil {
		return err
	}
	src := filepath.Join(s.opts.DataDir, uploadsDir)
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return copyTree(src, filepath.Join(dst, uploadsDir))
}

func copyBackup(src, dst string) error {
	tmp := dst + ".tmp"
	defer os.RemoveAll(tmp)
	if err := copyTree(src, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		return copyFile(p, filepath.Join(dst, rel))
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

func backupNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && backupName.MatchString(e.Name()) { // 自分が作った名前のものだけを対象にする
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names, err
}

func pruneBackups(dir string, keep int) error {
	names, err := backupNames(dir)
	if err != nil {
		return err
	}
	for _, n := range names[:max(len(names)-keep, 0)] {
		if err := os.RemoveAll(filepath.Join(dir, n)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ListBackups(a Actor) ([]Backup, error) {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return nil, err
	}
	names, err := backupNames(s.backupDir())
	if err != nil {
		return nil, err
	}
	out := []Backup{}
	for _, n := range slices.Backward(names) {
		b := Backup{Name: n}
		filepath.WalkDir(filepath.Join(s.backupDir(), n), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil {
					b.Bytes += info.Size()
				}
			}
			return nil
		})
		out = append(out, b)
	}
	return out, nil
}

// RunBackups は最後のバックアップから interval が経つごとにバックアップを取る。再起動をまたいでも間隔を守る。
func (s *Service) RunBackups(ctx context.Context, interval time.Duration) {
	for {
		wait := time.Duration(0)
		if names, err := backupNames(s.backupDir()); err == nil && len(names) > 0 {
			if last, err := time.Parse("20060102T150405Z", names[len(names)-1]); err == nil {
				wait = time.Until(last.Add(interval))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if name, err := s.backup(ctx); err != nil {
			if ctx.Err() == nil {
				slog.Error("定期バックアップに失敗しました", "error", err)
			}
			select { // 失敗時に連続で再試行しない
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Minute):
			}
		} else {
			slog.Info("バックアップを作成しました", "name", name)
		}
	}
}
