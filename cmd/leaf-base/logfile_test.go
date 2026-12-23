package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLogRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	l, err := openLog(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i := range byte(logKeep + 3) {
		if _, err := l.Write(bytes.Repeat([]byte{'a' + i}, logMaxBytes)); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(path + "*")
	if len(files) != logKeep+1 {
		t.Fatalf("%v", files)
	}
	for name, want := range map[string]byte{path: 'a' + logKeep + 2, path + ".1": 'a' + logKeep + 1} {
		if b, err := os.ReadFile(name); err != nil || b[0] != want {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
