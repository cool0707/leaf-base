//go:build !windows

package main

import (
	"context"
	"os/exec"
	"runtime"
)

func runPlatform(serve func(context.Context, func()) error) error { return runConsole(serve) }

func doubleClicked() bool { return false }

func checkPlace(string) error { return nil }

func openBrowser(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
