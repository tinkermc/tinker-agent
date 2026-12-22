//go:build !windows

package main

import (
	"context"
	"errors"
)

func runService(func(context.Context) error) error {
	return errors.New("--service is only for Windows; use systemd or launchd instead")
}
