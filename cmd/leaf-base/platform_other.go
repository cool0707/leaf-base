//go:build !windows

package main

import "context"

func runPlatform(serve func(context.Context, func()) error) error { return runConsole(serve) }
