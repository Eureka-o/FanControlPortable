package driver

import (
	"sort"
	"strings"
	"sync"
	"time"
)

type DecisionKind string

const (
	DecisionNone           DecisionKind = "none"
	DecisionConnect        DecisionKind = "connect"
	DecisionNeedsSelection DecisionKind = "needs_selection"
)

// ActiveSession represents the single primary-cooler connection currently owned by the arbiter.
type ActiveSession struct {
	Generation      uint64
	DriverID        string
	PluginID        string
	InstanceVersion uint64
	DeviceFamily    string
	Endpoint        DiscoveredEndpoint
	Driver          DeviceDriver
	ControlUnit     string
	TelemetryUnit   string
	UserPinned      bool
	ConnectedAt     time.Time
}

// OwnershipDecision is the deterministic output of candidate evaluation.
type OwnershipDecision struct {
	Kind       DecisionKind
	Selected   *DiscoveredEndpoint
	Candidates []DiscoveredEndpoint
	Reason     string
}

// DeviceOwnershipArbiter serializes ownership of the primary cooler slot.
type DeviceOwnershipArbiter struct {
	mu                 sync.Mutex
	generation         uint64
	active             *ActiveSession
	monitorOnly        func() bool
	leaseBlocksPreempt func(gen uint64) bool
	nowFn              func() time.Time
	cooldowns          map[string]time.Time
}

func NewDeviceOwnershipArbiter() *DeviceOwnershipArbiter {
	return &DeviceOwnershipArbiter{
		nowFn:     time.Now,
		cooldowns: make(map[string]time.Time),
	}
}

func (a *DeviceOwnershipArbiter) SetHooks(monitorOnly func() bool, leaseBlocksPreempt func(gen uint64) bool) {
	a.mu.Lock()
	a.monitorOnly = monitorOnly
	a.leaseBlocksPreempt = leaseBlocksPreempt
	a.mu.Unlock()
}

func (a *DeviceOwnershipArbiter) SetClock(nowFn func() time.Time) {
	a.mu.Lock()
	if nowFn == nil {
		a.nowFn = time.Now
	} else {
		a.nowFn = nowFn
	}
	a.mu.Unlock()
}

func (a *DeviceOwnershipArbiter) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

func (a *DeviceOwnershipArbiter) Active() *ActiveSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active == nil {
		return nil
	}
	cp := *a.active
	return &cp
}

func (a *DeviceOwnershipArbiter) PinActiveIfGeneration(generation uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active == nil || a.active.Generation != generation {
		return false
	}
	a.active.UserPinned = true
	return true
}

func (a *DeviceOwnershipArbiter) IsMonitorOnly() bool {
	a.mu.Lock()
	fn := a.monitorOnly
	a.mu.Unlock()
	return fn != nil && fn()
}

func (a *DeviceOwnershipArbiter) MarkEndpointFailed(endpointID string, cooldown time.Duration) {
	key := NormalizeEndpointID(endpointID)
	if key == "" || cooldown <= 0 {
		return
	}
	a.mu.Lock()
	a.cooldowns[key] = a.nowFn().Add(cooldown)
	a.mu.Unlock()
}

func (a *DeviceOwnershipArbiter) ClearEndpointCooldown(endpointID string) {
	key := NormalizeEndpointID(endpointID)
	if key == "" {
		return
	}
	a.mu.Lock()
	delete(a.cooldowns, key)
	a.mu.Unlock()
}

func (a *DeviceOwnershipArbiter) IsEndpointCoolingDown(endpointID string) bool {
	key := NormalizeEndpointID(endpointID)
	if key == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.cooldowns[key]
	if !ok {
		return false
	}
	if !a.nowFn().Before(until) {
		delete(a.cooldowns, key)
		return false
	}
	return true
}

// EvaluateCandidates deterministically ranks discovered physical endpoints.
// Priority order:
//  1. User pinned endpoint
//  2. WiFi when wifiPriorityActive is set
//  3. Enabled external driver plugin
//  4. Built-in driver
//  5. Compatibility profile
//
// Within the same source tier, higher TransportPriority wins (USB > HID > Sidecar > BLE > Serial > WiFi).
// If multiple distinct physical endpoints tie at the winning tier/priority without a pin, returns DecisionNeedsSelection.
func (a *DeviceOwnershipArbiter) EvaluateCandidates(
	raw []DiscoveredEndpoint,
	pinnedEndpointID string,
	wifiPriorityActive bool,
) OwnershipDecision {
	if a.IsMonitorOnly() {
		return OwnershipDecision{Kind: DecisionNone, Reason: "monitor-only"}
	}

	pinnedNorm := NormalizeEndpointID(pinnedEndpointID)
	const (
		defaultPriority = iota
		wifiPriority
		pinnedPriority
	)
	selectionPriority := func(ep DiscoveredEndpoint) int {
		switch {
		case pinnedNorm != "" && ep.ID == pinnedNorm:
			return pinnedPriority
		case wifiPriorityActive && strings.EqualFold(ep.Transport, "wifi"):
			return wifiPriority
		default:
			return defaultPriority
		}
	}
	better := func(left, right DiscoveredEndpoint) bool {
		leftPriority, rightPriority := selectionPriority(left), selectionPriority(right)
		if leftPriority != rightPriority {
			return leftPriority > rightPriority
		}
		return endpointBetter(left, right)
	}
	now := a.now()

	// Deduplicate by stable physical endpoint ID, retaining highest-ranked entry per endpoint.
	byID := make(map[string]DiscoveredEndpoint, len(raw))
	for _, ep := range raw {
		normID := NormalizeEndpointID(ep.ID)
		if normID == "" {
			continue
		}
		ep.ID = normID
		if ep.TransportPriority == 0 {
			ep.TransportPriority = DefaultTransportPriority(ep.Transport)
		}
		if selectionPriority(ep) == defaultPriority && a.isCoolingDownLockedCheck(normID, now) {
			continue
		}

		if existing, exists := byID[normID]; !exists || better(ep, existing) {
			byID[normID] = ep
		}
	}

	if len(byID) == 0 {
		return OwnershipDecision{Kind: DecisionNone, Reason: "no-eligible-candidates"}
	}

	candidates := make([]DiscoveredEndpoint, 0, len(byID))
	for _, ep := range byID {
		candidates = append(candidates, ep)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return better(candidates[i], candidates[j])
	})

	best := candidates[0]
	if priority := selectionPriority(best); priority != defaultPriority {
		reason := "wifi-priority"
		if priority == pinnedPriority {
			reason = "user-pinned"
		}
		selected := best
		return OwnershipDecision{
			Kind:       DecisionConnect,
			Selected:   &selected,
			Candidates: candidates,
			Reason:     reason,
		}
	}

	// Collect all distinct endpoints tying at the exact top (Source, TransportPriority).
	tied := []DiscoveredEndpoint{best}
	for i := 1; i < len(candidates); i++ {
		if candidates[i].Source == best.Source && candidates[i].TransportPriority == best.TransportPriority {
			tied = append(tied, candidates[i])
		} else {
			break
		}
	}
	if len(tied) > 1 {
		return OwnershipDecision{
			Kind:       DecisionNeedsSelection,
			Candidates: tied,
			Reason:     "multiple-equal-candidates",
		}
	}

	selected := best
	return OwnershipDecision{
		Kind:       DecisionConnect,
		Selected:   &selected,
		Candidates: candidates,
		Reason:     "highest-priority",
	}
}

func (a *DeviceOwnershipArbiter) now() time.Time {
	a.mu.Lock()
	fn := a.nowFn
	a.mu.Unlock()
	return fn()
}

func (a *DeviceOwnershipArbiter) isCoolingDownLockedCheck(normID string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.cooldowns[normID]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(a.cooldowns, normID)
		return false
	}
	return true
}

func endpointBetter(a, b DiscoveredEndpoint) bool {
	if a.Source != b.Source {
		return a.Source > b.Source
	}
	if a.TransportPriority != b.TransportPriority {
		return a.TransportPriority > b.TransportPriority
	}
	if IsFastTransport(a.Transport) != IsFastTransport(b.Transport) {
		return IsFastTransport(a.Transport)
	}
	return a.ID < b.ID
}

// CanPreempt atomically evaluates whether a newly arrived endpoint may take over the active primary slot.
func (a *DeviceOwnershipArbiter) CanPreempt(candidate DiscoveredEndpoint) (bool, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.canPreemptLocked(candidate)
}

func (a *DeviceOwnershipArbiter) canPreemptLocked(candidate DiscoveredEndpoint) (bool, string) {
	if a.monitorOnly != nil && a.monitorOnly() {
		return false, "monitor-only"
	}
	candID := NormalizeEndpointID(candidate.ID)
	if candID == "" {
		return false, "empty-endpoint"
	}
	if candidate.TransportPriority == 0 {
		candidate.TransportPriority = DefaultTransportPriority(candidate.Transport)
	}
	if a.active == nil {
		return true, "slot-empty"
	}
	if NormalizeEndpointID(a.active.Endpoint.ID) == candID {
		return false, "already-active"
	}
	if a.leaseBlocksPreempt != nil && a.leaseBlocksPreempt(a.active.Generation) {
		return false, "exclusive-lease-active"
	}
	if a.active.UserPinned {
		return false, "active-user-pinned"
	}
	activeFamily := strings.ToLower(strings.TrimSpace(a.active.DeviceFamily))
	candFamily := strings.ToLower(strings.TrimSpace(candidate.DeviceFamily))
	if activeFamily == "" || candFamily == "" || activeFamily != candFamily {
		return false, "different-device-family"
	}
	activePrio := a.active.Endpoint.TransportPriority
	if activePrio == 0 {
		activePrio = DefaultTransportPriority(a.active.Endpoint.Transport)
	}
	if candidate.TransportPriority > activePrio {
		return true, "same-family-higher-transport-priority"
	}
	return false, "lower-or-equal-transport-priority"
}

// CommitConnect atomically commits a new active session.
// If expectedPrevGen != 0 and current generation has moved on, commit is rejected cleanly.
// If a session is currently active and preemptionCheck is true, CanPreempt is re-verified atomically under lock.
func (a *DeviceOwnershipArbiter) CommitConnect(
	expectedPrevGen uint64,
	session ActiveSession,
	preemptionCheck bool,
) (newGen uint64, replaced *ActiveSession, ok bool, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.monitorOnly != nil && a.monitorOnly() {
		return a.generation, nil, false, "monitor-only"
	}
	if expectedPrevGen != 0 && a.generation != expectedPrevGen {
		return a.generation, nil, false, "generation-mismatch"
	}
	if preemptionCheck && a.active != nil {
		allowed, why := a.canPreemptLocked(session.Endpoint)
		if !allowed {
			return a.generation, nil, false, why
		}
	}

	session.Endpoint.ID = NormalizeEndpointID(session.Endpoint.ID)
	if session.Endpoint.TransportPriority == 0 {
		session.Endpoint.TransportPriority = DefaultTransportPriority(session.Endpoint.Transport)
	}
	if session.ConnectedAt.IsZero() {
		session.ConnectedAt = a.nowFn()
	}

	prev := a.active
	a.generation++
	session.Generation = a.generation
	cp := session
	a.active = &cp
	delete(a.cooldowns, session.Endpoint.ID)

	if prev != nil {
		prevCopy := *prev
		return a.generation, &prevCopy, true, "committed"
	}
	return a.generation, nil, true, "committed"
}

// ReleaseIfGeneration verifies expectedGen BEFORE clearing state or invoking onReleased.
// Passing expectedGen == 0 unconditionally releases the active session if any.
func (a *DeviceOwnershipArbiter) ReleaseIfGeneration(expectedGen uint64, onReleased func(ActiveSession)) bool {
	a.mu.Lock()
	if a.active == nil {
		if expectedGen != 0 && a.generation != expectedGen {
			a.mu.Unlock()
			return false
		}
		a.mu.Unlock()
		return false
	}
	if expectedGen != 0 && a.active.Generation != expectedGen {
		a.mu.Unlock()
		return false
	}
	released := *a.active
	a.active = nil
	a.generation++
	a.mu.Unlock()

	if onReleased != nil {
		onReleased(released)
	}
	return true
}

// RevokePlugin atomically detaches any active primary session owned by pluginID (used in hot-reload transactions).
func (a *DeviceOwnershipArbiter) RevokePlugin(pluginID string, onRevoked func(ActiveSession)) bool {
	target := strings.TrimSpace(pluginID)
	if target == "" {
		return false
	}
	a.mu.Lock()
	if a.active == nil || (a.active.PluginID != target && a.active.DriverID != target) {
		a.mu.Unlock()
		return false
	}
	released := *a.active
	a.active = nil
	a.generation++
	a.mu.Unlock()

	if onRevoked != nil {
		onRevoked(released)
	}
	return true
}
