package main

import (
	"context"

	"golang.org/x/sys/windows/svc"
)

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
