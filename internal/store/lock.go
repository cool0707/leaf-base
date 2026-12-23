package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Lock はデータディレクトリの排他ロック。プロセスが落ちればOSが解放する。
type Lock struct{ f *os.File }

// ErrInUse は、別のプロセスがデータディレクトリを使っていることを表す。
var ErrInUse = errors.New("別のプロセスが使用中です")

// LockDir は1つのデータディレクトリを複数プロセスで開くことを防ぐ。
func LockDir(dir string) (*Lock, error) {
	f, err := os.OpenFile(filepath.Join(dir, "leaf-base.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("データディレクトリ %s は%w: %w", dir, ErrInUse, err)
	}
	return &Lock{f}, nil
}

func (l *Lock) Release() error { return l.f.Close() }
