//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Cocoa -framework CoreGraphics

#include <stdlib.h>

extern int hasDarwinGUISession(void);
extern void runDarwinTray(const char *listen);
extern void stopDarwinTray(void);
*/
import "C"

import (
	"context"
	"runtime"
	"sync"
	"unsafe"
)

var (
	darwinTrayMu     sync.Mutex
	darwinTrayCancel context.CancelFunc
)

//export goTrayQuit
func goTrayQuit() {
	darwinTrayMu.Lock()
	cancel := darwinTrayCancel
	darwinTrayMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func runWithTray(ctx context.Context, cancel context.CancelFunc, listen string, runAgent func(context.Context) error) error {
	if C.hasDarwinGUISession() == 0 {
		return runAgent(ctx)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	darwinTrayMu.Lock()
	darwinTrayCancel = cancel
	darwinTrayMu.Unlock()

	errCh := make(chan error, 1)
	go func() {
		errCh <- runAgent(ctx)
		C.stopDarwinTray()
	}()

	go func() {
		<-ctx.Done()
		C.stopDarwinTray()
	}()

	cListen := C.CString(listen)
	defer C.free(unsafe.Pointer(cListen))
	C.runDarwinTray(cListen)

	return <-errCh
}
