package driver

import "time"

type OperationalState string

const (
	StateExplicitOff    OperationalState = "explicit_off"
	StateBelowStartup   OperationalState = "below_startup"
	StateSpinUpWait     OperationalState = "spin_up_wait"
	StateRunning        OperationalState = "running"
	StateSuspectedStall OperationalState = "suspected_stall"
)

const (
	DefaultSpinUpGrace         = 6 * time.Second
	DefaultStallDetectDuration = 18 * time.Second
)

type StallInput struct {
	Now                 time.Time
	Generation          uint64
	HasTarget           bool
	TargetValue         int
	MinActiveTarget     int
	PhysicalRPM         int
	TelemetryFresh      bool
	TelemetryValid      bool
	HostControlled      bool
	SpinUpGrace         time.Duration
	StallDetectDuration time.Duration
}

type StallStatus struct {
	State               OperationalState
	FreezeLearning      bool
	ResetLearningWindow bool
	AlertActive         bool
	ZeroSince           time.Time
	StalledFor          time.Duration
}

// StallDetector tracks the 5-state fan operational lifecycle and decouples
// 0ms learning freeze from delayed user-facing stall alerts (e.g. HKC F50 Pro deep-stop lock-in).
type StallDetector struct {
	generation       uint64
	lastExpectedSpin bool
	spinUpStartedAt  time.Time
	zeroSince        time.Time
	learningFrozen   bool
	lastState        OperationalState
}

func (d *StallDetector) Reset(gen uint64) {
	d.generation = gen
	d.lastExpectedSpin = false
	d.spinUpStartedAt = time.Time{}
	d.zeroSince = time.Time{}
	d.learningFrozen = false
	d.lastState = ""
}

// Evaluate updates state from the latest target + telemetry observation.
func (d *StallDetector) Evaluate(in StallInput) StallStatus {
	if in.Generation != d.generation {
		d.Reset(in.Generation)
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	spinUpGrace := in.SpinUpGrace
	if spinUpGrace <= 0 {
		spinUpGrace = DefaultSpinUpGrace
	}
	stallDuration := in.StallDetectDuration
	if stallDuration <= 0 {
		stallDuration = DefaultStallDetectDuration
	}

	if !in.HasTarget || in.TargetValue <= 0 {
		d.lastExpectedSpin = false
		d.spinUpStartedAt = time.Time{}
		d.zeroSince = time.Time{}
		d.learningFrozen = false
		d.lastState = StateExplicitOff
		return StallStatus{
			State:          StateExplicitOff,
			FreezeLearning: true, // Explicit 0 target is never an active cooling steady-state point.
		}
	}

	minActive := in.MinActiveTarget
	if minActive > 0 && in.TargetValue < minActive {
		d.lastExpectedSpin = false
		d.spinUpStartedAt = time.Time{}
		d.zeroSince = time.Time{}
		d.learningFrozen = false
		d.lastState = StateBelowStartup
		return StallStatus{
			State:          StateBelowStartup,
			FreezeLearning: true,
		}
	}

	// Expected to spin (>= MinActiveTarget, or > 0 when MinActiveTarget == 0).
	if !d.lastExpectedSpin {
		d.lastExpectedSpin = true
		d.spinUpStartedAt = now
		d.zeroSince = time.Time{}
	}

	// Fresh positive physical RPM clears stall tracking and unfreezes learning immediately.
	if in.TelemetryFresh && in.TelemetryValid && in.PhysicalRPM > 0 {
		d.zeroSince = time.Time{}
		d.learningFrozen = false
		d.spinUpStartedAt = time.Time{}
		d.lastState = StateRunning
		return StallStatus{
			State:          StateRunning,
			FreezeLearning: false,
			AlertActive:    false,
		}
	}

	// Fresh valid 0 RPM while host expects the fan to spin:
	// Freeze learning at 0ms and reset the learning observer window immediately.
	if in.HostControlled && in.TelemetryFresh && in.TelemetryValid && in.PhysicalRPM == 0 {
		wasFrozen := d.learningFrozen
		d.learningFrozen = true
		if d.zeroSince.IsZero() {
			d.zeroSince = now
		}
		stalledFor := now.Sub(d.zeroSince)
		inSpinUp := !d.spinUpStartedAt.IsZero() && now.Sub(d.spinUpStartedAt) < spinUpGrace

		state := StateRunning
		alert := false
		if stalledFor >= stallDuration {
			state = StateSuspectedStall
			alert = true
		} else if inSpinUp {
			state = StateSpinUpWait
		} else {
			state = StateSpinUpWait
		}
		d.lastState = state
		return StallStatus{
			State:               state,
			FreezeLearning:      true,
			ResetLearningWindow: !wasFrozen,
			AlertActive:         alert,
			ZeroSince:           d.zeroSince,
			StalledFor:          stalledFor,
		}
	}

	// Non-fresh or invalid telemetry: preserve frozen state until a fresh positive RPM arrives.
	if d.learningFrozen {
		stalledFor := time.Duration(0)
		if !d.zeroSince.IsZero() {
			stalledFor = now.Sub(d.zeroSince)
		}
		alert := !d.zeroSince.IsZero() && stalledFor >= stallDuration
		state := d.lastState
		if state == "" {
			state = StateSpinUpWait
		}
		if alert {
			state = StateSuspectedStall
		}
		return StallStatus{
			State:          state,
			FreezeLearning: true,
			AlertActive:    alert,
			ZeroSince:      d.zeroSince,
			StalledFor:     stalledFor,
		}
	}

	// Devices without valid physical RPM feedback (e.g. percent-only WiFi) never stall-freeze.
	if !in.TelemetryValid && !d.learningFrozen {
		d.lastState = StateRunning
		return StallStatus{
			State:          StateRunning,
			FreezeLearning: false,
		}
	}

	// Still within initial spin-up grace window before positive telemetry arrives.
	if !d.spinUpStartedAt.IsZero() && now.Sub(d.spinUpStartedAt) < spinUpGrace {
		d.lastState = StateSpinUpWait
		return StallStatus{
			State:          StateSpinUpWait,
			FreezeLearning: true,
		}
	}

	d.lastState = StateRunning
	return StallStatus{
		State:          StateRunning,
		FreezeLearning: false,
	}
}
