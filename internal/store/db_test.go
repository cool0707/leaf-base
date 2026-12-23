package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func open(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestPragmasAndPathEscaping(t *testing.T) {
	name := "空白 と?#%.db"
	if runtime.GOOS == "windows" { // ? はファイル名に使えない
		name = strings.ReplaceAll(name, "?", "")
	}
	db := open(t, filepath.Join(t.TempDir(), name))
	for q, want := range map[string]string{"journal_mode": "wal", "synchronous": "2", "foreign_keys": "1", "busy_timeout": "5000"} {
		var got string
		if err := db.w.QueryRow("PRAGMA " + q).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", q, got, err, want)
		}
	}
}

func TestWriteIsSerializedAndRollsBack(t *testing.T) {
	ctx := context.Background()
	db := open(t, filepath.Join(t.TempDir(), "a.db"))
	if err := db.Migrate(ctx, []string{"CREATE TABLE n (v INTEGER) STRICT; INSERT INTO n VALUES (0)"}, nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			err := db.Write(ctx, func(tx *sql.Tx) error { // 読んでから書く処理が失われないこと
				var v int
				if err := tx.QueryRow("SELECT v FROM n").Scan(&v); err != nil {
					return err
				}
				_, err := tx.Exec("UPDATE n SET v = ?", v+1)
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	boom := errors.New("boom")
	if err := db.Write(ctx, func(tx *sql.Tx) error { tx.Exec("UPDATE n SET v = -1"); return boom }); err != boom {
		t.Fatal(err)
	}
	var v int
	db.Read(ctx, func(tx *sql.Tx) error { return tx.QueryRow("SELECT v FROM n").Scan(&v) })
	if v != 50 {
		t.Fatalf("v = %d, want 50", v)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error { _, err := tx.Exec("DELETE FROM n"); return err }); err == nil {
		t.Fatal("読み取り用の接続で書き込めてしまった")
	}
}

func TestMigrate(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.db")
	db := open(t, path)
	v1 := "CREATE TABLE a (x TEXT) STRICT"
	backups := 0
	backup := func() error { backups++; return nil }
	step := func(steps ...string) error { return db.Migrate(ctx, steps, backup) }
	if err := step(v1); err != nil || backups != 0 {
		t.Fatal(err, backups)
	}
	if err := step(v1, "CREATE TABLE b (x TEXT) STRICT; broken"); err == nil {
		t.Fatal("壊れた手順が成功した")
	}
	if err := step(v1, "CREATE TABLE b (x TEXT) STRICT"); err != nil { // 失敗した手順は跡を残さない
		t.Fatal(err)
	}
	if backups != 2 {
		t.Fatalf("backups = %d", backups)
	}
	if err := step(v1); err == nil || !strings.Contains(err.Error(), "新しい") {
		t.Fatalf("新しいDBを古い版で開けてしまった: %v", err)
	}
}

func TestLockDir(t *testing.T) {
	dir := t.TempDir()
	l, err := LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockDir(dir); err == nil {
		t.Fatal("二重にロックできた")
	}
	l.Release()
	l, err = LockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
}
