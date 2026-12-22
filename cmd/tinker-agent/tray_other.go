//go:build (!darwin || !cgo) && !windows

package main

import "context"

func runWithTray(ctx context.Context, _ context.CancelFunc, _ string, runAgent func(context.Context) error) error {
	return runAgent(ctx)
}
