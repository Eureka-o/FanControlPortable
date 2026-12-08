//go:build !legacydevice && windows && !cgo

package device

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestFlyDigiHIDWinAPIInterruptReadUnblocksWait(t *testing.T) {
	readEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatalf("CreateEvent(readEv) failed: %v", err)
	}
	defer windows.CloseHandle(readEv)

	stopEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatalf("CreateEvent(stopEv) failed: %v", err)
	}
	defer windows.CloseHandle(stopEv)

	dev := &flyDigiHIDDevice{
		readEvent: readEv,
		stopEvent: stopEv,
	}

	done := make(chan uint32, 1)
	started := time.Now()
	go func() {
		res, _ := windows.WaitForMultipleObjects([]windows.Handle{dev.readEvent, dev.stopEvent}, false, 2000)
		done <- res
	}()

	time.Sleep(15 * time.Millisecond)
	dev.InterruptRead()

	select {
	case res := <-done:
		if res != waitObject0+1 {
			t.Fatalf("WaitForMultipleObjects returned 0x%X, want 0x%X (stopEvent)", res, waitObject0+1)
		}
		if elapsed := time.Since(started); elapsed > 400*time.Millisecond {
			t.Fatalf("InterruptRead took too long to wake wait: %s", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("InterruptRead did not unblock WaitForMultipleObjects")
	}
}
