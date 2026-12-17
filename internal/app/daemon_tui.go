package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	ultraviolet "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/lc-tyabuta/ccd-curfew/internal/automation"
	"github.com/lc-tyabuta/ccd-curfew/internal/config"
	"github.com/lc-tyabuta/ccd-curfew/internal/daemon"
	"github.com/lc-tyabuta/ccd-curfew/internal/model"
	"github.com/lc-tyabuta/ccd-curfew/internal/render"
	"golang.org/x/sys/unix"
)

type daemonRefreshMsg struct {
	status *daemon.Status
	err    error
}

type daemonRefreshTick struct{}

type daemonControlMsg struct {
	status *daemon.Status
	err    error
	notice string
}

type settingsNumericField uint8

const (
	settingsNumericNone settingsNumericField = iota
	settingsNumericIdle
	settingsNumericConfirmation
	settingsNumericBatch
	settingsNumericHourly
)

// Settings screen focus positions, in display order.
const (
	settingsFocusIdle = iota
	settingsFocusEnabled
	settingsFocusSwap
	settingsFocusConfirmation
	settingsFocusBatch
	settingsFocusHourly
	settingsFocusApply
	settingsFocusCount
)

type settingsNumericEdit struct {
	field    settingsNumericField
	before   string
	input    textinput.Model
	selected bool
}

type daemonMonitorModel struct {
	app                 *App
	interval            time.Duration
	intervalSet         bool
	status              *daemon.Status
	viewport            viewport.Model
	width               int
	height              int
	groupProject        bool
	settings            bool
	settingsFocus       int
	settingsBaseline    daemon.SettingsValues
	settingsRevision    string
	confirmSettingsExit bool
	settingsExitFocus   int
	draftIdle           string
	draftEnabled        bool
	draftSwap           bool
	draftConfirmation   string
	draftBatch          string
	draftHourly         string
	numericEdit         *settingsNumericEdit
	notice              string
	refreshNotice       string
	err                 error
	setSettings         func(daemon.SettingsValues, string) (daemon.Response, error)
}

func newDaemonMonitorModel(app *App, interval time.Duration, intervalSet bool) *daemonMonitorModel {
	view := viewport.New()
	view.SoftWrap = true
	view.FillHeight = true
	view.MouseWheelEnabled = false
	return &daemonMonitorModel{
		app: app, interval: max(interval, config.MinimumResidentRefreshInterval), intervalSet: intervalSet,
		viewport: view, setSettings: daemon.SetSettings,
	}
}

func (m *daemonMonitorModel) Init() tea.Cmd { return fetchDaemonStatus }

func fetchDaemonStatus() tea.Msg {
	response, err := daemon.Call(daemon.CommandSnapshot)
	if err != nil {
		return daemonRefreshMsg{err: err}
	}
	if !response.OK || response.Status == nil {
		return daemonRefreshMsg{err: fmt.Errorf("daemon snapshot failed: %s", response.Error)}
	}
	return daemonRefreshMsg{status: response.Status}
}

func (m *daemonMonitorModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = message.Width, message.Height
	case daemonRefreshMsg:
		if message.err != nil {
			if m.status == nil {
				m.err = message.err
				return m, tea.Quit
			}
			m.refreshNotice = "Daemon refresh failed: " + render.SanitizeTerminalText(message.err.Error()) + "; showing the last successful snapshot."
			return m, tea.Tick(m.interval, func(time.Time) tea.Msg { return daemonRefreshTick{} })
		}
		m.status = message.status
		m.refreshNotice = ""
		if !m.intervalSet {
			m.interval = daemonConfiguredInterval(message.status, m.interval)
		}
		return m, tea.Tick(m.interval, func(time.Time) tea.Msg { return daemonRefreshTick{} })
	case daemonRefreshTick:
		return m, fetchDaemonStatus
	case daemonControlMsg:
		if message.err != nil {
			m.notice = message.err.Error()
			return m, nil
		}
		m.status, m.notice = message.status, message.notice
		m.closeSettings()
		return m, nil
	case tea.PasteMsg:
		if m.settings && m.numericEdit != nil {
			m.insertNumericText(message.Content, message)
		}
		return m, nil
	case tea.KeyPressMsg:
		if m.settings {
			if m.confirmSettingsExit {
				switch message.String() {
				case "esc":
					m.confirmSettingsExit = false
				case "tab", "shift+tab", "left", "right", "up", "down":
					m.settingsExitFocus = (m.settingsExitFocus + 1) % 2
				case "enter":
					if m.settingsExitFocus == 0 {
						m.confirmSettingsExit = false
						return m, m.saveSettings()
					}
					m.closeSettings()
				}
				return m, nil
			}
			if m.numericEdit != nil {
				return m, m.updateNumericEdit(message)
			}
			switch message.String() {
			case "esc":
				if m.settingsDirty() {
					m.confirmSettingsExit, m.settingsExitFocus, m.notice = true, 0, ""
				} else {
					m.closeSettings()
				}
			case "tab", "down":
				m.settingsFocus = (m.settingsFocus + 1) % settingsFocusCount
			case "shift+tab", "up":
				m.settingsFocus = (m.settingsFocus + settingsFocusCount - 1) % settingsFocusCount
			case " ", "space":
				switch m.settingsFocus {
				case settingsFocusEnabled:
					m.draftEnabled = !m.draftEnabled
				case settingsFocusSwap:
					m.draftSwap = !m.draftSwap
				default:
					if field := settingsNumericAtFocus(m.settingsFocus); field != settingsNumericNone {
						m.startNumericEdit(field, *m.numericDraft(field))
					}
				}
			case "enter":
				if m.settingsFocus == settingsFocusApply {
					return m, m.saveSettings()
				}
			}
			return m, nil
		}
		switch message.String() {
		case "q", "Q", "ctrl+c":
			return m, tea.Quit
		case "p", "P":
			m.groupProject = !m.groupProject
		case "s", "S":
			if m.status != nil {
				saved := m.status.Settings.Saved
				m.settingsBaseline = saved
				m.settingsRevision = m.status.Settings.Revision
				m.draftIdle = strconv.Itoa(saved.IdleThresholdMinutes)
				m.draftEnabled = saved.Enabled
				m.draftSwap = saved.RequireSwap
				m.draftConfirmation = strconv.Itoa(saved.ConfirmationSeconds)
				m.draftBatch = strconv.Itoa(saved.MaxBatchSize)
				m.draftHourly = strconv.Itoa(saved.MaxSignalsPerHour)
				m.settingsFocus, m.settings, m.numericEdit, m.notice = 0, true, nil, ""
				m.confirmSettingsExit, m.settingsExitFocus = false, 0
			}
		case "up":
			m.viewport.ScrollUp(1)
		case "down":
			m.viewport.ScrollDown(1)
		case "pgup":
			m.viewport.PageUp()
		case "pgdown":
			m.viewport.PageDown()
		case "home":
			m.viewport.GotoTop()
		case "end":
			m.viewport.GotoBottom()
		}
	}
	return m, nil
}

func (m *daemonMonitorModel) closeSettings() {
	m.settings = false
	m.numericEdit = nil
	m.confirmSettingsExit = false
}

func (m *daemonMonitorModel) settingsDirty() bool {
	settings, err := m.settingsUpdate()
	return err != nil || settings != m.settingsBaseline
}

func (m *daemonMonitorModel) saveSettings() tea.Cmd {
	settings, err := m.settingsUpdate()
	if err != nil {
		m.notice = err.Error()
		return nil
	}
	revision := m.settingsRevision
	return func() tea.Msg {
		response, err := m.setSettings(settings, revision)
		if err != nil || !response.OK || response.Status == nil {
			if err == nil {
				err = errors.New(response.Error)
			}
			return daemonControlMsg{err: err}
		}
		return daemonControlMsg{status: response.Status, notice: "CCD Curfew settings saved."}
	}
}

// numericSettingDigits is the number of digits of the field's maximum, so
// every in-range value fits and no longer text can be typed.
func numericSettingDigits(field settingsNumericField) int {
	_, maximum := numericSettingBounds(field)
	return len(strconv.Itoa(maximum))
}

func newSettingsNumericInput(value string, digits int) textinput.Model {
	input := textinput.New()
	input.Prompt = ""
	input.CharLimit = digits
	input.SetWidth(digits + 1)
	input.Validate = validateNumericText
	input.SetValue(value)
	input.CursorEnd()
	styles := input.Styles()
	styles.Cursor.Blink = false
	input.SetStyles(styles)

	input.KeyMap.WordForward.Unbind()
	input.KeyMap.WordBackward.Unbind()
	input.KeyMap.DeleteWordBackward.Unbind()
	input.KeyMap.DeleteWordForward.Unbind()
	input.KeyMap.DeleteAfterCursor.Unbind()
	input.KeyMap.Paste.Unbind()
	input.KeyMap.AcceptSuggestion.Unbind()
	input.KeyMap.NextSuggestion.Unbind()
	input.KeyMap.PrevSuggestion.Unbind()
	input.KeyMap.CharacterForward.SetKeys("right")
	input.KeyMap.CharacterBackward.SetKeys("left")
	input.KeyMap.DeleteCharacterBackward.SetKeys("backspace")
	input.KeyMap.DeleteCharacterForward.SetKeys("delete")
	input.KeyMap.DeleteBeforeCursor.SetKeys("ctrl+u")
	input.KeyMap.LineStart.SetKeys("home")
	input.KeyMap.LineEnd.SetKeys("end")
	input.Focus()
	return input
}

func validateNumericText(value string) error {
	for _, character := range value {
		if character < '0' || character > '9' {
			return errors.New("numeric settings accept ASCII decimal digits only")
		}
	}
	return nil
}

func (m *daemonMonitorModel) startNumericEdit(field settingsNumericField, value string) {
	m.numericEdit = &settingsNumericEdit{
		field: field, before: value, input: newSettingsNumericInput(value, numericSettingDigits(field)), selected: true,
	}
	m.notice = ""
}

func (m *daemonMonitorModel) updateNumericEdit(message tea.KeyPressMsg) tea.Cmd {
	edit := m.numericEdit
	if edit == nil {
		return nil
	}
	switch message.String() {
	case "esc":
		m.cancelNumericEdit()
		return nil
	case "enter":
		m.commitNumericEdit()
		return nil
	case "backspace", "delete", "ctrl+u":
		if edit.selected {
			edit.input.SetValue("")
			edit.input.CursorStart()
			edit.selected = false
			m.notice = ""
			return nil
		}
	case "left", "right", "home", "end":
		edit.selected = false
	default:
		if message.Text == "" || message.Mod != 0 {
			return nil
		}
		m.insertNumericText(message.Text, message)
		return nil
	}
	var command tea.Cmd
	edit.input, command = edit.input.Update(message)
	if message.String() == "backspace" || message.String() == "delete" || message.String() == "ctrl+u" {
		m.notice = ""
	}
	return command
}

func (m *daemonMonitorModel) insertNumericText(value string, message tea.Msg) {
	edit := m.numericEdit
	if edit == nil || value == "" || validateNumericText(value) != nil {
		return
	}
	available := edit.input.CharLimit - len([]rune(edit.input.Value()))
	if edit.selected {
		available = edit.input.CharLimit
	}
	if len([]rune(value)) > available {
		return
	}
	if edit.selected {
		edit.input.SetValue("")
		edit.input.CursorStart()
		edit.selected = false
	}
	edit.input, _ = edit.input.Update(message)
	m.notice = ""
}

func (m *daemonMonitorModel) cancelNumericEdit() {
	edit := m.numericEdit
	if edit == nil {
		return
	}
	if draft := m.numericDraft(edit.field); draft != nil {
		*draft = edit.before
	}
	edit.input.Blur()
	m.numericEdit = nil
	m.notice = ""
}

func (m *daemonMonitorModel) commitNumericEdit() {
	edit := m.numericEdit
	if edit == nil {
		return
	}
	value, err := parseNumericSetting(edit.field, edit.input.Value())
	if err != nil {
		m.notice = err.Error()
		return
	}
	if draft := m.numericDraft(edit.field); draft != nil {
		*draft = strconv.Itoa(value)
	}
	edit.input.Blur()
	m.numericEdit = nil
	m.notice = ""
}

func parseNumericSetting(field settingsNumericField, value string) (int, error) {
	if value == "" || validateNumericText(value) != nil {
		return 0, numericSettingError(field)
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, numericSettingError(field)
	}
	minimum, maximum := numericSettingBounds(field)
	if parsed < minimum || parsed > maximum {
		return 0, numericSettingError(field)
	}
	return parsed, nil
}

// settingsNumericAtFocus maps a focus position to its numeric field, or
// settingsNumericNone for a toggle or the Apply action.
func settingsNumericAtFocus(focus int) settingsNumericField {
	switch focus {
	case settingsFocusIdle:
		return settingsNumericIdle
	case settingsFocusConfirmation:
		return settingsNumericConfirmation
	case settingsFocusBatch:
		return settingsNumericBatch
	case settingsFocusHourly:
		return settingsNumericHourly
	}
	return settingsNumericNone
}

func (m *daemonMonitorModel) numericDraft(field settingsNumericField) *string {
	switch field {
	case settingsNumericIdle:
		return &m.draftIdle
	case settingsNumericConfirmation:
		return &m.draftConfirmation
	case settingsNumericBatch:
		return &m.draftBatch
	case settingsNumericHourly:
		return &m.draftHourly
	}
	return nil
}

func numericSettingBounds(field settingsNumericField) (int, int) {
	switch field {
	case settingsNumericConfirmation:
		return config.MinConfirmationSeconds, config.MaxConfirmationSeconds
	case settingsNumericBatch:
		return config.MinBatchSizeLimit, config.MaxBatchSizeLimit
	case settingsNumericHourly:
		return config.MinSignalsPerHourLimit, config.MaxSignalsPerHourLimit
	}
	return config.MinIdleThresholdMinutes, config.MaxIdleThresholdMinutes
}

func numericSettingError(field settingsNumericField) error {
	minimum, maximum := numericSettingBounds(field)
	switch field {
	case settingsNumericConfirmation:
		return fmt.Errorf("confirmation_seconds must be a whole number between %d and %d.", minimum, maximum)
	case settingsNumericBatch:
		return fmt.Errorf("max_batch_size must be a whole number between %d and %d.", minimum, maximum)
	case settingsNumericHourly:
		return fmt.Errorf("max_signals_per_hour must be a whole number between %d and %d.", minimum, maximum)
	}
	return fmt.Errorf("idle_threshold_minutes must be a whole number between %d and %d.", minimum, maximum)
}

func (m *daemonMonitorModel) settingsUpdate() (daemon.SettingsValues, error) {
	idle, err := parseNumericSetting(settingsNumericIdle, m.draftIdle)
	if err != nil {
		return daemon.SettingsValues{}, err
	}
	confirmation, err := parseNumericSetting(settingsNumericConfirmation, m.draftConfirmation)
	if err != nil {
		return daemon.SettingsValues{}, err
	}
	batch, err := parseNumericSetting(settingsNumericBatch, m.draftBatch)
	if err != nil {
		return daemon.SettingsValues{}, err
	}
	hourly, err := parseNumericSetting(settingsNumericHourly, m.draftHourly)
	if err != nil {
		return daemon.SettingsValues{}, err
	}
	check := config.Default()
	check.Rules.ClaudeDesktopSSH.IdleThresholdMinutes = idle
	check.Rules.ClaudeDesktopSSH.AutoCleanup.ConfirmationSeconds = confirmation
	check.Rules.ClaudeDesktopSSH.AutoCleanup.MaxBatchSize = batch
	check.Rules.ClaudeDesktopSSH.AutoCleanup.MaxSignalsPerHour = hourly
	if err := check.Validate(); err != nil {
		return daemon.SettingsValues{}, err
	}
	return daemon.SettingsValues{
		IdleThresholdMinutes: idle,
		Enabled:              m.draftEnabled,
		RequireSwap:          m.draftSwap,
		ConfirmationSeconds:  confirmation,
		MaxBatchSize:         batch,
		MaxSignalsPerHour:    hourly,
	}, nil
}

func daemonConfiguredInterval(status *daemon.Status, fallback time.Duration) time.Duration {
	if status == nil || status.Configuration.Monitor.IntervalSeconds <= 0 {
		return fallback
	}
	interval := durationFromSeconds(status.Configuration.Monitor.IntervalSeconds)
	if interval < config.MinimumResidentRefreshInterval {
		return max(fallback, config.MinimumResidentRefreshInterval)
	}
	return interval
}

func (m *daemonMonitorModel) View() tea.View {
	if m.settings {
		settings := m.status.Settings
		editing, editValue, editCursor, editSelected := false, "", 0, false
		if m.numericEdit != nil {
			editing = true
			editValue = m.numericEdit.input.Value()
			editCursor = m.numericEdit.input.Position()
			editSelected = m.numericEdit.selected
		}
		view := tea.NewView(render.StyledSettings(render.SettingsForm{
			ConfigPath:              settings.ConfigPath,
			SavedIdleMinutes:        settings.Saved.IdleThresholdMinutes,
			EffectiveIdleMinutes:    settings.Effective.IdleThresholdMinutes,
			IdleThresholdOverridden: settings.IdleThresholdOverridden,
			IdleDraft:               m.draftIdle,
			EnabledDraft:            m.draftEnabled,
			RequireSwapDraft:        m.draftSwap,
			ConfirmationDraft:       m.draftConfirmation,
			BatchDraft:              m.draftBatch,
			HourlyDraft:             m.draftHourly,
			Focus:                   m.settingsFocus,
			Editing:                 editing,
			EditValue:               editValue,
			EditCursor:              editCursor,
			EditSelected:            editSelected,
			ConfirmExit:             m.confirmSettingsExit,
			ConfirmExitFocus:        m.settingsExitFocus,
			Notice:                  m.notice,
		}, m.width, m.height))
		view.AltScreen = true
		return view
	}
	if m.status == nil {
		view := tea.NewView("Connecting to the CCD Curfew daemon…")
		view.AltScreen = true
		return view
	}
	collectionNotice, emptyMessage := daemonCollectionPresentation(m.status)
	notice := combineNotices(m.notice, m.refreshNotice)
	notice = combineNotices(notice, daemonRuntimeNotice(m.status, m.app.version()))
	notice = combineNotices(notice, collectionNotice)
	notice = combineNotices(notice, survivedSIGTERMNotice(m.status))
	if m.status.Attention != "" {
		notice = combineNotices(notice, "Attention required: "+m.status.Attention)
	} else if m.status.Paused {
		notice = combineNotices(notice, "Automatic SIGTERM delivery is paused; monitoring continues.")
	}
	version := m.status.DaemonVersion
	if version == "" {
		version = m.app.version()
	}
	options := daemonMonitorTextOptions(m.status, version, notice, emptyMessage)
	options.GroupByProject = m.groupProject
	options.ShowKeyHelp = true
	layout := render.NewStyledMonitorLayout(options, m.width, m.height)
	header, processList := render.StyledMonitorSections(m.status.Snapshot, m.status.Findings, options, layout.ContentWidth)
	m.viewport.SetWidth(max(layout.ContentWidth, 1))
	m.viewport.SetHeight(layout.ScrollableHeight(header))
	m.viewport.SetContent(processList)
	view := tea.NewView(layout.RenderSections(header, m.viewport.View()))
	view.AltScreen = true
	return view
}

func daemonRuntimeNotice(status *daemon.Status, clientVersion string) string {
	if status == nil {
		return ""
	}
	if status.DaemonVersion == "" {
		return "Daemon version is unavailable; restart the daemon after upgrading."
	}
	if status.DaemonVersion != clientVersion {
		return fmt.Sprintf("Client %s is connected to daemon %s (pid %d); restart the daemon after upgrading.",
			clientVersion, status.DaemonVersion, status.DaemonPID)
	}
	return ""
}

func daemonCollectionPresentation(status *daemon.Status) (notice, emptyMessage string) {
	if status == nil {
		return "Waiting for the first process scan.", "No successful process scan is available yet."
	}
	// CapturedAt keeps the additive IPC change compatible with a daemon from the
	// preceding release, which does not send SnapshotReady but does send a
	// timestamp after its first successful scan.
	snapshotReady := status.SnapshotReady || !status.Snapshot.CapturedAt.IsZero()
	if !snapshotReady {
		if status.ScanError != "" {
			return "Process scan failed: " + status.ScanError, "No successful process scan is available; process matching is unknown."
		}
		return "Waiting for the first process scan.", "No successful process scan is available yet."
	}
	if status.ScanError != "" {
		return "Latest process scan failed: " + status.ScanError + "; showing the last successful snapshot.",
			"The last successful snapshot had no matches; the latest scan failed."
	}
	if failures := status.Diagnostics.ScanFailures; failures > 0 {
		return fmt.Sprintf("Latest process scan could not establish ownership or topology for %d process(es).", failures),
			"No rule matches were found, but ownership or topology collection was incomplete."
	}
	return "", ""
}

func combineNotices(left, right string) string {
	if left == "" {
		return right
	}
	if right == "" {
		return left
	}
	return left + " | " + right
}

const survivedSIGTERMJournalHint = "journalctl --user -u ccd-curfew.service"

// listedAttentionCounts counts PhaseAttention items whose exact identity is
// still listed in the current findings, split into SIGTERM survivors and other
// attention reasons. Retained history for identities that already exited is
// not counted.
func listedAttentionCounts(status *daemon.Status) (survived, other int) {
	if status == nil {
		return 0, 0
	}
	type identityKey struct {
		pid        int
		uid        int
		startTicks uint64
	}
	listed := make(map[identityKey]struct{})
	for _, finding := range status.Findings {
		for _, process := range finding.Processes {
			listed[identityKey{pid: process.PID(), uid: process.UID(), startTicks: process.Identity.StartTicks}] = struct{}{}
		}
	}
	survivors := make(map[identityKey]struct{})
	others := make(map[identityKey]struct{})
	for _, item := range status.Automation {
		if item.Phase != automation.PhaseAttention {
			continue
		}
		key := identityKey{pid: item.Identity.PID, uid: item.Identity.UID, startTicks: item.Identity.StartTicks}
		if _, exists := listed[key]; exists {
			if item.Reason == automation.SurvivorReason {
				survivors[key] = struct{}{}
			} else {
				others[key] = struct{}{}
			}
		}
	}
	return len(survivors), len(others)
}

// survivedSIGTERMCount counts currently listed exact identities whose
// automatic SIGTERM outcome is a survivor.
func survivedSIGTERMCount(status *daemon.Status) int {
	survived, _ := listedAttentionCounts(status)
	return survived
}

func survivedSIGTERMNotice(status *daemon.Status) string {
	count := survivedSIGTERMCount(status)
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("%d process(es) survived SIGTERM; check the journal: %s", count, survivedSIGTERMJournalHint)
}

func automaticCleanupAttentionNotice(status *daemon.Status) string {
	_, count := listedAttentionCounts(status)
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("%d process(es) require attention after an automatic-cleanup attempt; check the journal: %s", count, survivedSIGTERMJournalHint)
}

func daemonAutomationStatuses(status *daemon.Status) map[model.ProcessIdentity]string {
	if status == nil {
		return nil
	}
	labels := map[automation.Phase]string{
		automation.PhaseConfirming:      "Confirming",
		automation.PhaseAwaitingExit:    "Awaiting exit",
		automation.PhaseCleared:         "Cleared",
		automation.PhaseAttention:       "Attention",
		automation.PhaseIntentCommitted: "Confirming",
	}
	result := make(map[model.ProcessIdentity]string)
	for _, item := range status.Automation {
		label := labels[item.Phase]
		if item.Phase == automation.PhaseAttention && item.Reason == automation.SurvivorReason {
			label = "Survived"
		}
		switch model.AutomationReason(item.Reason) {
		case model.AutomationReasonPaused:
			label = "Paused"
		case model.AutomationReasonRateLimited:
			label = "Rate limited"
		}
		if item.Reason == automation.RetryBackoffReason {
			label = "Retry wait"
		}
		for _, finding := range status.Findings {
			for _, process := range finding.Processes {
				if process.PID() == item.Identity.PID && process.UID() == item.Identity.UID && process.Identity.StartTicks == item.Identity.StartTicks {
					if label != "" {
						result[process.Identity] = label
					}
				}
			}
		}
	}
	return result
}

func (a *App) runDaemonTUI(ctx context.Context, interval time.Duration, intervalSet bool) int {
	model := newDaemonMonitorModel(a, interval, intervalSet)
	if err := runDaemonTerminal(ctx, model, a.Stdin, a.Stdout); err != nil && ctx.Err() == nil {
		fmt.Fprintf(a.Stderr, "Monitor failed: %s\n", render.SanitizeTerminalText(err.Error()))
		return 2
	}
	if model.err != nil {
		fmt.Fprintln(a.Stderr, daemonFailureMessage(model.err))
		return 2
	}
	return 0
}

// daemonTerminalRenderer owns only terminal presentation. Unlike Bubble Tea's
// general-purpose renderer it has no frame ticker: a frame is parsed and
// written only when the application receives an input, resize, or daemon
// result event. Full-frame writes are cheap at that event rate and avoid an
// idle animation loop that this monitor does not need.
type daemonTerminalRenderer struct {
	output    io.Writer
	lastFrame string
	started   bool
}

func (r *daemonTerminalRenderer) start() error {
	if r.started {
		return nil
	}
	_, err := io.WriteString(r.output, ansi.SetModeAltScreenSaveCursor+ansi.SetModeBracketedPaste+ansi.HideCursor+ansi.EraseEntireScreen+ansi.CursorHomePosition)
	if err == nil {
		r.started = true
	}
	return err
}

func (r *daemonTerminalRenderer) render(frame string) error {
	if frame == r.lastFrame {
		return nil
	}
	// A dialog can be narrower than the preceding monitor frame. Clear the
	// unused suffix of every row so old frame contents cannot remain visible.
	frameOutput := strings.ReplaceAll(frame, "\r\n", "\n")
	frameOutput = strings.ReplaceAll(frameOutput, "\n", ansi.EraseLineRight+"\r\n") + ansi.EraseLineRight
	if _, err := io.WriteString(r.output, ansi.CursorHomePosition+ansi.ResetStyle+frameOutput+ansi.ResetStyle+ansi.EraseScreenBelow); err != nil {
		return err
	}
	r.lastFrame = frame
	return nil
}

func (r *daemonTerminalRenderer) close() error {
	if !r.started {
		return nil
	}
	r.started = false
	_, err := io.WriteString(r.output, ansi.ResetStyle+ansi.ResetModeBracketedPaste+ansi.ShowCursor+ansi.ResetModeAltScreenSaveCursor)
	return err
}

func runDaemonTerminal(ctx context.Context, model *daemonMonitorModel, input io.Reader, output io.Writer) (resultErr error) {
	outputFile, ok := output.(*os.File)
	if !ok || !term.IsTerminal(outputFile.Fd()) {
		return errors.New("interactive monitor output is not a terminal")
	}

	renderer := &daemonTerminalRenderer{output: output}
	if err := renderer.start(); err != nil {
		return fmt.Errorf("start terminal renderer: %w", err)
	}
	defer func() {
		if err := renderer.close(); resultErr == nil && err != nil {
			resultErr = fmt.Errorf("restore terminal renderer: %w", err)
		}
	}()

	width, height, err := term.GetSize(outputFile.Fd())
	if err != nil {
		return fmt.Errorf("read terminal size: %w", err)
	}
	model.Update(tea.WindowSizeMsg{Width: width, Height: height})
	if err := renderer.render(model.View().Content); err != nil {
		return fmt.Errorf("render monitor: %w", err)
	}

	events := make(chan tea.Msg, 16)
	startDaemonCommand(ctx, model.Init(), events)

	resize := make(chan os.Signal, 1)
	signal.Notify(resize, unix.SIGWINCH)
	defer signal.Stop(resize)

	inputEvents, inputErrors, stopInput, err := daemonTerminalInput(ctx, input)
	if err != nil {
		return err
	}
	defer func() {
		if err := stopInput(); resultErr == nil && err != nil {
			resultErr = err
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-inputErrors:
			if err != nil {
				return fmt.Errorf("read terminal input: %w", err)
			}
			inputErrors = nil
		case event, open := <-inputEvents:
			if !open {
				inputEvents = nil
				continue
			}
			message, ok := daemonTerminalMessage(event)
			if !ok {
				continue
			}
			quit, err := updateDaemonTerminal(ctx, model, message, events, renderer)
			if err != nil || quit {
				return err
			}
		case <-resize:
			width, height, err := term.GetSize(outputFile.Fd())
			if err != nil {
				return fmt.Errorf("read resized terminal: %w", err)
			}
			quit, err := updateDaemonTerminal(ctx, model, tea.WindowSizeMsg{Width: width, Height: height}, events, renderer)
			if err != nil || quit {
				return err
			}
		case message := <-events:
			quit, err := updateDaemonTerminal(ctx, model, message, events, renderer)
			if err != nil || quit {
				return err
			}
		}
	}
}

func daemonTerminalInput(ctx context.Context, input io.Reader) (<-chan ultraviolet.Event, <-chan error, func() error, error) {
	events := make(chan ultraviolet.Event, 16)
	inputErrors := make(chan error, 1)
	inputFile, terminalInput := input.(*os.File)
	if !terminalInput || !term.IsTerminal(inputFile.Fd()) {
		close(events)
		close(inputErrors)
		return events, inputErrors, func() error { return nil }, nil
	}

	state, err := term.MakeRaw(inputFile.Fd())
	if err != nil {
		return nil, nil, nil, fmt.Errorf("enable raw terminal input: %w", err)
	}
	cancelReader, err := ultraviolet.NewCancelReader(inputFile)
	if err != nil {
		_ = term.Restore(inputFile.Fd(), state)
		return nil, nil, nil, fmt.Errorf("create cancelable terminal input: %w", err)
	}
	reader := ultraviolet.NewTerminalReader(cancelReader, os.Getenv("TERM"))
	inputContext, cancel := context.WithCancel(ctx)
	go func() {
		inputErrors <- reader.StreamEvents(inputContext, events)
		close(events)
		close(inputErrors)
	}()
	stop := func() {
		cancel()
		cancelReader.Cancel()
	}
	restore := func() error {
		stop()
		if err := term.Restore(inputFile.Fd(), state); err != nil {
			return fmt.Errorf("restore terminal input: %w", err)
		}
		return nil
	}
	return events, inputErrors, restore, nil
}

func daemonTerminalMessage(event ultraviolet.Event) (tea.Msg, bool) {
	switch event := event.(type) {
	case ultraviolet.KeyPressEvent:
		return tea.KeyPressMsg(event), true
	case ultraviolet.PasteEvent:
		return tea.PasteMsg{Content: event.Content}, true
	default:
		return nil, false
	}
}

func updateDaemonTerminal(
	ctx context.Context,
	model *daemonMonitorModel,
	message tea.Msg,
	events chan<- tea.Msg,
	renderer *daemonTerminalRenderer,
) (bool, error) {
	if _, ok := message.(tea.QuitMsg); ok {
		return true, nil
	}
	_, command := model.Update(message)
	startDaemonCommand(ctx, command, events)
	if err := renderer.render(model.View().Content); err != nil {
		return false, fmt.Errorf("render monitor: %w", err)
	}
	return false, nil
}

func startDaemonCommand(ctx context.Context, command tea.Cmd, events chan<- tea.Msg) {
	if command == nil {
		return
	}
	go func() {
		message := command()
		if batch, ok := message.(tea.BatchMsg); ok {
			for _, next := range batch {
				startDaemonCommand(ctx, next, events)
			}
			return
		}
		if message == nil {
			return
		}
		select {
		case events <- message:
		case <-ctx.Done():
		}
	}()
}
