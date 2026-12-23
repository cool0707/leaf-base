package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cool0707/leaf-base/internal/store"
)

// 開発ブランチ(アプリ構造ブランチ)は、本番から独立したDBファイル。「アプリID@ブランチID」を
// アプリIDとして渡せば、構造の変更もレコードの操作も本番と同じ処理で行える。

const (
	devOpen      = "open"
	devMerged    = "merged"
	devDiscarded = "discarded"
)

type DevBranch struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	WithData  bool            `json:"withData"`
	Status    string          `json:"status"`
	CreatedBy string          `json:"createdBy"`
	CreatedAt string          `json:"createdAt"`
	ClosedBy  *string         `json:"closedBy"`
	ClosedAt  *string         `json:"closedAt"`
	Summary   json.RawMessage `json:"summary"` // 反映した変更の記録
	Broken    bool            `json:"broken,omitempty"`

	appID string
	base  *Schema
}

func (b DevBranch) key() string { return b.appID + "@" + b.ID }

func queryDevBranches(ctx context.Context, tx *sql.Tx, tail string, args ...any) ([]DevBranch, error) {
	return collect(ctx, tx, func(r *sql.Rows) (b DevBranch, err error) {
		var base, summary string
		if err = r.Scan(&b.ID, &b.appID, &b.Name, &b.WithData, &b.Status, &b.CreatedBy, &b.CreatedAt, &b.ClosedBy, &b.ClosedAt, &base, &summary); err != nil {
			return
		}
		b.Summary = json.RawMessage(summary)
		b.base, err = parseSchema(base)
		return
	}, `SELECT id, app_id, name, with_data, status, created_by, created_at, closed_by, closed_at, base_schema, summary FROM app_branches `+tail, args...)
}

// parseSchema は JSON で保存した定義を読む。物理名はIDから決まるので保存していない。
func parseSchema(raw string) (*Schema, error) {
	s := &Schema{}
	if err := unmarshal(raw, s); err != nil {
		return nil, err
	}
	for _, o := range s.Objects {
		o.physical = physicalName("t_", o.ID)
		for i := range o.Fields {
			o.Fields[i].objectID, o.Fields[i].physical = o.ID, physicalName("f_", o.Fields[i].ID)
		}
		for i := range o.Views {
			o.Views[i].objectID = o.ID
		}
	}
	return s, nil
}

// openDevBranches は起動時に未完了のブランチを開く。開けないブランチがあっても、本番は起動させる。
func (s *Service) openDevBranches(ctx context.Context, stamp string) error {
	var all []DevBranch
	if err := s.core.Read(ctx, func(tx *sql.Tx) (err error) {
		all, err = queryDevBranches(ctx, tx, "WHERE app_id IN (SELECT id FROM apps WHERE status = 'active')")
		return
	}); err != nil {
		return err
	}
	for _, b := range all {
		path := filepath.Join(s.opts.DataDir, appPath(b.key()))
		if b.Status != devOpen { // 前回、削除する前に終了した場合の後始末
			if err := store.RemoveFiles(path); err != nil {
				slog.Warn("完了した開発ブランチのファイルを削除できません", "path", path, "error", err)
			}
			continue
		}
		_, err := os.Stat(path)
		var db *store.DB
		if err == nil {
			db, err = s.openDB(ctx, appPath(b.key()), appMigrations, stamp)
		}
		if err != nil {
			slog.Error("開発ブランチを開けません", "branch", b.Name, "path", path, "error", err)
			continue
		}
		s.apps[b.key()] = db
	}
	return nil
}

func (s *Service) manageApp(a Actor, appID string) (*store.DB, error) {
	if err := a.require(ActionAppManage, appID); err != nil {
		return nil, err
	}
	return s.mainApp(appID)
}

func (s *Service) ListDevBranches(ctx context.Context, a Actor, appID string) (out []DevBranch, err error) {
	if _, err := s.manageApp(a, appID); err != nil {
		return nil, err
	}
	err = s.core.Read(ctx, func(tx *sql.Tx) (err error) {
		out, err = queryDevBranches(ctx, tx, "WHERE app_id = ? ORDER BY status <> 'open', id DESC", appID)
		return
	})
	for i := range out {
		if _, err := s.app(out[i].key()); err != nil && out[i].Status == devOpen {
			out[i].Broken = true
		}
	}
	return
}

// CreateDevBranch は本番の現在の構造からブランチを作る。withData ならレコードも複製する。
func (s *Service) CreateDevBranch(ctx context.Context, a Actor, appID, name string, withData bool) (string, error) {
	main, err := s.manageApp(a, appID)
	if err != nil {
		return "", err
	}
	if name = strings.TrimSpace(name); name == "" {
		return "", invalid("ブランチ名を入力してください")
	}
	b := DevBranch{ID: newID(), appID: appID}
	path := filepath.Join(s.opts.DataDir, appPath(b.key()))
	db, err := s.buildDevBranch(ctx, main, b, withData)
	if err == nil {
		err = db.Read(ctx, func(tx *sql.Tx) (err error) { b.base, err = loadSchema(ctx, tx); return })
	}
	if err == nil {
		err = s.core.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `INSERT INTO app_branches (id,app_id,name,with_data,base_schema,created_by,created_at)
				SELECT ?,id,?,?,?,?,? FROM apps WHERE id = ? AND status = 'active'`,
				b.ID, name, withData, jsonOf(b.base), a.ID, store.Now(), appID)
			return affected(res, err, "アプリ")
		})
	}
	if err != nil {
		if db != nil {
			db.Close()
		}
		return "", errors.Join(err, store.RemoveFiles(path))
	}
	s.mu.Lock()
	s.apps[b.key()] = db
	s.mu.Unlock()
	return b.ID, nil
}

func (s *Service) buildDevBranch(ctx context.Context, main *store.DB, b DevBranch, withData bool) (*store.DB, error) {
	if withData {
		if err := main.BackupTo(ctx, filepath.Join(s.opts.DataDir, appPath(b.key()))); err != nil {
			return nil, err
		}
	}
	db, err := s.openDB(ctx, appPath(b.key()), appMigrations, "")
	if err != nil {
		return nil, err
	}
	if withData {
		err = db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM data_changesets; DELETE FROM data_branches; DELETE FROM record_changes;
				DELETE FROM outbox; DELETE FROM _meta_field_versions`)
			return err
		})
		if err == nil {
			err = db.Compact(ctx)
		}
		return db, err
	}
	var schema *Schema
	if err := main.Read(ctx, func(tx *sql.Tx) (err error) { schema, err = loadSchema(ctx, tx); return }); err != nil {
		return db, err
	}
	return db, db.Write(ctx, func(tx *sql.Tx) error { return applySchema(ctx, tx, &Schema{}, schema) })
}

func (s *Service) devBranch(ctx context.Context, appID, id string) (b DevBranch, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		bs, err := queryDevBranches(ctx, tx, "WHERE app_id = ? AND id = ?", appID, id)
		if err != nil {
			return err
		}
		if len(bs) == 0 {
			return notFound("開発ブランチ")
		}
		b = bs[0]
		if b.Status != devOpen {
			return fail(CodeConflict, "開発ブランチ「%s」は完了しています", b.Name)
		}
		return nil
	})
	return
}

func (s *Service) DiscardDevBranch(ctx context.Context, a Actor, appID, id string) error {
	if _, err := s.manageApp(a, appID); err != nil {
		return err
	}
	s.devMu.Lock()
	defer s.devMu.Unlock()
	b, err := s.devBranch(ctx, appID, id)
	if err != nil {
		return err
	}
	return s.closeDevBranch(ctx, a, b, devDiscarded, "[]")
}

// closeDevBranch は台帳を先に更新する。ファイルの削除に失敗しても、次の起動時に消す。
func (s *Service) closeDevBranch(ctx context.Context, a Actor, b DevBranch, status, summary string) error {
	if err := s.core.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE app_branches SET status = ?, summary = ?, closed_by = ?, closed_at = ? WHERE id = ? AND status = 'open'",
			status, summary, a.ID, store.Now(), b.ID)
		return affected(res, err, "開発ブランチ")
	}); err != nil {
		return err
	}
	s.mu.Lock()
	db := s.apps[b.key()]
	delete(s.apps, b.key())
	s.mu.Unlock()
	if db != nil {
		if err := db.Remove(); err != nil {
			slog.Warn("開発ブランチのファイルを削除できません。次の起動時に削除します", "branch", b.Name, "error", err)
		}
	}
	return nil
}

// --- 復元ポイント ---
// 構造の反映と復元の直前に、アプリのDBだけを保存する。ファイル名は 日時_種類_ID.db。

const (
	pointMerge   = "merge"
	pointRestore = "restore"
)

var pointName = regexp.MustCompile(`^(\d{8}T\d{6}Z)_(merge|restore)_([0-9a-f-]{36})\.db$`)

type RestorePoint struct {
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	Kind      string `json:"kind"`             // merge: 構造の反映前, restore: 復元の前
	Branch    string `json:"branch,omitempty"` // 反映した開発ブランチの名前
	Bytes     int64  `json:"bytes"`
}

func (s *Service) pointDir(appID string) string {
	return filepath.Join(s.backupDir(), "restore-points", appID)
}

func (s *Service) savePoint(ctx context.Context, db *store.DB, appID, kind, id string) (string, error) {
	path := filepath.Join(s.pointDir(appID), fmt.Sprintf("%s_%s_%s.db", time.Now().UTC().Format("20060102T150405Z"), kind, id))
	if err := db.BackupTo(ctx, path); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

func (s *Service) restorePoints(appID string) (out []RestorePoint, err error) {
	entries, err := os.ReadDir(s.pointDir(appID))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out = []RestorePoint{}
	for _, e := range slices.Backward(entries) { // 名前順なので新しい順になる
		m := pointName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		at, err := time.Parse("20060102T150405Z", m[1])
		info, infoErr := e.Info()
		if err != nil || infoErr != nil {
			continue
		}
		p := RestorePoint{Name: e.Name(), CreatedAt: store.Time(at), Kind: m[2], Bytes: info.Size()}
		if m[2] == pointMerge {
			p.Branch = m[3]
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) prunePoints(appID string) {
	points, err := s.restorePoints(appID)
	if err == nil && len(points) > s.opts.BackupKeep {
		for _, p := range points[s.opts.BackupKeep:] {
			err = errors.Join(err, os.Remove(filepath.Join(s.pointDir(appID), p.Name)))
		}
	}
	if err != nil {
		slog.Warn("古い復元ポイントを削除できません", "app", appID, "error", err)
	}
}

func (s *Service) ListRestorePoints(ctx context.Context, a Actor, appID string) ([]RestorePoint, error) {
	if _, err := s.manageApp(a, appID); err != nil {
		return nil, err
	}
	points, err := s.restorePoints(appID)
	if err != nil {
		return nil, err
	}
	branches, err := s.ListDevBranches(ctx, a, appID)
	if err != nil {
		return nil, err
	}
	for i := range points {
		id := points[i].Branch
		points[i].Branch = ""
		for _, b := range branches {
			if b.ID == id {
				points[i].Branch = b.Name
			}
		}
	}
	return points, nil
}

// RestoreApp はアプリの構造とレコードを復元ポイントの時点に戻す。その後の入力は失われるが、
// 直前の状態も復元ポイントとして残す。
func (s *Service) RestoreApp(ctx context.Context, a Actor, appID, name string) error {
	db, err := s.manageApp(a, appID)
	if err != nil {
		return err
	}
	src := filepath.Join(s.pointDir(appID), name)
	if !pointName.MatchString(name) {
		return notFound("復元ポイント")
	}
	if _, err := os.Stat(src); err != nil {
		return notFound("復元ポイント")
	}
	// 古いバージョンで保存したものなら、複製を最新の形式にしてから入れる
	tmp, err := os.MkdirTemp(s.pointDir(appID), "tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	ready := filepath.Join(tmp, "main.db")
	if err := copyFile(src, ready); err != nil {
		return err
	}
	copied, err := store.Open(ready)
	if err != nil {
		return err
	}
	if err := errors.Join(copied.Migrate(ctx, appMigrations, nil), copied.Close()); err != nil {
		return err
	}
	if err := db.Restore(ctx, ready, func() error {
		_, err := s.savePoint(ctx, db, appID, pointRestore, newID())
		return err
	}); err != nil {
		return err
	}
	slog.Info("アプリを復元しました", "app", appID, "point", name, "by", a.ID)
	s.prunePoints(appID)
	return nil
}
