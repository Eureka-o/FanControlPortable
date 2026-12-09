package hidwin

import (
	"context"
	"errors"
	"strings"
	"time"
)

var (
	ErrUnsupportedPlatform = errors.New("hidwin is only supported on Windows")
	ErrDeviceClosed        = errors.New("hid device is closed or invalidated")
	ErrEndpointQuarantined = errors.New("hid endpoint is quarantined while previous blocking I/O unwinds")
	ErrInvalidReportLength = errors.New("hid report length does not match device caps")
)

type WriteOutcome int

const (
	WriteFailedOrCancelled WriteOutcome = iota
	WriteSucceeded
	WriteUnknown
)

// DeviceInfo describes an enumerated HID interface with exact caps from HidD/HidP.
type DeviceInfo struct {
	Path                  string
	NormalizedID          string
	VID                   uint16
	PID                   uint16
	Version               uint16
	UsagePage             uint16
	Usage                 uint16
	InputReportByteLen    uint16
	OutputReportByteLen   uint16
	FeatureReportByteLen  uint16
	Manufacturer          string
	Product               string
}

// Filter narrows HID enumeration. Zero fields are treated as wildcards.
type Filter struct {
	VID       uint16
	PID       uint16
	UsagePage uint16
	Usage     uint16
}

// Device is the minimal HID I/O contract consumed by Go drivers and the JS driver sandbox.
type Device interface {
	Info() DeviceInfo
	WriteInterrupt(report []byte, deadline time.Time) (WriteOutcome, error)
	SetOutputReport(report []byte, deadline time.Time) error
	WriteWithFallback(report []byte, deadline time.Time) error
	ReadInterrupt(deadline time.Time) ([]byte, error)
	GetInputReport(reportID byte, length int, deadline time.Time) ([]byte, error)
	GetFeatureReport(reportID byte, length int, deadline time.Time) ([]byte, error)
	SetFeatureReport(report []byte, deadline time.Time) error
	Close() error
}

// Provider abstracts enumeration and opening so unit tests can inject virtual HID hardware.
type Provider interface {
	Enumerate(filter Filter) ([]DeviceInfo, error)
	OpenPath(path string) (Device, error)
}

func NormalizePath(path string) string {
	return strings.ToLower(strings.TrimSpace(path))
}

// MatchesFilter checks whether info satisfies all non-zero fields of f.
func (info DeviceInfo) MatchesFilter(f Filter) bool {
	if f.VID != 0 && info.VID != f.VID {
		return false
	}
	if f.PID != 0 && info.PID != f.PID {
		return false
	}
	if f.UsagePage != 0 && info.UsagePage != f.UsagePage {
		return false
	}
	if f.Usage != 0 && info.Usage != f.Usage {
		return false
	}
	return true
}

// ExecuteWriteWithFallback enforces the shared-deadline, non-duplicating fallback contract:
//   - WriteInterrupt runs first (capped at primaryStepCap if smaller than remaining budget).
//   - WriteSucceeded returns nil immediately (never falls back, preventing duplicate frames).
//   - WriteFailedOrCancelled falls back to SetOutputReport using the SAME absolute deadline.
//   - WriteUnknown returns the error without falling back.
func ExecuteWriteWithFallback(
	nowFn func() time.Time,
	primaryStepCap time.Duration,
	deadline time.Time,
	writeInterrupt func(stepDeadline time.Time) (WriteOutcome, error),
	setOutputReport func(finalDeadline time.Time) error,
) error {
	if nowFn == nil {
		nowFn = time.Now
	}
	if primaryStepCap <= 0 {
		primaryStepCap = 300 * time.Millisecond
	}
	now := nowFn()
	if !deadline.IsZero() && !now.Before(deadline) {
		return context.DeadlineExceeded
	}

	stepDeadline := now.Add(primaryStepCap)
	if !deadline.IsZero() {
		// Reserve a sliver for fallback when total budget is tight, otherwise cap step 1.
		remaining := deadline.Sub(now)
		if remaining <= primaryStepCap {
			half := remaining / 2
			if half >= 50*time.Millisecond {
				stepDeadline = now.Add(half)
			} else {
				stepDeadline = deadline
			}
		}
	}

	outcome, err := writeInterrupt(stepDeadline)
	switch outcome {
	case WriteSucceeded:
		return nil
	case WriteUnknown:
		if err != nil {
			return err
		}
		return errors.New("hid interrupt write outcome unknown; fallback suppressed")
	case WriteFailedOrCancelled:
		if !deadline.IsZero() && !nowFn().Before(deadline) {
			if err != nil {
				return err
			}
			return context.DeadlineExceeded
		}
		return setOutputReport(deadline)
	default:
		return err
	}
}
