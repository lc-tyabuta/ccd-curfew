package render

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/lc-tyabuta/ccd-curfew/internal/config"
	"github.com/lc-tyabuta/ccd-curfew/internal/model"
)

const (
	defaultTUIWidth    = 100
	defaultTUIHeight   = 24
	maximumDialogWidth = 120
	terminalMargin     = 1
)

var (
	accentColor    = lipgloss.Color("#7D56F4")
	frameColor     = lipgloss.Color("#5F87D7")
	mutedColor     = lipgloss.Color("#7F849C")
	belowColor     = lipgloss.Color("#5FD787")
	overColor      = lipgloss.Color("#FFAF00")
	autoOnColor    = lipgloss.Color("#87D700")
	autoOffColor   = lipgloss.Color("#FFAF00")
	waitingColor   = lipgloss.Color("#5FD7FF")
	confirmedColor = lipgloss.Color("#FF5F5F")
)

// StyledMonitor renders the TTY-only monitor presentation. Status text remains
// present because color is a supplemental cue and may be unavailable.
func StyledMonitor(snapshot model.ProcessSnapshot, findings []model.Finding, options TextOptions, terminalWidth int) string {
	frameWidth := normalizedMonitorWidth(terminalWidth)
	body := StyledMonitorBody(snapshot, findings, options, monitorContentWidth(frameWidth))
	frame := renderMonitorFrame(frameStyle(frameWidth), body, frameWidth)
	if !options.ShowKeyHelp {
		return frame
	}
	footer := styledMonitorFooter(options, frameWidth)
	return lipgloss.JoinVertical(lipgloss.Left, frame, footer)
}

// StyledMonitorBody renders the complete monitor body. The table uses the
// available content width so wider terminals reveal more of CWD.
func StyledMonitorBody(snapshot model.ProcessSnapshot, findings []model.Finding, options TextOptions, contentWidth int) string {
	plainOptions := options
	plainOptions.ShowKeyHelp = false
	plainOptions.ProcessTableWidth = max(contentWidth, 1)
	body := addMonitorSectionDividers(TextWithOptions(snapshot, findings, plainOptions), contentWidth)
	return styleMonitorLines(body)
}

// StyledMonitorSections separates the fixed monitor information from the
// process content that belongs in the viewport. The process-column header
// remains fixed in both views; project headings and totals stay with the
// scrollable rows because each heading applies only to its own group.
func StyledMonitorSections(snapshot model.ProcessSnapshot, findings []model.Finding, options TextOptions, contentWidth int) (string, string) {
	plainOptions := options
	plainOptions.ShowKeyHelp = false
	plainOptions.ProcessTableWidth = max(contentWidth, 1)
	body := addMonitorSectionDividers(TextWithOptions(snapshot, findings, plainOptions), contentWidth)
	lines := strings.Split(body, "\n")
	boundary := monitorListStart(lines)
	if boundary < 0 {
		return styleMonitorLines(body), ""
	}
	styledLines := strings.Split(styleMonitorLines(body), "\n")
	headerLines := append([]string(nil), styledLines[:boundary]...)
	processLines := make([]string, 0, len(styledLines)-boundary)
	processHeader := ""
	for index := boundary; index < len(lines); index++ {
		if isMonitorProcessHeader(lines[index]) {
			if processHeader == "" {
				processHeader = styledLines[index]
			}
			continue
		}
		processLines = append(processLines, styledLines[index])
	}
	if processHeader != "" {
		headerLines = append(headerLines, processHeader)
	}
	return strings.Join(headerLines, "\n"), strings.Join(processLines, "\n")
}

func addMonitorSectionDividers(value string, contentWidth int) string {
	if value == "" {
		return value
	}
	lines := strings.Split(value, "\n")

	divider := strings.Repeat("─", max(contentWidth, 1))
	listStart := monitorListStart(lines)
	result := make([]string, 0, len(lines)+2)
	result = append(result, lines[0], divider)
	for index := 1; index < len(lines); index++ {
		if index == 1 && lines[index] == "" {
			continue
		}
		if index == listStart {
			for len(result) > 0 && result[len(result)-1] == "" {
				result = result[:len(result)-1]
			}
			result = append(result, divider)
		}
		result = append(result, lines[index])
	}
	return strings.Join(result, "\n")
}

func monitorListStart(lines []string) int {
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Project:") ||
			isMonitorProcessHeader(line) {
			return index
		}
	}
	return -1
}

func isMonitorProcessHeader(line string) bool {
	trimmed := strings.TrimSpace(line)
	return strings.HasPrefix(trimmed, "STATUS") && strings.Contains(trimmed, "PID")
}

type StyledMonitorLayout struct {
	ContentWidth  int
	ContentHeight int
	frameWidth    int
	frameHeight   int
	footer        string
}

// NewStyledMonitorLayout reserves the bottom of the terminal for key help and
// assigns every remaining row to the framed monitor body.
func NewStyledMonitorLayout(options TextOptions, terminalWidth, terminalHeight int) StyledMonitorLayout {
	frameWidth := normalizedMonitorWidth(terminalWidth)
	footer := styledMonitorFooter(options, frameWidth)
	footerHeight := lipgloss.Height(footer)
	if terminalHeight <= 0 {
		terminalHeight = defaultTUIHeight
	}
	frameHeight := max(terminalHeight-footerHeight, 1)
	return StyledMonitorLayout{
		ContentWidth:  monitorContentWidth(frameWidth),
		ContentHeight: max(frameHeight-frameStyle(frameWidth).GetVerticalFrameSize(), 1),
		frameWidth:    frameWidth,
		frameHeight:   frameHeight,
		footer:        footer,
	}
}

// ScrollableHeight reserves the fixed monitor header. Very short terminals can
// leave no visible process row until they are resized.
func (l StyledMonitorLayout) ScrollableHeight(header string) int {
	return max(l.ContentHeight-wrappedTextHeight(header, l.ContentWidth), 0)
}

func wrappedTextHeight(value string, width int) int {
	if value == "" {
		return 0
	}
	height := 0
	for line := range strings.SplitSeq(value, "\n") {
		height += max((lipgloss.Width(line)+max(width, 1)-1)/max(width, 1), 1)
	}
	return height
}

func (l StyledMonitorLayout) Render(viewport string) string {
	frame := renderMonitorFrame(frameStyle(l.frameWidth).Height(l.frameHeight), viewport, l.frameWidth)
	if l.footer == "" {
		return frame
	}
	return lipgloss.JoinVertical(lipgloss.Left, frame, l.footer)
}

// RenderSections places the fixed header above the already height-constrained
// process viewport inside the shared monitor frame.
func (l StyledMonitorLayout) RenderSections(header, viewport string) string {
	// If an extremely narrow and short terminal leaves no room for even one
	// process row, discard fixed lines from the bottom before allowing the frame
	// to grow beyond the terminal. The title and its timestamp remain first.
	headerLines := strings.Split(header, "\n")
	for len(headerLines) > 1 && wrappedTextHeight(header, l.ContentWidth) > l.ContentHeight {
		headerLines = headerLines[:len(headerLines)-1]
		header = strings.Join(headerLines, "\n")
	}
	body := viewport
	if header != "" {
		body = header
		if viewport != "" {
			body = lipgloss.JoinVertical(lipgloss.Left, header, viewport)
		}
	}
	return l.Render(body)
}

func renderMonitorFrame(style lipgloss.Style, body string, frameWidth int) string {
	rendered := style.Render(body)
	insetDivider := strings.Repeat("─", monitorContentWidth(frameWidth))
	connectedDivider := styledConnectedDivider(frameWidth)
	lines := strings.Split(rendered, "\n")
	for index, line := range lines {
		if strings.Contains(line, insetDivider) && !strings.ContainsAny(line, "╭╮╰╯") {
			lines[index] = connectedDivider
		}
	}
	return strings.Join(lines, "\n")
}

func styledConnectedDivider(frameWidth int) string {
	border := lipgloss.RoundedBorder()
	if frameWidth < 2 {
		return lipgloss.NewStyle().Foreground(frameColor).Render(border.Top)
	}
	line := border.MiddleLeft + strings.Repeat(border.Top, frameWidth-2) + border.MiddleRight
	return lipgloss.NewStyle().Foreground(frameColor).Render(line)
}

type SettingsForm struct {
	ConfigPath              string
	SavedIdleMinutes        int
	EffectiveIdleMinutes    int
	IdleThresholdOverridden bool
	IdleDraft               string
	EnabledDraft            bool
	RequireSwapDraft        bool
	ConfirmationDraft       string
	BatchDraft              string
	HourlyDraft             string
	Focus                   int
	Editing                 bool
	EditValue               string
	EditCursor              int
	EditSelected            bool
	ConfirmExit             bool
	ConfirmExitFocus        int
	Notice                  string
}

// StyledSettings renders the settings screen. With a positive terminal height
// the frame fills the terminal and every part keeps its row whether or not a
// notice is shown: the notice uses the rows left free between the action and
// the key help, and it is cut short rather than moving anything. When the
// content does not fit, blank separators go first, then the description of
// the selected key, and finally only the rows around the focus are shown.
func StyledSettings(form SettingsForm, terminalWidth, terminalHeight int) string {
	notice := SanitizeTerminalText(form.Notice)
	frameWidth := normalizedDialogWidth(terminalWidth)
	contentWidth := max(frameWidth-frameStyle(frameWidth).GetHorizontalFrameSize(), 1)
	boolLabel := func(value bool) string {
		if value {
			return "true"
		}
		return "false"
	}
	focusStyle := lipgloss.NewStyle().Reverse(true)
	cursorStyle := lipgloss.NewStyle().Underline(true)
	focusedValue := func(index int, value string) string {
		if form.ConfirmExit || form.Focus != index {
			return value
		}
		return focusStyle.Render(value)
	}
	numericField := func(index int, draft string) string {
		if !form.Editing || form.Focus != index {
			return focusedValue(index, draft) + "\u00a0"
		}
		if form.EditSelected {
			return cursorStyle.Render(form.EditValue) + "\u00a0"
		}
		return renderNumericCursor(form.EditValue, form.EditCursor, cursorStyle)
	}
	const settingsLabelWidth = len("idle_threshold_minutes")
	settingsRow := func(label, value string) string {
		return fmt.Sprintf("  %*s: %s", settingsLabelWidth, label, value)
	}
	wrapped := func(text string) []string {
		return strings.Split(ansi.Wrap(text, contentWidth, ""), "\n")
	}
	// The breakdown follows the text being typed so it updates on every key.
	idleText := form.IdleDraft
	if form.Editing && form.Focus == 0 {
		idleText = form.EditValue
	}
	title := lipgloss.NewStyle().Bold(true).Foreground(accentColor).Render("CCD Curfew  Settings")
	head := wrapped("Configuration file: " + SanitizeTerminalText(form.ConfigPath))
	// Each setting is a block of lines; focusBlock maps the focus to a block.
	detection := [][]string{
		{"rules.claude_desktop_ssh"},
		append(wrapped(settingsRow("idle_threshold_minutes", fmt.Sprintf("%s(range: %d–%d)", numericField(0, form.IdleDraft), config.MinIdleThresholdMinutes, config.MaxIdleThresholdMinutes))),
			wrapped(alignedSettingsNote(idleThresholdPreview(idleText), settingsLabelWidth+4, contentWidth))...),
	}
	cleanup := [][]string{
		{"rules.claude_desktop_ssh.auto_cleanup"},
		wrapped(settingsRow("enabled", focusedValue(1, boolLabel(form.EnabledDraft)))),
		wrapped(settingsRow("require_swap", focusedValue(2, boolLabel(form.RequireSwapDraft)))),
		wrapped(settingsRow("confirmation_seconds", fmt.Sprintf("%s(range: %d–%d)", numericField(3, form.ConfirmationDraft), config.MinConfirmationSeconds, config.MaxConfirmationSeconds))),
		wrapped(settingsRow("max_batch_size", fmt.Sprintf("%s(0 = no limit; range: %d–%d)", numericField(4, form.BatchDraft), config.MinBatchSizeLimit, config.MaxBatchSizeLimit))),
		wrapped(settingsRow("max_signals_per_hour", fmt.Sprintf("%s(0 = no limit; range: %d–%d)", numericField(5, form.HourlyDraft), config.MinSignalsPerHourLimit, config.MaxSignalsPerHourLimit))),
	}
	// The description area is as tall as the longest description at this
	// width, so moving the focus never moves the lines below it.
	descriptionHeight := 0
	for focus := range settingsFocusCount {
		if description := settingDescription(focus); description != "" {
			descriptionHeight = max(descriptionHeight, len(wrapped(description)))
		}
	}
	description := make([]string, descriptionHeight)
	if text := settingDescription(form.Focus); text != "" && !form.ConfirmExit {
		copy(description, wrapped(text))
	}
	var override []string
	if form.IdleThresholdOverridden {
		override = append(override, wrapped(fmt.Sprintf("Saved idle_threshold_minutes: %d (%s)", form.SavedIdleMinutes, config.FormatIdleThreshold(form.SavedIdleMinutes)))...)
		override = append(override, wrapped(fmt.Sprintf("Effective idle_threshold_minutes: %d (%s, runtime override)", form.EffectiveIdleMinutes, config.FormatIdleThreshold(form.EffectiveIdleMinutes)))...)
		override = append(override, wrapped("The saved value takes effect after a daemon start without the runtime override.")...)
	}
	action := []string{"  " + focusedValue(6, "Apply and save")}
	footerText := "[Tab/↑/↓] move  [Space] edit/toggle  [Enter on Apply] save  [Esc] close"
	if form.Editing {
		footerText = "[0–9] input  [←/→/Home/End] move  [Backspace/Delete/Ctrl+U] edit  [Enter] accept  [Esc] cancel edit"
	}
	footer := wrapped(footerText)
	var noticeLines []string
	if notice != "" {
		noticeLines = wrapped("Notice: " + notice)
	}

	// layout builds the lines above the notice for one compaction level and
	// reports the line of the focused setting.
	layout := func(spacing, withDescription bool) ([]string, int) {
		lines := []string{title}
		lines = append(lines, head...)
		focusLine := 0
		addBlank := func() {
			if spacing {
				lines = append(lines, "")
			}
		}
		addBlocks := func(blocks [][]string, firstFocus int) {
			for index, block := range blocks {
				if index > 0 && form.Focus == firstFocus+index-1 {
					focusLine = len(lines)
				}
				lines = append(lines, block...)
			}
		}
		addBlank()
		addBlocks(detection, 0)
		addBlank()
		addBlocks(cleanup, 1)
		if withDescription && descriptionHeight > 0 {
			addBlank()
			lines = append(lines, description...)
		}
		if len(override) > 0 {
			addBlank()
			lines = append(lines, override...)
		}
		addBlank()
		if form.Focus == settingsFocusApply {
			focusLine = len(lines)
		}
		lines = append(lines, action...)
		return lines, focusLine
	}

	contentHeight := 0
	if terminalHeight > 0 {
		contentHeight = max(terminalHeight-frameStyle(frameWidth).GetVerticalFrameSize(), 1)
	}
	var lines []string
	if contentHeight == 0 {
		// Without a known height the screen takes its natural height, and the
		// notice occupies its own lines above the key help.
		lines, _ = layout(true, true)
		lines = append(lines, "")
		if len(noticeLines) > 0 {
			lines = append(lines, noticeLines...)
			lines = append(lines, "")
		}
		lines = append(lines, footer...)
	} else {
		// Keep at least two rows for a notice and one blank row before the key
		// help, so a notice never needs a row that another part uses.
		reserved := settingsNoticeRows + 1 + len(footer)
		var focusLine int
		fitted := false
		for _, level := range []struct{ spacing, description bool }{{true, true}, {false, true}, {false, false}} {
			lines, focusLine = layout(level.spacing, level.description)
			if len(lines)+reserved <= contentHeight {
				fitted = true
				break
			}
		}
		if !fitted {
			// Show the title and the rows around the focus.
			window := max(contentHeight-reserved-1, 1)
			body := lines[1:]
			focusLine = max(focusLine-1, 0)
			first := min(max(focusLine-window/2, 0), max(len(body)-window, 0))
			lines = append([]string{title}, body[first:min(first+window, len(body))]...)
		}
		free := max(contentHeight-len(lines)-1-len(footer), 0)
		if len(noticeLines) > 0 && len(noticeLines) < free {
			// Separate the notice from the action when a row is to spare.
			noticeLines = append([]string{""}, noticeLines...)
		}
		if len(noticeLines) > free {
			noticeLines = noticeLines[:free]
			if free > 0 {
				last := ansi.Truncate(noticeLines[free-1], max(contentWidth-1, 0), "")
				noticeLines[free-1] = last + "…"
			}
		}
		lines = append(lines, noticeLines...)
		for len(lines) < contentHeight-1-len(footer) {
			lines = append(lines, "")
		}
		lines = append(lines, "")
		lines = append(lines, footer...)
		if len(lines) > contentHeight {
			lines = lines[:contentHeight]
		}
	}
	settings := frameStyle(frameWidth).Render(strings.Join(lines, "\n"))
	if !form.ConfirmExit {
		return settings
	}
	return overlaySettingsExitDialog(settings, form.ConfirmExitFocus, frameWidth)
}

func overlaySettingsExitDialog(settings string, focus, settingsWidth int) string {
	focusStyle := lipgloss.NewStyle().Reverse(true)
	choice := func(index int, value string) string {
		if focus != index {
			return value
		}
		return focusStyle.Render(value)
	}
	dialogWidth := min(max(settingsWidth-8, 1), 54)
	dialogStyle := lipgloss.NewStyle().
		Width(dialogWidth).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(accentColor).
		Padding(0, 1)
	contentWidth := max(dialogWidth-dialogStyle.GetHorizontalFrameSize(), 1)
	dialog := dialogStyle.Render(strings.Join([]string{
		lipgloss.NewStyle().Bold(true).Foreground(accentColor).Render("Unsaved changes"),
		ansi.Wrap("Save changes before leaving settings?", contentWidth, ""),
		"",
		"  " + choice(0, "Save and exit"),
		"  " + choice(1, "Discard and exit"),
		"",
		ansi.Wrap("[Tab/↑/↓] choose  [Enter] confirm  [Esc] keep editing", contentWidth, ""),
	}, "\n"))
	x := max((lipgloss.Width(settings)-lipgloss.Width(dialog))/2, 0)
	y := max((lipgloss.Height(settings)-lipgloss.Height(dialog))/2, 0)
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(settings),
		lipgloss.NewLayer(dialog).X(x).Y(y).Z(1),
	).Render()
}

func renderNumericCursor(value string, position int, style lipgloss.Style) string {
	runes := []rune(value)
	position = min(max(position, 0), len(runes))
	if position == len(runes) {
		return string(runes) + style.Render("\u00a0")
	}
	return string(runes[:position]) + style.Render(string(runes[position])) + string(runes[position+1:]) + "\u00a0"
}

// WriteStyled writes generated styles through Lip Gloss's capability-aware
// writer. It downgrades colors for limited terminals and strips ANSI from a
// non-TTY writer.
func WriteStyled(output io.Writer, value string) {
	_, _ = lipgloss.Fprintln(output, value)
}

func normalizedMonitorWidth(width int) int {
	if width <= 0 {
		return defaultTUIWidth
	}
	// Keep the terminal's final column empty. Writing a framed line into that
	// column enters the terminal's pending-wrap state; after the process list
	// gets shorter, some terminals and multiplexers then wrap redraws onto the
	// wrong row and leave fragments of the old frame behind.
	return max(width-terminalMargin, 1)
}

func normalizedDialogWidth(width int) int {
	return min(normalizedMonitorWidth(width), maximumDialogWidth)
}

func monitorContentWidth(frameWidth int) int {
	return max(frameWidth-frameStyle(frameWidth).GetHorizontalFrameSize(), 1)
}

func styledMonitorFooter(options TextOptions, width int) string {
	if !options.ShowKeyHelp {
		return ""
	}
	return lipgloss.NewStyle().
		Foreground(mutedColor).
		Width(width).
		Render(keyHelp(options))
}

func frameStyle(width int) lipgloss.Style {
	return lipgloss.NewStyle().
		Width(width).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(frameColor).
		Padding(0, 1)
}

func styleMonitorLines(value string) string {
	lines := strings.Split(value, "\n")
	for index, line := range lines {
		switch {
		case index == 0:
			lines[index] = styleMonitorTitle(line)
		case isMonitorDivider(line):
			lines[index] = lipgloss.NewStyle().Foreground(frameColor).Render(line)
		case hasMonitorStatus(line, model.StatusBelowThreshold):
			lines[index] = lipgloss.NewStyle().Foreground(belowColor).Render(line)
		case hasMonitorStatus(line, model.StatusCandidate),
			hasMonitorStatus(line, model.StatusTTYAttached),
			hasMonitorStatus(line, model.StatusUnverifiable),
			hasMonitorStatus(line, model.StatusNotSwapped),
			hasMonitorStatus(line, model.StatusSessionError):
			lines[index] = lipgloss.NewStyle().Foreground(overColor).Render(line)
		case strings.HasPrefix(line, "Notice:"):
			lines[index] = lipgloss.NewStyle().Foreground(mutedColor).Render(line)
		case hasMonitorStatus(line, "Confirming"),
			hasMonitorStatus(line, "Paused"),
			hasMonitorStatus(line, "Rate limited"),
			hasMonitorStatus(line, "Retry wait"),
			hasMonitorStatus(line, "Awaiting exit"):
			lines[index] = lipgloss.NewStyle().Foreground(waitingColor).Render(line)
		case hasMonitorStatus(line, "Cleared"),
			hasMonitorStatus(line, "Survived"),
			hasMonitorStatus(line, "Attention"):
			lines[index] = lipgloss.NewStyle().Bold(true).Foreground(confirmedColor).Render(line)
		case strings.Contains(line, "STATUS") && strings.Contains(line, "PID"):
			lines[index] = lipgloss.NewStyle().Bold(true).Foreground(mutedColor).Render(line)
		}
	}
	return strings.Join(lines, "\n")
}

// styleMonitorTitle colors the automatic SIGTERM value in the title line:
// ON, OFF, and a trailing (Paused) each get their own color.
func styleMonitorTitle(line string) string {
	title := lipgloss.NewStyle().Bold(true).Foreground(accentColor)
	index := strings.LastIndex(line, autoSIGTERMLabel)
	if index < 0 {
		return title.Render(line)
	}
	valueStart := index + len(autoSIGTERMLabel)
	value, color := "", autoOffColor
	switch rest := line[valueStart:]; {
	case strings.HasPrefix(rest, "ON"):
		value, color = "ON", autoOnColor
	case strings.HasPrefix(rest, "OFF"):
		value = "OFF"
	default:
		return title.Render(line)
	}
	styled := title.Render(line[:valueStart]) + lipgloss.NewStyle().Bold(true).Foreground(color).Render(value)
	rest := line[valueStart+len(value):]
	if paused, found := strings.CutPrefix(rest, " (Paused)"); found {
		styled += title.Render(" ") + lipgloss.NewStyle().Bold(true).Foreground(waitingColor).Render("(Paused)")
		rest = paused
	}
	return styled + title.Render(rest)
}

func hasMonitorStatus(line, status string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " "), status+" ")
}

func isMonitorDivider(line string) bool {
	return line != "" && strings.Trim(line, "─") == ""
}

// idleThresholdPreview presents the idle threshold text in minutes as days,
// hours, and minutes, or says why it cannot.
// settingDescription explains the configuration key at a settings focus.
// The rows name the keys exactly as the configuration file spells them, and
// this text says what the focused key decides.
const (
	settingsFocusApply = 6
	settingsFocusCount = 7
	// settingsNoticeRows is the least number of rows kept free for a notice.
	settingsNoticeRows = 2
)

func settingDescription(focus int) string {
	switch focus {
	case 0:
		return "idle_threshold_minutes: how long a Claude session must be idle, in minutes, before its processes can receive automatic SIGTERM."
	case 1:
		return "enabled: whether CCD Curfew sends automatic SIGTERM to eligible processes."
	case 2:
		return "require_swap: when true, only processes that have memory swapped out are eligible."
	case 3:
		return "confirmation_seconds: how long a process must stay eligible, in seconds, before it receives automatic SIGTERM."
	case 4:
		return "max_batch_size: the most processes that receive automatic SIGTERM at one time. 0 means no limit."
	case 5:
		return "max_signals_per_hour: the most automatic SIGTERM signals sent in one hour. 0 means no limit."
	}
	return ""
}

func idleThresholdPreview(text string) string {
	if text == "" {
		return "= enter minutes"
	}
	minutes, err := strconv.Atoi(text)
	if err != nil || minutes < config.MinIdleThresholdMinutes || minutes > config.MaxIdleThresholdMinutes {
		return "= outside the range"
	}
	return "= " + config.FormatIdleThreshold(minutes)
}

// alignedSettingsNote indents a note under the setting values when it fits
// the content width, and otherwise under the section, so that a narrow
// terminal does not wrap it into the left margin.
func alignedSettingsNote(note string, valueColumn, contentWidth int) string {
	indent := valueColumn
	if indent+ansi.StringWidth(note) > contentWidth {
		indent = 2
	}
	return strings.Repeat(" ", indent) + note
}
