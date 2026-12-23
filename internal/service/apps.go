package service

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"github.com/cool0707/leaf-base/internal/store"
)

type App struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CanManage   bool   `json:"canManage"`
	CanWrite    bool   `json:"canWrite"`
	CanDraft    bool   `json:"canDraft"` // データブランチで編集できる
	CanMerge    bool   `json:"canMerge"` // データブランチを本番へ反映できる
}

func (s *Service) ListApps(ctx context.Context, a Actor) (out []App, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		all, err := collect(ctx, tx, func(r *sql.Rows) (v App, err error) {
			err = r.Scan(&v.ID, &v.Name, &v.Description)
			return
		}, "SELECT id, name, description FROM apps WHERE status = 'active' ORDER BY name, id")
		out = []App{}
		for _, v := range all {
			if a.Can(ActionRecordRead, v.ID) {
				v.CanManage, v.CanWrite = a.Can(ActionAppManage, v.ID), a.Can(ActionRecordWrite, v.ID)
				v.CanDraft, v.CanMerge = a.Can(ActionBranchWrite, v.ID), a.Can(ActionBranchMerge, v.ID)
				out = append(out, v)
			}
		}
		return err
	})
	return
}

func (s *Service) CreateApp(ctx context.Context, a Actor, name, description string) (string, error) {
	if err := a.require(ActionAppManage, "*"); err != nil {
		return "", err
	}
	if name = strings.TrimSpace(name); name == "" {
		return "", invalid("アプリ名を入力してください")
	}
	// ファイルを先に作る。台帳への登録に失敗しても、参照されないファイルが残るだけで済む。
	id := newID()
	db, err := s.openDB(ctx, appPath(id), appMigrations, "")
	if err != nil {
		return "", err
	}
	err = s.core.Write(ctx, func(tx *sql.Tx) error {
		now := store.Now()
		_, err := tx.ExecContext(ctx, "INSERT INTO apps (id,name,description,created_by,created_at,updated_at) VALUES (?,?,?,?,?,?)",
			id, name, description, a.ID, now, now)
		return err
	})
	if err != nil {
		db.Close()
		return "", err
	}
	s.mu.Lock()
	s.apps[id] = db
	s.mu.Unlock()
	return id, nil
}

func (s *Service) UpdateApp(ctx context.Context, a Actor, id, name, description string) error {
	if err := a.require(ActionAppManage, id); err != nil {
		return err
	}
	if name = strings.TrimSpace(name); name == "" {
		return invalid("アプリ名を入力してください")
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE apps SET name = ?, description = ?, updated_at = ? WHERE id = ? AND status = 'active'",
			name, description, store.Now(), id)
		return affected(res, err, "アプリ")
	})
}

// DeleteApp はアプリを台帳上で無効にする。DBファイルは復旧できるよう残す。
func (s *Service) DeleteApp(ctx context.Context, a Actor, id string) error {
	if err := a.require(ActionAppManage, id); err != nil {
		return err
	}
	err := s.core.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE apps SET status = 'deleted', updated_at = ? WHERE id = ? AND status = 'active'", store.Now(), id)
		if err := affected(res, err, "アプリ"); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM permissions WHERE app_id = ?", id)
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	var errs []error
	for key, db := range s.apps {
		if key == id || strings.HasPrefix(key, id+"@") {
			delete(s.apps, key)
			errs = append(errs, db.Close())
		}
	}
	s.mu.Unlock()
	return errors.Join(errs...)
}

func (s *Service) backupDir() string { return filepath.Join(s.opts.DataDir, "backups") }
