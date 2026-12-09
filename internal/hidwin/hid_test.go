package hidwin

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestExecuteWriteWithFallbackNeverDuplicatesOnSuccess(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	fallbackCalled := false

	err := ExecuteWriteWithFallback(
		func() time.Time { return now },
		300*time.Millisecond,
		now.Add(450*time.Millisecond),
		func(stepDeadline time.Time) (WriteOutcome, error) {
			if !stepDeadline.Equal(now.Add(300 * time.Millisecond)) {
				t.Fatalf("unexpected step deadline: %v", stepDeadline.Sub(now))
			}
			return WriteSucceeded, nil
		},
		func(finalDeadline time.Time) error {
			fallbackCalled = true
			return nil
		},
	)
	if err != nil {
		t.Fatalf("expected nil err, got %v", err)
	}
	if fallbackCalled {
		t.Fatal("fallback MUST NOT be called when interrupt write succeeded")
	}
}

func TestExecuteWriteWithFallbackTriggersOnErrorAndTimeoutWithinSharedDeadline(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC)
	totalDeadline := now.Add(450 * time.Millisecond)

	// Case 1: Normal WriteFile error -> falls back to SetOutputReport with shared deadline.
	var gotFallbackDeadline time.Time
	err := ExecuteWriteWithFallback(
		func() time.Time { return now },
		300*time.Millisecond,
		totalDeadline,
		func(stepDeadline time.Time) (WriteOutcome, error) {
			now = now.Add(15 * time.Millisecond)
			return WriteFailedOrCancelled, errors.New("write error")
		},
		func(finalDeadline time.Time) error {
			gotFallbackDeadline = finalDeadline
			return nil
		},
	)
	if err != nil {
		t.Fatalf("expected fallback success, got %v", err)
	}
	if !gotFallbackDeadline.Equal(totalDeadline) {
		t.Fatalf("fallback deadline %v != shared total deadline %v", gotFallbackDeadline, totalDeadline)
	}

	// Case 2: WriteUnknown MUST NOT fall back (prevents duplicate power frame!).
	fallbackCalled := false
	err = ExecuteWriteWithFallback(
		func() time.Time { return now },
		300*time.Millisecond,
		totalDeadline,
		func(stepDeadline time.Time) (WriteOutcome, error) {
			return WriteUnknown, context.DeadlineExceeded
		},
		func(finalDeadline time.Time) error {
			fallbackCalled = true
			return nil
		},
	)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if fallbackCalled {
		t.Fatal("WriteUnknown must suppress fallback")
	}

	// Case 3: Total deadline already expired -> skip fallback.
	fallbackCalled = false
	err = ExecuteWriteWithFallback(
		func() time.Time { return now },
		300*time.Millisecond,
		totalDeadline,
		func(stepDeadline time.Time) (WriteOutcome, error) {
			now = totalDeadline.Add(time.Millisecond)
			return WriteFailedOrCancelled, context.DeadlineExceeded
		},
		func(finalDeadline time.Time) error {
			fallbackCalled = true
			return nil
		},
	)
	if !errors.Is(err, context.DeadlineExceeded) || fallbackCalled {
		t.Fatalf("expected deadline skip without fallback, err=%v called=%v", err, fallbackCalled)
	}
}

func TestDeviceInfoMatchesFilter(t *testing.T) {
	info := DeviceInfo{VID: 0x4348, PID: 0xF500, UsagePage: 0xFF00, Usage: 0x0001}
	if !info.MatchesFilter(Filter{VID: 0x4348, PID: 0xF500, UsagePage: 0xFF00, Usage: 0x0001}) {
		t.Fatal("exact filter should match")
	}
	if !info.MatchesFilter(Filter{VID: 0x4348}) {
		t.Fatal("partial VID filter should match")
	}
	if info.MatchesFilter(Filter{VID: 0x4348, PID: 0xF501}) {
		t.Fatal("mismatched PID should not match")
	}
}
