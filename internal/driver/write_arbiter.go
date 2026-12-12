package driver

import (
	"context"
	"errors"
	"sync"
	"time"
)

type WritePriority int

const (
	PriorityPowerSafety        WritePriority = 0
	PriorityManualOrSettings   WritePriority = 1
	PrioritySmartControl       WritePriority = 2
	PriorityKeepaliveTelemetry WritePriority = 3
)

type WriteOutcome string

const (
	OutcomeWritten   WriteOutcome = "written"
	OutcomeCoalesced WriteOutcome = "coalesced"
	OutcomeCancelled WriteOutcome = "cancelled"
	OutcomeSkipped   WriteOutcome = "skipped"
	OutcomeFailed    WriteOutcome = "failed"
	OutcomeSealed    WriteOutcome = "sealed"
)

var (
	ErrLeaseConflict      = errors.New("exclusive lease already active")
	ErrGenerationMismatch = errors.New("connection generation mismatch")
	ErrPowerSealed        = errors.New("power sealing active")
	ErrInvalidSealToken   = errors.New("invalid or expired power seal token")
)

const DefaultPowerSealBudget = 600 * time.Millisecond

// LeaseScope specifies what concurrent operations an exclusive lease allows or blocks.
type LeaseScope struct {
	AllowTelemetry    bool
	AllowKeepalive    bool
	BlockSmartControl bool
	BlockManual       bool
	BlockPreemption   bool
}

// NoiseDiagnosticLeaseScope blocks P2 smart control and preemption while keeping telemetry and keepalive alive.
func NoiseDiagnosticLeaseScope() LeaseScope {
	return LeaseScope{
		AllowTelemetry:    true,
		AllowKeepalive:    true,
		BlockSmartControl: true,
		BlockManual:       false,
		BlockPreemption:   true,
	}
}

// WireExclusiveLeaseScope reserves full wire exclusivity (e.g., BlackShark screen image transfer).
func WireExclusiveLeaseScope() LeaseScope {
	return LeaseScope{
		AllowTelemetry:    false,
		AllowKeepalive:    false,
		BlockSmartControl: true,
		BlockManual:       true,
		BlockPreemption:   true,
	}
}

// LeaseHandle represents an acquired ExclusiveLease.
// TTL expiration cancels Ctx without revoking ownership behind the holder's back;
// the holder must call Release after finishing wire cleanup.
type LeaseHandle struct {
	ID         uint64
	Owner      string
	Generation uint64
	Scope      LeaseScope
	ExpiresAt  time.Time
	Ctx        context.Context
	Release    func()
}

type activeLease struct {
	id         uint64
	owner      string
	generation uint64
	scope      LeaseScope
	expiresAt  time.Time
	cancel     context.CancelFunc
	ttlTimer   *time.Timer
}

// WriteResult carries the outcome of an arbitrated write task.
type WriteResult struct {
	Outcome      WriteOutcome
	Err          error
	Generation   uint64
	ControlEpoch uint64
	TargetValue  int
	TargetUnit   string
	At           time.Time
}

// WriteTask is an immutable work unit submitted to ControlWriteArbiter.
type WriteTask struct {
	Priority             WritePriority
	Generation           uint64
	ControlEpoch         uint64
	Intent               string
	CoalesceKey          string
	HasTarget            bool
	TargetValue          int
	TargetUnit           string
	BypassLeaseOwner     string
	AllowDuringPowerSeal bool
	KeepaliveInterval    time.Duration
	Execute              func(ctx context.Context) (WriteOutcome, error)
	OnDone               func(WriteResult)
}

type ConfirmedTargetSnapshot struct {
	Valid             bool
	Generation        uint64
	Value             int
	Unit              string
	ConfirmedAt       time.Time
	NextKeepaliveAt   time.Time
	KeepaliveInterval time.Duration
}

// ControlWriteArbiter serializes all writes for the active primary cooler, replacing PushSpeedAsync.
// Lock-ordering invariants:
//   - Execute and OnDone callbacks are NEVER called while holding mu.
//   - The worker NEVER blocks waiting on an ExclusiveLease release while holding mu.
//   - Power sealing seals P1/P2/P3 immediately and bounds the entire power transaction by one absolute deadline.
type ControlWriteArbiter struct {
	mu           sync.Mutex
	generation   uint64
	controlEpoch uint64
	nextLeaseID  uint64
	lease        *activeLease
	nowFn        func() time.Time

	powerSealed       bool
	powerSealGen      uint64
	powerSealToken    uint64
	powerSealEvent    PowerEventKind
	powerSealDeadline time.Time
	powerFrameSent    bool
	powerTxActive     bool

	queues         [4][]*WriteTask
	workerRunning  bool
	inFlightActive bool
	inFlightCancel context.CancelFunc
	inFlightDoneCh chan struct{}

	confirmed      ConfirmedTargetSnapshot
	confirmedEvent chan struct{}
}

func NewControlWriteArbiter() *ControlWriteArbiter {
	return &ControlWriteArbiter{
		nowFn:          time.Now,
		confirmedEvent: make(chan struct{}, 1),
	}
}

func (a *ControlWriteArbiter) SetClock(nowFn func() time.Time) {
	a.mu.Lock()
	if nowFn == nil {
		a.nowFn = time.Now
	} else {
		a.nowFn = nowFn
	}
	a.mu.Unlock()
}

func (a *ControlWriteArbiter) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

func (a *ControlWriteArbiter) ControlEpoch() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.controlEpoch
}

// BumpControlEpoch advances controlEpoch (commit config first, bump epoch, then send)
// and cancels any queued smart-control tasks from earlier epochs with OutcomeCancelled.
func (a *ControlWriteArbiter) BumpControlEpoch() uint64 {
	var cancelled []*WriteTask
	var now time.Time
	var newEpoch uint64

	a.mu.Lock()
	a.controlEpoch++
	newEpoch = a.controlEpoch
	now = a.nowFn()
	remaining := a.queues[PrioritySmartControl][:0]
	for _, t := range a.queues[PrioritySmartControl] {
		if t.ControlEpoch != 0 && t.ControlEpoch != newEpoch {
			cancelled = append(cancelled, t)
		} else {
			remaining = append(remaining, t)
		}
	}
	a.queues[PrioritySmartControl] = remaining
	a.mu.Unlock()

	notifyTasks(cancelled, OutcomeCancelled, nil, now)
	return newEpoch
}

// SetGeneration switches the active connection generation, clears confirmed target and power seal,
// cancels leases/tasks from older generations, and never touches tasks already tagged with newGen.
func (a *ControlWriteArbiter) SetGeneration(newGen uint64) {
	var cancelled []*WriteTask
	var leaseCancel context.CancelFunc
	var inFlightCancel context.CancelFunc
	var oldConfirmedEvent chan struct{}
	var now time.Time

	a.mu.Lock()
	if a.generation == newGen {
		a.mu.Unlock()
		return
	}
	now = a.nowFn()
	a.generation = newGen
	a.confirmed = ConfirmedTargetSnapshot{Generation: newGen}
	oldConfirmedEvent = a.confirmedEvent
	a.confirmedEvent = make(chan struct{}, 1)
	if oldConfirmedEvent != nil {
		close(oldConfirmedEvent)
	}
	a.signalConfirmedTargetLocked()
	a.powerSealed = false
	a.powerSealGen = 0
	a.powerFrameSent = false
	a.powerSealEvent = ""
	a.powerSealDeadline = time.Time{}

	if a.lease != nil && a.lease.generation != newGen {
		if a.lease.ttlTimer != nil {
			a.lease.ttlTimer.Stop()
		}
		leaseCancel = a.lease.cancel
		a.lease = nil
	}
	if a.inFlightActive && a.inFlightCancel != nil {
		inFlightCancel = a.inFlightCancel
	}
	for p := 0; p < len(a.queues); p++ {
		keep := a.queues[p][:0]
		for _, t := range a.queues[p] {
			if t.Generation == 0 || t.Generation != newGen {
				cancelled = append(cancelled, t)
			} else {
				keep = append(keep, t)
			}
		}
		a.queues[p] = keep
	}
	a.mu.Unlock()

	if leaseCancel != nil {
		leaseCancel()
	}
	if inFlightCancel != nil {
		inFlightCancel()
	}
	notifyTasks(cancelled, OutcomeCancelled, nil, now)
}

// CancelForGeneration cancels queued tasks belonging ONLY to expectedGen (generation-first safety).
// If expectedGen == 0, cancels all queued tasks for the current generation.
func (a *ControlWriteArbiter) CancelForGeneration(expectedGen uint64) int {
	var cancelled []*WriteTask
	var now time.Time

	a.mu.Lock()
	if expectedGen != 0 && a.generation != expectedGen {
		a.mu.Unlock()
		return 0
	}
	now = a.nowFn()
	for p := 0; p < len(a.queues); p++ {
		keep := a.queues[p][:0]
		for _, t := range a.queues[p] {
			if expectedGen == 0 || t.Generation == expectedGen {
				cancelled = append(cancelled, t)
			} else {
				keep = append(keep, t)
			}
		}
		a.queues[p] = keep
	}
	a.mu.Unlock()

	notifyTasks(cancelled, OutcomeCancelled, nil, now)
	return len(cancelled)
}

// ConfirmedTarget returns the last actually-written target and keepalive deadline for the active generation.
func (a *ControlWriteArbiter) ConfirmedTarget() ConfirmedTargetSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.confirmed
}

// ConfirmedTargetUpdates returns the current generation's coalescing notification
// channel. SetGeneration replaces and closes the previous channel, so an older
// session cannot consume notifications belonging to a newer session.
func (a *ControlWriteArbiter) ConfirmedTargetUpdates() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.confirmedEvent == nil {
		a.confirmedEvent = make(chan struct{}, 1)
	}
	return a.confirmedEvent
}

// AcquireLease grants a generation-scoped exclusive lease.
func (a *ControlWriteArbiter) AcquireLease(
	gen uint64,
	owner string,
	scope LeaseScope,
	ttl time.Duration,
) (LeaseHandle, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.powerSealed {
		return LeaseHandle{}, ErrPowerSealed
	}
	if gen != 0 && a.generation != gen {
		return LeaseHandle{}, ErrGenerationMismatch
	}
	if a.lease != nil {
		return LeaseHandle{}, ErrLeaseConflict
	}

	a.nextLeaseID++
	id := a.nextLeaseID
	ctx, cancel := context.WithCancel(context.Background())
	now := a.nowFn()
	var expiresAt time.Time
	var timer *time.Timer
	if ttl > 0 {
		expiresAt = now.Add(ttl)
		// TTL signals cancellation only; ownership is released cleanly by holder calling Release.
		timer = time.AfterFunc(ttl, cancel)
	}

	effectiveGen := gen
	if effectiveGen == 0 {
		effectiveGen = a.generation
	}
	a.lease = &activeLease{
		id:         id,
		owner:      owner,
		generation: effectiveGen,
		scope:      scope,
		expiresAt:  expiresAt,
		cancel:     cancel,
		ttlTimer:   timer,
	}
	a.signalConfirmedTargetLocked()

	return LeaseHandle{
		ID:         id,
		Owner:      owner,
		Generation: effectiveGen,
		Scope:      scope,
		ExpiresAt:  expiresAt,
		Ctx:        ctx,
		Release: func() {
			a.ReleaseLease(id)
		},
	}, nil
}

// ReleaseLease releases an active lease by ID and wakes queued writes if needed.
func (a *ControlWriteArbiter) ReleaseLease(id uint64) bool {
	var cancel context.CancelFunc
	var startWorker bool

	a.mu.Lock()
	if a.lease == nil || a.lease.id != id {
		a.mu.Unlock()
		return false
	}
	if a.lease.ttlTimer != nil {
		a.lease.ttlTimer.Stop()
	}
	cancel = a.lease.cancel
	a.lease = nil
	a.signalConfirmedTargetLocked()
	startWorker = a.maybeStartWorkerLocked()
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if startWorker {
		go a.workerLoop()
	}
	return true
}

// ActiveLeaseInfo reports whether a lease is currently active and its scope.
func (a *ControlWriteArbiter) ActiveLeaseInfo() (active bool, owner string, gen uint64, scope LeaseScope) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lease == nil {
		return false, "", 0, LeaseScope{}
	}
	return true, a.lease.owner, a.lease.generation, a.lease.scope
}

// HasLeaseBlockingPreemption reports whether an active lease on gen forbids preemption.
func (a *ControlWriteArbiter) HasLeaseBlockingPreemption(gen uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lease == nil {
		return false
	}
	if gen != 0 && a.lease.generation != gen {
		return false
	}
	return a.lease.scope.BlockPreemption
}

// BeginPowerSeal immediately enters PowerSealing state with a single shared deadline.
// It rejects subsequent P1/P2/P3 writes, drains queued non-power tasks with OutcomeSealed,
// cancels active leases and non-power in-flight work, and remains sealed until ClearPowerSeal/SetGeneration.
func (a *ControlWriteArbiter) BeginPowerSeal(
	gen uint64,
	event PowerEventKind,
	budget time.Duration,
) (sealToken uint64, deadline time.Time) {
	if budget <= 0 {
		budget = DefaultPowerSealBudget
	}

	var sealedTasks []*WriteTask
	var leaseCancel context.CancelFunc
	var inFlightCancel context.CancelFunc
	var now time.Time

	a.mu.Lock()
	now = a.nowFn()
	// If already sealed for the same event/generation, preserve the existing deadline and token
	// so duplicate callbacks (e.g. WM_ENDSESSION followed by Stop) cannot re-open or double-send.
	if a.powerSealed && (gen == 0 || a.powerSealGen == gen || a.powerSealGen == 0) {
		tok := a.powerSealToken
		dl := a.powerSealDeadline
		a.mu.Unlock()
		return tok, dl
	}

	a.powerSealed = true
	a.powerSealGen = gen
	a.powerSealToken++
	a.powerSealEvent = event
	a.powerSealDeadline = now.Add(budget)
	a.powerFrameSent = false
	a.signalConfirmedTargetLocked()
	sealToken = a.powerSealToken
	deadline = a.powerSealDeadline

	if a.lease != nil {
		if a.lease.ttlTimer != nil {
			a.lease.ttlTimer.Stop()
		}
		leaseCancel = a.lease.cancel
	}
	if a.inFlightActive && a.inFlightCancel != nil {
		inFlightCancel = a.inFlightCancel
	}

	for p := int(PriorityManualOrSettings); p < len(a.queues); p++ {
		sealedTasks = append(sealedTasks, a.queues[p]...)
		a.queues[p] = nil
	}
	a.mu.Unlock()

	if leaseCancel != nil {
		leaseCancel()
	}
	if inFlightCancel != nil {
		inFlightCancel()
	}
	notifyTasks(sealedTasks, OutcomeSealed, nil, now)
	return sealToken, deadline
}

// SubmitPowerTransaction executes the single authorized P0 power frame under the seal's absolute deadline.
// Duplicate calls after a power frame was already sent under the same seal return OutcomeSkipped.
func (a *ControlWriteArbiter) SubmitPowerTransaction(
	ctx context.Context,
	sealToken uint64,
	task WriteTask,
) WriteResult {
	a.mu.Lock()
	now := a.nowFn()
	if !a.powerSealed || a.powerSealToken != sealToken {
		a.mu.Unlock()
		return WriteResult{Outcome: OutcomeCancelled, Err: ErrInvalidSealToken, At: now}
	}
	if a.powerFrameSent {
		a.mu.Unlock()
		return WriteResult{Outcome: OutcomeSkipped, Generation: a.generation, At: now}
	}
	deadline := a.powerSealDeadline
	waitCh := a.inFlightDoneCh
	inFlight := a.inFlightActive
	a.powerTxActive = true
	a.mu.Unlock()

	txCtx := ctx
	if txCtx == nil {
		txCtx = context.Background()
	}
	var cancel context.CancelFunc
	if !deadline.IsZero() {
		txCtx, cancel = context.WithDeadline(txCtx, deadline)
		defer cancel()
	}

	// Wait for any in-flight non-power worker to exit without holding a.mu.
	if inFlight && waitCh != nil {
		select {
		case <-waitCh:
		case <-txCtx.Done():
			a.mu.Lock()
			a.powerTxActive = false
			a.mu.Unlock()
			return WriteResult{
				Outcome:    OutcomeFailed,
				Err:        txCtx.Err(),
				Generation: task.Generation,
				At:         a.now(),
			}
		}
	}

	outcome := OutcomeSkipped
	var err error
	if task.Execute != nil {
		outcome, err = task.Execute(txCtx)
	}

	doneAt := a.now()
	a.mu.Lock()
	a.powerTxActive = false
	if a.powerSealed && a.powerSealToken == sealToken {
		if outcome == OutcomeWritten || outcome == OutcomeSkipped {
			a.powerFrameSent = true
		}
	}
	gen := a.generation
	a.mu.Unlock()

	res := WriteResult{
		Outcome:      outcome,
		Err:          err,
		Generation:   gen,
		ControlEpoch: task.ControlEpoch,
		TargetValue:  task.TargetValue,
		TargetUnit:   task.TargetUnit,
		At:           doneAt,
	}
	if task.OnDone != nil {
		task.OnDone(res)
	}
	return res
}

func (a *ControlWriteArbiter) IsPowerSealed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.powerSealed
}

func (a *ControlWriteArbiter) PowerFrameSent() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.powerFrameSent
}

func (a *ControlWriteArbiter) ClearPowerSeal() {
	var startWorker bool
	a.mu.Lock()
	a.powerSealed = false
	a.powerSealGen = 0
	a.powerSealEvent = ""
	a.powerSealDeadline = time.Time{}
	a.powerFrameSent = false
	a.signalConfirmedTargetLocked()
	startWorker = a.maybeStartWorkerLocked()
	a.mu.Unlock()
	if startWorker {
		go a.workerLoop()
	}
}

// Submit enqueues an arbitrated write task. Coalesced or immediately-rejected tasks notify OnDone outside mu.
func (a *ControlWriteArbiter) Submit(task WriteTask) {
	prio := task.Priority
	if prio < PriorityPowerSafety {
		prio = PriorityPowerSafety
	}
	if prio > PriorityKeepaliveTelemetry {
		prio = PriorityKeepaliveTelemetry
	}
	task.Priority = prio

	var immediateOutcome WriteOutcome
	var coalesced []*WriteTask
	var cancelled []*WriteTask
	var startWorker bool
	var now time.Time

	a.mu.Lock()
	now = a.nowFn()
	if a.powerSealed && !task.AllowDuringPowerSeal {
		immediateOutcome = OutcomeSealed
	} else if task.Generation != 0 && task.Generation != a.generation {
		immediateOutcome = OutcomeCancelled
	} else if task.Priority == PrioritySmartControl && task.ControlEpoch != 0 && task.ControlEpoch != a.controlEpoch {
		immediateOutcome = OutcomeCancelled
	} else if a.isBlockedByLeaseLocked(&task) {
		immediateOutcome = OutcomeSkipped
	} else {
		// A manual write supersedes stale queued smart-control tasks if caller bumped epoch,
		// and coalescing replaces any queued task with the same non-empty CoalesceKey at the same priority.
		tCopy := task
		if tCopy.CoalesceKey != "" {
			q := a.queues[prio]
			keep := q[:0]
			for _, existing := range q {
				if existing.CoalesceKey == tCopy.CoalesceKey {
					coalesced = append(coalesced, existing)
				} else {
					keep = append(keep, existing)
				}
			}
			a.queues[prio] = append(keep, &tCopy)
		} else {
			a.queues[prio] = append(a.queues[prio], &tCopy)
		}
		startWorker = a.maybeStartWorkerLocked()
	}
	a.mu.Unlock()

	if immediateOutcome != "" {
		if task.OnDone != nil {
			task.OnDone(WriteResult{
				Outcome:      immediateOutcome,
				Generation:   task.Generation,
				ControlEpoch: task.ControlEpoch,
				TargetValue:  task.TargetValue,
				TargetUnit:   task.TargetUnit,
				At:           now,
			})
		}
		return
	}

	notifyTasks(coalesced, OutcomeCoalesced, nil, now)
	notifyTasks(cancelled, OutcomeCancelled, nil, now)
	if startWorker {
		go a.workerLoop()
	}
}

func (a *ControlWriteArbiter) isBlockedByLeaseLocked(task *WriteTask) bool {
	if a.lease == nil {
		return false
	}
	if task.Priority == PriorityPowerSafety {
		return false
	}
	if task.BypassLeaseOwner != "" && task.BypassLeaseOwner == a.lease.owner {
		return false
	}
	switch task.Priority {
	case PriorityManualOrSettings:
		return a.lease.scope.BlockManual
	case PrioritySmartControl:
		return a.lease.scope.BlockSmartControl
	case PriorityKeepaliveTelemetry:
		if task.Intent == "telemetry" {
			return !a.lease.scope.AllowTelemetry
		}
		if task.Intent == "keepalive" {
			return !a.lease.scope.AllowKeepalive
		}
		return !a.lease.scope.AllowKeepalive && !a.lease.scope.AllowTelemetry
	default:
		return false
	}
}

func (a *ControlWriteArbiter) maybeStartWorkerLocked() bool {
	if a.workerRunning || a.powerTxActive {
		return false
	}
	if !a.hasQueuedWorkLocked() {
		return false
	}
	a.workerRunning = true
	return true
}

func (a *ControlWriteArbiter) hasQueuedWorkLocked() bool {
	for p := 0; p < len(a.queues); p++ {
		if len(a.queues[p]) > 0 {
			return true
		}
	}
	return false
}

func (a *ControlWriteArbiter) popNextLocked() *WriteTask {
	for p := 0; p < len(a.queues); p++ {
		if len(a.queues[p]) > 0 {
			t := a.queues[p][0]
			a.queues[p] = a.queues[p][1:]
			return t
		}
	}
	return nil
}

func (a *ControlWriteArbiter) workerLoop() {
	for {
		a.mu.Lock()
		if a.powerTxActive {
			a.workerRunning = false
			a.mu.Unlock()
			return
		}
		task := a.popNextLocked()
		if task == nil {
			a.workerRunning = false
			a.mu.Unlock()
			return
		}
		now := a.nowFn()
		// Re-verify generation, epoch, power sealing, and lease at transport entry.
		var rejectOutcome WriteOutcome
		switch {
		case a.powerSealed && !task.AllowDuringPowerSeal:
			rejectOutcome = OutcomeSealed
		case task.Generation != 0 && task.Generation != a.generation:
			rejectOutcome = OutcomeCancelled
		case task.Priority == PrioritySmartControl && task.ControlEpoch != 0 && task.ControlEpoch != a.controlEpoch:
			rejectOutcome = OutcomeCancelled
		case a.isBlockedByLeaseLocked(task):
			rejectOutcome = OutcomeSkipped
		}
		if rejectOutcome != "" {
			a.mu.Unlock()
			if task.OnDone != nil {
				task.OnDone(WriteResult{
					Outcome:      rejectOutcome,
					Generation:   task.Generation,
					ControlEpoch: task.ControlEpoch,
					TargetValue:  task.TargetValue,
					TargetUnit:   task.TargetUnit,
					At:           now,
				})
			}
			continue
		}

		execCtx, execCancel := context.WithCancel(context.Background())
		doneCh := make(chan struct{})
		a.inFlightActive = true
		a.inFlightCancel = execCancel
		a.inFlightDoneCh = doneCh
		startGen := a.generation
		a.mu.Unlock()

		outcome := OutcomeSkipped
		var err error
		if task.Execute != nil {
			outcome, err = task.Execute(execCtx)
		}
		execCancel()

		doneAt := a.now()
		a.mu.Lock()
		a.inFlightActive = false
		a.inFlightCancel = nil
		close(doneCh)
		a.inFlightDoneCh = nil

		// Re-verify generation and control epoch at completion before updating confirmed target.
		genMatches := a.generation == startGen && (task.Generation == 0 || task.Generation == a.generation)
		epochMatches := task.Priority != PrioritySmartControl || task.ControlEpoch == 0 || task.ControlEpoch == a.controlEpoch

		finalOutcome := outcome
		if !genMatches {
			finalOutcome = OutcomeCancelled
		} else if outcome == OutcomeFailed && task.Intent == "keepalive" && a.confirmed.Valid && !a.powerSealed {
			a.confirmed.NextKeepaliveAt = doneAt.Add(a.confirmed.KeepaliveInterval)
			a.signalConfirmedTargetLocked()
		} else if outcome == OutcomeWritten && task.HasTarget && epochMatches && !a.powerSealed {
			interval := task.KeepaliveInterval
			if interval <= 0 {
				interval = a.confirmed.KeepaliveInterval
			}
			nextKA := time.Time{}
			if interval > 0 {
				nextKA = doneAt.Add(interval)
			}
			a.confirmed = ConfirmedTargetSnapshot{
				Valid:             true,
				Generation:        a.generation,
				Value:             task.TargetValue,
				Unit:              task.TargetUnit,
				ConfirmedAt:       doneAt,
				NextKeepaliveAt:   nextKA,
				KeepaliveInterval: interval,
			}
			a.signalConfirmedTargetLocked()
		}
		a.mu.Unlock()

		if task.OnDone != nil {
			task.OnDone(WriteResult{
				Outcome:      finalOutcome,
				Err:          err,
				Generation:   startGen,
				ControlEpoch: task.ControlEpoch,
				TargetValue:  task.TargetValue,
				TargetUnit:   task.TargetUnit,
				At:           doneAt,
			})
		}
	}
}

func (a *ControlWriteArbiter) signalConfirmedTargetLocked() {
	if a.confirmedEvent == nil {
		a.confirmedEvent = make(chan struct{}, 1)
	}
	select {
	case a.confirmedEvent <- struct{}{}:
	default:
	}
}

func (a *ControlWriteArbiter) now() time.Time {
	a.mu.Lock()
	fn := a.nowFn
	a.mu.Unlock()
	return fn()
}

func notifyTasks(tasks []*WriteTask, outcome WriteOutcome, err error, at time.Time) {
	for _, t := range tasks {
		if t != nil && t.OnDone != nil {
			t.OnDone(WriteResult{
				Outcome:      outcome,
				Err:          err,
				Generation:   t.Generation,
				ControlEpoch: t.ControlEpoch,
				TargetValue:  t.TargetValue,
				TargetUnit:   t.TargetUnit,
				At:           at,
			})
		}
	}
}
