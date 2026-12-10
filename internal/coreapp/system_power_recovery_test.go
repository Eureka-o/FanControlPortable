package coreapp

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestCanceledReconnectDoesNotSuppressResumeRequest(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	ctx, cancel := context.WithCancel(context.Background())
	app.reconnectCancel = cancel
	app.reconnectGeneration = 1
	app.reconnectIntentPriority.Store(reconnectReasonPriority("hid-interface-arrival"))
	app.reconnectInProgress.Store(true)
	t.Cleanup(app.cancelReconnect)

	app.cancelReconnect()
	app.requestReconnect("system-resume", []time.Duration{time.Hour})
	app.reconnectMutex.Lock()
	defer app.reconnectMutex.Unlock()
	if ctx.Err() == nil || app.reconnectGeneration == 1 ||
		app.reconnectIntentPriority.Load() != reconnectReasonPriority("system-resume") {
		t.Fatalf("canceled request retained priority %d at generation %d", app.reconnectIntentPriority.Load(), app.reconnectGeneration)
	}
}

func TestSuspendWakeBypassesRecoveryCooldown(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	app.systemSuspended.Store(true)
	app.suspendGeneration.Add(1)
	app.deviceManager.BlockWrites()
	app.monitoringDone = make(chan struct{})
	atomic.StoreInt64(&app.lastResumeRecoveryUnix, time.Now().UnixNano())
	app.onSystemResume()
	deadline := time.Now().Add(time.Second)
	for (app.systemSuspended.Load() || app.resumeRecoveryRunning.Load()) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if app.systemSuspended.Load() || app.deviceManager.WritesBlocked() {
		t.Fatal("actual wake was dropped by the recovery cooldown")
	}
}

func TestResumeDoesNotUndoLaterManualDisconnect(t *testing.T) {
	app := newTestCoreAppForArbitration(t)
	app.systemSuspended.Store(true)
	app.resumeReconnectWanted.Store(true)
	app.monitoringMutex.Lock()
	app.monitoringDone = make(chan struct{})
	app.monitoringMutex.Unlock()

	app.DisconnectDevice()
	app.handleSystemResume("test", 0, true)
	t.Cleanup(app.cancelReconnect)
	if !app.autoReconnectSuppressed.Load() || app.reconnectInProgress.Load() {
		t.Fatal("resume overwrote the manual disconnect made after suspend")
	}
}
