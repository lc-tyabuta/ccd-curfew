package rules

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lc-tyabuta/ccd-curfew/internal/config"
	"github.com/lc-tyabuta/ccd-curfew/internal/model"
)

const ClaudeDesktopSSHRuleID = "claude-desktop-ssh"

// sessionStatusClockTolerance absorbs procfs tick rounding and small
// CLOCK_REALTIME/CLOCK_BOOTTIME divergence around suspend and resume.
const sessionStatusClockTolerance = 2 * time.Second

type ClaudeDesktopSSHRule struct {
	Config        config.ClaudeDesktopSSHConfig
	canonicalHome string
	sessionReader func(model.ProcessInfo) model.SessionActivity
	matcher       atomic.Pointer[claudeExecutableMatcher]
	diagnostic    atomic.Pointer[string]
}

type claudeExecutableMatcher struct {
	pattern *regexp.Regexp
}

func NewClaudeDesktopSSHRule(cfg config.ClaudeDesktopSSHConfig, homeDir string) *ClaudeDesktopSSHRule {
	installRoot := filepath.Join(filepath.Clean(homeDir), ".claude", "remote", "ccd-cli")
	rule := &ClaudeDesktopSSHRule{Config: cfg, canonicalHome: filepath.Clean(homeDir)}
	rule.publishMatcher(installRoot)
	return rule
}

func NewClaudeDesktopSSHRuleChecked(cfg config.ClaudeDesktopSSHConfig, homeDir string) (*ClaudeDesktopSSHRule, error) {
	canonicalHome, err := filepath.EvalSymlinks(filepath.Clean(homeDir))
	if err != nil {
		return nil, fmt.Errorf("canonicalize user home: %w", err)
	}
	rule := &ClaudeDesktopSSHRule{Config: cfg, canonicalHome: canonicalHome}
	rule.ResolveInstallationRoot()
	return rule, nil
}

func (r *ClaudeDesktopSSHRule) publishMatcher(installRoot string) {
	r.matcher.Store(&claudeExecutableMatcher{pattern: regexp.MustCompile(`^` + regexp.QuoteMeta(installRoot) + `/([^/ ]+)(?: \(deleted\))?$`)})
}

// ResolveInstallationRoot publishes one immutable matcher for the next scan.
// A missing ordinary path uses its canonical-HOME location so later creation
// is detected. Broken symlinks and other unsafe states publish no matcher.
func (r *ClaudeDesktopSSHRule) ResolveInstallationRoot() string {
	installRoot := filepath.Join(r.canonicalHome, ".claude", "remote", "ccd-cli")
	canonicalRoot, err := filepath.EvalSymlinks(installRoot)
	if errors.Is(err, fs.ErrNotExist) && !containsSymlinkPrefix(installRoot, r.canonicalHome) {
		r.publishMatcher(installRoot)
		return r.publishDiagnostic("")
	}
	if err != nil {
		r.matcher.Store(nil)
		return r.publishDiagnostic(installationRootDiagnostic(err))
	}
	info, err := os.Stat(canonicalRoot)
	if err != nil {
		r.matcher.Store(nil)
		return r.publishDiagnostic(installationRootDiagnostic(err))
	}
	if !info.IsDir() {
		r.matcher.Store(nil)
		return r.publishDiagnostic("Claude installation root is unavailable (not a directory)")
	}
	r.publishMatcher(canonicalRoot)
	return r.publishDiagnostic("")
}

func (r *ClaudeDesktopSSHRule) publishDiagnostic(diagnostic string) string {
	r.diagnostic.Store(&diagnostic)
	return diagnostic
}

func (r *ClaudeDesktopSSHRule) InstallationRootDiagnostic() string {
	diagnostic := r.diagnostic.Load()
	if diagnostic == nil {
		return ""
	}
	return *diagnostic
}

func installationRootDiagnostic(err error) string {
	class := "unresolvable"
	switch {
	case errors.Is(err, fs.ErrPermission):
		class = "permission denied"
	case errors.Is(err, fs.ErrNotExist):
		class = "broken symlink or missing path component"
	}
	return "Claude installation root is unavailable (" + class + ")"
}

func containsSymlinkPrefix(path, stop string) bool {
	for current := path; current != stop && current != filepath.Dir(current); current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func (r *ClaudeDesktopSSHRule) ID() string { return ClaudeDesktopSSHRuleID }

// AutomaticDeliveryPolicy permits SIGTERM of the exact Claude worker without
// adding or separately signaling any of its descendants. Claude Desktop remote
// workers are known to retain session-scoped helper descendants such as MCP
// servers for their lifetime.
func (r *ClaudeDesktopSSHRule) AutomaticDeliveryPolicy() AutomaticDeliveryPolicy {
	return AutomaticDeliveryPolicy{Descendants: AllowDescendantsForAutomaticSIGTERM}
}

func (r *ClaudeDesktopSSHRule) Matches(process model.ProcessInfo) bool {
	matcher := r.matcher.Load()
	return matcher != nil && matcher.pattern.MatchString(process.Executable())
}

func (r *ClaudeDesktopSSHRule) Version(process model.ProcessInfo) string {
	matcher := r.matcher.Load()
	if matcher == nil {
		return "unknown"
	}
	match := matcher.pattern.FindStringSubmatch(process.Executable())
	if len(match) == 2 {
		return match[1]
	}
	return "unknown"
}

func (r *ClaudeDesktopSSHRule) Evaluate(snapshot model.ProcessSnapshot) []model.Finding {
	var candidates []model.ProcessInfo
	for _, process := range snapshot.Processes {
		if r.Matches(process) {
			candidates = append(candidates, process)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	versions := map[string]int{}
	parents := map[int]struct{}{}
	residualSuspectCount := 0
	desktopManagedCount, terminalDirectCount, unknownLaunchCount := 0, 0, 0
	idleThreshold := time.Duration(r.Config.IdleThresholdHours) * time.Hour
	assessments := make([]model.ProcessAssessment, 0, len(candidates))
	for _, process := range candidates {
		versions[r.Version(process)]++
		parents[process.PPID] = struct{}{}
		assessment := model.ProcessAssessment{Identity: process.Identity, LaunchMode: r.LaunchMode(process)}
		idle, idleKnown := sessionIdleDuration(process, snapshot)
		if idleKnown && idle >= idleThreshold {
			residualSuspectCount++
			assessment.StatusLabel = r.residualStatusLabel(process, snapshot)
			assessment.Classification = model.ClassificationResidualSuspected
			assessment.Reasons = []string{"Session idle duration is at or above the idle judgment threshold"}
		} else {
			assessment.StatusLabel = model.StatusBelowThreshold
			assessment.Classification = model.ClassificationWithinThreshold
			switch process.Session.Status {
			case model.SessionStatusIdle:
				if idleKnown {
					assessment.Reasons = []string{"Session idle duration is below the idle judgment threshold"}
				} else {
					assessment.StatusLabel = model.StatusSessionError
					assessment.Reasons = []string{"Session idle duration is unavailable"}
				}
			case model.SessionStatusBusy:
				assessment.Reasons = []string{"Session is busy"}
			case model.SessionStatusWaiting:
				assessment.Reasons = []string{"Session is waiting for user input"}
			default:
				assessment.StatusLabel = model.StatusSessionError
				assessment.Reasons = []string{"Session status is unavailable"}
			}
		}
		assessment.AutomationDisposition, assessment.AutomationReason = r.AutomationEligibilityInSnapshot(process, snapshot)
		assessments = append(assessments, assessment)
		switch assessment.LaunchMode {
		case model.LaunchModeClaudeDesktop:
			desktopManagedCount++
		case model.LaunchModeDirectTerminal:
			terminalDirectCount++
		default:
			unknownLaunchCount++
		}
	}
	requiresAttention := residualSuspectCount > 0
	severity, status := model.SeverityInfo, "Monitoring"
	if requiresAttention {
		severity, status = model.SeverityAttention, "Needs review"
	}

	versionKeys := make([]string, 0, len(versions))
	for version := range versions {
		versionKeys = append(versionKeys, version)
	}
	sort.Strings(versionKeys)
	versionParts := make([]string, 0, len(versionKeys))
	for _, version := range versionKeys {
		versionParts = append(versionParts, fmt.Sprintf("%s × %d", version, versions[version]))
	}
	parentIDs := make([]int, 0, len(parents))
	for parent := range parents {
		parentIDs = append(parentIDs, parent)
	}
	sort.Ints(parentIDs)
	parentParts := make([]string, len(parentIDs))
	for index, parent := range parentIDs {
		parentParts[index] = fmt.Sprint(parent)
	}
	reasons := []string{
		fmt.Sprintf("Idle judgment threshold (%s)", formatHours(r.Config.IdleThresholdHours)),
		"ccd-cli Version distribution: " + strings.Join(versionParts, ", "),
		"Parent PIDs: " + strings.Join(parentParts, ", "),
		fmt.Sprintf("Launch mode: Claude Desktop %d/%d, direct terminal %d/%d, unknown %d/%d",
			desktopManagedCount, len(candidates), terminalDirectCount, len(candidates), unknownLaunchCount, len(candidates)),
	}

	return []model.Finding{{
		ID: "claude-desktop-ssh:all", RuleID: r.ID(), Title: "Claude Desktop SSH remote session workers",
		StatusLabel: status, Severity: severity, Processes: candidates, Assessments: assessments, Reasons: reasons,
		Guidance: []string{
			"Automatic cleanup applies only to continuously eligible, exact Claude Desktop worker identities",
			"Session helper descendants do not block parent-worker SIGTERM and are not added merely by their relationship",
			"Direct-terminal and unknown launch modes remain visible but monitor-only",
			"Every automatic SIGTERM is durably recorded and immediately revalidated through pidfd",
		},
		Metadata: map[string]any{
			"versions": versions, "parent_pids": parentIDs,
			"idle_threshold_hours": r.Config.IdleThresholdHours,
		},
	}}
}

func (r *ClaudeDesktopSSHRule) LaunchMode(process model.ProcessInfo) model.LaunchMode {
	inputOutputPiped := strings.HasPrefix(process.StdinTarget, "pipe:") && strings.HasPrefix(process.StdoutTarget, "pipe:")
	switch {
	case process.TTYNumber == 0 && inputOutputPiped:
		return model.LaunchModeClaudeDesktop
	case process.TTYNumber != 0:
		return model.LaunchModeDirectTerminal
	default:
		return model.LaunchModeUnknown
	}
}

// AutomationEligibilityInSnapshot is the sole Claude-specific automatic action
// policy. Delivery code consumes this typed result and never repeats path, idle,
// launch, Swap, session-status, or session-clock plausibility heuristics.
func (r *ClaudeDesktopSSHRule) AutomationEligibilityInSnapshot(process model.ProcessInfo, snapshot model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason) {
	return r.automationEligibility(process, snapshot)
}

func (r *ClaudeDesktopSSHRule) automationEligibility(process model.ProcessInfo, snapshot model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason) {
	if !r.Config.AutoCleanup.Enabled {
		return model.AutomationMonitorOnly, model.AutomationReasonDisabled
	}
	return r.processEligibility(process, snapshot)
}

// processEligibility applies every automatic-action condition except the
// configuration switch, so the monitor can show which processes would be
// eligible while automatic cleanup is disabled.
func (r *ClaudeDesktopSSHRule) processEligibility(process model.ProcessInfo, snapshot model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason) {
	if !r.Matches(process) {
		return model.AutomationIneligibleUnknown, model.AutomationReasonExecutableMismatch
	}
	if r.LaunchMode(process) != model.LaunchModeClaudeDesktop {
		return model.AutomationMonitorOnly, model.AutomationReasonLaunchMode
	}
	if r.Config.AutoCleanup.RequireSwap {
		if !process.HasSwap {
			return model.AutomationIneligibleUnknown, model.AutomationReasonSwapUnknown
		}
		if process.SwapKiB <= 0 {
			return model.AutomationMonitorOnly, model.AutomationReasonSwapRequiredZero
		}
	}
	switch process.Session.Status {
	case model.SessionStatusIdle:
		idle, ok := sessionIdleDuration(process, snapshot)
		if !ok {
			return model.AutomationIneligibleUnknown, model.AutomationReasonSessionUnknown
		}
		if idle < time.Duration(r.Config.IdleThresholdHours)*time.Hour {
			return model.AutomationMonitorOnly, model.AutomationReasonIdleBelowThreshold
		}
	case model.SessionStatusBusy:
		return model.AutomationMonitorOnly, model.AutomationReasonSessionBusy
	case model.SessionStatusWaiting:
		return model.AutomationMonitorOnly, model.AutomationReasonSessionWaiting
	default:
		return model.AutomationIneligibleUnknown, model.AutomationReasonSessionUnknown
	}
	return model.AutomationCandidate, model.AutomationReasonEligible
}

// residualStatusLabel names a process whose session has been idle for at least
// the threshold by the condition that keeps it from automatic cleanup. It
// ignores the configuration switch, which the title line shows instead.
func (r *ClaudeDesktopSSHRule) residualStatusLabel(process model.ProcessInfo, snapshot model.ProcessSnapshot) string {
	_, reason := r.processEligibility(process, snapshot)
	switch reason {
	case model.AutomationReasonEligible:
		return model.StatusCandidate
	case model.AutomationReasonLaunchMode:
		if r.LaunchMode(process) == model.LaunchModeDirectTerminal {
			return model.StatusTTYAttached
		}
		return model.StatusUnverifiable
	case model.AutomationReasonExecutableMismatch:
		return model.StatusUnverifiable
	case model.AutomationReasonSwapUnknown, model.AutomationReasonSwapRequiredZero:
		return model.StatusNotSwapped
	default:
		return model.StatusSessionError
	}
}

// sessionIdleDuration returns Claude's wall-clock idle duration only when it
// fits within the worker's CLOCK_BOOTTIME lifetime. The worker writes its own
// session file after it starts, so a longer idle duration means the wall clock
// moved and the evidence is unknown.
func sessionIdleDuration(process model.ProcessInfo, snapshot model.ProcessSnapshot) (time.Duration, bool) {
	if !sessionTimestampWithinLifetime(process, snapshot) {
		return 0, false
	}
	return snapshot.CapturedAt.Sub(process.Session.StatusSince), true
}

func sessionTimestampWithinLifetime(process model.ProcessInfo, snapshot model.ProcessSnapshot) bool {
	if process.Session.Status != model.SessionStatusIdle || process.Session.StatusSince.IsZero() ||
		snapshot.CapturedAt.IsZero() || process.Session.StatusSince.After(snapshot.CapturedAt) {
		return false
	}
	lifetime, ok := process.BootAge(snapshot)
	if !ok {
		return false
	}
	idle := snapshot.CapturedAt.Sub(process.Session.StatusSince)
	return idle <= lifetime || idle-lifetime <= sessionStatusClockTolerance
}

func formatHours(hours int) string {
	unit := "hours"
	if hours == 1 {
		unit = "hour"
	}
	return fmt.Sprintf("%d %s", hours, unit)
}
