// Package automation owns rule-neutral automatic SIGTERM state transitions.
// It is not concurrency-safe: the daemon owner goroutine is its sole caller.
package automation

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lc-tyabuta/ccd-curfew/internal/config"
	"github.com/lc-tyabuta/ccd-curfew/internal/model"
	"github.com/lc-tyabuta/ccd-curfew/internal/rules"
	"github.com/lc-tyabuta/ccd-curfew/internal/state"
)

const MaxCandidates = 4096

const (
	RetryBackoffReason = "retry_backoff"
	// SurvivorReason marks an exact identity still present after the
	// post-SIGTERM grace period.
	SurvivorReason = "survivor"
	// ObservationUnknownReason marks a post-SIGTERM check that could not
	// establish presence or absence.
	ObservationUnknownReason = "observation_unknown"
)

const (
	minimumRetryBackoff = 30 * time.Second
	maximumRetryBackoff = 15 * time.Minute
)

type Phase string

const (
	PhaseConfirming      Phase = "auto_cleanup_pending"
	PhaseIntentCommitted Phase = "delivery_intent_committed"
	PhaseAwaitingExit    Phase = "awaiting_sigterm_exit"
	PhaseCleared         Phase = "cleared_automatically"
	PhaseAttention       Phase = "attention_required"
)

type Item struct {
	Identity       model.ProcessIdentity `json:"identity"`
	RuleID         string                `json:"rule_id"`
	Phase          Phase                 `json:"phase"`
	Reason         string                `json:"reason,omitempty"`
	FirstBootNS    int64                 `json:"first_boot_ns,omitempty"`
	DeadlineBootNS int64                 `json:"deadline_boot_ns,omitempty"`
	SwapKiBBefore  int64                 `json:"swap_kib_before,omitempty"`
}

type Transition struct {
	Event    string
	Identity model.ProcessIdentity
	Reason   string
	Phase    Phase
}

type Decision struct {
	Batch       []model.ProcessIdentity
	Transitions []Transition
	RateLimited bool
}

type candidate struct {
	process model.ProcessInfo
	first   time.Duration
	reason  model.AutomationReason
}

type retryBackoff struct {
	until time.Duration
	delay time.Duration
}

type BlockerKey string

const (
	BlockerSafety            BlockerKey = "safety"
	BlockerInvariant         BlockerKey = "invariant"
	BlockerDeadline          BlockerKey = "deadline"
	BlockerStateAuthority    BlockerKey = "state_authority"
	BlockerConfiguration     BlockerKey = "configuration"
	BlockerObservationClock  BlockerKey = "observation_clock"
	BlockerCandidateCapacity BlockerKey = "candidate_capacity"
)

type boundedBlockerError struct {
	message string
	cause   error
}

func (e boundedBlockerError) Error() string { return e.message }
func (e boundedBlockerError) Unwrap() error { return e.cause }

func boundedBlocker(err error) error {
	message := strings.ToValidUTF8(err.Error(), "\uFFFD")
	if len(message) > 512 {
		end := 512
		for end > 0 && !utf8.ValidString(message[:end]) {
			end--
		}
		message = message[:end]
	}
	return boundedBlockerError{message: message, cause: err}
}

type Engine struct {
	config     config.AutoCleanupConfig
	bootID     string
	data       state.Data
	candidates map[model.ProcessIdentity]candidate
	backoffs   map[model.ProcessIdentity]retryBackoff
	active     map[model.ProcessIdentity]Item
	paused     bool
	blockers   map[BlockerKey]error
	rateNotice bool
	termGrace  time.Duration
}

func New(cfg config.AutoCleanupConfig, bootID string, data state.Data, termGrace time.Duration) *Engine {
	engine := &Engine{
		config: cfg, bootID: bootID, data: data.Clone(), candidates: make(map[model.ProcessIdentity]candidate),
		backoffs: make(map[model.ProcessIdentity]retryBackoff), active: make(map[model.ProcessIdentity]Item),
		paused: data.Paused, termGrace: termGrace, blockers: make(map[BlockerKey]error),
	}
	engine.restoreRecords()
	return engine
}

func (e *Engine) Block(err error) { e.SetBlocker(BlockerSafety, err) }

func (e *Engine) SetBlocker(key BlockerKey, err error) {
	if err != nil {
		e.blockers[key] = boundedBlocker(err)
	}
}

func (e *Engine) setRecoverableBlocker(key BlockerKey, err error) {
	if err == nil {
		return
	}
	if _, exists := e.blockers[key]; !exists {
		e.ResetConfirmationCandidates()
	}
	e.blockers[key] = boundedBlocker(err)
}

// ClearRecoverableBlocker accepts only observation producers whose recovery
// can be proven by a complete new observation.
func (e *Engine) ClearRecoverableBlocker(key BlockerKey) {
	if key != BlockerObservationClock && key != BlockerCandidateCapacity {
		return
	}
	if _, exists := e.blockers[key]; exists {
		delete(e.blockers, key)
		e.ResetConfirmationCandidates()
	}
}

func (e *Engine) Blocked() error {
	if len(e.blockers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(e.blockers))
	for key := range e.blockers {
		keys = append(keys, string(key))
	}
	sort.Strings(keys)
	errs := make([]error, 0, len(keys))
	for _, key := range keys {
		errs = append(errs, fmt.Errorf("%s: %w", key, e.blockers[BlockerKey(key)]))
	}
	return errors.Join(errs...)
}

func (e *Engine) StateAuthoritative() bool {
	_, blocked := e.blockers[BlockerStateAuthority]
	return !blocked
}

func (e *Engine) Paused() bool                           { return e.paused }
func (e *Engine) Data() state.Data                       { return e.data.Clone() }
func (e *Engine) SetConfig(cfg config.AutoCleanupConfig) { e.config = cfg }

// ResetUncommitted discards confirmation and retry time collected under the
// previous effective policy. Durable attempts, outcomes, active observations,
// and hourly signal history remain authoritative.
func (e *Engine) ResetUncommitted() {
	e.candidates = make(map[model.ProcessIdentity]candidate)
	e.backoffs = make(map[model.ProcessIdentity]retryBackoff)
}

// ResetConfirmationCandidates breaks continuity across an observation gap.
// Retry backoff and every durable or post-intent state remain unchanged.
func (e *Engine) ResetConfirmationCandidates() {
	e.candidates = make(map[model.ProcessIdentity]candidate)
}

func (e *Engine) ReplaceData(data state.Data) {
	e.data = data.Clone()
	e.paused = data.Paused
	e.active = make(map[model.ProcessIdentity]Item)
	e.restoreRecords()
}

func (e *Engine) restoreRecords() {
	for _, record := range e.data.Records {
		identity := model.ProcessIdentity{PID: record.Identity.PID, UID: record.Identity.UID, StartTicks: record.Identity.StartTicks}
		item := Item{Identity: identity, RuleID: record.Identity.RuleID, Reason: record.Reason, SwapKiBBefore: record.SwapKiBBefore}
		switch record.Status {
		case state.StatusSIGTERMSent:
			item.Phase = PhaseAwaitingExit
			if record.UpdatedBootNS > math.MaxInt64-int64(e.termGrace) {
				e.SetBlocker(BlockerDeadline, errors.New("post-SIGTERM deadline overflow"))
				item.Phase = PhaseAttention
				item.Reason = "deadline_overflow"
			} else {
				item.DeadlineBootNS = record.UpdatedBootNS + int64(e.termGrace)
			}
		case state.StatusConfirmedExited:
			item.Phase = PhaseCleared
		case state.StatusAttention, state.StatusUncertain, state.StatusIntentCommitted:
			item.Phase = PhaseAttention
			if item.Reason == "" {
				item.Reason = string(record.Status)
			}
		default:
			continue
		}
		e.active[identity] = item
	}
}

func (e *Engine) SetPaused(paused bool, persist func(state.Data) error) error {
	next := e.data.Clone()
	next.Paused = paused
	if paused {
		e.paused = true
		if !e.StateAuthoritative() {
			return errors.New("automation is paused for this process only because runtime state is not authoritative")
		}
		if err := persist(next); err != nil {
			e.SetBlocker(BlockerStateAuthority, err)
			return fmt.Errorf("automation is paused for this process only: persist pause: %w", err)
		}
		e.data = next
		return nil
	}
	if !e.StateAuthoritative() {
		return errors.New("cannot resume because runtime state is not authoritative")
	}
	if err := persist(next); err != nil {
		e.SetBlocker(BlockerStateAuthority, err)
		return fmt.Errorf("persist resume: %w", err)
	}
	e.data, e.paused = next, paused
	return nil
}

// Observe advances only from a completed scan. Ineligible or missing processes
// discard uncommitted confirmation; committed attempts remain durable.
func (e *Engine) Observe(snapshot model.ProcessSnapshot, findings []model.Finding, bootNow time.Duration) Decision {
	return e.ObserveWithCompleteness(snapshot, findings, bootNow, true)
}

func (e *Engine) ObserveWithCompleteness(snapshot model.ProcessSnapshot, findings []model.Finding, bootNow time.Duration, complete bool) Decision {
	decision := Decision{}
	if bootNow < 0 || int64(bootNow) < 0 || !snapshot.MonotonicAvailable {
		e.setRecoverableBlocker(BlockerObservationClock, errors.New("boot-relative clock is unavailable"))
		return decision
	}
	e.ClearRecoverableBlocker(BlockerObservationClock)
	eligible := make(map[model.ProcessIdentity]model.ProcessInfo)
	present := make(map[model.ProcessIdentity]struct{}, len(snapshot.Processes))
	for _, process := range snapshot.Processes {
		present[process.Identity] = struct{}{}
	}
	if complete {
		for identity := range e.backoffs {
			if _, exists := present[identity]; !exists {
				delete(e.backoffs, identity)
			}
		}
	}
	for _, finding := range findings {
		if finding.RuleID != rules.ClaudeDesktopSSHRuleID {
			continue
		}
		byIdentity := make(map[model.ProcessIdentity]model.ProcessInfo, len(finding.Processes))
		for _, process := range finding.Processes {
			byIdentity[process.Identity] = process
		}
		for _, assessment := range finding.Assessments {
			process, exists := byIdentity[assessment.Identity]
			if !exists || assessment.AutomationDisposition != model.AutomationCandidate {
				delete(e.candidates, assessment.Identity)
				continue
			}
			key := e.key(assessment.Identity, finding.RuleID)
			if e.data.HasAttempt(key) {
				continue
			}
			eligible[assessment.Identity] = process
		}
	}
	for identity := range e.candidates {
		if _, exists := eligible[identity]; !exists {
			delete(e.candidates, identity)
		}
	}
	bounded := make(map[model.ProcessIdentity]struct{}, len(eligible)+len(e.backoffs))
	for identity := range eligible {
		bounded[identity] = struct{}{}
	}
	for identity := range e.backoffs {
		bounded[identity] = struct{}{}
	}
	if len(bounded) > MaxCandidates {
		e.setRecoverableBlocker(BlockerCandidateCapacity, errors.New("candidate capacity reached"))
		return decision
	}
	if complete {
		e.ClearRecoverableBlocker(BlockerCandidateCapacity)
	}
	if _, blocked := e.blockers[BlockerCandidateCapacity]; blocked {
		return decision
	}
	identities := make([]model.ProcessIdentity, 0, len(eligible))
	for identity, process := range eligible {
		if backoff, exists := e.backoffs[identity]; exists && bootNow < backoff.until {
			delete(e.candidates, identity)
			continue
		}
		identities = append(identities, identity)
		entry, exists := e.candidates[identity]
		if !exists {
			e.candidates[identity] = candidate{process: process, first: bootNow}
			decision.Transitions = append(decision.Transitions, Transition{Event: "auto_cleanup_candidate", Identity: identity, Phase: PhaseConfirming})
		} else {
			entry.process = process
			entry.reason = ""
			e.candidates[identity] = entry
		}
	}
	sort.Slice(identities, func(i, j int) bool {
		if identities[i].StartTicks != identities[j].StartTicks {
			return identities[i].StartTicks < identities[j].StartTicks
		}
		return identities[i].PID < identities[j].PID
	})
	if e.paused {
		for _, identity := range identities {
			entry := e.candidates[identity]
			entry.reason = model.AutomationReasonPaused
			e.candidates[identity] = entry
		}
	}
	if !e.config.Enabled || e.paused || e.Blocked() != nil {
		return decision
	}
	// A limit of zero means no limit. Signal times are still recorded so a
	// limit set later counts the signals of the last hour.
	hourlyRemaining := math.MaxInt
	if e.config.MaxSignalsPerHour > 0 {
		hourlyRemaining = max(e.config.MaxSignalsPerHour-e.signalsInLastHour(bootNow), 0)
	}
	batchLimit := hourlyRemaining
	if e.config.MaxBatchSize > 0 {
		batchLimit = min(e.config.MaxBatchSize, hourlyRemaining)
	}
	for _, identity := range identities {
		entry, exists := e.candidates[identity]
		if !exists || bootNow < entry.first {
			e.SetBlocker(BlockerInvariant, errors.New("inconsistent confirmation timestamp"))
			return Decision{Transitions: decision.Transitions}
		}
		if bootNow-entry.first < time.Duration(e.config.ConfirmationSeconds)*time.Second {
			continue
		}
		if len(decision.Batch) >= batchLimit {
			if hourlyRemaining <= len(decision.Batch) {
				decision.RateLimited = true
				entry.reason = model.AutomationReasonRateLimited
				e.candidates[identity] = entry
			}
			continue
		}
		decision.Batch = append(decision.Batch, identity)
	}
	if decision.RateLimited && !e.rateNotice {
		decision.Transitions = append(decision.Transitions, Transition{Event: "auto_cleanup_rate_limited", Reason: "rate_limited", Phase: PhaseConfirming})
	}
	e.rateNotice = decision.RateLimited
	return decision
}

func (e *Engine) CommitIntent(identity model.ProcessIdentity, ruleID string, bootNow time.Duration, wallNow time.Time, swapKiB int64, persist func(state.Data) error) error {
	if e.Blocked() != nil || e.paused || !e.config.Enabled {
		return errors.New("automatic delivery is not enabled")
	}
	key := e.key(identity, ruleID)
	if e.data.HasAttempt(key) {
		return errors.New("automatic delivery was already attempted for this identity")
	}
	next := e.data.Clone()
	next.Upsert(state.Record{Identity: key, Status: state.StatusIntentCommitted, UpdatedBootNS: int64(bootNow), UpdatedAt: wallNow, SwapKiBBefore: swapKiB})
	if len(next.Records) > state.MaxRecords {
		return errors.New("runtime state capacity reached")
	}
	if err := persist(next); err != nil {
		return fmt.Errorf("persist delivery intent: %w", err)
	}
	e.data = next
	delete(e.candidates, identity)
	delete(e.backoffs, identity)
	e.active[identity] = Item{Identity: identity, RuleID: ruleID, Phase: PhaseIntentCommitted, SwapKiBBefore: swapKiB}
	return nil
}

func (e *Engine) RecordSent(identity model.ProcessIdentity, ruleID string, bootNow time.Duration, wallNow time.Time, grace time.Duration, persist func(state.Data) error) error {
	if int64(bootNow) > math.MaxInt64-int64(grace) {
		return errors.New("post-SIGTERM deadline overflow")
	}
	return e.updateRecord(identity, ruleID, state.StatusSIGTERMSent, "", bootNow, wallNow, persist, func(item *Item) {
		item.Phase = PhaseAwaitingExit
		item.DeadlineBootNS = int64(bootNow + grace)
	})
}

func (e *Engine) RecordAttention(identity model.ProcessIdentity, ruleID, reason string, bootNow time.Duration, wallNow time.Time, persist func(state.Data) error) error {
	return e.updateRecord(identity, ruleID, state.StatusAttention, reason, bootNow, wallNow, persist, func(item *Item) {
		item.Phase, item.Reason = PhaseAttention, reason
	})
}

func (e *Engine) RecordExited(identity model.ProcessIdentity, ruleID string, bootNow time.Duration, wallNow time.Time, persist func(state.Data) error) error {
	return e.updateRecord(identity, ruleID, state.StatusConfirmedExited, "", bootNow, wallNow, persist, func(item *Item) {
		item.Phase = PhaseCleared
	})
}

func (e *Engine) updateRecord(identity model.ProcessIdentity, ruleID string, status state.RecordStatus, reason string, bootNow time.Duration, wallNow time.Time, persist func(state.Data) error, update func(*Item)) error {
	key := e.key(identity, ruleID)
	if !e.data.HasAttempt(key) {
		return errors.New("automatic delivery has no durable intent")
	}
	next := e.data.Clone()
	var swap int64
	for _, record := range next.Records {
		if record.Identity == key {
			swap = record.SwapKiBBefore
		}
	}
	next.Upsert(state.Record{Identity: key, Status: status, UpdatedBootNS: int64(bootNow), UpdatedAt: wallNow, Reason: reason, SwapKiBBefore: swap})
	if status == state.StatusSIGTERMSent {
		next.SignalBootNS = append(next.SignalBootNS, int64(bootNow))
		slices.Sort(next.SignalBootNS)
	}
	if err := persist(next); err != nil {
		return err
	}
	e.data = next
	for existing := range e.active {
		if existing.PID == identity.PID && existing.UID == identity.UID && existing.StartTicks == identity.StartTicks {
			delete(e.active, existing)
		}
	}
	item := e.active[identity]
	item.Identity, item.RuleID, item.SwapKiBBefore = identity, ruleID, swap
	update(&item)
	e.active[identity] = item
	return nil
}

func (e *Engine) Items() []Item {
	items := make([]Item, 0, len(e.candidates)+len(e.backoffs)+len(e.active))
	for identity, value := range e.candidates {
		items = append(items, Item{Identity: identity, RuleID: rules.ClaudeDesktopSSHRuleID, Phase: PhaseConfirming, Reason: string(value.reason), FirstBootNS: int64(value.first)})
	}
	for identity, value := range e.backoffs {
		if _, confirming := e.candidates[identity]; confirming {
			continue
		}
		items = append(items, Item{Identity: identity, RuleID: rules.ClaudeDesktopSSHRuleID, Phase: PhaseConfirming, Reason: RetryBackoffReason, DeadlineBootNS: int64(value.until)})
	}
	for _, item := range e.active {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Identity.PID < items[j].Identity.PID })
	return items
}

func (e *Engine) Candidates() int {
	count := len(e.backoffs)
	for identity := range e.candidates {
		if _, exists := e.backoffs[identity]; !exists {
			count++
		}
	}
	return count
}

func (e *Engine) ScheduleRetry(identity model.ProcessIdentity, bootNow time.Duration) (time.Duration, error) {
	if bootNow < 0 || int64(bootNow) < 0 {
		return 0, errors.New("boot-relative clock is unavailable")
	}
	previous, hasBackoff := e.backoffs[identity]
	_, hasCandidate := e.candidates[identity]
	if !hasBackoff && !hasCandidate && e.Candidates() >= MaxCandidates {
		e.setRecoverableBlocker(BlockerCandidateCapacity, errors.New("candidate capacity reached"))
		return 0, errors.New("candidate capacity reached")
	}
	delay := max(time.Duration(e.config.ConfirmationSeconds)*time.Second, minimumRetryBackoff)
	if hasBackoff {
		delay = min(previous.delay*2, maximumRetryBackoff)
	}
	if int64(bootNow) > math.MaxInt64-int64(delay) {
		return 0, errors.New("retry backoff deadline overflow")
	}
	delete(e.candidates, identity)
	e.backoffs[identity] = retryBackoff{until: bootNow + delay, delay: delay}
	return delay, nil
}

// ResetCandidate discards only uncommitted confirmation. Durable attempts are
// retained in Data and continue to suppress redelivery.
func (e *Engine) ResetCandidate(identity model.ProcessIdentity) {
	delete(e.candidates, identity)
}

func (e *Engine) key(identity model.ProcessIdentity, ruleID string) state.IdentityKey {
	return state.IdentityKey{BootID: e.bootID, PID: identity.PID, UID: identity.UID, StartTicks: identity.StartTicks, RuleID: ruleID}
}

func (e *Engine) signalsInLastHour(now time.Duration) int {
	cutoff := int64(now - time.Hour)
	if now < time.Hour {
		cutoff = 0
	}
	count := 0
	for _, value := range e.data.SignalBootNS {
		if value >= cutoff && value <= int64(now) {
			count++
		}
	}
	return count
}
