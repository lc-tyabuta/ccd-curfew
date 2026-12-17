package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/lc-tyabuta/ccd-curfew/internal/automation"
	"github.com/lc-tyabuta/ccd-curfew/internal/cleanup"
	clockpkg "github.com/lc-tyabuta/ccd-curfew/internal/clock"
	"github.com/lc-tyabuta/ccd-curfew/internal/config"
	"github.com/lc-tyabuta/ccd-curfew/internal/logging"
	"github.com/lc-tyabuta/ccd-curfew/internal/model"
	"github.com/lc-tyabuta/ccd-curfew/internal/procfs"
	"github.com/lc-tyabuta/ccd-curfew/internal/rules"
	"github.com/lc-tyabuta/ccd-curfew/internal/state"
	"golang.org/x/sys/unix"
)

const (
	maxClients      = 16
	connectionLimit = 5 * time.Second
	acceptRetryMin  = 10 * time.Millisecond
	acceptRetryMax  = time.Second
)

type unixAccepter interface {
	AcceptUnix() (*net.UnixConn, error)
}

type unixListener interface {
	unixAccepter
	Close() error
}

type Diagnostics struct {
	CurrentCandidates int `json:"current_candidates"`
	// ScanFailures counts owner/topology failures surfaced to operators.
	// Unreadable executable identities remain internal and are not candidates.
	ScanFailures     int           `json:"scan_failures"`
	RetainedRecords  int           `json:"retained_records"`
	ActiveClients    int           `json:"active_clients"`
	ActiveWorkers    int           `json:"active_workers"`
	Goroutines       int           `json:"goroutines"`
	HeapAllocBytes   uint64        `json:"heap_alloc_bytes"`
	LastScanDuration time.Duration `json:"last_scan_duration"`
}

type Status struct {
	Running         bool                  `json:"running"`
	DaemonVersion   string                `json:"daemon_version,omitempty"`
	DaemonPID       int                   `json:"daemon_pid"`
	DaemonUID       int                   `json:"daemon_uid"`
	SnapshotReady   bool                  `json:"snapshot_ready"`
	ScanError       string                `json:"scan_error,omitempty"`
	Paused          bool                  `json:"paused"`
	AutomationReady bool                  `json:"automation_ready"`
	Attention       string                `json:"attention,omitempty"`
	Configuration   config.Config         `json:"configuration"`
	Settings        SettingsStatus        `json:"settings"`
	Snapshot        model.ProcessSnapshot `json:"snapshot"`
	Findings        []model.Finding       `json:"findings"`
	Automation      []automation.Item     `json:"automation"`
	History         []state.Record        `json:"history"`
	Diagnostics     Diagnostics           `json:"diagnostics"`
	Reclaim         *model.ReclaimSummary `json:"reclaim,omitempty"`
}

type Service struct {
	Config                  config.Config
	PersistedConfig         config.Config
	ConfigPath              string
	Source                  *procfs.Reader
	Rule                    *rules.ClaudeDesktopSSHRule
	Rules                   rules.Engine
	Clock                   clockpkg.Source
	Store                   runtimeStateStore
	Logger                  *logging.Logger
	UID                     int
	BootID                  string
	Version                 string
	IdleThresholdOverridden bool

	automation     *automation.Engine
	snapshot       model.ProcessSnapshot
	findings       []model.Finding
	lastScan       time.Duration
	scanError      string
	scanErrorKey   string
	scanFailures   int
	snapshotReady  bool
	rootDiagnostic string
	configRevision string
	configSave     func(string, config.Config, string) (string, error)
	resolveRoot    func() string
	enrichSnapshot func(*model.ProcessSnapshot)
	observeSession func(model.ProcessInfo) model.SessionActivity
	runtimeOpener  func(int) (*runtimeFiles, error)
	clients        atomic.Int32
	workers        int
	commands       chan commandRequest
	peerUID        func(*net.UnixConn) (int, error)
	reclaim        *reclaimTracker

	// exitCheckDeferred holds SIGTERM-sent identities whose deadline check ran
	// on an incomplete observation once. It is deliberately not persisted.
	exitCheckDeferred map[state.IdentityKey]struct{}
}

type commandRequest struct {
	request Request
	reply   chan Response
}

type preparedSettings struct {
	values           SettingsValues
	revision         string
	persisted        config.Config
	effective        config.Config
	effectiveChanged bool
}

type scanResult struct {
	observation procfs.Observation
	findings    []model.Finding
	diagnostic  string
	duration    time.Duration
	err         error
}

type configSaveResult struct {
	prepared preparedSettings
	revision string
	reply    chan Response
	err      error
}

type deliveryResult struct {
	delivery cleanup.SignalDelivery
	batch    []model.ProcessIdentity
	err      error
}

type runtimeStateStore interface {
	Save(state.Data) error
}

type intentCommitRequest struct {
	context context.Context
	process model.ProcessInfo
	reply   chan error
}

func NewService(cfg config.Config, configPath, homeDir string, source *procfs.Reader, logger *logging.Logger) (*Service, error) {
	return newServiceWithPersisted(cfg, cfg, configPath, homeDir, source, logger, nil, "")
}

// NewDaemonService is the production daemon constructor. Process evidence is
// always collected from the kernel's real procfs and cannot be caller-selected.
func NewDaemonService(cfg config.Config, loaded config.LoadResult, configPath, homeDir string, logger *logging.Logger) (*Service, error) {
	return newServiceWithPersisted(cfg, loaded.Config, configPath, homeDir, procfs.New("/proc"), logger, loaded.AutomationError(), loaded.Revision)
}

func NewServiceWithPersisted(cfg, persistedConfig config.Config, configPath, homeDir string, source *procfs.Reader, logger *logging.Logger) (*Service, error) {
	return newServiceWithPersisted(cfg, persistedConfig, configPath, homeDir, source, logger, nil, "")
}

func newServiceWithPersisted(cfg, persistedConfig config.Config, configPath, homeDir string, source *procfs.Reader, logger *logging.Logger, configErr error, configRevision string) (*Service, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validate effective configuration: %w", err)
	}
	if err := persistedConfig.Validate(); err != nil {
		return nil, fmt.Errorf("validate persisted configuration: %w", err)
	}
	uid := os.Geteuid()
	clockSource := clockpkg.Source(clockpkg.Linux{})
	bootID, bootErr := clockpkg.ReadBootID("")
	stateDirectory, err := state.DefaultDirectory()
	if err != nil {
		return nil, err
	}
	store := state.New(stateDirectory, uid)
	bootNow, clockErr := clockSource.BootNow()
	data := state.NewData(bootID)
	stateErr := error(nil)
	if bootErr == nil && clockErr == nil {
		data, stateErr = store.Load(bootID, bootNow)
	}
	rule, err := rules.NewClaudeDesktopSSHRuleChecked(cfg.Rules.ClaudeDesktopSSH, homeDir)
	if err != nil {
		return nil, err
	}
	if err := validateDaemonDeliveryPolicy(rule.AutomaticDeliveryPolicy()); err != nil {
		return nil, err
	}
	source.DetailedExecutable = func(executable string) bool {
		return rule.Matches(model.ProcessInfo{Identity: model.ProcessIdentity{Executable: executable}})
	}
	termGrace, err := config.DurationFromSeconds("cleanup.term_grace_seconds", cfg.Cleanup.TermGraceSeconds, time.Nanosecond)
	if err != nil {
		return nil, err
	}
	engine := automation.New(cfg.Rules.ClaudeDesktopSSH.AutoCleanup, bootID, data, termGrace)
	if configRevision == "" && configPath != "" {
		if loaded, loadErr := config.LoadWithSecurity(configPath, uid); loadErr == nil {
			configRevision = loaded.Revision
		}
	}
	if bootErr != nil {
		engine.SetBlocker(automation.BlockerStateAuthority, bootErr)
		logger.Error("runtime_state_error", bootErr)
	}
	if clockErr != nil {
		engine.SetBlocker(automation.BlockerObservationClock, clockErr)
		logger.Error("runtime_state_error", clockErr)
	}
	if stateErr != nil {
		engine.SetBlocker(automation.BlockerStateAuthority, stateErr)
		logger.Error("runtime_state_error", stateErr)
	}
	if configErr != nil {
		engine.SetBlocker(automation.BlockerConfiguration, configErr)
		logger.Error("runtime_state_error", configErr)
	}
	service := &Service{
		Config: cfg, PersistedConfig: persistedConfig, ConfigPath: configPath, Source: source, Rule: rule,
		Rules: rules.Engine{Rules: []rules.Rule{rule}}, Clock: clockSource, Store: store,
		Logger: logger, UID: uid, BootID: bootID, automation: engine,
		commands: make(chan commandRequest), configRevision: configRevision, configSave: config.SaveIfRevision,
	}
	service.resolveRoot = rule.ResolveInstallationRoot
	service.enrichSnapshot = service.Rules.Enrich
	service.observeSession = rule.ObserveSessionActivity
	service.updateRootDiagnostic(rule.InstallationRootDiagnostic())
	return service, nil
}

func (s *Service) Run(ctx context.Context) error {
	if s.configSave == nil {
		s.configSave = config.SaveIfRevision
	}
	opener := openRuntime
	if s.runtimeOpener != nil {
		opener = s.runtimeOpener
	}
	runtimeFiles, err := opener(s.UID)
	if err != nil {
		return err
	}
	defer runtimeFiles.close()
	bootNow, bootErr := s.Clock.BootNow()
	s.reclaim = newReclaimTracker(bootNow, s.Clock.WallNow(), bootErr)
	s.Logger.Event("service_started", "pid", os.Getpid(), "automation_enabled", s.Config.Rules.ClaudeDesktopSSH.AutoCleanup.Enabled)
	s.Logger.Event("configuration_loaded",
		"monitor_interval_seconds", s.Config.Monitor.IntervalSeconds,
		"idle_threshold_minutes", s.Config.Rules.ClaudeDesktopSSH.IdleThresholdMinutes,
		"require_swap", s.Config.Rules.ClaudeDesktopSSH.AutoCleanup.RequireSwap,
		"confirmation_seconds", s.Config.Rules.ClaudeDesktopSSH.AutoCleanup.ConfirmationSeconds,
		"max_batch_size", s.Config.Rules.ClaudeDesktopSSH.AutoCleanup.MaxBatchSize,
		"max_signals_per_hour", s.Config.Rules.ClaudeDesktopSSH.AutoCleanup.MaxSignalsPerHour,
	)
	defer s.Logger.Event("service_stopped")

	serverContext, cancelServer := context.WithCancel(ctx)
	defer cancelServer()
	serverResults := make(chan error, 1)
	go func() { serverResults <- s.serve(serverContext, runtimeFiles, runtimeFiles.listener) }()
	serverRunning := true

	interval, err := s.scanInterval()
	if err != nil {
		return fmt.Errorf("initialize scan scheduler: %w", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	scanResults := make(chan scanResult, 1)
	deliveryResults := make(chan deliveryResult, 1)
	configSaveResults := make(chan configSaveResult, 1)
	intentRequests := make(chan intentCommitRequest)
	scanRunning := false
	deliveryRunning := false
	configSaveRunning := false
	var deliveryCancel context.CancelFunc
	shutdown := func(runErr error) error {
		cancelServer()
		if deliveryCancel != nil {
			result := s.cancelAndJoinDelivery(deliveryCancel, deliveryResults, intentRequests, "automatic delivery is stopping")
			deliveryRunning = false
			deliveryCancel = nil
			s.workers--
			s.finishDelivery(result)
			if logErr := s.Logger.Err(); runErr == nil && logErr != nil {
				runErr = fmt.Errorf("operational logging failed: %w", logErr)
			}
		}
		if scanRunning {
			<-scanResults
			scanRunning = false
			s.workers--
		}
		if configSaveRunning {
			result := <-configSaveResults
			configSaveRunning = false
			s.workers--
			s.finishConfigSave(result)
		}
		if logErr := s.Logger.Err(); runErr == nil && logErr != nil {
			runErr = fmt.Errorf("operational logging failed: %w", logErr)
		}
		runtimeFiles.close()
		if serverRunning {
			serverErr := <-serverResults
			serverRunning = false
			if runErr == nil && serverErr != nil {
				runErr = serverErr
			}
		}
		return runErr
	}
	startScan := func() {
		if scanRunning {
			return
		}
		scanRunning = true
		s.workers++
		go func() {
			scanResults <- s.collectScanResult()
		}()
	}
	startScan()

	for {
		select {
		case <-ctx.Done():
			return shutdown(nil)
		case serverErr := <-serverResults:
			serverRunning = false
			if serverErr != nil {
				return shutdown(serverErr)
			}
			return shutdown(errors.New("control listener stopped unexpectedly"))
		case <-ticker.C:
			if !scanRunning && !deliveryRunning {
				startScan()
			}
		case result := <-scanResults:
			scanRunning = false
			s.workers--
			s.lastScan = result.duration
			s.updateRootDiagnostic(result.diagnostic)
			if result.err != nil {
				s.automation.ResetConfirmationCandidates()
				s.scanFailures = 0
				if logErr := s.recordScanError(result.err); logErr != nil {
					return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
				}
				continue
			}
			if logErr := s.recordScanRecovery(); logErr != nil {
				return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
			}
			s.scanFailures = result.observation.TopologyFailureCount()
			s.snapshotReady = true
			result.findings = s.Rules.Evaluate(result.observation.Snapshot)
			s.snapshot, s.findings = result.observation.Snapshot, result.findings
			if logErr := s.Logger.Err(); logErr != nil {
				return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
			}
			bootNow, clockErr := s.Clock.BootNow()
			if clockErr != nil {
				// A boot-clock gap cannot count toward continuous confirmation.
				s.automation.ResetConfirmationCandidates()
				s.automation.SetBlocker(automation.BlockerObservationClock, clockErr)
				continue
			}
			s.reclaim.start(bootNow, s.Clock.WallNow())
			if s.automation.StateAuthoritative() {
				s.observeSent(result.observation, bootNow)
				s.pruneState(result.observation, bootNow)
			}
			decision := s.automation.ObserveWithCompleteness(s.snapshot, s.findings, bootNow, result.observation.Complete())
			for _, transition := range decision.Transitions {
				s.Logger.Event(transition.Event, "rule", rules.ClaudeDesktopSSHRuleID, "pid", transition.Identity.PID, "reason", transition.Reason)
			}
			if logErr := s.Logger.Err(); logErr != nil {
				return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
			}
			if len(decision.Batch) > 0 && !deliveryRunning && !configSaveRunning {
				deliveryContext, cancel := context.WithCancel(ctx)
				deliveryCancel = cancel
				deliveryRunning = true
				s.workers++
				batch := append([]model.ProcessIdentity(nil), decision.Batch...)
				go func() { deliveryResults <- s.deliver(deliveryContext, batch, intentRequests) }()
			}
		case request := <-intentRequests:
			if configSaveRunning {
				request.reply <- fmt.Errorf("%w: configuration save is pending", cleanup.ErrIntentCommitCancelled)
			} else {
				request.reply <- s.commitIntent(request)
			}
		case result := <-deliveryResults:
			deliveryRunning = false
			deliveryCancel = nil
			s.workers--
			s.finishDelivery(result)
			if logErr := s.Logger.Err(); logErr != nil {
				return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
			}
		case command := <-s.commands:
			if command.request.Command == CommandSetSettings && configSaveRunning {
				command.reply <- Response{Version: ProtocolVersion, Error: "configuration save is already pending"}
				continue
			}
			prepared, needsBarrier, prepareErr := s.prepareControl(command.request)
			if prepareErr != nil {
				command.reply <- Response{Version: ProtocolVersion, Error: prepareErr.Error()}
				continue
			}
			if needsBarrier && deliveryRunning && deliveryCancel != nil {
				result := s.cancelAndJoinDelivery(deliveryCancel, deliveryResults, intentRequests, "automatic delivery was cancelled by a control operation")
				deliveryRunning = false
				deliveryCancel = nil
				s.workers--
				s.finishDelivery(result)
				if logErr := s.Logger.Err(); logErr != nil {
					return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
				}
			}
			if prepared != nil {
				configSaveRunning = true
				s.workers++
				preparedValue := *prepared
				go func(reply chan Response) {
					revision, saveErr := s.configSave(s.ConfigPath, preparedValue.persisted, preparedValue.revision)
					configSaveResults <- configSaveResult{prepared: preparedValue, revision: revision, reply: reply, err: saveErr}
				}(command.reply)
			} else {
				command.reply <- s.handle(command.request)
				if logErr := s.Logger.Err(); logErr != nil {
					return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
				}
			}
		case result := <-configSaveResults:
			configSaveRunning = false
			s.workers--
			s.finishConfigSave(result)
			if logErr := s.Logger.Err(); logErr != nil {
				return shutdown(fmt.Errorf("operational logging failed: %w", logErr))
			}
		}
	}
}

func (s *Service) collectScanResult() scanResult {
	started := time.Now()
	diagnostic := ""
	if s.resolveRoot != nil {
		diagnostic = s.resolveRoot()
	}
	observation, scanErr := s.Source.ObserveResident(s.UID)
	if scanErr == nil && s.enrichSnapshot != nil {
		s.enrichSnapshot(&observation.Snapshot)
	}
	return scanResult{observation: observation, diagnostic: diagnostic, duration: time.Since(started), err: scanErr}
}

func (s *Service) prepareControl(request Request) (*preparedSettings, bool, error) {
	switch request.Command {
	case CommandPause:
		return nil, true, nil
	case CommandSetSettings:
		prepared, err := s.prepareSettings(request)
		if err != nil {
			return nil, false, err
		}
		return &prepared, true, nil
	default:
		return nil, false, nil
	}
}

func (s *Service) refreshInstallationRoot() {
	if s.Rule == nil {
		return
	}
	s.updateRootDiagnostic(s.Rule.ResolveInstallationRoot())
}

func (s *Service) updateRootDiagnostic(diagnostic string) {
	if diagnostic == s.rootDiagnostic {
		return
	}
	previous := s.rootDiagnostic
	s.rootDiagnostic = diagnostic
	if diagnostic != "" {
		s.Logger.Event("installation_root_degraded", "reason", diagnostic)
	} else if previous != "" {
		s.Logger.Event("installation_root_recovered")
	}
}

func (s *Service) recordScanError(err error) error {
	s.scanError = err.Error()
	if s.scanErrorKey != s.scanError {
		s.Logger.Error("runtime_state_error", err, "reason", "scan_failed")
		s.scanErrorKey = s.scanError
	}
	return s.Logger.Err()
}

func (s *Service) recordScanRecovery() error {
	if s.scanErrorKey != "" {
		s.Logger.Event("process_scan_recovered")
		s.scanErrorKey = ""
	}
	s.scanError = ""
	return s.Logger.Err()
}

func (s *Service) scanInterval() (time.Duration, error) {
	return config.DurationFromSeconds("monitor.interval_seconds", s.Config.Monitor.IntervalSeconds, config.MinimumMonitorInterval)
}

// cancelAndJoinDelivery establishes the owner's cancellation barrier before it
// waits for the worker. It must continue servicing an intent request that was
// already queued, otherwise the worker and owner could wait on each other.
func (s *Service) cancelAndJoinDelivery(
	cancel context.CancelFunc,
	results <-chan deliveryResult,
	requests <-chan intentCommitRequest,
	reason string,
) deliveryResult {
	cancel()
	for {
		select {
		case request := <-requests:
			request.reply <- fmt.Errorf("%w: %s", cleanup.ErrIntentCommitCancelled, reason)
		case result := <-results:
			return result
		}
	}
}

func (s *Service) deliver(ctx context.Context, batch []model.ProcessIdentity, requests chan<- intentCommitRequest) deliveryResult {
	policy := s.Rule.AutomaticDeliveryPolicy()
	if err := validateDaemonDeliveryPolicy(policy); err != nil {
		return deliveryResult{batch: append([]model.ProcessIdentity(nil), batch...), err: err}
	}
	workflow := cleanup.NewWorkflow(s.Source, io.Discard)
	workflow.Context = ctx
	workflow.UID = s.UID
	eligibility := func(process model.ProcessInfo, snapshot model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason) {
		return s.deliveryEligibility(process, snapshot)
	}
	commit := func(process model.ProcessInfo) error {
		return requestIntentCommit(ctx, process, requests)
	}
	delivery, err := workflow.DeliverAutomaticSIGTERM(cleanup.AutomaticAuthorization{
		Targets: batch, DeliveryPolicy: policy,
		Eligibility: eligibility, CommitIntent: commit,
	})
	return deliveryResult{delivery: delivery, batch: batch, err: err}
}

func (s *Service) deliveryEligibility(process model.ProcessInfo, snapshot model.ProcessSnapshot) (model.AutomationDisposition, model.AutomationReason) {
	observeSession := s.observeSession
	if observeSession == nil {
		observeSession = s.Rule.ObserveSessionActivity
	}
	process.Session = observeSession(process)
	return s.Rule.AutomationEligibilityInSnapshot(process, snapshot)
}

func validateDaemonDeliveryPolicy(policy rules.AutomaticDeliveryPolicy) error {
	if policy.Descendants == rules.RequireNoDescendants {
		return errors.New("automatic delivery requiring proof of no descendants is unavailable with same-UID-only topology")
	}
	if policy.Descendants != rules.AllowDescendantsForAutomaticSIGTERM {
		return errors.New("automatic delivery descendant policy is invalid")
	}
	return nil
}

func requestIntentCommit(ctx context.Context, process model.ProcessInfo, requests chan<- intentCommitRequest) error {
	request := intentCommitRequest{context: ctx, process: process, reply: make(chan error, 1)}
	select {
	case requests <- request:
	case <-ctx.Done():
		return fmt.Errorf("%w: %v", cleanup.ErrIntentCommitCancelled, ctx.Err())
	}
	return <-request.reply
}

func (s *Service) commitIntent(request intentCommitRequest) error {
	if err := request.context.Err(); err != nil {
		return fmt.Errorf("%w: %v", cleanup.ErrIntentCommitCancelled, err)
	}
	bootNow, err := s.Clock.BootNow()
	if err != nil {
		s.automation.SetBlocker(automation.BlockerObservationClock, err)
		return err
	}
	var persistErr error
	err = s.automation.CommitIntent(
		request.process.Identity,
		rules.ClaudeDesktopSSHRuleID,
		bootNow,
		s.Clock.WallNow(),
		request.process.SwapKiB,
		func(data state.Data) error {
			persistErr = s.Store.Save(data)
			return persistErr
		},
	)
	if persistErr != nil {
		s.blockForStateError(persistErr)
	}
	if err == nil {
		s.reclaim.committed(s.identityKey(request.process.Identity, rules.ClaudeDesktopSSHRuleID), request.process)
	}
	return err
}

func (s *Service) finishDelivery(result deliveryResult) {
	bootNow, clockErr := s.Clock.BootNow()
	if result.err != nil {
		s.Logger.Error("auto_cleanup_refused", result.err, "reason", "delivery_failed")
		for _, identity := range result.batch {
			if !s.hasIntent(identity) {
				s.automation.ResetCandidate(identity)
			}
		}
	}
	if clockErr != nil {
		s.automation.SetBlocker(automation.BlockerObservationClock, clockErr)
		return
	}
	wallNow := s.Clock.WallNow()
	data := s.automation.Data()
	grace, graceErr := config.DurationFromSeconds("cleanup.term_grace_seconds", s.Config.Cleanup.TermGraceSeconds, time.Nanosecond)
	if graceErr != nil {
		s.automation.SetBlocker(automation.BlockerDeadline, graceErr)
		return
	}
	for _, identity := range result.delivery.Sent {
		if err := s.automation.RecordSent(identity, rules.ClaudeDesktopSSHRuleID, bootNow, wallNow, grace, s.Store.Save); err != nil {
			s.automation.SetBlocker(automation.BlockerStateAuthority, err)
			s.Logger.Error("runtime_state_error", err)
			continue
		}
		s.Logger.Event("auto_cleanup_sigterm_sent", "rule", rules.ClaudeDesktopSSHRuleID, "pid", identity.PID, "signal", "SIGTERM")
	}
	for _, identity := range result.delivery.Exited {
		if s.hasIntent(identity) {
			if err := s.automation.RecordExited(identity, rules.ClaudeDesktopSSHRuleID, bootNow, wallNow, s.Store.Save); err != nil {
				s.blockForStateError(err)
				continue
			}
			s.reclaim.drop(s.identityKey(identity, rules.ClaudeDesktopSSHRuleID))
			s.Logger.Event("auto_cleanup_completed", "rule", rules.ClaudeDesktopSSHRuleID, "pid", identity.PID, "signal", "SIGTERM", "result", "exited", "swap_kib_before", swapBefore(identity, data))
		}
	}
	for _, refusal := range result.delivery.Refused {
		if s.hasIntent(refusal.Identity) {
			if err := s.automation.RecordAttention(refusal.Identity, rules.ClaudeDesktopSSHRuleID, refusal.Reason, bootNow, wallNow, s.Store.Save); err != nil {
				s.blockForStateError(err)
				continue
			}
			s.reclaim.drop(s.identityKey(refusal.Identity, rules.ClaudeDesktopSSHRuleID))
		} else {
			disposition := preIntentRefusalDisposition(refusal.Reason)
			if disposition == refusalBlockAutomation {
				s.automation.ResetCandidate(refusal.Identity)
				s.automation.SetBlocker(automation.BlockerInvariant, fmt.Errorf("automatic delivery invariant failed before intent: %s", refusal.Reason))
			} else {
				delay, err := s.automation.ScheduleRetry(refusal.Identity, bootNow)
				if err != nil {
					if !strings.Contains(err.Error(), "candidate capacity") {
						s.automation.SetBlocker(automation.BlockerInvariant, err)
					}
					s.Logger.Error("runtime_state_error", err, "reason", "retry_backoff_failed")
					continue
				}
				s.Logger.Event("auto_cleanup_retry_scheduled", "rule", rules.ClaudeDesktopSSHRuleID, "pid", refusal.Identity.PID, "reason", refusal.Reason, "delay_seconds", int64(delay/time.Second))
				continue
			}
		}
		s.Logger.Event("auto_cleanup_refused", "rule", rules.ClaudeDesktopSSHRuleID, "pid", refusal.Identity.PID, "reason", refusal.Reason)
	}
}

type refusalDisposition uint8

const (
	refusalRestartConfirmation refusalDisposition = iota
	refusalBlockAutomation
)

func preIntentRefusalDisposition(reason string) refusalDisposition {
	switch reason {
	case cleanup.RefusalDescendants,
		cleanup.RefusalIdentityChanged,
		cleanup.RefusalPIDFDResourceExhausted,
		cleanup.RefusalObservationUnknown,
		cleanup.RefusalRevalidationFailed,
		cleanup.RefusalDeliveryCancelled,
		cleanup.RefusalAutomaticDisabled,
		cleanup.RefusalAutomaticChanged,
		cleanup.RefusalDeliveryIntent,
		cleanup.RefusalLaunchMode,
		string(model.AutomationReasonExecutableMismatch),
		cleanup.RefusalIdleBelowThreshold,
		cleanup.RefusalSwapRequiredZero,
		cleanup.RefusalSwapRequiredUnknown,
		cleanup.RefusalSessionBusy,
		cleanup.RefusalSessionWaiting,
		cleanup.RefusalSessionUnknown:
		return refusalRestartConfirmation
	case cleanup.RefusalEffectiveUIDChanged,
		cleanup.RefusalPIDFDUnavailable,
		cleanup.RefusalSignalFailed,
		string(model.AutomationReasonClockUnavailable):
		return refusalBlockAutomation
	default:
		return refusalBlockAutomation
	}
}

func swapBefore(identity model.ProcessIdentity, data state.Data) int64 {
	for _, record := range data.Records {
		if record.Identity.PID == identity.PID && record.Identity.UID == identity.UID && record.Identity.StartTicks == identity.StartTicks {
			return record.SwapKiBBefore
		}
	}
	return 0
}

func (s *Service) blockForStateError(err error) {
	s.automation.SetBlocker(automation.BlockerStateAuthority, err)
	s.Logger.Error("runtime_state_error", err)
}

func (s *Service) pruneState(observation procfs.Observation, bootNow time.Duration) {
	defer func() { s.reclaim.reconcile(s.automation.Data()) }()
	before := s.automation.Data()
	after := before.Clone()
	live := make(map[state.IdentityKey]struct{})
	observedPIDs := make(map[int]struct{}, len(observation.Topology)+len(observation.Failures))
	for _, topology := range observation.Topology {
		observedPIDs[topology.PID] = struct{}{}
	}
	for _, failure := range observation.Failures {
		observedPIDs[failure.PID] = struct{}{}
	}
	for _, process := range s.snapshot.Processes {
		live[state.IdentityKey{BootID: s.BootID, PID: process.PID(), UID: process.UID(), StartTicks: process.Identity.StartTicks, RuleID: rules.ClaudeDesktopSSHRuleID}] = struct{}{}
	}
	for _, record := range before.Records {
		if _, exists := observedPIDs[record.Identity.PID]; exists {
			live[record.Identity] = struct{}{}
		}
	}
	if err := after.Prune(bootNow, s.Clock.WallNow(), live); err != nil {
		s.blockForStateError(err)
		return
	}
	if before.Equal(after) {
		return
	}
	if err := s.Store.Save(after); err != nil {
		s.blockForStateError(err)
		return
	}
	s.automation.ReplaceData(after)
}

func (s *Service) hasIntent(identity model.ProcessIdentity) bool {
	return s.automation.Data().HasAttempt(s.identityKey(identity, rules.ClaudeDesktopSSHRuleID))
}

func (s *Service) identityKey(identity model.ProcessIdentity, ruleID string) state.IdentityKey {
	return state.IdentityKey{BootID: s.BootID, PID: identity.PID, UID: identity.UID, StartTicks: identity.StartTicks, RuleID: ruleID}
}

func (s *Service) observeSent(observation procfs.Observation, bootNow time.Duration) {
	data := s.automation.Data()
	sent := make(map[state.IdentityKey]struct{})
	for _, record := range data.Records {
		if record.Status == state.StatusSIGTERMSent {
			sent[record.Identity] = struct{}{}
		}
	}
	for key := range s.exitCheckDeferred {
		if _, exists := sent[key]; !exists {
			delete(s.exitCheckDeferred, key)
		}
	}
	byPID := observation.Snapshot.ByPID()
	for _, record := range data.Records {
		if record.Status != state.StatusSIGTERMSent {
			continue
		}
		process, present := byPID[record.Identity.PID]
		matching := present && process.UID() == record.Identity.UID && process.Identity.StartTicks == record.Identity.StartTicks
		identity := model.ProcessIdentity{PID: record.Identity.PID, UID: record.Identity.UID, StartTicks: record.Identity.StartTicks}
		complete := observation.TopologyComplete()
		for _, failure := range observation.Failures {
			if failure.PID == record.Identity.PID {
				complete = false
			}
		}
		if !matching && complete {
			if err := s.automation.RecordExited(identity, record.Identity.RuleID, bootNow, s.Clock.WallNow(), s.Store.Save); err != nil {
				s.blockForStateError(err)
				continue
			}
			s.reclaim.cleared(record.Identity, bootNow)
			delete(s.exitCheckDeferred, record.Identity)
			s.Logger.Event("auto_cleanup_completed", "rule", record.Identity.RuleID, "pid", identity.PID, "signal", "SIGTERM", "result", "exited", "swap_kib_before", record.SwapKiBBefore)
			continue
		}
		grace, graceErr := config.DurationFromSeconds("cleanup.term_grace_seconds", s.Config.Cleanup.TermGraceSeconds, time.Nanosecond)
		if graceErr != nil {
			s.automation.SetBlocker(automation.BlockerDeadline, graceErr)
			continue
		}
		if record.UpdatedBootNS > math.MaxInt64-int64(grace) {
			s.automation.SetBlocker(automation.BlockerDeadline, errors.New("post-SIGTERM deadline overflow"))
			continue
		}
		deadline := time.Duration(record.UpdatedBootNS) + grace
		if bootNow < deadline {
			continue
		}
		if !complete {
			if _, deferred := s.exitCheckDeferred[record.Identity]; !deferred {
				if s.exitCheckDeferred == nil {
					s.exitCheckDeferred = make(map[state.IdentityKey]struct{})
				}
				s.exitCheckDeferred[record.Identity] = struct{}{}
				continue
			}
		}
		reason := automation.SurvivorReason
		if !complete {
			reason = automation.ObservationUnknownReason
		}
		if err := s.automation.RecordAttention(identity, record.Identity.RuleID, reason, bootNow, s.Clock.WallNow(), s.Store.Save); err != nil {
			s.blockForStateError(err)
			continue
		}
		s.reclaim.drop(record.Identity)
		delete(s.exitCheckDeferred, record.Identity)
		s.Logger.Event("auto_cleanup_survived", "rule", record.Identity.RuleID, "pid", identity.PID, "reason", reason)
	}
}

func (s *Service) handle(request Request) Response {
	response := Response{Version: ProtocolVersion}
	if request.Version != ProtocolVersion {
		response.Error = "unsupported protocol version"
		return response
	}
	if request.Command != CommandSetSettings && (request.Settings != nil || request.Revision != "") {
		response.Error = "settings are not accepted for this command"
		return response
	}
	switch request.Command {
	case CommandStatus:
		response.OK = true
		status := s.commandStatus()
		response.Status = &status
	case CommandSnapshot:
		response.OK = true
		status := s.monitorStatus()
		response.Status = &status
	case CommandHistory:
		response.OK = true
		status := s.historyStatus()
		response.Status = &status
	case CommandPause, CommandResume:
		paused := request.Command == CommandPause
		if err := s.automation.SetPaused(paused, s.Store.Save); err != nil {
			response.Error = err.Error()
			s.Logger.Error("runtime_state_error", err)
			return response
		}
		response.OK = true
		status := s.monitorStatus()
		response.Status = &status
		if paused {
			s.Logger.Event("automation_paused")
		} else {
			s.Logger.Event("automation_resumed")
		}
	default:
		response.Error = "unknown command"
	}
	return response
}

func (s *Service) prepareSettings(request Request) (preparedSettings, error) {
	if request.Version != ProtocolVersion {
		return preparedSettings{}, errors.New("unsupported protocol version")
	}
	if request.Settings == nil {
		return preparedSettings{}, errors.New("settings are required")
	}
	if request.Revision == "" {
		return preparedSettings{}, errors.New("configuration revision is required")
	}
	if request.Revision != s.configRevision {
		return preparedSettings{}, config.ErrRevisionConflict
	}
	nextPersisted := s.PersistedConfig
	nextPersisted.Rules.ClaudeDesktopSSH.IdleThresholdMinutes = request.Settings.IdleThresholdMinutes
	nextPersisted.Rules.ClaudeDesktopSSH.AutoCleanup.Enabled = request.Settings.Enabled
	nextPersisted.Rules.ClaudeDesktopSSH.AutoCleanup.RequireSwap = request.Settings.RequireSwap
	nextPersisted.Rules.ClaudeDesktopSSH.AutoCleanup.ConfirmationSeconds = request.Settings.ConfirmationSeconds
	nextPersisted.Rules.ClaudeDesktopSSH.AutoCleanup.MaxBatchSize = request.Settings.MaxBatchSize
	nextPersisted.Rules.ClaudeDesktopSSH.AutoCleanup.MaxSignalsPerHour = request.Settings.MaxSignalsPerHour
	if err := nextPersisted.Validate(); err != nil {
		return preparedSettings{}, err
	}
	nextEffective := s.Config
	if !s.IdleThresholdOverridden {
		nextEffective.Rules.ClaudeDesktopSSH.IdleThresholdMinutes = request.Settings.IdleThresholdMinutes
	}
	nextEffective.Rules.ClaudeDesktopSSH.AutoCleanup.Enabled = request.Settings.Enabled
	nextEffective.Rules.ClaudeDesktopSSH.AutoCleanup.RequireSwap = request.Settings.RequireSwap
	nextEffective.Rules.ClaudeDesktopSSH.AutoCleanup.ConfirmationSeconds = request.Settings.ConfirmationSeconds
	nextEffective.Rules.ClaudeDesktopSSH.AutoCleanup.MaxBatchSize = request.Settings.MaxBatchSize
	nextEffective.Rules.ClaudeDesktopSSH.AutoCleanup.MaxSignalsPerHour = request.Settings.MaxSignalsPerHour
	return preparedSettings{
		values: *request.Settings, revision: request.Revision, persisted: nextPersisted, effective: nextEffective,
		effectiveChanged: settingsValues(s.Config) != settingsValues(nextEffective),
	}, nil
}

func (s *Service) finishConfigSave(result configSaveResult) {
	response := s.publishSettings(result.prepared, result.revision, result.err)
	result.reply <- response
}

func (s *Service) publishSettings(prepared preparedSettings, revision string, saveErr error) Response {
	response := Response{Version: ProtocolVersion}
	if saveErr != nil {
		response.Error = saveErr.Error()
		return response
	}
	s.configRevision = revision
	s.PersistedConfig = prepared.persisted
	s.Config = prepared.effective
	s.Rule.Config = prepared.effective.Rules.ClaudeDesktopSSH
	s.automation.SetConfig(prepared.effective.Rules.ClaudeDesktopSSH.AutoCleanup)
	if prepared.effectiveChanged {
		s.automation.ResetUncommitted()
	}
	response.OK = true
	status := s.monitorStatus()
	response.Status = &status
	s.Logger.Event("configuration_loaded",
		"idle_threshold_minutes", prepared.effective.Rules.ClaudeDesktopSSH.IdleThresholdMinutes,
		"automatic_cleanup_enabled", prepared.values.Enabled,
		"require_swap", prepared.values.RequireSwap,
		"confirmation_seconds", prepared.values.ConfirmationSeconds,
		"max_batch_size", prepared.values.MaxBatchSize,
		"max_signals_per_hour", prepared.values.MaxSignalsPerHour,
	)
	return response
}

func (s *Service) baseStatus() Status {
	attention := s.rootDiagnostic
	if err := s.automation.Blocked(); err != nil {
		if attention != "" {
			attention += "; "
		}
		attention += err.Error()
	}
	return Status{
		Running: true, DaemonVersion: s.Version, DaemonPID: os.Getpid(), DaemonUID: s.UID,
		SnapshotReady: s.snapshotReady, ScanError: s.scanError,
		Paused: s.automation.Paused(), AutomationReady: s.automation.Blocked() == nil, Attention: attention,
		Settings: SettingsStatus{
			ConfigPath:              s.ConfigPath,
			Revision:                s.configRevision,
			Saved:                   settingsValues(s.PersistedConfig),
			Effective:               settingsValues(s.Config),
			IdleThresholdOverridden: s.IdleThresholdOverridden,
		},
	}
}

func settingsValues(value config.Config) SettingsValues {
	auto := value.Rules.ClaudeDesktopSSH.AutoCleanup
	return SettingsValues{
		IdleThresholdMinutes: value.Rules.ClaudeDesktopSSH.IdleThresholdMinutes,
		Enabled:              auto.Enabled,
		RequireSwap:          auto.RequireSwap,
		ConfirmationSeconds:  auto.ConfirmationSeconds,
		MaxBatchSize:         auto.MaxBatchSize,
		MaxSignalsPerHour:    auto.MaxSignalsPerHour,
	}
}

// monitorStatus contains only data consumed by the resident monitor. In
// particular, the matching processes already live in Findings, so sending the
// complete same-UID snapshot would duplicate them and disclose rows the UI
// never renders.
func (s *Service) monitorStatus() Status {
	status := s.baseStatus()
	status.Reclaim = s.reclaimSummary()
	status.Configuration = s.Config
	status.Snapshot = s.snapshot
	status.Snapshot.Processes = nil
	status.Findings = monitorFindings(s.findings)
	status.Automation = s.automation.Items()
	status.Diagnostics.ScanFailures = s.scanFailures
	return status
}

func monitorFindings(findings []model.Finding) []model.Finding {
	result := append([]model.Finding(nil), findings...)
	for index := range result {
		result[index].Metadata = nil
		result[index].Guidance = nil
	}
	return result
}

// commandStatus is the one-shot operational summary. It includes the bounded
// monitor findings and automation items needed for current-outcome guidance;
// expensive runtime and durable-state diagnostics are intentionally collected
// here rather than on every monitor refresh.
func (s *Service) commandStatus() Status {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	data := s.automation.Data()
	status := s.baseStatus()
	status.Reclaim = s.reclaimSummary()
	status.Configuration = s.Config
	status.Findings = monitorFindings(s.findings)
	status.Automation = s.automation.Items()
	status.Diagnostics = Diagnostics{
		CurrentCandidates: s.automation.Candidates(), ScanFailures: s.scanFailures,
		RetainedRecords: len(data.Records), ActiveClients: int(s.clients.Load()), ActiveWorkers: s.workers,
		Goroutines: runtime.NumGoroutine(), HeapAllocBytes: memory.HeapAlloc, LastScanDuration: s.lastScan,
	}
	return status
}

func (s *Service) historyStatus() Status {
	data := s.automation.Data()
	history := append([]state.Record(nil), data.Records...)
	sort.Slice(history, func(i, j int) bool { return history[i].UpdatedAt.After(history[j].UpdatedAt) })
	if len(history) > state.MaxTerminalHistory {
		history = history[:state.MaxTerminalHistory]
	}
	status := s.baseStatus()
	status.History = history
	return status
}

func (s *Service) reclaimSummary() *model.ReclaimSummary {
	summary := model.ReclaimSummary{}
	if s.Clock == nil || s.reclaim == nil {
		return &summary
	}
	bootNow, err := s.Clock.BootNow()
	if err != nil {
		return &summary
	}
	summary = s.reclaim.summary(bootNow)
	return &summary
}

func (s *Service) serve(ctx context.Context, files *runtimeFiles, listener unixAccepter) error {
	backoff := acceptRetryMin
	lastError := ""
	for {
		connection, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			if !temporaryAcceptError(err) {
				return fmt.Errorf("accept control connection: %w", err)
			}
			key := err.Error()
			if key != lastError {
				s.Logger.Error("control_accept_degraded", err)
				if logErr := s.Logger.Err(); logErr != nil {
					return fmt.Errorf("operational logging failed: %w", logErr)
				}
				lastError = key
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				if !timer.Stop() {
					<-timer.C
				}
				return nil
			case <-timer.C:
			}
			backoff = min(backoff*2, acceptRetryMax)
			continue
		}
		if lastError != "" {
			s.Logger.Event("control_accept_recovered")
			if logErr := s.Logger.Err(); logErr != nil {
				return fmt.Errorf("operational logging failed: %w", logErr)
			}
			lastError = ""
		}
		backoff = acceptRetryMin
		if !files.admit(connection) {
			_ = connection.Close()
			continue
		}
		s.clients.Add(1)
		go func() {
			defer func() {
				s.clients.Add(-1)
				files.release(connection)
			}()
			s.handleConnection(ctx, connection)
		}()
	}
}

func temporaryAcceptError(err error) bool {
	return errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) || errors.Is(err, unix.ENOBUFS) || errors.Is(err, unix.ENOMEM)
}

func (s *Service) handleConnection(ctx context.Context, connection *net.UnixConn) {
	if !s.peerAllowed(connection) {
		return
	}
	_ = connection.SetDeadline(time.Now().Add(connectionLimit))
	contents, err := io.ReadAll(io.LimitReader(connection, MaxRequestBytes+1))
	if err != nil || len(contents) > MaxRequestBytes || !utf8.Valid(contents) {
		s.writeResponse(connection, Response{Version: ProtocolVersion, Error: "invalid request"})
		return
	}
	request, err := decodeRequest(contents)
	if err != nil {
		s.writeResponse(connection, Response{Version: ProtocolVersion, Error: "invalid request"})
		return
	}
	reply := make(chan Response, 1)
	select {
	case s.commands <- commandRequest{request: request, reply: reply}:
	case <-ctx.Done():
		return
	}
	select {
	case response := <-reply:
		s.writeResponse(connection, response)
	case <-ctx.Done():
	}
}

func (s *Service) peerAllowed(connection *net.UnixConn) bool {
	readPeerUID := peerUID
	if s.peerUID != nil {
		readPeerUID = s.peerUID
	}
	uid, err := readPeerUID(connection)
	return err == nil && uid == s.UID
}

func decodeRequest(contents []byte) (Request, error) {
	if len(contents) > MaxRequestBytes || !utf8.Valid(contents) {
		return Request{}, errors.New("invalid request encoding")
	}
	var request Request
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return Request{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Request{}, errors.New("trailing request data")
	}
	return request, nil
}

func (s *Service) writeResponse(connection net.Conn, response Response) {
	contents, err := json.Marshal(response)
	if err != nil || len(contents) > MaxResponseBytes {
		contents, _ = json.Marshal(Response{Version: ProtocolVersion, Error: "response unavailable"})
	}
	contents = append(contents, '\n')
	_, _ = connection.Write(contents)
}
