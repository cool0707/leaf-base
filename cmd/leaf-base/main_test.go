package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cool0707/leaf-base/internal/service"
)

func openFor(t *testing.T, c config) (*endpoint, *service.Service) {
	t.Helper()
	svc, err := service.Open(t.Context(), c.Options)
	if err != nil {
		t.Fatal(err)
	}
	e, err := openEndpoint(t.Context(), &c, svc)
	if err != nil {
		t.Fatal(err)
	}
	e.newServer = func() *http.Server {
		return &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })}
	}
	t.Cleanup(func() {
		if e.srv != nil {
			e.srv.Close()
		}
		e.ln.Close()
		svc.Close()
	})
	return e, svc
}

func reach(port int) bool {
	c := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := c.Get("http://127.0.0.1:" + strconv.Itoa(port))
	if err == nil {
		res.Body.Close()
	}
	return err == nil
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestEndpoint(t *testing.T) {
	c := config{interactive: true, Options: service.Options{DataDir: t.TempDir()}}
	e, svc := openFor(t, c)
	if ip := e.ln.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() || e.LAN {
		t.Fatalf("設定前に、ほかのパソコンから開ける: %v", ip)
	}
	if u := e.localURL("TOK"); !strings.HasSuffix(u, ":"+strconv.Itoa(e.Port)+"/#/setup/TOK") {
		t.Fatal(u)
	}
	if e.Info().Fixed || len(e.Info().URLs) != 0 {
		t.Fatalf("%+v", e.Info())
	}
	moved := 0
	e.moved = func() { moved++ }
	e.serve()
	first := e.Port
	if !reach(first) {
		t.Fatal("つながらない")
	}
	// 同じポートのまま公開する
	if err := e.Change(service.ServerSettings{Port: first, LAN: true}); err != nil {
		t.Fatal(err)
	}
	if !e.ln.Addr().(*net.TCPAddr).IP.IsUnspecified() || !reach(first) || len(e.Info().URLs) == 0 {
		t.Fatalf("%v %+v", e.ln.Addr(), e.Info())
	}
	// 使われているポートには変えられず、今のまま続く
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	if err := e.Change(service.ServerSettings{Port: busy.Addr().(*net.TCPAddr).Port}); err == nil {
		t.Fatal("使われているポートに変えられた")
	}
	if e.Port != first || !reach(first) {
		t.Fatal("失敗したのに待受が変わった")
	}
	// つながったままの画面も、切り替えると古い接続では使えなくなる
	keep := &http.Client{Timeout: 2 * time.Second}
	get := func() error {
		res, err := keep.Get("http://127.0.0.1:" + strconv.Itoa(first))
		if err == nil {
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		return err
	}
	if err := get(); err != nil {
		t.Fatal(err)
	}
	next := freePort(t)
	if err := e.Change(service.ServerSettings{Port: next}); err != nil {
		t.Fatal(err)
	}
	if !reach(next) || reach(first) || moved != 2 {
		t.Fatal("ポートが切り替わらない", moved)
	}
	for i := 0; get() == nil; i++ {
		if i == 100 {
			t.Fatal("古い接続が使えるまま")
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case err := <-e.failed:
		t.Fatal("切り替えがエラーとして扱われた", err)
	default:
	}
	// 初回に選んだ待受は、セットアップの途中でやめても残る
	if st, ok, err := svc.ServerSettings(t.Context()); err != nil || !ok || st.Port != first || st.LAN {
		t.Fatalf("%+v %v %v", st, ok, err)
	}
}

// 使い終わった環境では、保存した設定 → 既定値 の順で決まり、引数があれば常にそれを使う。
func TestEndpointPrecedence(t *testing.T) {
	port := freePort(t)
	c := config{Options: service.Options{DataDir: t.TempDir()}}
	svc, err := service.Open(t.Context(), c.Options)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Setup(t.Context(), svc.SetupToken(), "a@example.com", "a", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := svc.InitServerSettings(t.Context(), service.ServerSettings{Port: port}); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	c.interactive = true
	e, svc := openFor(t, c)
	if e.ln.Addr().String() != address(service.ServerSettings{Port: port}) {
		t.Fatal(e.ln.Addr())
	}
	e.ln.Close()
	svc.Close()
	c.addr = "127.0.0.1:0"
	if e, _ = openFor(t, c); e.ln.Addr().(*net.TCPAddr).Port == port || !e.Info().Fixed {
		t.Fatal(e.ln.Addr())
	}
}

// 保存した番号が塞がっていれば別の番号で起動し、空けば元に戻る。
func TestPortTaken(t *testing.T) {
	c := config{Options: service.Options{DataDir: t.TempDir()}}
	svc, err := service.Open(t.Context(), c.Options)
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	if err := svc.InitServerSettings(t.Context(), service.ServerSettings{Port: port, LAN: true}); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	busy, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	e, svc := openFor(t, c)
	if e.Port == port || e.Port == 0 || !e.LAN || e.movedFrom != port || e.ln.Addr().(*net.TCPAddr).Port != e.Port {
		t.Fatalf("%+v %v", e.ServerSettings, e.ln.Addr())
	}
	e.ln.Close()
	svc.Close()
	explicit := c
	explicit.addr = busy.Addr().String()
	svc, err = service.Open(t.Context(), c.Options)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openEndpoint(t.Context(), &explicit, svc); err == nil {
		t.Fatal("引数で指定した番号が、黙って変わった")
	}
	svc.Close()
	busy.Close()
	if e, _ = openFor(t, c); e.Port != port || e.movedFrom != 0 {
		t.Fatalf("%+v", e.ServerSettings)
	}
}

// 二重に起動すると、動いている方をブラウザで開いて終わる。
func TestSecondLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ブラウザの起動を差し替えられない")
	}
	bin, dir := t.TempDir(), t.TempDir()
	opened := filepath.Join(bin, "opened")
	if err := os.WriteFile(filepath.Join(bin, "xdg-open"), []byte("#!/bin/sh\necho \"$1\" >>'"+opened+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	c := config{interactive: true, Options: service.Options{DataDir: dir, BackupKeep: 1}}
	ctx, cancel := context.WithCancel(t.Context())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- run(ctx, c, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}
	if err := run(t.Context(), c, func() { t.Error("2つ目が起動した") }); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for range 100 {
		b, _ := os.ReadFile(opened)
		if lines = strings.Fields(string(b)); len(lines) == 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(lines) != 2 || lines[0] != lines[1] || !strings.Contains(lines[0], "/#/setup/") {
		t.Fatalf("%q", lines)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(addressFile(dir)); err == nil {
		t.Fatal("止めたあともアドレスが残っている")
	}
}
