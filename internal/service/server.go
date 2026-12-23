package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/cool0707/leaf-base/internal/store"
)

// ServerSettings は、画面から決める接続の受け付け方。起動時の引数で待受アドレスを指定した場合は使わない。
type ServerSettings struct {
	Port int  `json:"port"`
	LAN  bool `json:"lan"` // false なら、サーバーのパソコンからだけ開ける
}

// ServerSettings は保存されている設定を返す。なければ ok は false。
func (s *Service) ServerSettings(ctx context.Context) (st ServerSettings, ok bool, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'server'").Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		ok = true
		return json.Unmarshal([]byte(raw), &st)
	})
	return
}

// InitServerSettings は、最初の起動で選んだ待受方法を記録する。
func (s *Service) InitServerSettings(ctx context.Context, st ServerSettings) error {
	return s.core.Write(ctx, func(tx *sql.Tx) error { return saveServer(ctx, tx, nil, st) })
}

// ChangeServerSettings は設定を保存し、apply で待受を切り替える。切り替えられなければ保存もしない。
func (s *Service) ChangeServerSettings(ctx context.Context, a Actor, st ServerSettings, apply func() error) error {
	if err := a.require(ActionSystemAdmin, "*"); err != nil {
		return err
	}
	if st.Port < 1 || st.Port > 65535 {
		return fail(CodeInvalid, "ポート番号は1〜65535で入力してください")
	}
	return s.core.Write(ctx, func(tx *sql.Tx) error {
		if err := saveServer(ctx, tx, a.ID, st); err != nil {
			return err
		}
		return apply()
	})
}

func saveServer(ctx context.Context, tx *sql.Tx, by any, st ServerSettings) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO settings VALUES ('server',?,?,?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_by = excluded.updated_by, updated_at = excluded.updated_at`, string(raw), by, store.Now())
	return err
}
