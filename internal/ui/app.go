package ui

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"nvihelper/internal/model"
	"nvihelper/internal/nvidia"
	"nvihelper/internal/proc"
)

const refreshInterval = 2 * time.Second

const (
	resetViewportState = "\x1b[?6l\x1b[?69l\x1b[r"
	homeCursor         = "\x1b[H"
	clearScreen        = "\x1b[2J"
	clearToEnd         = "\x1b[J"
	softReset          = "\x1b[!p"
)

const (
	ansiReset     = "\x1b[0m"
	ansiBold      = "\x1b[1m"
	ansiDim       = "\x1b[2m"
	ansiCyan      = "\x1b[38;5;45m"
	ansiBlue      = "\x1b[38;5;39m"
	ansiGreen     = "\x1b[38;5;78m"
	ansiYellow    = "\x1b[38;5;221m"
	ansiRed       = "\x1b[38;5;203m"
	ansiMagenta   = "\x1b[38;5;141m"
	ansiSlate     = "\x1b[38;5;244m"
	ansiWhite     = "\x1b[38;5;255m"
	ansiHeaderBG  = "\x1b[48;5;24m"
	ansiStatusBG  = "\x1b[48;5;237m"
	ansiAlertBG   = "\x1b[48;5;52m"
	ansiSelectBG  = "\x1b[48;5;31m"
	ansiSelectFG  = "\x1b[38;5;255m"
	ansiBorder    = "\x1b[38;5;33m"
	ansiHeaderRow = "\x1b[48;5;236m\x1b[38;5;255m"
)

var signalKill = func(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}

var sudoTerminateInteractive = func(pid int) error {
	cmd := exec.Command(
		"sudo",
		"-p",
		fmt.Sprintf("Password to terminate PID %d: ", pid),
		"kill",
		"-TERM",
		strconv.Itoa(pid),
	)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

var requestElevatedKill = func(a *app, process model.GPUProcess) error {
	return a.promptForElevatedKill(process)
}

type keyEvent int

const (
	keyUnknown keyEvent = iota
	keyUp
	keyDown
	keyDelete
	keyEnter
	keyEscape
	keyRefresh
	keyQuit
)

type app struct {
	state           model.Snapshot
	selected        int
	confirming      bool
	statusLine      string
	errLine         string
	width           int
	height          int
	stdinFd         int
	term            termState
	keyReaderPaused bool
}

type termState struct {
	original syscall.Termios
	active   bool
}

type winsize struct {
	rows uint16
	cols uint16
	x    uint16
	y    uint16
}

func Run() error {
	application := &app{stdinFd: int(os.Stdin.Fd())}
	if err := application.enterAltScreen(); err != nil {
		return err
	}
	defer application.restoreTerminal()

	if err := application.enableRawMode(); err != nil {
		return err
	}

	application.updateWindowSize()
	application.statusLine = "Loading GPU state..."
	application.refresh()
	application.render()

	keyCh := make(chan keyEvent, 16)
	errCh := make(chan error, 1)
	go readKeys(application.stdinFd, keyCh, errCh, &application.keyReaderPaused)

	resizeCh := make(chan os.Signal, 1)
	signal.Notify(resizeCh, syscall.SIGWINCH)
	defer signal.Stop(resizeCh)

	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			application.refresh()
			application.render()
		case <-resizeCh:
			application.updateWindowSize()
			application.render()
		case err := <-errCh:
			return err
		case key := <-keyCh:
			if application.handleKey(key) {
				return nil
			}
			application.render()
		}
	}
}

func (a *app) handleKey(key keyEvent) bool {
	if a.confirming {
		switch key {
		case keyEnter:
			a.killSelected()
			a.confirming = false
			return false
		case keyEscape, keyDelete:
			a.confirming = false
			a.statusLine = "Kill cancelled"
			return false
		case keyQuit:
			return true
		default:
			return false
		}
	}

	switch key {
	case keyUp:
		if a.selected > 0 {
			a.selected--
		}
	case keyDown:
		if a.selected < len(a.state.Processes)-1 {
			a.selected++
		}
	case keyDelete:
		if len(a.state.Processes) > 0 {
			a.confirming = true
		}
	case keyRefresh:
		a.refresh()
	case keyQuit:
		return true
	}

	return false
}

func (a *app) refresh() {
	snapshot, err := nvidia.LoadSnapshot()
	if err != nil {
		a.errLine = err.Error()
		a.statusLine = "Refresh failed"
		return
	}

	a.errLine = ""
	snapshot.Processes = proc.EnrichProcesses(snapshot.Processes)
	snapshot.RefreshedAt = time.Now()
	a.state = snapshot
	if len(a.state.Processes) == 0 {
		a.selected = 0
		a.statusLine = fmt.Sprintf("No active GPU processes • refreshed %s", snapshot.RefreshedAt.Format("15:04:05"))
		return
	}

	if a.selected >= len(a.state.Processes) {
		a.selected = len(a.state.Processes) - 1
	}

	a.statusLine = fmt.Sprintf("Refreshed %s • %d GPU process(es)", snapshot.RefreshedAt.Format("15:04:05"), len(snapshot.Processes))
}

func (a *app) killSelected() {
	if len(a.state.Processes) == 0 || a.selected >= len(a.state.Processes) {
		return
	}

	process := a.state.Processes[a.selected]
	message := a.terminateProcess(process)
	a.refresh()
	a.statusLine = message
}

func (a *app) terminateProcess(process model.GPUProcess) string {
	if err := signalKill(process.PID, syscall.SIGTERM); err == nil {
		return fmt.Sprintf("Sent SIGTERM to PID %d", process.PID)
	} else if !errors.Is(err, syscall.EPERM) {
		return fmt.Sprintf("SIGTERM failed for PID %d: %v", process.PID, err)
	}

	if err := requestElevatedKill(a, process); err == nil {
		return fmt.Sprintf("Sent SIGTERM to PID %d via sudo", process.PID)
	} else if errors.Is(err, exec.ErrNotFound) {
		return "sudo is not available on this system"
	}

	return elevatedKillHint(process)
}

func elevatedKillHint(process model.GPUProcess) string {
	owner := process.User
	if owner == "" || owner == "-" {
		owner = "another user"
	}

	return fmt.Sprintf("PID %d belongs to %s. Retry and enter your sudo password to terminate it.", process.PID, owner)
}

func (a *app) promptForElevatedKill(process model.GPUProcess) (err error) {
	if err = a.suspendForShellPrompt(); err != nil {
		return err
	}
	defer func() {
		resumeErr := a.resumeAfterShellPrompt()
		if err == nil && resumeErr != nil {
			err = resumeErr
		}
	}()

	owner := process.User
	if owner == "" || owner == "-" {
		owner = "another user"
	}

	_, _ = fmt.Fprintf(os.Stdout, "\nRequesting sudo to terminate PID %d owned by %s.\n", process.PID, owner)
	err = sudoTerminateInteractive(process.PID)
	_, _ = fmt.Fprintln(os.Stdout)
	return err
}

func (a *app) suspendForShellPrompt() error {
	a.keyReaderPaused = true
	a.disableRawMode()
	_, err := os.Stdout.WriteString("\x1b[?25h\x1b[?1049l\r\n")
	return err
}

func (a *app) resumeAfterShellPrompt() error {
	a.keyReaderPaused = false
	if err := a.enterAltScreen(); err != nil {
		return err
	}
	if err := a.enableRawMode(); err != nil {
		return err
	}
	a.updateWindowSize()
	return nil
}

func (a *app) render() {
	if a.width <= 0 {
		a.width = 120
	}

	var builder strings.Builder
	header := a.renderHeader()
	gpuPanel := a.renderGPUs()
	footer := a.renderFooter()
	processHeight := a.height - lineCount(header) - lineCount(gpuPanel) - lineCount(footer) - 2
	if processHeight < 8 {
		processHeight = 8
	}

	var processPanel string
	if a.confirming && len(a.state.Processes) > 0 && a.selected < len(a.state.Processes) {
		processPanel = a.renderConfirmModal(processHeight)
	} else {
		processPanel = a.renderProcesses(processHeight)
	}

	builder.WriteString(resetViewportState)
	builder.WriteString(homeCursor)
	builder.WriteString(header)
	builder.WriteString("\n")
	builder.WriteString(gpuPanel)
	builder.WriteString("\n")
	builder.WriteString(processPanel)
	builder.WriteString("\n")
	builder.WriteString(footer)
	builder.WriteString(ansiReset)
	builder.WriteString(clearToEnd)
	_, _ = os.Stdout.WriteString(builder.String())
}

func (a *app) renderHeader() string {
	left := fmt.Sprintf(" nvihelper  monitor  %d GPU(s) ", len(a.state.GPUs))
	right := "Delete TERM  Enter confirm  Esc cancel  r refresh  q quit "
	line := joinLeftRight(left, right, a.width)
	if a.width < 72 {
		line = truncatePlain(left, a.width)
	}
	return colorize(padVisibleRight(line, a.width), ansiHeaderBG, ansiWhite, ansiBold)
}

func (a *app) renderGPUs() string {
	if len(a.state.GPUs) == 0 {
		return renderPanel("GPU STATUS", []string{colorize("No GPU data available from nvidia-smi", ansiSlate)}, a.width)
	}

	lines := make([]string, 0, len(a.state.GPUs))
	innerWidth := max(20, a.width-4)
	barWidth := gpuBarWidth(innerWidth)
	nameWidth := gpuNameWidth(innerWidth)
	selectedGPU := a.selectedGPUIndex()
	for _, gpu := range a.state.GPUs {
		utilPercent := parseInt(gpu.Utilization)
		memoryPercent := percent(gpu.MemoryUsed, gpu.MemoryTotal)
		temp := parseInt(gpu.Temperature)
		name := trimRunes(gpu.Name, nameWidth)

		line := renderGPULine(gpu.Index, name, gpu.Temperature, temp, utilPercent, memoryPercent, gpu.MemoryUsed, gpu.MemoryTotal, barWidth, innerWidth)
		if gpu.Index == selectedGPU {
			line = colorize("▶"+padVisibleRight(truncateVisible(line, innerWidth-1), innerWidth-1), ansiSelectBG, ansiSelectFG, ansiBold)
		} else {
			line = " " + padVisibleRight(truncateVisible(line, innerWidth-1), innerWidth-1)
		}

		lines = append(lines, line)
	}

	return renderPanel("GPU STATUS", lines, a.width)
}

func (a *app) selectedGPUIndex() string {
	if len(a.state.Processes) == 0 {
		return ""
	}
	if a.selected < 0 || a.selected >= len(a.state.Processes) {
		return ""
	}
	return a.state.Processes[a.selected].GPUIndex
}

func (a *app) renderProcesses(maxHeight int) string {
	innerWidth := max(20, a.width-4)
	rowsVisible := maxHeight - 4
	if rowsVisible < 1 {
		rowsVisible = 1
	}

	start, end := visibleWindow(len(a.state.Processes), a.selected, rowsVisible)
	lines := make([]string, 0, rowsVisible+2)
	meta := fmt.Sprintf("active %d", len(a.state.Processes))
	if len(a.state.Processes) > rowsVisible {
		meta = fmt.Sprintf("showing %d-%d / %d", start+1, end, len(a.state.Processes))
	}
	title := fmt.Sprintf("PROCESSES  %s", meta)

	layout := processLayoutForWidth(innerWidth)
	header := processHeader(layout, innerWidth)
	lines = append(lines, colorize(padVisibleRight(header, innerWidth), ansiHeaderRow))

	if len(a.state.Processes) == 0 {
		lines = append(lines, colorize(" No active GPU processes", ansiSlate))
		return renderPanel(title, lines, a.width)
	}

	for index := start; index < end; index++ {
		process := a.state.Processes[index]
		line := processRow(process, layout, innerWidth)
		if index == a.selected {
			line = colorize("▶"+padVisibleRight(truncateVisible(line, innerWidth-1), innerWidth-1), ansiSelectBG, ansiSelectFG, ansiBold)
		} else {
			line = " "+padVisibleRight(line, innerWidth-1)
		}
		lines = append(lines, line)
	}

	return renderPanel(title, lines, a.width)
}

func (a *app) renderConfirmModal(processHeight int) string {
	process := a.state.Processes[a.selected]
	innerWidth := a.width - 4
	if innerWidth < 30 {
		innerWidth = 30
	}

	gpuLabel := "GPU " + process.GPUIndex
	if process.GPUIndex == "" {
		gpuLabel = "N/A"
	}
	memLabel := process.UsedGPUMemory
	if memLabel == "" || memLabel == "-" {
		memLabel = "N/A"
	}
	userLabel := process.User
	if userLabel == "" || userLabel == "-" {
		userLabel = "unknown"
	}

	title := " ⚠  CONFIRM KILL  "
	detailLines := []string{
		"",
		"  " + colorize("PID:", ansiBold, ansiYellow) + fmt.Sprintf("     %d", process.PID),
		"  " + colorize("Process:", ansiBold, ansiYellow) + fmt.Sprintf("  %s", process.ProcessName),
		"  " + colorize("User:", ansiBold, ansiYellow) + fmt.Sprintf("    %s", userLabel),
		"  " + colorize("GPU:", ansiBold, ansiYellow) + fmt.Sprintf("     %s", gpuLabel),
		"  " + colorize("Memory:", ansiBold, ansiYellow) + fmt.Sprintf("  %s MiB", memLabel),
		"",
	}

	cmd := strings.TrimSpace(process.Command)
	if cmd != "" && cmd != "-" {
		detailLines = append(detailLines, "  Command: "+truncatePlain(cmd, max(10, innerWidth-14)))
		detailLines = append(detailLines, "")
	}

	// Build the button bar
	enterBtn := colorize("  [ Enter ]  ", ansiAlertBG, ansiWhite, ansiBold) + " Confirm SIGTERM"
	escBtn := colorize("  [ Esc ]  ", ansiStatusBG, ansiWhite) + " Cancel"
	btnLine := "  " + enterBtn + "     " + escBtn
	if visibleWidth(btnLine) > innerWidth {
		enterBtn = colorize("  [Enter]  ", ansiAlertBG, ansiWhite, ansiBold)
		escBtn = colorize("  [Esc]  ", ansiStatusBG, ansiWhite)
		btnLine = "  " + enterBtn + " " + colorize("Confirm", ansiWhite, ansiBold) + "    " + escBtn + " " + colorize("Cancel", ansiSlate)
		if visibleWidth(btnLine) > innerWidth {
			btnLine = "  " + enterBtn + " " + colorize("Confirm", ansiWhite, ansiBold) + "  " + escBtn + " " + colorize("Cancel", ansiSlate)
		}
	}

	// Build modal box content
	modalLines := make([]string, 0, len(detailLines)+6)
	modalLines = append(modalLines, "")
	for _, line := range detailLines {
		modalLines = append(modalLines, padVisibleRight(line, innerWidth))
	}
	modalLines = append(modalLines, padVisibleRight(btnLine, innerWidth))
	modalLines = append(modalLines, "")

	// Calculate vertical centering
	modalHeight := len(modalLines) + 2
	emptyLines := processHeight - modalHeight
	if emptyLines < 0 {
		emptyLines = 0
	}
	topPad := emptyLines / 2

	lines := make([]string, 0, processHeight)
	for i := 0; i < topPad; i++ {
		lines = append(lines, strings.Repeat(" ", a.width-2))
	}
	lines = append(lines, renderPanel(title, modalLines, a.width))
	for i := 0; i < processHeight-topPad-modalHeight; i++ {
		lines = append(lines, strings.Repeat(" ", a.width-2))
	}

	return strings.Join(lines, "\n")
}

func (a *app) renderFooter() string {
	parts := []string{colorize(padVisibleRight(a.fitLine(a.statusLine, a.width), a.width), ansiStatusBG, ansiWhite)}
	if a.errLine != "" {
		errLine := " Error: " + a.errLine + " "
		parts = append(parts, colorize(padVisibleRight(a.fitLine(errLine, a.width), a.width), ansiAlertBG, ansiWhite))
	}

	return strings.Join(parts, "\n")
}

func (a *app) fitLine(input string, width int) string {
	if width <= 0 {
		return input
	}

	runes := []rune(input)
	if len(runes) <= width {
		return input
	}

	if width <= 1 {
		return string(runes[:width])
	}

	return string(runes[:width-1]) + "…"
}

func colorize(input string, codes ...string) string {
	if len(codes) == 0 {
		return input
	}
	return strings.Join(codes, "") + input + ansiReset
}

func renderPanel(title string, content []string, width int) string {
	if width < 12 {
		width = 12
	}
	innerWidth := width - 4
	horizontalWidth := width - 2
	titleText := " " + title + " "
	if visibleWidth(titleText) > horizontalWidth {
		titleText = " " + trimRunes(title, max(1, horizontalWidth-2)) + " "
	}

	top := "┌" + titleText + strings.Repeat("─", max(0, horizontalWidth-visibleWidth(titleText))) + "┐"
	bottom := "└" + strings.Repeat("─", horizontalWidth) + "┘"
	lines := make([]string, 0, len(content)+2)
	lines = append(lines, colorize(top, ansiBorder, ansiBold))
	for _, line := range content {
		trimmed := truncateVisible(line, innerWidth)
		lines = append(lines, colorize("│ ", ansiBorder)+padVisibleRight(trimmed, innerWidth)+colorize(" │", ansiBorder))
	}
	lines = append(lines, colorize(bottom, ansiBorder, ansiBold))
	return strings.Join(lines, "\n")
}

func renderBar(value int, width int) string {
	width = clamp(width, 4, 24)
	filled := (value*width + 50) / 100
	if filled < 0 {
		filled = 0
	}
	if filled > width {
		filled = width
	}
	filledBar := strings.Repeat("█", filled)
	emptyBar := strings.Repeat("░", width-filled)
	return colorize(filledBar, intensityColor(value), ansiBold) + colorize(emptyBar, ansiSlate)
}

func intensityColor(value int) string {
	switch {
	case value >= 80:
		return ansiRed
	case value >= 40:
		return ansiYellow
	default:
		return ansiGreen
	}
}

func tempColor(value int) string {
	switch {
	case value >= 75:
		return ansiRed
	case value >= 55:
		return ansiYellow
	default:
		return ansiCyan
	}
}

func percent(used, total string) int {
	totalInt := parseInt(total)
	if totalInt <= 0 {
		return 0
	}
	usedInt := parseInt(used)
	return clamp((usedInt*100)/totalInt, 0, 100)
}

func parseInt(input string) int {
	value := 0
	for _, char := range strings.TrimSpace(input) {
		if char < '0' || char > '9' {
			break
		}
		value = value*10 + int(char-'0')
	}
	return value
}

func joinLeftRight(left, right string, width int) string {
	if width <= 0 {
		return ""
	}
	leftWidth := visibleWidth(left)
	rightWidth := visibleWidth(right)
	if leftWidth+rightWidth >= width {
		return truncatePlain(left+right, width)
	}
	return left + strings.Repeat(" ", width-leftWidth-rightWidth) + right
}

func visibleWindow(total, selected, rows int) (int, int) {
	if total <= 0 {
		return 0, 0
	}
	if rows >= total {
		return 0, total
	}
	start := selected - rows/2
	if start < 0 {
		start = 0
	}
	end := start + rows
	if end > total {
		end = total
		start = end - rows
	}
	return start, end
}

func trimRunes(input string, width int) string {
	return truncatePlain(input, width)
}

func truncateVisible(input string, width int) string {
	if width <= 0 {
		return ""
	}

	if visibleWidth(input) <= width {
		return input
	}

	target := width
	if width > 1 {
		target = width - 1
	}

	var builder strings.Builder
	visible := 0
	for index := 0; index < len(input); {
		if input[index] == 0x1b && index+1 < len(input) && input[index+1] == '[' {
			start := index
			index += 2
			for index < len(input) {
				char := input[index]
				index++
				if char >= '@' && char <= '~' {
					break
				}
			}
			builder.WriteString(input[start:index])
			continue
		}

		runeValue, size := utf8.DecodeRuneInString(input[index:])
		if runeValue == utf8.RuneError && size == 1 {
			break
		}
		if visible >= target {
			break
		}
		builder.WriteRune(runeValue)
		visible++
		index += size
	}

	if width > 1 {
		builder.WriteRune('…')
	}
	return builder.String()
}

func truncatePlain(input string, width int) string {
	if width <= 0 {
		return ""
	}
	runes := []rune(input)
	if len(runes) <= width {
		return input
	}
	if width == 1 {
		return string(runes[:1])
	}
	return string(runes[:width-1]) + "…"
}

func padVisibleRight(input string, width int) string {
	visible := visibleWidth(input)
	if visible >= width {
		return input
	}
	return input + strings.Repeat(" ", width-visible)
}

func visibleWidth(input string) int {
	return len([]rune(stripANSI(input)))
}

func stripANSI(input string) string {
	var builder strings.Builder
	for index := 0; index < len(input); index++ {
		if input[index] == 0x1b && index+1 < len(input) && input[index+1] == '[' {
			index += 2
			for index < len(input) {
				char := input[index]
				if char >= '@' && char <= '~' {
					break
				}
				index++
			}
			continue
		}
		builder.WriteByte(input[index])
	}
	return builder.String()
}

type processLayout struct {
	gpuWidth     int
	pidWidth     int
	userWidth    int
	memoryWidth  int
	nameWidth    int
	commandWidth int
	showUser     bool
	showName     bool
	showCommand  bool
}

func gpuBarWidth(innerWidth int) int {
	switch {
	case innerWidth >= 100:
		return 12
	case innerWidth >= 80:
		return 8
	case innerWidth >= 64:
		return 6
	default:
		return 0
	}
}

func gpuNameWidth(innerWidth int) int {
	switch {
	case innerWidth >= 100:
		return 24
	case innerWidth >= 80:
		return 16
	case innerWidth >= 64:
		return 10
	default:
		return 8
	}
}

func renderGPULine(index, name, temperature string, temp, utilPercent, memoryPercent int, memoryUsed, memoryTotal string, barWidth, innerWidth int) string {
	basePrefix := fmt.Sprintf("%s %-*s %s", colorize("GPU "+index, ansiBold, ansiBlue), gpuNameWidth(innerWidth), name, colorize(fmt.Sprintf("%sC", temperature), tempColor(temp), ansiBold))

	if barWidth == 0 || innerWidth < 64 {
		return fmt.Sprintf(
			"%s  U:%s%%  M:%s/%s MiB",
			basePrefix,
			colorize(fmt.Sprintf("%d", utilPercent), intensityColor(utilPercent), ansiBold),
			colorize(memoryUsed, intensityColor(memoryPercent), ansiBold),
			memoryTotal,
		)
	}

	return fmt.Sprintf(
		"%s  gpu %s %3d%%  mem %s %3d%%  %s/%s MiB",
		basePrefix,
		renderBar(utilPercent, barWidth),
		utilPercent,
		renderBar(memoryPercent, barWidth),
		memoryPercent,
		colorize(memoryUsed, intensityColor(memoryPercent), ansiBold),
		memoryTotal,
	)
}

func processLayoutForWidth(innerWidth int) processLayout {
	layout := processLayout{
		gpuWidth:    3,
		pidWidth:    7,
		userWidth:   10,
		memoryWidth: 8,
		nameWidth:   12,
		showUser:    true,
		showName:    true,
		showCommand: true,
	}

	switch {
	case innerWidth >= 96:
		layout.commandWidth = max(12, innerWidth-46)
	case innerWidth >= 80:
		layout.userWidth = 8
		layout.nameWidth = 10
		layout.commandWidth = max(10, innerWidth-40)
	case innerWidth >= 64:
		layout.userWidth = 8
		layout.nameWidth = 0
		layout.showName = false
		layout.commandWidth = max(10, innerWidth-28)
	case innerWidth >= 48:
		layout.userWidth = 0
		layout.nameWidth = 0
		layout.showUser = false
		layout.showName = false
		layout.commandWidth = max(8, innerWidth-19)
	default:
		layout.userWidth = 0
		layout.nameWidth = 0
		layout.memoryWidth = 0
		layout.showUser = false
		layout.showName = false
		layout.commandWidth = max(6, innerWidth-11)
	}

	return layout
}

func processHeader(layout processLayout, innerWidth int) string {
	columns := []string{fmt.Sprintf(" %-*s", layout.gpuWidth, "GPU"), fmt.Sprintf(" %-*s", layout.pidWidth, "PID")}
	if layout.showUser {
		columns = append(columns, fmt.Sprintf(" %-*s", layout.userWidth, "USER"))
	}
	if layout.memoryWidth > 0 {
		columns = append(columns, fmt.Sprintf(" %-*s", layout.memoryWidth, "GPU-MEM"))
	}
	if layout.showName {
		columns = append(columns, fmt.Sprintf(" %-*s", layout.nameWidth, "PROC"))
	}
	if layout.showCommand {
		columns = append(columns, " COMMAND")
	}
	return truncatePlain(strings.Join(columns, ""), innerWidth)
}

func processRow(process model.GPUProcess, layout processLayout, innerWidth int) string {
	columns := []string{
		fmt.Sprintf(" %-*s", layout.gpuWidth, trimRunes(process.GPUIndex, layout.gpuWidth)),
		fmt.Sprintf(" %-*d", layout.pidWidth, process.PID),
	}
	if layout.showUser {
		columns = append(columns, fmt.Sprintf(" %-*s", layout.userWidth, trimRunes(process.User, layout.userWidth)))
	}
	if layout.memoryWidth > 0 {
		columns = append(columns, fmt.Sprintf(" %-*s", layout.memoryWidth, trimRunes(process.UsedGPUMemory, layout.memoryWidth)))
	}
	if layout.showName {
		columns = append(columns, fmt.Sprintf(" %-*s", layout.nameWidth, trimRunes(process.ProcessName, layout.nameWidth)))
	}
	if layout.showCommand {
		columns = append(columns, " "+trimRunes(process.Command, layout.commandWidth))
	}
	return truncatePlain(strings.Join(columns, ""), innerWidth)
}

func lineCount(input string) int {
	if input == "" {
		return 0
	}
	return strings.Count(input, "\n") + 1
}

func clamp(value, lower, upper int) int {
	if value < lower {
		return lower
	}
	if value > upper {
		return upper
	}
	return value
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (a *app) enterAltScreen() error {
	// Only enter alt screen and hide cursor, do NOT clear screen or move cursor.
	_, err := os.Stdout.WriteString("\x1b[?1049h\x1b[?25l")
	return err
}

func (a *app) restoreTerminal() {
	a.disableRawMode()
	// Only exit alt screen and restore cursor, do NOT clear screen or move cursor.
	_, _ = os.Stdout.WriteString("\x1b[?25h\x1b[?1049l")
}

func (a *app) enableRawMode() error {
	termios, err := getTermios(a.stdinFd)
	if err != nil {
		return err
	}

	raw := *termios
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0

	if err := setTermios(a.stdinFd, &raw); err != nil {
		return err
	}

	a.term = termState{original: *termios, active: true}
	return nil
}

func (a *app) disableRawMode() {
	if !a.term.active {
		return
	}
	_ = setTermios(a.stdinFd, &a.term.original)
	a.term.active = false
}

func (a *app) updateWindowSize() {
	ws, err := getWindowSize(a.stdinFd)
	if err != nil {
		a.width = 120
		a.height = 40
		return
	}
	a.width = int(ws.cols)
	a.height = int(ws.rows)
}

func readKeys(stdinFd int, keyCh chan<- keyEvent, errCh chan<- error, paused *bool) {
	buffer := make([]byte, 32)
	for {
		if *paused {
			time.Sleep(50 * time.Millisecond)
			continue
		}

		// Use select with 100ms timeout to allow checking the paused flag regularly
		readFds := &syscall.FdSet{}
		readFds.Bits[stdinFd/64] |= 1 << (uint(stdinFd) % 64)
		timeout := &syscall.Timeval{Sec: 0, Usec: 100000} // 100ms

		n, err := syscall.Select(stdinFd+1, readFds, nil, nil, timeout)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			errCh <- err
			return
		}
		if n == 0 {
			continue // timeout, check paused flag again
		}

		n, err = syscall.Read(stdinFd, buffer)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			errCh <- err
			return
		}
		if n == 0 {
			continue
		}

		for _, key := range parseKeys(buffer[:n]) {
			keyCh <- key
		}
	}
}

func parseKeys(buffer []byte) []keyEvent {
	keys := make([]keyEvent, 0, len(buffer))
	for index := 0; index < len(buffer); index++ {
		switch buffer[index] {
		case 'q', 'Q':
			keys = append(keys, keyQuit)
		case 'r', 'R':
			keys = append(keys, keyRefresh)
		case '\r', '\n':
			keys = append(keys, keyEnter)
		case 3:
			keys = append(keys, keyQuit)
		case 127:
			keys = append(keys, keyDelete)
		case 27:
			if index+2 < len(buffer) && buffer[index+1] == '[' {
				switch buffer[index+2] {
				case 'A':
					keys = append(keys, keyUp)
					index += 2
					continue
				case 'B':
					keys = append(keys, keyDown)
					index += 2
					continue
				case '3':
					if index+3 < len(buffer) && buffer[index+3] == '~' {
						keys = append(keys, keyDelete)
						index += 3
						continue
					}
				}
			}
			keys = append(keys, keyEscape)
		default:
			keys = append(keys, keyUnknown)
		}
	}
	return keys
}

func getTermios(fd int) (*syscall.Termios, error) {
	termios := &syscall.Termios{}
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(termios)), 0, 0, 0)
	if errno != 0 {
		return nil, errno
	}
	return termios, nil
}

func setTermios(fd int, termios *syscall.Termios) error {
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(termios)), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func getWindowSize(fd int) (*winsize, error) {
	ws := &winsize{}
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(ws)), 0, 0, 0)
	if errno != 0 {
		return nil, errno
	}
	return ws, nil
}
