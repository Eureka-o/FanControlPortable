package guiapp

import (
	"context"
	"testing"
	"time"
)

func TestReconnectCoreStandsDownDuringShutdown(t *testing.T) {
	app := &App{}
	app.signalShutdown()
	app.reconnectCore()
}

func TestStartIPCWatchdogExitsPromptlyOnShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app := &App{ctx: ctx}
	done := make(chan struct{})
	stopCh := app.shutdownChan()
	go func() {
		<-stopCh
		close(done)
	}()

	app.startIPCWatchdog()
	app.signalShutdown()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected signalShutdown to unblock IPC watchdog promptly")
	}

	// Cancel context path should also be safe if invoked repeatedly.
	cancel()
	app.signalShutdown()
}

func TestNextIPCWatchdogInterval(t *testing.T) {
	if got := nextIPCWatchdogInterval(true, true); got != ipcWatchdogHiddenInterval {
		t.Fatalf("hidden+connected = %v, want %v", got, ipcWatchdogHiddenInterval)
	}
	if got := nextIPCWatchdogInterval(true, false); got != ipcWatchdogInterval {
		t.Fatalf("hidden+disconnected = %v, want %v", got, ipcWatchdogInterval)
	}
	if got := nextIPCWatchdogInterval(false, true); got != ipcWatchdogInterval {
		t.Fatalf("visible+connected = %v, want %v", got, ipcWatchdogInterval)
	}
}
