package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lc-tyabuta/ccd-curfew/internal/config"
	"github.com/lc-tyabuta/ccd-curfew/internal/daemon"
	"github.com/lc-tyabuta/ccd-curfew/internal/logging"
	"github.com/lc-tyabuta/ccd-curfew/internal/procfs"
	"github.com/lc-tyabuta/ccd-curfew/internal/render"
	"github.com/lc-tyabuta/ccd-curfew/internal/rules"
	"golang.org/x/sys/unix"
)

type App struct {
	Stdout     io.Writer
	Stderr     io.Writer
	Stdin      io.Reader
	Version    string
	daemonCall func(daemon.Command) (daemon.Response, error)
}

func New() *App {
	return &App{Stdout: os.Stdout, Stderr: os.Stderr, Stdin: os.Stdin, Version: buildVersion()}
}

func (a *App) version() string {
	if a.Version == "" {
		return buildVersion()
	}
	return a.Version
}

func (a *App) usage() {
	fmt.Fprintln(a.Stdout, `CCD Curfew - inspect and safely manage AI-related processes on remote Linux hosts

Usage:
  ccd-curfew [monitor options]
  ccd-curfew [scan options] scan [--json]
  ccd-curfew [daemon options] daemon
  ccd-curfew status|pause|resume|history [--json]

Commands:
  daemon     Run the supervised foreground service
  status     Show daemon health and effective policy
  monitor    Monitor snapshots from the resident service
  pause      Pause new automatic SIGTERM delivery
  resume     Resume automatic SIGTERM delivery
  history    Show recent automatic-cleanup outcomes
  scan       Inspect the current state once (read-only)

Option scope:
  --config PATH      daemon, scan
  --proc-root PATH   scan only (default: /proc)
  --interval SECONDS daemon runtime override (minimum 0.01) or monitor refresh (minimum 1)
  --no-clear         monitor only; preserve every refresh
  --idle-threshold DURATION
                     idle threshold override for daemon or scan
                     (whole number with unit m, h, or d; 5m to 30d;
                     examples: 90m, 36h, 2d)

Exit status (status):
  0  healthy          1  attention required
  2  unavailable      3  automatic SIGTERM paused

Interactive keys:
  p  Toggle project grouping
  s  Open CCD Curfew settings
  q  Quit`)
}

func resolveConfigPath(path string) (string, error) {
	if path == "" {
		var err error
		path, err = config.DefaultPath()
		if err != nil {
			return "", err
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.Clean(absolute), nil
}

func durationFromSeconds(seconds float64) time.Duration {
	duration, _ := config.DurationFromSeconds("duration", seconds, time.Nanosecond)
	return duration
}

func buildEngineChecked(cfg config.Config, homeDir string) (rules.Engine, string, error) {
	rule, err := rules.NewClaudeDesktopSSHRuleChecked(cfg.Rules.ClaudeDesktopSSH, homeDir)
	if err != nil {
		return rules.Engine{}, "", err
	}
	diagnostic := rule.InstallationRootDiagnostic()
	return rules.Engine{Rules: []rules.Rule{rule}}, diagnostic, nil
}

func validateOptionScope(command string, supplied map[string]bool) error {
	allowed := map[string]map[string]bool{
		"daemon":  {"config": true, "interval": true, "idle-threshold": true},
		"monitor": {"interval": true, "no-clear": true},
		"scan":    {"config": true, "proc-root": true, "idle-threshold": true},
		"status":  {}, "pause": {}, "resume": {}, "history": {},
	}
	commandOptions, known := allowed[command]
	if !known {
		return nil
	}
	for option := range supplied {
		if !commandOptions[option] {
			return fmt.Errorf("--%s is not valid for %s", option, command)
		}
	}
	return nil
}

func (a *App) Run(arguments []string) int {
	if usesRemovedResidualThreshold(arguments) {
		fmt.Fprintln(a.Stderr, "--residual-threshold was renamed to --idle-threshold")
		return 2
	}
	global := flag.NewFlagSet("ccd-curfew", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	configPath := global.String("config", "", "config path")
	procRoot := global.String("proc-root", "/proc", "procfs root")
	interval := global.Float64("interval", 0, "monitor interval seconds")
	noClear := global.Bool("no-clear", false, "do not clear terminal")
	idleThreshold := global.String("idle-threshold", "", "idle threshold duration")
	global.Usage = a.usage
	if err := global.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(a.Stderr, render.SanitizeTerminalText(err.Error()))
		return 2
	}
	remaining := global.Args()
	command := "monitor"
	if len(remaining) > 0 {
		command = remaining[0]
		remaining = remaining[1:]
	}
	if command == "help" || command == "-h" || command == "--help" {
		a.usage()
		return 0
	}
	supplied := make(map[string]bool)
	global.Visit(func(option *flag.Flag) {
		supplied[option.Name] = true
	})
	if err := validateOptionScope(command, supplied); err != nil {
		fmt.Fprintln(a.Stderr, render.SanitizeTerminalText(err.Error()))
		return 2
	}
	intervalSet := supplied["interval"]
	switch command {
	case "status":
		return a.runDaemonCommand(daemon.CommandStatus, remaining)
	case "pause":
		return a.runDaemonCommand(daemon.CommandPause, remaining)
	case "resume":
		return a.runDaemonCommand(daemon.CommandResume, remaining)
	case "history":
		return a.runDaemonCommand(daemon.CommandHistory, remaining)
	case "monitor":
		if len(remaining) > 0 {
			fmt.Fprintf(a.Stderr, "Unexpected argument: %s\n", render.SanitizeTerminalText(remaining[0]))
			return 2
		}
		if !intervalSet {
			*interval = config.Default().Monitor.IntervalSeconds
		}
		monitorInterval, err := config.DurationFromSeconds("--interval", *interval, config.MinimumResidentRefreshInterval)
		if err != nil {
			fmt.Fprintln(a.Stderr, render.SanitizeTerminalText(err.Error()))
			return 2
		}
		return a.runDaemonMonitor(monitorInterval, intervalSet, *noClear)
	}
	effectiveConfigPath, err := resolveConfigPath(*configPath)
	if err != nil {
		fmt.Fprintf(a.Stderr, "Failed to resolve configuration path: %s\n", render.SanitizeTerminalText(err.Error()))
		return 2
	}
	loadedConfig, err := config.LoadWithSecurity(effectiveConfigPath, os.Geteuid())
	if err != nil {
		fmt.Fprintf(a.Stderr, "Failed to load configuration: %s\n", render.SanitizeTerminalText(err.Error()))
		return 2
	}
	persistedConfig := loadedConfig.Config
	cfg := persistedConfig
	if supplied["idle-threshold"] {
		minutes, parseErr := parseIdleThreshold(*idleThreshold)
		if parseErr != nil {
			fmt.Fprintf(a.Stderr, "--idle-threshold: %s\n", render.SanitizeTerminalText(parseErr.Error()))
			return 2
		}
		cfg.Rules.ClaudeDesktopSSH.IdleThresholdMinutes = minutes
	}
	if command == "daemon" && intervalSet {
		cfg.Monitor.IntervalSeconds = *interval
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(a.Stderr, "Invalid effective configuration: %s\n", render.SanitizeTerminalText(err.Error()))
		return 2
	}
	if _, err := config.DurationFromSeconds("monitor.interval_seconds", cfg.Monitor.IntervalSeconds, config.MinimumMonitorInterval); err != nil {
		fmt.Fprintln(a.Stderr, render.SanitizeTerminalText(err.Error()))
		return 2
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(a.Stderr, "Failed to determine current user's home directory: %s\n", render.SanitizeTerminalText(err.Error()))
		return 2
	}
	if !filepath.IsAbs(homeDir) {
		fmt.Fprintf(a.Stderr, "Failed to determine current user's home directory: path %q is not absolute\n", render.SanitizeTerminalText(homeDir))
		return 2
	}
	homeDir = filepath.Clean(homeDir)
	switch command {
	case "scan":
		engine, rootDiagnostic, ruleErr := buildEngineChecked(cfg, homeDir)
		if ruleErr != nil {
			fmt.Fprintf(a.Stderr, "Failed to initialize process rule: %s\n", render.SanitizeTerminalText(ruleErr.Error()))
			return 2
		}
		return a.runScan(remaining, procfs.New(*procRoot), engine, rootDiagnostic, cfg.Rules.ClaudeDesktopSSH.AutoCleanup.Enabled)
	case "daemon":
		if len(remaining) > 0 {
			fmt.Fprintf(a.Stderr, "Unexpected argument: %s\n", render.SanitizeTerminalText(remaining[0]))
			return 2
		}
		serviceLogger := logging.New(a.Stdout, cfg.Logging.Level)
		logDeprecatedConfiguration(serviceLogger, persistedConfig)
		service, serviceErr := daemon.NewDaemonService(cfg, loadedConfig, effectiveConfigPath, homeDir, serviceLogger)
		if serviceErr != nil {
			fmt.Fprintf(a.Stderr, "Failed to initialize daemon: %s\n", render.SanitizeTerminalText(serviceErr.Error()))
			return 2
		}
		service.Version = a.version()
		service.IdleThresholdOverridden = supplied["idle-threshold"]
		signalContext, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, unix.SIGTERM)
		defer stopSignals()
		if serviceErr := service.Run(signalContext); serviceErr != nil {
			fmt.Fprintf(a.Stderr, "Daemon failed: %s\n", render.SanitizeTerminalText(serviceErr.Error()))
			return 2
		}
		return 0
	default:
		fmt.Fprintf(a.Stderr, "Unknown command: %s\n", render.SanitizeTerminalText(command))
		a.usage()
		return 2
	}
}

func (a *App) runScan(
	arguments []string,
	source *procfs.Reader,
	engine rules.Engine,
	rootDiagnostic string,
	autoSIGTERM bool,
) int {
	flags := flag.NewFlagSet("scan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "JSON output")
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(a.Stderr, render.SanitizeTerminalText(err.Error()))
		return 2
	}
	snapshot, err := source.Scan(os.Geteuid())
	if err != nil {
		fmt.Fprintf(a.Stderr, "Scan failed: %s\n", render.SanitizeTerminalText(err.Error()))
		return 2
	}
	engine.Enrich(&snapshot)
	findings := engine.Evaluate(snapshot)
	if *asJSON {
		payload, err := render.JSON(snapshot, findings)
		if err != nil {
			fmt.Fprintf(a.Stderr, "Failed to render JSON: %s\n", render.SanitizeTerminalText(err.Error()))
			return 2
		}
		fmt.Fprintln(a.Stdout, string(payload))
	} else {
		fmt.Fprintln(a.Stdout, render.TextWithOptions(snapshot, findings, scanTextOptions(a.version(), autoSIGTERM)))
	}
	if rootDiagnostic != "" {
		fmt.Fprintf(a.Stderr, "Attention required: %s\n", render.SanitizeTerminalText(rootDiagnostic))
	}
	hasAttention := rootDiagnostic != ""
	for _, finding := range findings {
		if !finding.RequiresAttention() {
			continue
		}
		hasAttention = true
	}
	if hasAttention {
		return 1
	}
	return 0
}

func (a *App) runDaemonCommand(command daemon.Command, arguments []string) int {
	flags := flag.NewFlagSet(string(command), flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "JSON output")
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(a.Stderr, render.SanitizeTerminalText(err.Error()))
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(a.Stderr, "Unexpected argument: %s\n", render.SanitizeTerminalText(flags.Arg(0)))
		return 2
	}
	response, err := a.callDaemon(command)
	if err != nil {
		fmt.Fprintln(a.Stderr, daemonFailureMessage(err))
		return 2
	}
	if !response.OK {
		fmt.Fprintf(a.Stderr, "Daemon request failed: %s\n", render.SanitizeTerminalText(response.Error))
		return 2
	}
	if command == daemon.CommandStatus && response.Status == nil {
		fmt.Fprintln(a.Stderr, "Daemon returned no status.")
		return 2
	}
	if *asJSON {
		payload, marshalErr := json.MarshalIndent(response.Status, "", "  ")
		if marshalErr != nil {
			fmt.Fprintf(a.Stderr, "Failed to render daemon response: %s\n", render.SanitizeTerminalText(marshalErr.Error()))
			return 2
		}
		fmt.Fprintln(a.Stdout, string(payload))
		if command == daemon.CommandStatus {
			return daemonStatusExitCode(response.Status)
		}
		return 0
	}
	if response.Status == nil {
		fmt.Fprintln(a.Stdout, "Daemon request completed.")
		return 0
	}
	status := response.Status
	switch command {
	case daemon.CommandPause:
		fmt.Fprintln(a.Stdout, "Automatic SIGTERM delivery is paused; monitoring continues.")
	case daemon.CommandResume:
		fmt.Fprintln(a.Stdout, "Automatic SIGTERM delivery is resumed.")
	case daemon.CommandHistory:
		if len(status.History) == 0 {
			fmt.Fprintln(a.Stdout, "No retained automatic-cleanup outcomes. Use journalctl --user -u ccd-curfew.service for operational events.")
			return 0
		}
		for _, record := range status.History {
			fmt.Fprintf(a.Stdout, "%s  pid=%d  rule=%s  status=%s", record.UpdatedAt.Format(time.RFC3339), record.Identity.PID,
				render.SanitizeTerminalText(record.Identity.RuleID), render.SanitizeTerminalText(string(record.Status)))
			if record.Reason != "" {
				fmt.Fprintf(a.Stdout, "  reason=%s", render.SanitizeTerminalText(record.Reason))
			}
			fmt.Fprintln(a.Stdout)
		}
		fmt.Fprintln(a.Stdout, "Journal: journalctl --user -u ccd-curfew.service")
	case daemon.CommandStatus:
		writeDaemonStatusSummary(a.Stdout, status)
		return daemonStatusExitCode(status)
	}
	return 0
}

func (a *App) callDaemon(command daemon.Command) (daemon.Response, error) {
	if a.daemonCall != nil {
		return a.daemonCall(command)
	}
	return daemon.Call(command)
}

// daemonStatusExitCode maps a daemon status to the documented status exit
// contract: 1 attention, 3 paused automation, 0 otherwise.
func daemonStatusExitCode(status *daemon.Status) int {
	if status == nil {
		return 2
	}
	survivors, otherAttention := listedAttentionCounts(status)
	if status.Attention != "" || survivors > 0 || otherAttention > 0 ||
		status.ScanError != "" || status.Diagnostics.ScanFailures > 0 {
		return 1
	}
	if status.Paused && status.Configuration.Rules.ClaudeDesktopSSH.AutoCleanup.Enabled {
		return 3
	}
	return 0
}

func writeDaemonStatusSummary(w io.Writer, status *daemon.Status) {
	auto := status.Configuration.Rules.ClaudeDesktopSSH.AutoCleanup
	daemonVersion := status.DaemonVersion
	if daemonVersion == "" {
		daemonVersion = "unknown"
	}
	fmt.Fprintf(w, "CCD Curfew daemon %s: running  pid=%d  uid=%d  paused=%t  ready=%t\n",
		render.SanitizeTerminalText(daemonVersion), status.DaemonPID, status.DaemonUID, status.Paused, status.AutomationReady)
	if status.Attention != "" {
		fmt.Fprintf(w, "Attention required: %s\n", render.SanitizeTerminalText(status.Attention))
	}
	if notice := survivedSIGTERMNotice(status); notice != "" {
		fmt.Fprintln(w, render.SanitizeTerminalText(notice))
	}
	if notice := automaticCleanupAttentionNotice(status); notice != "" {
		fmt.Fprintln(w, render.SanitizeTerminalText(notice))
	}
	if status.Paused && auto.Enabled {
		fmt.Fprintln(w, render.SanitizeTerminalText("Automatic SIGTERM delivery is paused; monitoring continues. Resume with: ccd-curfew resume"))
	}
	fmt.Fprintf(w, "Policy: enabled=%t  require_swap=%t  confirmation_seconds=%d  max_batch_size=%s  max_signals_per_hour=%s\n",
		auto.Enabled, auto.RequireSwap, auto.ConfirmationSeconds, cleanupLimitText(auto.MaxBatchSize), cleanupLimitText(auto.MaxSignalsPerHour))
	fmt.Fprintf(w, "State: candidates=%d  retained=%d  clients=%d  workers=%d  scan=%s\n",
		status.Diagnostics.CurrentCandidates, status.Diagnostics.RetainedRecords, status.Diagnostics.ActiveClients,
		status.Diagnostics.ActiveWorkers, status.Diagnostics.LastScanDuration)
	if notice, _ := daemonCollectionPresentation(status); notice != "" {
		fmt.Fprintf(w, "Collection: %s\n", render.SanitizeTerminalText(notice))
	}
}

func (a *App) runDaemonMonitor(interval time.Duration, intervalOverride, noClear bool) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, unix.SIGTERM)
	defer stop()
	if !noClear && isTerminal(a.Stdout) {
		return a.runDaemonTUI(ctx, interval, intervalOverride)
	}
	for {
		response, err := daemon.Call(daemon.CommandSnapshot)
		if err != nil {
			fmt.Fprintln(a.Stderr, daemonFailureMessage(err))
			return 2
		}
		if !response.OK || response.Status == nil {
			fmt.Fprintf(a.Stderr, "Daemon snapshot failed: %s\n", render.SanitizeTerminalText(response.Error))
			return 2
		}
		notice, emptyMessage := daemonCollectionPresentation(response.Status)
		notice = combineNotices(daemonRuntimeNotice(response.Status, a.version()), notice)
		notice = combineNotices(notice, survivedSIGTERMNotice(response.Status))
		version := response.Status.DaemonVersion
		if version == "" {
			version = a.version()
		}
		options := daemonMonitorTextOptions(response.Status, version, notice, emptyMessage)
		fmt.Fprintln(a.Stdout, render.TextWithOptions(response.Status.Snapshot, response.Status.Findings, options))
		if noClear {
			fmt.Fprintln(a.Stdout)
		}
		refreshInterval := interval
		if !intervalOverride {
			refreshInterval = daemonConfiguredInterval(response.Status, interval)
		}
		timer := time.NewTimer(refreshInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-timer.C:
		}
	}
}

// scanTextOptions shows the configured automatic SIGTERM setting. A scan does
// not contact the resident service, so it never reports a pause.
func scanTextOptions(version string, autoSIGTERM bool) render.TextOptions {
	return render.TextOptions{Version: version, AutoSIGTERM: &render.AutoSIGTERMState{Enabled: autoSIGTERM}}
}

func daemonMonitorTextOptions(status *daemon.Status, version, notice, emptyMessage string) render.TextOptions {
	return render.TextOptions{
		Version: version, CleanupStatuses: daemonAutomationStatuses(status),
		Notice: notice, EmptyMessage: emptyMessage, Resident: true,
		Reclaim: status.Reclaim,
		AutoSIGTERM: &render.AutoSIGTERMState{
			Enabled: status.Configuration.Rules.ClaudeDesktopSSH.AutoCleanup.Enabled,
			Paused:  status.Paused,
		},
	}
}

// logDeprecatedConfiguration reports load-only compatibility keys found in
// the configuration file once at daemon start.
func logDeprecatedConfiguration(logger *logging.Logger, cfg config.Config) {
	if cfg.Logging.DeprecatedDirectory {
		logger.Event("configuration_deprecated_field", "field", "logging.directory")
	}
	switch cfg.Rules.ClaudeDesktopSSH.LegacyIdleThreshold {
	case config.LegacyIdleThresholdApplied:
		logger.Event("configuration_deprecated_field", "field", "rules.claude_desktop_ssh.idle_threshold_hours", "result", "applied_as_hours")
	case config.LegacyIdleThresholdIgnored:
		logger.Event("configuration_deprecated_field", "field", "rules.claude_desktop_ssh.idle_threshold_hours", "result", "ignored_for_idle_threshold_minutes")
	}
}

// parseIdleThreshold reads a whole number followed by exactly one unit, m, h,
// or d, and returns minutes. A bare number is refused: earlier releases read it
// as hours, so reading it as minutes would silently shorten the threshold.
func parseIdleThreshold(value string) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, errors.New("enter a value")
	}
	unitSize := map[byte]int{'m': 1, 'h': 60, 'd': 24 * 60}
	size, ok := unitSize[value[len(value)-1]]
	number := value[:len(value)-1]
	if !ok || number == "" || validateNumericText(number) != nil {
		return 0, errors.New("enter a whole number with a unit m, h, or d, for example 90m, 36h, or 2d")
	}
	count, err := strconv.Atoi(number)
	// Compare in the given unit before multiplying so a huge number cannot
	// overflow into the range.
	if err != nil || count > config.MaxIdleThresholdMinutes/size || count*size < config.MinIdleThresholdMinutes {
		return 0, fmt.Errorf("the threshold must be between %s and %s", config.FormatIdleThreshold(config.MinIdleThresholdMinutes), config.FormatIdleThreshold(config.MaxIdleThresholdMinutes))
	}
	return count * size, nil
}

func usesRemovedResidualThreshold(arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--" {
			return false
		}
		if argument == "--residual-threshold" || argument == "-residual-threshold" ||
			strings.HasPrefix(argument, "--residual-threshold=") || strings.HasPrefix(argument, "-residual-threshold=") {
			return true
		}
	}
	return false
}

func isTerminal(stream any) bool {
	file, ok := stream.(*os.File)
	if !ok {
		return false
	}
	return terminalDevice(file)
}

// cleanupLimitText shows a cleanup limit, where zero means no limit.
func cleanupLimitText(limit int) string {
	if limit == 0 {
		return "0 (no limit)"
	}
	return strconv.Itoa(limit)
}

// daemonFailureMessage explains a failed daemon request and how to recover.
// A protocol version mismatch means the daemon is running but was started
// from another version, so it needs a restart rather than a start.
func daemonFailureMessage(err error) string {
	text := render.SanitizeTerminalText(err.Error())
	var mismatch *daemon.ProtocolVersionError
	if errors.As(err, &mismatch) {
		return text + ". The running daemon is from another version; restart it after upgrading: systemctl --user restart ccd-curfew.service"
	}
	return text + ". Start it with: systemctl --user enable --now ccd-curfew.service"
}
