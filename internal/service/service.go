// Package service は認可・検証・変更ログを担う。DBへの操作は必ずここを通す。
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/cool0707/leaf-base/internal/store"
)

// Error は利用者に見せてよいエラー。これ以外のエラーは内部エラーとして扱う。
type Error struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"` // フィールドID -> 理由
}

func (e *Error) Error() string { return e.Message }

const (
	CodeInvalid      = "invalid"
	CodeUnauthorized = "unauthorized"
	CodeForbidden    = "forbidden"
	CodeNotFound     = "not_found"
	CodeConflict     = "conflict"
	CodeRateLimited  = "rate_limited"
	CodeUnavailable  = "unavailable" // 外部の認証サーバーなどに接続できない
)

func fail(code, format string, a ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}
func invalid(format string, a ...any) error { return fail(CodeInvalid, format, a...) }
func notFound(what string) error            { return fail(CodeNotFound, "%sが見つかりません", what) }

type Options struct {
	DataDir      string
	BackupKeep   int    // 保持世代数
	BackupCopyTo string // 完成したバックアップの複製先(任意)

	Directory    *DirectoryOptions // 社内のIDとパスワードでのログイン(任意)
	NewUserRoles []string          // 社内アカウントで初めてログインした人に付けるロール名
}

type Service struct {
	opts Options
	core *store.DB

	mu   sync.RWMutex
	apps map[string]*store.DB // キーは「アプリID」(本番)か「アプリID@ブランチID」(開発ブランチ)

	setupToken     string
	logins         loginLimiter
	directoryFails lockGuard
	hashSlots      chan struct{}
	wake           chan struct{}
	backupMu       sync.Mutex
	uploadMu       sync.Mutex // アップロードされたファイルとDBを、食い違ったままバックアップしない
	devMu          sync.Mutex // 開発ブランチの反映と破棄を同時に行わない
}

// Open はデータディレクトリ内の全DBを開き、マイグレーションを適用する。
func Open(ctx context.Context, opts Options) (*Service, error) {
	if opts.BackupKeep < 1 {
		opts.BackupKeep = 7
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return nil, err
	}
	s := &Service{opts: opts, apps: map[string]*store.DB{}, wake: make(chan struct{}, 1), hashSlots: make(chan struct{}, 4)}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	var err error
	if s.core, err = s.openDB(ctx, "core.db", coreMigrations, stamp); err != nil {
		return nil, err
	}
	ids, err := s.appIDs(ctx)
	if err != nil {
		s.Close()
		return nil, err
	}
	for _, id := range ids {
		if _, err := os.Stat(filepath.Join(opts.DataDir, appPath(id))); err != nil {
			s.Close() // 空のDBを作って気づかれないより、起動に失敗する方がよい
			return nil, fmt.Errorf("アプリ %s のDBが開けません: %w", id, err)
		}
		db, err := s.openDB(ctx, appPath(id), appMigrations, stamp)
		if err != nil {
			s.Close()
			return nil, err
		}
		s.apps[id] = db
	}
	if err := s.openDevBranches(ctx, stamp); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.initSetupToken(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// appPath はDBファイルの、データディレクトリからの相対パス。
func appPath(id string) string {
	if app, branch, ok := strings.Cut(id, "@"); ok {
		return filepath.Join("apps", app, "branches", branch+".db")
	}
	return filepath.Join("apps", id, "main.db")
}

func (s *Service) openDB(ctx context.Context, rel string, steps []string, stamp string) (*store.DB, error) {
	path := filepath.Join(s.opts.DataDir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	err = db.Migrate(ctx, steps, func() error {
		dst := filepath.Join(s.opts.DataDir, "backups", "pre-migrate-"+stamp, rel)
		slog.Info("マイグレーション前のバックアップを作成します", "path", dst)
		return db.BackupTo(ctx, dst)
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for _, db := range s.apps {
		errs = append(errs, db.Close())
	}
	if s.core != nil {
		errs = append(errs, s.core.Close())
	}
	return errors.Join(errs...)
}

// app は本番か開発ブランチのDBを返す。
func (s *Service) app(id string) (*store.DB, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if db, ok := s.apps[id]; ok {
		return db, nil
	}
	return nil, notFound("アプリ")
}

// mainApp は本番のDBだけを返す。
func (s *Service) mainApp(id string) (*store.DB, error) {
	if strings.Contains(id, "@") {
		return nil, notFound("アプリ")
	}
	return s.app(id)
}

func (s *Service) appIDs(ctx context.Context) (ids []string, err error) {
	err = s.core.Read(ctx, func(tx *sql.Tx) error {
		ids, err = stringList(ctx, tx, "SELECT id FROM apps WHERE status = 'active' ORDER BY id")
		return err
	})
	return
}

func newID() string { return uuid.Must(uuid.NewV7()).String() }

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// collect は行を順に読み、scan の結果を集める。結果がなければ空スライスを返す。
func collect[T any](ctx context.Context, q querier, scan func(*sql.Rows) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func stringList(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	return collect(ctx, q, func(r *sql.Rows) (v string, err error) { err = r.Scan(&v); return }, query, args...)
}

func affected(res sql.Result, err error, what string) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return notFound(what)
}
