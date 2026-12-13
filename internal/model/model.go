package model

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type Severity string

const (
	SeverityInfo      Severity = "info"
	SeverityAttention Severity = "attention"
	SeverityWarning   Severity = "warning"
)

type Classification string

const (
	ClassificationWithinThreshold   Classification = "within_threshold"
	ClassificationResidualSuspected Classification = "residual_suspected"
)

// Process status labels shown in the STATUS column and the JSON status field.
// Each fits the 13-column STATUS cell.
const (
	StatusSessionError   = "Session error"
	StatusBelowThreshold = "Below thresh"
	StatusTTYAttached    = "TTY attached"
	StatusUnverifiable   = "Unverifiable"
	StatusNotSwapped     = "Not swapped"
	StatusCandidate      = "Candidate"
)

type LaunchMode string

const (
	LaunchModeClaudeDesktop  LaunchMode = "claude_desktop"
	LaunchModeDirectTerminal LaunchMode = "direct_terminal"
	LaunchModeUnknown        LaunchMode = "unknown"
)

type AutomationDisposition string

const (
	AutomationMonitorOnly       AutomationDisposition = "monitor_only"
	AutomationCandidate         AutomationDisposition = "candidate"
	AutomationIneligibleUnknown AutomationDisposition = "ineligible_unknown"
)

type AutomationReason string

const (
	AutomationReasonEligible           AutomationReason = "eligible"
	AutomationReasonIdleBelowThreshold AutomationReason = "idle_below_threshold"
	AutomationReasonDisabled           AutomationReason = "automatic_cleanup_disabled"
	AutomationReasonLaunchMode         AutomationReason = "launch_mode_not_eligible"
	AutomationReasonExecutableMismatch AutomationReason = "executable_mismatch"
	AutomationReasonSwapRequiredZero   AutomationReason = "swap_required_zero"
	AutomationReasonSwapUnknown        AutomationReason = "swap_required_unknown"
	AutomationReasonSessionBusy        AutomationReason = "session_busy"
	AutomationReasonSessionWaiting     AutomationReason = "session_waiting"
	AutomationReasonSessionUnknown     AutomationReason = "session_status_unknown"
	AutomationReasonClockUnavailable   AutomationReason = "monotonic_clock_unavailable"
	AutomationReasonPaused             AutomationReason = "automation_paused"
	AutomationReasonRateLimited        AutomationReason = "rate_limited"
)

type SessionStatus string

const (
	SessionStatusUnknown SessionStatus = "unknown"
	SessionStatusIdle    SessionStatus = "idle"
	SessionStatusBusy    SessionStatus = "busy"
	SessionStatusWaiting SessionStatus = "waiting"
)

// SessionActivity is product-reported activity evidence attached by a rule.
// The zero value means "not observed" and must be treated as unknown.
type SessionActivity struct {
	Status      SessionStatus `json:"status,omitempty"`
	StatusSince time.Time     `json:"status_since,omitzero"`
}

type ProcessIdentity struct {
	PID        int    `json:"pid"`
	UID        int    `json:"uid"`
	StartTicks uint64 `json:"start_ticks"`
	Executable string `json:"exe"`
}

type ProcessInfo struct {
	Identity        ProcessIdentity `json:"identity"`
	PPID            int             `json:"ppid"`
	PGID            int             `json:"pgid"`
	SID             int             `json:"sid"`
	Command         string          `json:"command"`
	State           string          `json:"state"`
	TTYNumber       int64           `json:"tty_number"`
	StartTime       time.Time       `json:"start_time"`
	StartBootNS     int64           `json:"start_boot_ns"`
	RSSKiB          int64           `json:"rss_kib"`
	PSSKiB          int64           `json:"pss_kib"`
	HasPSS          bool            `json:"has_pss"`
	PrivateCleanKiB int64           `json:"private_clean_kib"`
	PrivateDirtyKiB int64           `json:"private_dirty_kib"`
	SwapKiB         int64           `json:"swap_kib"`
	HasSwap         bool            `json:"has_swap"`
	WorkingDir      string          `json:"cwd,omitempty"`
	StdinTarget     string          `json:"stdin_target,omitempty"`
	StdoutTarget    string          `json:"stdout_target,omitempty"`
	CGroups         []string        `json:"cgroups,omitempty"`
	IOReadChars     uint64          `json:"io_read_chars,omitempty"`
	IOWriteChars    uint64          `json:"io_write_chars,omitempty"`
	Session         SessionActivity `json:"session,omitzero"`
}

// ReclaimWindow summarizes processes cleared by automatic SIGTERM whose
// clearance was confirmed within one rolling window.
type ReclaimWindow struct {
	Cleared      int   `json:"cleared"`
	PSSKiB       int64 `json:"pss_kib"`
	PSSComplete  bool  `json:"pss_complete"`
	SwapKiB      int64 `json:"swap_kib"`
	SwapComplete bool  `json:"swap_complete"`
}

// ReclaimSummary is presentation-only, in-memory daemon telemetry. It resets
// when the daemon restarts and never influences automatic delivery.
type ReclaimSummary struct {
	Available     bool          `json:"available"`
	TrackingSince time.Time     `json:"tracking_since"`
	Last24h       ReclaimWindow `json:"last_24h"`
	Last7d        ReclaimWindow `json:"last_7d"`
	Last30d       ReclaimWindow `json:"last_30d"`
}

func (p ProcessInfo) PID() int           { return p.Identity.PID }
func (p ProcessInfo) UID() int           { return p.Identity.UID }
func (p ProcessInfo) Executable() string { return p.Identity.Executable }

func (p ProcessInfo) Age(now time.Time) time.Duration {
	age := now.Sub(p.StartTime)
	if age < 0 {
		return 0
	}
	return age
}

func (p ProcessInfo) EffectiveMemoryKiB() int64 {
	if p.HasPSS {
		return p.PSSKiB
	}
	return p.RSSKiB
}

type ProcessSnapshot struct {
	CapturedAt         time.Time     `json:"captured_at"`
	CapturedBootNS     int64         `json:"captured_boot_ns"`
	MonotonicAvailable bool          `json:"monotonic_available"`
	Processes          []ProcessInfo `json:"processes"`
}

func (p ProcessInfo) BootAge(snapshot ProcessSnapshot) (time.Duration, bool) {
	if !snapshot.MonotonicAvailable || snapshot.CapturedBootNS < 0 || p.StartBootNS < 0 || snapshot.CapturedBootNS < p.StartBootNS {
		return 0, false
	}
	return time.Duration(snapshot.CapturedBootNS - p.StartBootNS), true
}

func (s ProcessSnapshot) ByPID() map[int]ProcessInfo {
	result := make(map[int]ProcessInfo, len(s.Processes))
	for _, process := range s.Processes {
		result[process.PID()] = process
	}
	return result
}

type Finding struct {
	ID          string              `json:"finding_id"`
	RuleID      string              `json:"rule_id"`
	Title       string              `json:"title"`
	StatusLabel string              `json:"status"`
	Severity    Severity            `json:"severity"`
	Processes   []ProcessInfo       `json:"processes"`
	Assessments []ProcessAssessment `json:"assessments"`
	Reasons     []string            `json:"reasons"`
	Guidance    []string            `json:"guidance"`
	Metadata    map[string]any      `json:"metadata,omitempty"`
}

type ProcessAssessment struct {
	Identity              ProcessIdentity       `json:"identity"`
	StatusLabel           string                `json:"status"`
	Classification        Classification        `json:"classification"`
	LaunchMode            LaunchMode            `json:"launch_mode"`
	AutomationDisposition AutomationDisposition `json:"automation_disposition"`
	AutomationReason      AutomationReason      `json:"automation_reason"`
	Reasons               []string              `json:"reasons"`
}

func (f Finding) RequiresAttention() bool {
	return f.Severity == SeverityAttention || f.Severity == SeverityWarning
}

func (f Finding) HasProcessStatus(status string) bool {
	for _, assessment := range f.Assessments {
		if assessment.StatusLabel == status {
			return true
		}
	}
	return false
}

func (f Finding) Identities() map[ProcessIdentity]struct{} {
	result := make(map[ProcessIdentity]struct{}, len(f.Processes))
	for _, process := range f.Processes {
		result[process.Identity] = struct{}{}
	}
	return result
}

func (f Finding) AssessmentByIdentity() map[ProcessIdentity]ProcessAssessment {
	result := make(map[ProcessIdentity]ProcessAssessment, len(f.Assessments))
	for _, assessment := range f.Assessments {
		result[assessment.Identity] = assessment
	}
	return result
}

func (f Finding) TotalRSSKiB() int64 {
	var total int64
	for _, process := range f.Processes {
		total += process.RSSKiB
	}
	return total
}

func (f Finding) TotalPSSKiB() (int64, bool) {
	var total int64
	for _, process := range f.Processes {
		if !process.HasPSS {
			return 0, false
		}
		total += process.PSSKiB
	}
	return total, len(f.Processes) > 0
}

func (f Finding) TotalPrivateDirtyKiB() int64 {
	var total int64
	for _, process := range f.Processes {
		total += process.PrivateDirtyKiB
	}
	return total
}

func (f Finding) TotalSwapKiB() (int64, bool) {
	var total int64
	for _, process := range f.Processes {
		if !process.HasSwap {
			return 0, false
		}
		total += process.SwapKiB
	}
	return total, len(f.Processes) > 0
}

func (f Finding) EventFingerprint() string {
	identities := make([]ProcessIdentity, 0, len(f.Processes))
	for _, process := range f.Processes {
		identities = append(identities, process.Identity)
	}
	sort.Slice(identities, func(i, j int) bool {
		return processIdentityLess(identities[i], identities[j])
	})
	assessments := append([]ProcessAssessment(nil), f.Assessments...)
	sort.Slice(assessments, func(i, j int) bool {
		if assessments[i].Identity != assessments[j].Identity {
			return processIdentityLess(assessments[i].Identity, assessments[j].Identity)
		}
		if assessments[i].StatusLabel != assessments[j].StatusLabel {
			return assessments[i].StatusLabel < assessments[j].StatusLabel
		}
		if assessments[i].AutomationDisposition != assessments[j].AutomationDisposition {
			return assessments[i].AutomationDisposition < assessments[j].AutomationDisposition
		}
		return assessments[i].AutomationReason < assessments[j].AutomationReason
	})
	parts := []string{f.ID, string(f.Severity)}
	for _, identity := range identities {
		parts = append(parts, fmt.Sprintf("%d:%d:%d:%s", identity.PID, identity.UID, identity.StartTicks, identity.Executable))
	}
	for _, assessment := range assessments {
		identity := assessment.Identity
		parts = append(parts, fmt.Sprintf("assessment:%d:%d:%d:%s:%s:%s:%s",
			identity.PID, identity.UID, identity.StartTicks, identity.Executable, assessment.StatusLabel,
			assessment.AutomationDisposition, assessment.AutomationReason))
	}
	return strings.Join(parts, "|")
}

func processIdentityLess(left, right ProcessIdentity) bool {
	if left.PID != right.PID {
		return left.PID < right.PID
	}
	if left.UID != right.UID {
		return left.UID < right.UID
	}
	if left.StartTicks != right.StartTicks {
		return left.StartTicks < right.StartTicks
	}
	return left.Executable < right.Executable
}
