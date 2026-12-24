// Package store はSQLiteファイルへのアクセスを一手に引き受ける。
// ドライバ固有のコードはこのパッケージの外に出さない。
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// DB は1つのSQLiteファイル。書き込みは1本の接続に直列化し、読み取りは並行に行う。
type DB struct {
	path string
	w, r *sql.DB
	gate chan struct{} // 書き込みの順番待ち。database/sql のプール待ちは順序を保証しないため自前で持つ
}

// RegisterFunction は SQL から呼べる関数を登録する。同じ引数には同じ値を返すこと。DBを開く前に呼ぶ。
func RegisterFunction(name string, fn func([]driver.Value) (driver.Value, error)) {
	sqlite.MustRegisterDeterministicScalarFunction(name, -1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return fn(args)
	})
}

func dsn(path string, params ...string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") { // Windows: C:/... -> /C:/...
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	return u.String() + "?" + strings.Join(params, "&"), nil
}

// Open はファイルを開く(なければ作る)。
func Open(path string) (*DB, error) {
	wdsn, err := dsn(path, "_txlock=immediate", "_pragma=busy_timeout(5000)", "_pragma=foreign_keys(1)",
		"_pragma=journal_mode(WAL)", "_pragma=synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	rdsn, err := dsn(path, "_pragma=busy_timeout(5000)", "_pragma=query_only(1)")
	if err != nil {
		return nil, err
	}
	w, err := sql.Open("sqlite", wdsn)
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	if err := w.Ping(); err != nil { // 先に書き込み側を開いてWALモードを確定させる
		w.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	r, err := sql.Open("sqlite", rdsn)
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(8)
	r.SetMaxIdleConns(4)
	return &DB{path: path, w: w, r: r, gate: make(chan struct{}, 1)}, nil
}

func (d *DB) Close() error { return errors.Join(d.r.Close(), d.w.Close()) }

// Write は書き込みトランザクションを実行する。fn がエラーを返せばすべて取り消す。
// fn の中で同じDBの Write を呼ぶとデッドロックする。
func (d *DB) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	select {
	case d.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-d.gate }()
	return inTx(ctx, d.w, nil, fn)
}

// Read は一貫したスナップショットに対して読み取りを行う。
func (d *DB) Read(ctx context.Context, fn func(*sql.Tx) error) error {
	return inTx(ctx, d.r, &sql.TxOptions{ReadOnly: true}, fn)
}

func inTx(ctx context.Context, db *sql.DB, opts *sql.TxOptions, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// BackupTo は稼働中のDBの整合した複製を dst に作る。dst が既にあれば失敗する。
func (d *DB) BackupTo(ctx context.Context, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("backup destination already exists: %s", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	name, err := dsn(d.path, "mode=rw", "_pragma=busy_timeout(5000)") // rw: 削除済みのファイルを空で作り直さない
	if err != nil {
		return err
	}
	c, err := sql.Open("sqlite", name)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.ExecContext(ctx, "VACUUM INTO ?", dst)
	return err
}

// Compact は削除済みのデータが残る空き領域を取り除く。
func (d *DB) Compact(ctx context.Context) error {
	d.gate <- struct{}{}
	defer func() { <-d.gate }()
	_, err := d.w.ExecContext(ctx, "VACUUM")
	return err
}

// Restore は稼働中のDBの内容を src で置き換える。書き込みを止めた状態で before を呼んでから始める。
// ファイルを差し替えずSQLiteのバックアップAPIで1つのトランザクションとして書くため、接続を閉じる必要がなく、
// 途中で落ちても元の内容が残る。
func (d *DB) Restore(ctx context.Context, src string, before func() error) error {
	name, err := dsn(src, "mode=ro")
	if err != nil {
		return err
	}
	select {
	case d.gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-d.gate }()
	if err := before(); err != nil {
		return err
	}
	c, err := d.w.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Raw(func(dc any) error {
		b, err := dc.(interface {
			NewRestore(string) (*sqlite.Backup, error)
		}).NewRestore(name)
		if err != nil {
			return err
		}
		more, err := b.Step(-1)
		if err == nil && more {
			err = errors.New("restore did not complete")
		}
		return errors.Join(err, b.Finish())
	})
}

// Remove は書き込みの終了を待ってDBを閉じ、ファイルを削除する。
func (d *DB) Remove() error {
	d.gate <- struct{}{}
	err := d.Close()
	<-d.gate
	return errors.Join(err, RemoveFiles(d.path))
}

// RemoveFiles はDBファイルと付随するファイルを削除する。
// Windows では読み取り中の接続が閉じるまで削除できないため、少しの間は再試行する。
func RemoveFiles(path string) error {
	var errs []error
	for _, p := range []string{path + "-wal", path + "-shm", path} {
		var err error
		for range 20 {
			if err = os.Remove(p); err == nil || errors.Is(err, os.ErrNotExist) {
				err = nil
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Migrate は user_version を見て未適用の手順だけを1つのトランザクションで適用する。
// 既存データがある場合は適用前に beforeUpgrade を呼ぶ。
func (d *DB) Migrate(ctx context.Context, steps []string, beforeUpgrade func() error) error {
	var v int
	if err := d.w.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v > len(steps) {
		return fmt.Errorf("%s はこのバージョンより新しい leaf-base で作成されています (schema %d > %d)", d.path, v, len(steps))
	}
	if v == len(steps) {
		return nil
	}
	if v > 0 && beforeUpgrade != nil {
		if err := beforeUpgrade(); err != nil {
			return fmt.Errorf("backup before migration: %w", err)
		}
	}
	return d.Write(ctx, func(tx *sql.Tx) error {
		for i := v; i < len(steps); i++ {
			if _, err := tx.ExecContext(ctx, steps[i]); err != nil {
				return fmt.Errorf("migrate %s to %d: %w", d.path, i+1, err)
			}
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(steps)))
		return err
	})
}

// IsUnique は一意制約違反かどうかを返す。
func IsUnique(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) &&
		(e.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || e.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY)
}

const timeLayout = "2006-01-02T15:04:05.000Z"

// Time は日時をDB格納形式(UTC・ミリ秒固定)にする。桁数が揃うため文字列比較で並ぶ。
func Time(t time.Time) string { return t.UTC().Format(timeLayout) }

// Now は現在時刻の格納形式。
func Now() string { return Time(time.Now()) }
