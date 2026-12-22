//go:build windows

package main

import (
	"context"

	"golang.org/x/sys/windows/svc"
)

// serviceName must match the name install-windows.ps1 registers.
const serviceName = "TinkerAgent"

// runService hands the Agent to the Windows Service Control Manager.
// When Windows asks the service to stop (or shuts down), the context is
// cancelled so running Minecraft servers are saved first.
func runService(run func(context.Context) error) error {
	return svc.Run(serviceName, &handler{run: run})
}

type handler struct {
	run func(context.Context) error
}

func (h *handler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	status <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.run(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: accepts}

	for {
		select {
		case err := <-done:
			if err != nil {
				return true, 1 // non-zero tells Windows to apply the restart-on-failure policy
			}
			return false, 0
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus
			case svc.Stop, svc.Shutdown:
				// Saving worlds can take up to a minute; tell Windows to wait.
				status <- svc.Status{State: svc.StopPending, WaitHint: 90_000}
				cancel()
			}
		}
	}
}
