package render

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/lc-tyabuta/ccd-curfew/internal/model"
)

func FormatKiB(value int64, available bool) string {
	if !available {
		return "n/a"
	}
	if value >= 1024*1024 {
		return fmt.Sprintf("%.2f GiB", float64(value)/1024/1024)
	}
	if value >= 1024 {
		return fmt.Sprintf("%.1f MiB", float64(value)/1024)
	}
	return fmt.Sprintf("%d KiB", value)
}

func formatProcessMemoryKiB(value int64, available bool) string {
	if !available {
		return "n/a"
	}
	mebibytes := float64(value) / 1024
	if value > 0 && mebibytes < 0.1 {
		mebibytes = 0.1
	}
	return fmt.Sprintf("%.1f MiB", mebibytes)
}

func FormatDuration(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	seconds := int64(duration / time.Second)
	days := seconds / 86400
	seconds %= 86400
	hours := seconds / 3600
	seconds %= 3600
	minutes := seconds / 60
	seconds %= 60
	if days > 0 {
		return fmt.Sprintf("%dd %02dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %02dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm %02ds", minutes, seconds)
	}
	return fmt.Sprintf("%ds", seconds)
}

const maximumDisplayedProcessAgeDays int64 = 999

func formatProcessAge(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	totalMinutes := int64(duration / time.Minute)
	days := totalMinutes / (24 * 60)
	hours := totalMinutes % (24 * 60) / 60
	minutes := totalMinutes % 60
	if days > 0 {
		days = min(days, maximumDisplayedProcessAgeDays)
		return fmt.Sprintf("%dd %2dh %02dm", days, hours, minutes)
	}
	if hours > 0 {
		return fmt.Sprintf("%2dh %02dm", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm", minutes)
	}
	return ""
}

func FormatCountdown(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	seconds := int64(duration / time.Second)
	if duration%time.Second != 0 {
		seconds++
	}
	hours := seconds / 3600
	minutes := seconds % 3600 / 60
	seconds %= 60
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}

func FormatTimestamp(value time.Time) string {
	return value.Format("2006-01-02 15:04:05")
}

func FormatHours(hours int) string {
	hourUnit := "hours"
	if hours == 1 {
		hourUnit = "hour"
	}
	plain := fmt.Sprintf("%d %s", hours, hourUnit)
	if hours < 24 {
		return plain
	}
	return fmt.Sprintf("%s (%s)", plain, formatDayHourBreakdown(hours))
}

func formatDayHourBreakdown(hours int) string {
	days, remainingHours := hours/24, hours%24
	dayUnit := "days"
	if days == 1 {
		dayUnit = "day"
	}
	breakdown := fmt.Sprintf("%d %s", days, dayUnit)
	if remainingHours > 0 {
		remainingUnit := "hours"
		if remainingHours == 1 {
			remainingUnit = "hour"
		}
		breakdown += fmt.Sprintf(" %d %s", remainingHours, remainingUnit)
	}
	return breakdown
}

func FormatHoursPreview(hours int) string {
	if hours < 24 {
		return FormatHours(hours)
	}
	return formatDayHourBreakdown(hours)
}

type TextOptions struct {
	Version           string
	GroupByProject    bool
	ShowKeyHelp       bool
	ProcessTableWidth int
	CleanupStatuses   map[model.ProcessIdentity]string
	Notice            string
	Resident          bool
	EmptyMessage      string
	Reclaim           *model.ReclaimSummary
	AutoSIGTERM       *AutoSIGTERMState
}

// AutoSIGTERMState is the automatic SIGTERM setting shown in the title line.
// Paused reports a resident-service pause and is false when unknown.
type AutoSIGTERMState struct {
	Enabled bool
	Paused  bool
}

const autoSIGTERMLabel = "Auto SIGTERM: "

func (state AutoSIGTERMState) text() string {
	value := autoSIGTERMLabel + "OFF"
	if state.Enabled {
		value = autoSIGTERMLabel + "ON"
	}
	if state.Paused {
		value += " (Paused)"
	}
	return value
}

func Text(snapshot model.ProcessSnapshot, findings []model.Finding) string {
	return TextWithOptions(snapshot, findings, TextOptions{})
}

func TextWithOptions(snapshot model.ProcessSnapshot, findings []model.Finding, options TextOptions) string {
	findings, options = sanitizeMonitorText(findings, options)
	var output strings.Builder
	output.WriteString(monitorHeader(snapshot.CapturedAt, options.Version, options.AutoSIGTERM, options.ProcessTableWidth))
	output.WriteByte('\n')
	if options.Notice != "" {
		fmt.Fprintf(&output, "Notice: %s\n", options.Notice)
	}
	output.WriteString("\n")
	var information strings.Builder
	if len(findings) == 0 {
		emptyMessage := options.EmptyMessage
		if emptyMessage == "" {
			emptyMessage = "No AI-related processes matched the active rules."
		}
		information.WriteString(emptyMessage)
	} else {
		renderFindingInformation(&information, findings[0], options.Resident)
	}
	output.WriteString(renderInformationPanes(strings.TrimRight(information.String(), "\n"), options))
	for findingIndex, finding := range findings {
		if findingIndex > 0 {
			output.WriteString("\n")
			var laterInformation strings.Builder
			renderFindingInformation(&laterInformation, finding, options.Resident)
			output.WriteString(strings.TrimRight(laterInformation.String(), "\n"))
		}
		output.WriteString("\n\n")
		renderFindingProcesses(&output, snapshot.CapturedAt, finding, options)
	}
	if options.ShowKeyHelp {
		fmt.Fprintf(&output, "\n\n%s", keyHelp(options))
	}
	return strings.TrimRight(output.String(), "\n")
}

func renderFindingInformation(output *strings.Builder, finding model.Finding, resident bool) {
	pss, hasPSS := finding.TotalPSSKiB()
	swap, hasSwap := finding.TotalSwapKiB()
	renderTotals(output, "  ", len(finding.Processes), finding.TotalRSSKiB(), pss, hasPSS,
		finding.TotalPrivateDirtyKiB(), swap, hasSwap, resident)
	for _, reason := range finding.Reasons {
		fmt.Fprintf(output, "  - %s\n", reason)
	}
}

func renderFindingProcesses(output *strings.Builder, now time.Time, finding model.Finding, options TextOptions) {
	assessments := finding.AssessmentByIdentity()
	if options.GroupByProject {
		renderProjectGroups(output, now, finding.Processes, assessments, options.CleanupStatuses, options.ProcessTableWidth, options.Resident)
		return
	}
	renderProcessHeader(output, "  ", options.ProcessTableWidth, options.Resident)
	for _, process := range finding.Processes {
		renderProcess(output, "  ", now, process, assessments, options.CleanupStatuses, options.ProcessTableWidth, options.Resident)
	}
}

func renderInformationPanes(left string, options TextOptions) string {
	if options.Reclaim == nil {
		return left
	}
	right := renderReclaimPane(*options.Reclaim)
	if options.ProcessTableWidth < 100 {
		return left + "\n\n  " + strings.ReplaceAll(right, "\n", "\n  ")
	}
	const rightWidth = reclaimPaneWidth
	leftWidth := options.ProcessTableWidth - rightWidth - 3
	leftLines := strings.Split(ansi.Wrap(left, leftWidth, ""), "\n")
	rightLines := strings.Split(right, "\n")
	height := max(len(leftLines), len(rightLines))
	lines := make([]string, height)
	for index := range height {
		var leftLine, rightLine string
		if index < len(leftLines) {
			leftLine = leftLines[index]
		}
		if index < len(rightLines) {
			rightLine = ansi.Truncate(rightLines[index], rightWidth, "")
		}
		lines[index] = lipgloss.NewStyle().Inline(true).Width(leftWidth).Render(leftLine) + " │ " +
			lipgloss.NewStyle().Inline(true).Width(rightWidth).Render(rightLine)
	}
	return strings.Join(lines, "\n")
}

const (
	reclaimPaneWidth    = 33
	reclaimContentWidth = reclaimPaneWidth
	reclaimProcessWidth = 5
	reclaimSwapWidth    = 11
)

// renderReclaimPane keeps the same five-row table whether or not the
// statistics are available, so an unavailable summary shows n/a in every
// value cell instead of collapsing the pane.
func renderReclaimPane(summary model.ReclaimSummary) string {
	const title = "Stats"
	since := "Since n/a"
	if summary.Available {
		since = "Since " + FormatTimestamp(summary.TrackingSince)
	}
	lines := []string{
		fmt.Sprintf("%s%*s", title, reclaimContentWidth-len(title), since),
		fmt.Sprintf("%4s %*s %10s %*s", "", reclaimProcessWidth, "Procs", "PSS", reclaimSwapWidth, "Swap"),
	}
	for _, row := range []struct {
		label  string
		window model.ReclaimWindow
	}{
		{label: "1d", window: summary.Last24h},
		{label: "7d", window: summary.Last7d},
		{label: "30d", window: summary.Last30d},
	} {
		processes := "n/a"
		pss := FormatKiB(row.window.PSSKiB, summary.Available)
		swap := FormatKiB(row.window.SwapKiB, summary.Available)
		if summary.Available {
			processes = strconv.Itoa(row.window.Cleared)
			if row.window.Cleared > 0 && !row.window.PSSComplete {
				pss = "≥" + pss
			}
			if row.window.Cleared > 0 && !row.window.SwapComplete {
				swap = "≥" + swap
			}
		}
		lines = append(lines, fmt.Sprintf("%4s %*s %10s %*s", row.label, reclaimProcessWidth, processes, pss, reclaimSwapWidth, swap))
	}
	return strings.Join(lines, "\n")
}

func sanitizeMonitorText(findings []model.Finding, options TextOptions) ([]model.Finding, TextOptions) {
	options.Version = SanitizeTerminalText(options.Version)
	options.Notice = SanitizeTerminalText(options.Notice)
	options.EmptyMessage = SanitizeTerminalText(options.EmptyMessage)
	if options.CleanupStatuses != nil {
		statuses := make(map[model.ProcessIdentity]string, len(options.CleanupStatuses))
		for identity, status := range options.CleanupStatuses {
			statuses[identity] = SanitizeTerminalText(status)
		}
		options.CleanupStatuses = statuses
	}
	result := append([]model.Finding(nil), findings...)
	for findingIndex := range result {
		finding := &result[findingIndex]
		finding.Title = SanitizeTerminalText(finding.Title)
		finding.StatusLabel = SanitizeTerminalText(finding.StatusLabel)
		finding.Reasons = append([]string(nil), finding.Reasons...)
		for reasonIndex := range finding.Reasons {
			finding.Reasons[reasonIndex] = SanitizeTerminalText(finding.Reasons[reasonIndex])
		}
		finding.Processes = append([]model.ProcessInfo(nil), finding.Processes...)
		for processIndex := range finding.Processes {
			finding.Processes[processIndex].WorkingDir = SanitizeTerminalText(finding.Processes[processIndex].WorkingDir)
		}
		finding.Assessments = append([]model.ProcessAssessment(nil), finding.Assessments...)
		for assessmentIndex := range finding.Assessments {
			assessment := &finding.Assessments[assessmentIndex]
			assessment.StatusLabel = SanitizeTerminalText(assessment.StatusLabel)
		}
	}
	return result, options
}

func monitorHeader(capturedAt time.Time, version string, autoSIGTERM *AutoSIGTERMState, width int) string {
	title := "CCD Curfew"
	if version = strings.TrimSpace(version); version != "" {
		title += " " + version
	}
	right := FormatTimestamp(capturedAt)
	if autoSIGTERM != nil {
		right = autoSIGTERM.text() + "  " + right
	}
	minimumGap := 2
	if padding := width - lipgloss.Width(title) - lipgloss.Width(right); padding >= minimumGap {
		return title + strings.Repeat(" ", padding) + right
	}
	return title + strings.Repeat(" ", minimumGap) + right
}

func keyHelp(options TextOptions) string {
	mode := "all"
	if options.GroupByProject {
		mode = "by project"
	}
	help := fmt.Sprintf("view=%s  [p] toggle view  [s] settings", mode)
	help += "  [↑/↓] scroll  [PgUp/PgDn] page"
	return help + "  [q] quit"
}

func renderTotals(output *strings.Builder, indent string, count int, rss, pss int64, hasPSS bool, privateDirty, swap int64, hasSwap, resident bool) {
	if resident {
		fmt.Fprintf(output, "%sprocesses=%d  RSS=%s  Swap=%s\n",
			indent, count, FormatKiB(rss, true), FormatKiB(swap, hasSwap))
		return
	}
	fmt.Fprintf(output, "%sprocesses=%d  RSS=%s  PSS=%s  PrivateDirty=%s  Swap=%s\n",
		indent, count, FormatKiB(rss, true), FormatKiB(pss, hasPSS),
		FormatKiB(privateDirty, true), FormatKiB(swap, hasSwap))
}

type processTableLayout struct {
	statusWidth  int
	pidWidth     int
	ageWidth     int
	pssWidth     int
	swapWidth    int
	sessionWidth int
	idleWidth    int
	gaps         [7]int
	cwdWidth     int
}

const processColumnGap = 2
const processStatusWidth = 13

func newProcessTableLayout(totalWidth, indentWidth int) processTableLayout {
	layout := processTableLayout{
		statusWidth: processStatusWidth, pidWidth: 8, ageWidth: 12, pssWidth: 10, swapWidth: 10, sessionWidth: 7, idleWidth: 12,
		gaps: [7]int{processColumnGap, processColumnGap, processColumnGap, processColumnGap, processColumnGap, processColumnGap, processColumnGap},
	}
	if totalWidth > 0 && totalWidth < 100 {
		layout.pidWidth = 7
		layout.ageWidth = 12
		layout.pssWidth = 9
		layout.swapWidth = 9
	}
	fixedWidth := indentWidth + layout.statusWidth + layout.pidWidth + layout.ageWidth + layout.pssWidth + layout.swapWidth + layout.sessionWidth + layout.idleWidth
	for _, gap := range layout.gaps {
		fixedWidth += gap
	}
	if totalWidth <= 0 {
		layout.cwdWidth = 0
	} else {
		layout.cwdWidth = max(totalWidth-fixedWidth, 1)
	}
	return layout
}

func renderProcessHeader(output *strings.Builder, indent string, totalWidth int, resident bool) {
	memoryLabel := "PSS"
	if resident {
		memoryLabel = "RSS"
	}
	if totalWidth <= 0 {
		fmt.Fprintf(output, "%s%-*s  %-8s  %-12s  %-10s  %-10s  %-7s  %-12s  %s\n", indent, processStatusWidth, "STATUS", "PID", "AGE", memoryLabel, "SWAP", "SESSION", "IDLE", "CWD")
		return
	}
	layout := newProcessTableLayout(totalWidth, lipgloss.Width(indent))
	renderProcessCells(output, indent, layout, lipgloss.Left, "STATUS", "PID", "AGE", memoryLabel, "SWAP", "SESSION", "IDLE", "CWD")
}

func renderProcess(
	output *strings.Builder,
	indent string,
	now time.Time,
	process model.ProcessInfo,
	assessments map[model.ProcessIdentity]model.ProcessAssessment,
	cleanupStatuses map[model.ProcessIdentity]string,
	totalWidth int,
	resident bool,
) {
	status := "Unknown"
	if assessment, exists := assessments[process.Identity]; exists {
		status = assessment.StatusLabel
	}
	if cleanupStatus, exists := cleanupStatuses[process.Identity]; exists {
		status = cleanupStatus
	}
	memoryKiB, hasMemory := process.PSSKiB, process.HasPSS
	if resident {
		memoryKiB, hasMemory = process.RSSKiB, true
	}
	if totalWidth <= 0 {
		fmt.Fprintf(output, "%s%-*s  %-8d  %12s  %10s  %10s  %-7s  %12s  %s\n",
			indent, processStatusWidth, status, process.PID(), formatProcessAge(process.Age(now)),
			formatProcessMemoryKiB(memoryKiB, hasMemory), formatProcessMemoryKiB(process.SwapKiB, process.HasSwap),
			formatSessionStatus(process.Session.Status), formatSessionIdle(now, process.Session),
			cmp.Or(process.WorkingDir, "unknown"))
		return
	}
	layout := newProcessTableLayout(totalWidth, lipgloss.Width(indent))
	renderProcessCells(output, indent, layout, lipgloss.Right,
		status, strconv.Itoa(process.PID()), formatProcessAge(process.Age(now)),
		formatProcessMemoryKiB(memoryKiB, hasMemory), formatProcessMemoryKiB(process.SwapKiB, process.HasSwap),
		formatSessionStatus(process.Session.Status), formatSessionIdle(now, process.Session),
		cmp.Or(process.WorkingDir, "unknown"))
}

func renderProcessCells(output *strings.Builder, indent string, layout processTableLayout, numericAlignment lipgloss.Position, status, pid, age, pss, swap, session, idle, cwd string) {
	cells := []string{
		fitCell(status, layout.statusWidth, lipgloss.Left),
		fitCell(pid, layout.pidWidth, lipgloss.Left),
		fitCell(age, layout.ageWidth, numericAlignment),
		fitCell(pss, layout.pssWidth, numericAlignment),
		fitCell(swap, layout.swapWidth, numericAlignment),
		fitCell(session, layout.sessionWidth, lipgloss.Left),
		fitCell(idle, layout.idleWidth, numericAlignment),
		fitCellFromEnd(cwd, layout.cwdWidth),
	}
	output.WriteString(indent)
	for index, cell := range cells {
		output.WriteString(cell)
		if index < len(layout.gaps) {
			output.WriteString(strings.Repeat(" ", layout.gaps[index]))
		}
	}
	output.WriteByte('\n')
}

func formatSessionStatus(status model.SessionStatus) string {
	switch status {
	case model.SessionStatusIdle, model.SessionStatusBusy, model.SessionStatusWaiting:
		return string(status)
	default:
		return "unknown"
	}
}

func formatSessionIdle(now time.Time, session model.SessionActivity) string {
	if session.Status != model.SessionStatusIdle || session.StatusSince.IsZero() {
		return ""
	}
	return formatProcessAge(now.Sub(session.StatusSince))
}

func fitCell(value string, width int, alignment lipgloss.Position) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) > width {
		if width == 1 {
			return "…"
		}
		value = lipgloss.NewStyle().Inline(true).MaxWidth(width-1).Render(value) + "…"
	}
	return lipgloss.NewStyle().Inline(true).Width(width).Align(alignment).Render(value)
}

func fitCellFromEnd(value string, width int) string {
	if width <= 0 {
		return ""
	}
	valueWidth := lipgloss.Width(value)
	if valueWidth > width {
		if width == 1 {
			return "…"
		}
		suffixWidth := width - lipgloss.Width("…")
		dropWidth := valueWidth - suffixWidth
		suffix := ansi.TruncateLeft(value, dropWidth, "")
		for lipgloss.Width(suffix) > suffixWidth {
			dropWidth += lipgloss.Width(suffix) - suffixWidth
			suffix = ansi.TruncateLeft(value, dropWidth, "")
		}
		value = "…" + suffix
	}
	return lipgloss.NewStyle().Inline(true).Width(width).Align(lipgloss.Left).Render(value)
}

type projectGroup struct {
	directory string
	processes []model.ProcessInfo
}

func renderProjectGroups(
	output *strings.Builder,
	now time.Time,
	processes []model.ProcessInfo,
	assessments map[model.ProcessIdentity]model.ProcessAssessment,
	cleanupStatuses map[model.ProcessIdentity]string,
	totalWidth int,
	resident bool,
) {
	byDirectory := map[string][]model.ProcessInfo{}
	for _, process := range processes {
		directory := cmp.Or(process.WorkingDir, "unknown")
		byDirectory[directory] = append(byDirectory[directory], process)
	}
	groups := make([]projectGroup, 0, len(byDirectory))
	for directory, groupedProcesses := range byDirectory {
		groups = append(groups, projectGroup{directory: directory, processes: groupedProcesses})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].directory < groups[j].directory })
	for index, group := range groups {
		name := group.directory
		if group.directory != "unknown" {
			name = filepath.Base(group.directory)
		}
		fmt.Fprintf(output, "  Project: %s (%s)\n", name, group.directory)
		var rss, pss, privateDirty, swap int64
		hasPSS := len(group.processes) > 0
		hasSwap := len(group.processes) > 0
		for _, process := range group.processes {
			rss += process.RSSKiB
			privateDirty += process.PrivateDirtyKiB
			if process.HasSwap {
				swap += process.SwapKiB
			} else {
				hasSwap = false
			}
			if process.HasPSS {
				pss += process.PSSKiB
			} else {
				hasPSS = false
			}
		}
		renderTotals(output, "    ", len(group.processes), rss, pss, hasPSS, privateDirty, swap, hasSwap, resident)
		renderProcessHeader(output, "    ", totalWidth, resident)
		for _, process := range group.processes {
			renderProcess(output, "    ", now, process, assessments, cleanupStatuses, totalWidth, resident)
		}
		if index < len(groups)-1 {
			output.WriteString("\n")
		}
	}
}

type jsonTotals struct {
	RSSKiB          int64  `json:"rss"`
	PSSKiB          *int64 `json:"pss"`
	PrivateDirtyKiB int64  `json:"private_dirty"`
	SwapKiB         *int64 `json:"swap"`
}

type jsonFinding struct {
	FindingID   string                    `json:"finding_id"`
	RuleID      string                    `json:"rule_id"`
	Title       string                    `json:"title"`
	Status      string                    `json:"status"`
	Severity    model.Severity            `json:"severity"`
	Reasons     []string                  `json:"reasons"`
	TotalsKiB   jsonTotals                `json:"totals_kib"`
	Processes   []model.ProcessInfo       `json:"processes"`
	Assessments []model.ProcessAssessment `json:"assessments"`
}

func JSON(snapshot model.ProcessSnapshot, findings []model.Finding) ([]byte, error) {
	items := make([]jsonFinding, 0, len(findings))
	for _, finding := range findings {
		pss, hasPSS := finding.TotalPSSKiB()
		var pssPointer *int64
		if hasPSS {
			pssPointer = new(pss)
		}
		swap, hasSwap := finding.TotalSwapKiB()
		var swapPointer *int64
		if hasSwap {
			swapPointer = new(swap)
		}
		items = append(items, jsonFinding{
			FindingID: finding.ID, RuleID: finding.RuleID, Title: finding.Title,
			Status: finding.StatusLabel, Severity: finding.Severity, Reasons: finding.Reasons,
			TotalsKiB: jsonTotals{RSSKiB: finding.TotalRSSKiB(), PSSKiB: pssPointer, PrivateDirtyKiB: finding.TotalPrivateDirtyKiB(), SwapKiB: swapPointer},
			Processes: finding.Processes, Assessments: finding.Assessments,
		})
	}
	payload := struct {
		CapturedAt time.Time     `json:"captured_at"`
		Findings   []jsonFinding `json:"findings"`
	}{snapshot.CapturedAt, items}
	return json.MarshalIndent(payload, "", "  ")
}

const ClearTerminal = "\033[H\033[2J"
