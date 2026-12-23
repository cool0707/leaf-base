package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// doubleClicked は、エクスプローラーなどから単独で起動され、専用のコンソールが開いたかを返す。
// コマンドプロンプトから起動した場合は、同じコンソールにコマンドプロンプト自身もいる。
func doubleClicked() bool {
	var session uint32 // 0 はサービスなど、画面のない環境
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil || session == 0 {
		return false
	}
	var pids [2]uint32
	n, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)))
	return n == 1
}

// checkPlace は、ダブルクリックで使い始めるとデータを失う場所を断る。
func checkPlace(dir string) error {
	temp := os.TempDir()
	if p, err := windows.UTF16PtrFromString(temp); err == nil { // C:\Users\LONGNA~1 のような短い名前のことがある
		buf := make([]uint16, windows.MAX_LONG_PATH)
		if n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf))); err == nil && n > 0 && int(n) < len(buf) {
			temp = windows.UTF16ToString(buf[:n])
		}
	}
	if rel, err := filepath.Rel(temp, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, `..\`) {
		return errors.New("一時フォルダーから起動されています。ZIPファイルの中から直接開かず、展開してから起動してください")
	}
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(dir) + `\`)
	if err != nil {
		return err
	}
	if windows.GetDriveType(root) == windows.DRIVE_REMOTE {
		return errors.New("共有フォルダーでは使えません。このパソコンの中のフォルダーに置いてください")
	}
	return nil
}

func openBrowser(url string) error {
	u, err := windows.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, nil, u, nil, nil, windows.SW_SHOWNORMAL)
}

// runPlatform は、サービスとして起動された場合に Windows のサービス制御に応答する。
func runPlatform(serve func(context.Context, func()) error) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isService {
		return runConsole(serve)
	}
	h := &winService{serve: serve}
	if err := svc.Run("leaf-base", h); err != nil {
		return err
	}
	return h.err
}

type winService struct {
	serve func(context.Context, func()) error
	err   error
}

func (w *winService) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- w.serve(ctx, func() { close(ready) }) }()
	for {
		select {
		case <-ready:
			ready = nil
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
		case w.err = <-done:
			if w.err != nil {
				return true, 1
			}
			return false, 0
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 30000}
				cancel()
			}
		}
	}
}
