package driver

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOwnershipPriorityAndMultipleCandidates(t *testing.T) {
	arb := NewDeviceOwnershipArbiter()

	// External plugin beats builtin driver; builtin beats compat profile.
	decision := arb.EvaluateCandidates([]DiscoveredEndpoint{
		{ID: "wifi://192.168.1.2", Transport: "wifi", Source: EndpointSourceCompatProfile},
		{ID: "hid://flydigi-1", Transport: "hid", Source: EndpointSourceBuiltinDriver},
		{ID: "hid://f50pro-1", Transport: "hid", Source: EndpointSourceExternalPlugin},
	}, "", false)
	if decision.Kind != DecisionConnect || decision.Selected == nil || decision.Selected.ID != "hid://f50pro-1" {
		t.Fatalf("expected external plugin hid://f50pro-1, got %+v", decision)
	}

	// WiFi priority affects ranking while preserving the profile source.
	decision = arb.EvaluateCandidates([]DiscoveredEndpoint{
		{ID: "wifi://192.168.1.2", Transport: "wifi", Source: EndpointSourceCompatProfile},
		{ID: "hid://f50pro-1", Transport: "hid", Source: EndpointSourceExternalPlugin},
	}, "", true)
	if decision.Kind != DecisionConnect || decision.Selected == nil || decision.Selected.ID != "wifi://192.168.1.2" ||
		decision.Selected.Source != EndpointSourceCompatProfile {
		t.Fatalf("expected wifi priority to win, got %+v", decision)
	}

	// Two physical devices of identical model/profile tie -> DecisionNeedsSelection (no blind overwrite).
	decision = arb.EvaluateCandidates([]DiscoveredEndpoint{
		{ID: `\\?\hid#vid_4348&pid_f500#7&1111`, ProfileID: "driver-hkc-f50pro", Transport: "hid", Source: EndpointSourceExternalPlugin},
		{ID: `\\?\hid#vid_4348&pid_f500#7&2222`, ProfileID: "driver-hkc-f50pro", Transport: "hid", Source: EndpointSourceExternalPlugin},
	}, "", false)
	if decision.Kind != DecisionNeedsSelection || len(decision.Candidates) != 2 {
		t.Fatalf("expected DecisionNeedsSelection with 2 candidates, got %+v", decision)
	}

	// Explicit user pin resolves the tie even during cooldown and beats WiFi priority.
	arb.MarkEndpointFailed(`\\?\hid#vid_4348&pid_f500#7&2222`, time.Minute)
	decision = arb.EvaluateCandidates([]DiscoveredEndpoint{
		{ID: "wifi://192.168.1.2", Transport: "wifi", Source: EndpointSourceCompatProfile, TransportPriority: 500},
		{ID: `\\?\hid#vid_4348&pid_f500#7&1111`, ProfileID: "driver-hkc-f50pro", Transport: "hid", Source: EndpointSourceExternalPlugin},
		{ID: `\\?\hid#vid_4348&pid_f500#7&2222`, ProfileID: "driver-hkc-f50pro", Transport: "hid", Source: EndpointSourceExternalPlugin},
	}, `\\?\hid#vid_4348&pid_f500#7&2222`, true)
	if decision.Kind != DecisionConnect || decision.Selected == nil || decision.Selected.ID != `\\?\hid#vid_4348&pid_f500#7&2222` ||
		decision.Selected.Source != EndpointSourceExternalPlugin {
		t.Fatalf("expected pinned endpoint to win, got %+v", decision)
	}
}

func TestOwnershipPerEndpointCooldownDoesNotBlockOthers(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	arb := NewDeviceOwnershipArbiter()
	arb.SetClock(func() time.Time { return now })

	arb.MarkEndpointFailed("ble://dead-device", 30*time.Second)
	decision := arb.EvaluateCandidates([]DiscoveredEndpoint{
		{ID: "ble://dead-device", Transport: "ble", Source: EndpointSourceBuiltinDriver},
		{ID: "hid://healthy-device", Transport: "hid", Source: EndpointSourceBuiltinDriver},
	}, "", false)
	if decision.Kind != DecisionConnect || decision.Selected.ID != "hid://healthy-device" {
		t.Fatalf("expected healthy HID device to be selected, got %+v", decision)
	}

	// After cooldown expires, BLE candidate becomes eligible again.
	now = now.Add(31 * time.Second)
	if arb.IsEndpointCoolingDown("ble://dead-device") {
		t.Fatalf("expected cooldown to expire")
	}
}

func TestOwnershipPreemptionRulesAndGenerationFirstRelease(t *testing.T) {
	arb := NewDeviceOwnershipArbiter()
	leaseBlocked := false
	monitorOnly := false
	arb.SetHooks(func() bool { return monitorOnly }, func(gen uint64) bool { return leaseBlocked })

	gen1, _, ok, _ := arb.CommitConnect(0, ActiveSession{
		DriverID:     "builtin.blackshark.ble",
		DeviceFamily: "blackshark-brb02",
		Endpoint: DiscoveredEndpoint{
			ID:                "ble://aa:bb:cc",
			DeviceFamily:      "blackshark-brb02",
			Transport:         "ble",
			TransportPriority: TransportPriorityBLE,
		},
	}, false)
	if !ok || gen1 == 0 {
		t.Fatalf("initial commit failed")
	}

	// Different device family must NOT preempt active session.
	allowed, reason := arb.CanPreempt(DiscoveredEndpoint{
		ID:                "hid://f50pro-1",
		DeviceFamily:      "hkc-f50pro",
		Transport:         "hid",
		TransportPriority: TransportPriorityHID,
	})
	if allowed || reason != "different-device-family" {
		t.Fatalf("expected different family preemption denied, got allowed=%v reason=%s", allowed, reason)
	}

	// Same family with higher transport priority (USB > BLE) is blocked during exclusive lease.
	usbCand := DiscoveredEndpoint{
		ID:                "usb://blackshark-1",
		DeviceFamily:      "blackshark-brb02",
		Transport:         "usb",
		TransportPriority: TransportPriorityUSB,
	}
	leaseBlocked = true
	if allowed, reason := arb.CanPreempt(usbCand); allowed || reason != "exclusive-lease-active" {
		t.Fatalf("expected lease to block preemption, got allowed=%v reason=%s", allowed, reason)
	}

	// Once lease ends, same-family USB atomically preempts BLE.
	leaseBlocked = false
	gen2, replaced, ok, _ := arb.CommitConnect(gen1, ActiveSession{
		DriverID:     "builtin.blackshark.usb",
		DeviceFamily: "blackshark-brb02",
		Endpoint:     usbCand,
	}, true)
	if !ok || gen2 <= gen1 || replaced == nil || replaced.Endpoint.ID != "ble://aa:bb:cc" {
		t.Fatalf("expected USB preemption commit, got ok=%v gen2=%d replaced=%+v", ok, gen2, replaced)
	}

	// Stale generation release must NOT invoke cleanup or touch gen2!
	cleanupCalled := false
	if arb.ReleaseIfGeneration(gen1, func(ActiveSession) { cleanupCalled = true }) {
		t.Fatalf("stale release must return false")
	}
	if cleanupCalled || arb.Active() == nil || arb.Active().Generation != gen2 {
		t.Fatalf("stale release damaged active session")
	}

	// Monitor-only mode blocks new commits.
	monitorOnly = true
	if _, _, ok, reason := arb.CommitConnect(gen2, ActiveSession{DriverID: "x"}, false); ok || reason != "monitor-only" {
		t.Fatalf("expected monitor-only denial, got ok=%v reason=%s", ok, reason)
	}
}

func TestControlWriteArbiterCoalesceCancelZeroTargetAndOutcomes(t *testing.T) {
	arb := NewControlWriteArbiter()
	arb.SetGeneration(1)
	epoch1 := arb.BumpControlEpoch()

	blockFirst := make(chan struct{})
	firstStarted := make(chan struct{})
	var mu sync.Mutex
	var outcomes []WriteOutcome
	var executedTargets []int
	doneAll := make(chan struct{})
	var remaining atomic.Int32
	remaining.Store(3)

	record := func(res WriteResult) {
		mu.Lock()
		outcomes = append(outcomes, res.Outcome)
		mu.Unlock()
		if remaining.Add(-1) == 0 {
			close(doneAll)
		}
	}

	// 1) In-flight smart control write (target=300)
	arb.Submit(WriteTask{
		Priority:     PrioritySmartControl,
		Generation:   1,
		ControlEpoch: epoch1,
		Intent:       "smart-control",
		CoalesceKey:  "smart-control",
		HasTarget:    true,
		TargetValue:  300,
		TargetUnit:   ControlUnitPercent1000,
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			close(firstStarted)
			<-blockFirst
			mu.Lock()
			executedTargets = append(executedTargets, 300)
			mu.Unlock()
			return OutcomeWritten, nil
		},
		OnDone: record,
	})
	<-firstStarted

	// 2) Queued smart control write (target=500) - will be coalesced by #3!
	arb.Submit(WriteTask{
		Priority:     PrioritySmartControl,
		Generation:   1,
		ControlEpoch: epoch1,
		Intent:       "smart-control",
		CoalesceKey:  "smart-control",
		HasTarget:    true,
		TargetValue:  500,
		TargetUnit:   ControlUnitPercent1000,
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			t.Errorf("coalesced task should never execute")
			return OutcomeWritten, nil
		},
		OnDone: record,
	})

	// 3) Newer smart control write with explicit 0 target (valid active-stop target!)
	arb.Submit(WriteTask{
		Priority:          PrioritySmartControl,
		Generation:        1,
		ControlEpoch:      epoch1,
		Intent:            "smart-control",
		CoalesceKey:       "smart-control",
		HasTarget:         true,
		TargetValue:       0,
		TargetUnit:        ControlUnitPercent1000,
		KeepaliveInterval: 1500 * time.Millisecond,
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			mu.Lock()
			executedTargets = append(executedTargets, 0)
			mu.Unlock()
			return OutcomeWritten, nil
		},
		OnDone: record,
	})

	close(blockFirst)
	select {
	case <-doneAll:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for write tasks")
	}

	if len(executedTargets) != 2 || executedTargets[0] != 300 || executedTargets[1] != 0 {
		t.Fatalf("unexpected executed targets: %v", executedTargets)
	}
	hasCoalesced := false
	for _, o := range outcomes {
		if o == OutcomeCoalesced {
			hasCoalesced = true
		}
		if o == OutcomeFailed {
			t.Fatalf("coalesced task must not report OutcomeFailed: %v", outcomes)
		}
	}
	if !hasCoalesced {
		t.Fatalf("expected OutcomeCoalesced in %v", outcomes)
	}

	confirmed := arb.ConfirmedTarget()
	if !confirmed.Valid || confirmed.Value != 0 || confirmed.Unit != ControlUnitPercent1000 || confirmed.NextKeepaliveAt.IsZero() {
		t.Fatalf("expected confirmed target 0 with keepalive deadline, got %+v", confirmed)
	}

	// Skipped write (e.g. BlackShark device-side curve follow) must NOT overwrite ConfirmedTarget.
	skipDone := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:     PrioritySmartControl,
		Generation:   1,
		ControlEpoch: epoch1,
		Intent:       "smart-control",
		HasTarget:    true,
		TargetValue:  777,
		TargetUnit:   ControlUnitPercent1000,
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			return OutcomeSkipped, nil
		},
		OnDone: func(r WriteResult) { skipDone <- r },
	})
	res := <-skipDone
	if res.Outcome != OutcomeSkipped {
		t.Fatalf("expected OutcomeSkipped, got %+v", res)
	}
	if arb.ConfirmedTarget().Value != 0 {
		t.Fatalf("skipped write must not modify confirmed target, got %+v", arb.ConfirmedTarget())
	}
}

func TestControlWriteArbiterGenerationNotificationsDoNotCrossSessions(t *testing.T) {
	arb := NewControlWriteArbiter()
	oldUpdates := arb.ConfirmedTargetUpdates()
	arb.SetGeneration(1)
	genOneUpdates := arb.ConfirmedTargetUpdates()
	select {
	case <-genOneUpdates:
	default:
	}
	select {
	case _, ok := <-oldUpdates:
		if ok {
			t.Fatal("old generation notification channel must be closed")
		}
	case <-time.After(time.Second):
		t.Fatal("old generation notification channel was not closed")
	}

	arb.SetGeneration(2)
	genTwoUpdates := arb.ConfirmedTargetUpdates()
	select {
	case <-genTwoUpdates:
	default:
	}
	select {
	case _, ok := <-genOneUpdates:
		if ok {
			t.Fatal("previous generation notification channel must be closed")
		}
	case <-time.After(time.Second):
		t.Fatal("previous generation notification channel was not closed")
	}

	done := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:    PriorityManualOrSettings,
		Generation:  2,
		HasTarget:   true,
		TargetValue: 400,
		TargetUnit:  ControlUnitRPM,
		Execute:     func(context.Context) (WriteOutcome, error) { return OutcomeWritten, nil },
		OnDone:      func(r WriteResult) { done <- r },
	})
	if r := <-done; r.Outcome != OutcomeWritten {
		t.Fatalf("target write failed: %+v", r)
	}
	select {
	case <-genTwoUpdates:
	case <-time.After(time.Second):
		t.Fatal("current generation did not receive target confirmation")
	}
}

func TestControlWriteArbiterPowerSealingSingleDeadlineAndNoDuplicateSend(t *testing.T) {
	arb := NewControlWriteArbiter()
	arb.SetGeneration(7)

	lease, err := arb.AcquireLease(7, "noise-diag", NoiseDiagnosticLeaseScope(), 10*time.Second)
	if err != nil {
		t.Fatalf("AcquireLease failed: %v", err)
	}

	// Start an in-flight write that respects ctx cancellation.
	started := make(chan struct{})
	inFlightDone := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:         PriorityManualOrSettings,
		Generation:       7,
		BypassLeaseOwner: "noise-diag",
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			close(started)
			<-ctx.Done()
			return OutcomeCancelled, ctx.Err()
		},
		OnDone: func(r WriteResult) { inFlightDone <- r },
	})
	<-started

	sealStart := time.Now()
	token, deadline := arb.BeginPowerSeal(7, PowerEventSuspend, 300*time.Millisecond)
	if deadline.Sub(sealStart) > 350*time.Millisecond {
		t.Fatalf("unexpected seal deadline: %v", deadline.Sub(sealStart))
	}

	// Active lease must receive cancellation signal immediately.
	select {
	case <-lease.Ctx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("BeginPowerSeal did not cancel active lease")
	}

	// Post-seal non-power writes (e.g. noise-diag speed restore or keepalive) must be rejected immediately as OutcomeSealed.
	restoreRes := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:   PriorityManualOrSettings,
		Generation: 7,
		Intent:     "noise-diag-restore",
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			t.Errorf("non-power restore write must never run during power seal")
			return OutcomeWritten, nil
		},
		OnDone: func(r WriteResult) { restoreRes <- r },
	})
	if r := <-restoreRes; r.Outcome != OutcomeSealed {
		t.Fatalf("expected OutcomeSealed for restore write, got %+v", r)
	}

	// Authorized power frame executes once and respects seal deadline.
	var powerCalls atomic.Int32
	pRes := arb.SubmitPowerTransaction(context.Background(), token, WriteTask{
		Priority:   PriorityPowerSafety,
		Generation: 7,
		Intent:     "power-suspend",
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Errorf("power transaction ctx missing deadline")
			}
			powerCalls.Add(1)
			return OutcomeWritten, nil
		},
	})
	if pRes.Outcome != OutcomeWritten || powerCalls.Load() != 1 {
		t.Fatalf("expected power transaction written once, got %+v calls=%d", pRes, powerCalls.Load())
	}

	// Second power call under same seal (e.g. WM_ENDSESSION followed by Stop()) must be skipped, never double-sent.
	token2, _ := arb.BeginPowerSeal(7, PowerEventAppExit, 300*time.Millisecond)
	pRes2 := arb.SubmitPowerTransaction(context.Background(), token2, WriteTask{
		Priority:   PriorityPowerSafety,
		Generation: 7,
		Intent:     "app-exit",
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			powerCalls.Add(1)
			return OutcomeWritten, nil
		},
	})
	if pRes2.Outcome != OutcomeSkipped || powerCalls.Load() != 1 {
		t.Fatalf("expected duplicate power transaction skipped, got %+v calls=%d", pRes2, powerCalls.Load())
	}

	// Even after power frame sent, subsequent keepalives stay blocked until new generation / ClearPowerSeal.
	kaRes := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:   PriorityKeepaliveTelemetry,
		Generation: 7,
		Intent:     "keepalive",
		Execute: func(ctx context.Context) (WriteOutcome, error) {
			t.Errorf("keepalive must stay blocked after power frame")
			return OutcomeWritten, nil
		},
		OnDone: func(r WriteResult) { kaRes <- r },
	})
	if r := <-kaRes; r.Outcome != OutcomeSealed {
		t.Fatalf("expected keepalive sealed, got %+v", r)
	}

	lease.Release()
	<-inFlightDone
}

func TestExclusiveLeaseScopesAndTTLCancelOnly(t *testing.T) {
	arb := NewControlWriteArbiter()
	arb.SetGeneration(2)

	// Noise diagnostic lease blocks P2 smart control, allows telemetry + keepalive.
	lease, err := arb.AcquireLease(2, "noise-diag", NoiseDiagnosticLeaseScope(), 40*time.Millisecond)
	if err != nil {
		t.Fatalf("AcquireLease failed: %v", err)
	}

	smartRes := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:   PrioritySmartControl,
		Generation: 2,
		Intent:     "smart-control",
		Execute:    func(ctx context.Context) (WriteOutcome, error) { return OutcomeWritten, nil },
		OnDone:     func(r WriteResult) { smartRes <- r },
	})
	if r := <-smartRes; r.Outcome != OutcomeSkipped {
		t.Fatalf("expected smart-control skipped under noise-diag lease, got %+v", r)
	}

	kaRes := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:   PriorityKeepaliveTelemetry,
		Generation: 2,
		Intent:     "keepalive",
		Execute:    func(ctx context.Context) (WriteOutcome, error) { return OutcomeWritten, nil },
		OnDone:     func(r WriteResult) { kaRes <- r },
	})
	if r := <-kaRes; r.Outcome != OutcomeWritten {
		t.Fatalf("expected keepalive allowed under noise-diag lease, got %+v", r)
	}

	// Wait for TTL expiry: Ctx cancels, but lease remains held until holder calls Release (no stealing behind wire I/O!).
	select {
	case <-lease.Ctx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected lease TTL to cancel Ctx")
	}
	if _, err := arb.AcquireLease(2, "other", WireExclusiveLeaseScope(), time.Second); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict until holder releases, got %v", err)
	}

	lease.Release()
	lease2, err := arb.AcquireLease(2, "blackshark-img", WireExclusiveLeaseScope(), time.Second)
	if err != nil {
		t.Fatalf("expected new lease after release, got %v", err)
	}
	defer lease2.Release()

	// WireExclusive lease blocks keepalive too.
	kaBlocked := make(chan WriteResult, 1)
	arb.Submit(WriteTask{
		Priority:   PriorityKeepaliveTelemetry,
		Generation: 2,
		Intent:     "keepalive",
		Execute:    func(ctx context.Context) (WriteOutcome, error) { return OutcomeWritten, nil },
		OnDone:     func(r WriteResult) { kaBlocked <- r },
	})
	if r := <-kaBlocked; r.Outcome != OutcomeSkipped {
		t.Fatalf("expected keepalive skipped under WireExclusiveLease, got %+v", r)
	}
}

func TestStallDetectorZeroMsFreezeAndDelayedAlert(t *testing.T) {
	var d StallDetector
	base := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)

	// 1. Explicit off -> StateExplicitOff, no alert.
	st := d.Evaluate(StallInput{
		Now: base, Generation: 1, HasTarget: true, TargetValue: 0, MinActiveTarget: 200,
		PhysicalRPM: 0, TelemetryFresh: true, TelemetryValid: true, HostControlled: true,
	})
	if st.State != StateExplicitOff || !st.FreezeLearning || st.AlertActive {
		t.Fatalf("unexpected explicit-off status: %+v", st)
	}

	// 2. Below startup threshold (e.g. 100 < 200) -> StateBelowStartup, no alert.
	st = d.Evaluate(StallInput{
		Now: base.Add(time.Second), Generation: 1, HasTarget: true, TargetValue: 100, MinActiveTarget: 200,
		PhysicalRPM: 0, TelemetryFresh: true, TelemetryValid: true, HostControlled: true,
	})
	if st.State != StateBelowStartup || !st.FreezeLearning || st.AlertActive {
		t.Fatalf("unexpected below-startup status: %+v", st)
	}

	// 3. Expected running (>= 200) + fresh 0 rpm -> 0ms IMMEDIATE learning freeze + window reset, NO alert yet!
	t0 := base.Add(2 * time.Second)
	st = d.Evaluate(StallInput{
		Now: t0, Generation: 1, HasTarget: true, TargetValue: 500, MinActiveTarget: 200,
		PhysicalRPM: 0, TelemetryFresh: true, TelemetryValid: true, HostControlled: true,
		StallDetectDuration: 18 * time.Second,
	})
	if !st.FreezeLearning || !st.ResetLearningWindow || st.AlertActive {
		t.Fatalf("expected immediate 0ms learning freeze without alert, got %+v", st)
	}

	// 4. Stale telemetry in between must NOT unfreeze learning.
	st = d.Evaluate(StallInput{
		Now: t0.Add(10 * time.Second), Generation: 1, HasTarget: true, TargetValue: 500, MinActiveTarget: 200,
		PhysicalRPM: 0, TelemetryFresh: false, TelemetryValid: true, HostControlled: true,
		StallDetectDuration: 18 * time.Second,
	})
	if !st.FreezeLearning || st.AlertActive {
		t.Fatalf("expected still frozen without alert at 10s, got %+v", st)
	}

	// 5. At 18s of continuous 0 rpm -> StateSuspectedStall + AlertActive!
	st = d.Evaluate(StallInput{
		Now: t0.Add(18 * time.Second), Generation: 1, HasTarget: true, TargetValue: 500, MinActiveTarget: 200,
		PhysicalRPM: 0, TelemetryFresh: true, TelemetryValid: true, HostControlled: true,
		StallDetectDuration: 18 * time.Second,
	})
	if st.State != StateSuspectedStall || !st.FreezeLearning || !st.AlertActive {
		t.Fatalf("expected suspected stall alert at 18s, got %+v", st)
	}

	// 6. User presses physical button -> fresh positive RPM resumes learning immediately and clears alert!
	st = d.Evaluate(StallInput{
		Now: t0.Add(20 * time.Second), Generation: 1, HasTarget: true, TargetValue: 500, MinActiveTarget: 200,
		PhysicalRPM: 1850, TelemetryFresh: true, TelemetryValid: true, HostControlled: true,
		StallDetectDuration: 18 * time.Second,
	})
	if st.State != StateRunning || st.FreezeLearning || st.AlertActive {
		t.Fatalf("expected recovery to running on positive RPM, got %+v", st)
	}
}

func TestHardwareFingerprintIndexExcludesBootloader(t *testing.T) {
	idx := NewHardwareFingerprintIndex(BuiltinHardwareFingerprints())

	// Normal HKC F50 Pro matches.
	rec, ok := idx.MatchHID(`\\?\hid#vid_4348&pid_f500#1`, 0x4348, 0xF500, 0xFF00, 0x0001, nil)
	if !ok || rec.PluginID != "driver-hkc-f50pro" || rec.Source != "builtin-index" {
		t.Fatalf("expected HKC F50 Pro match, got ok=%v rec=%+v", ok, rec)
	}

	// Bootloader PID 0xF501 must NOT match.
	if _, ok := idx.MatchHID(`\\?\hid#vid_4348&pid_f501#1`, 0x4348, 0xF501, 0xFF00, 0x0001, nil); ok {
		t.Fatalf("bootloader PID 0xF501 must never match")
	}

	// Already installed plugin should not be recommended.
	if _, ok := idx.MatchHID(`\\?\hid#vid_4348&pid_f500#1`, 0x4348, 0xF500, 0xFF00, 0x0001, map[string]bool{"driver-hkc-f50pro": true}); ok {
		t.Fatalf("installed plugin should not be recommended")
	}
}
