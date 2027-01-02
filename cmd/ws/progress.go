package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"github.com/d1ys3nk0/ws/internal/ws"
	"golang.org/x/term"
)

type repositoryKey struct {
	workspace string
	name      string
}

type repositoryRow struct {
	key         repositoryKey
	state       string
	resultState string // Retain worktree results during the separate lifecycle inspection.
	values      []string
	printed     string
}

type tableColumn struct {
	label string
	width int
}

type terminalProgress struct {
	mu        sync.Mutex
	out       io.Writer
	size      func() (int, int, error)
	style     humanStyle
	command   string
	workspace string
	dry       bool
	verbose   bool

	phase  string
	group  string
	rows   []*repositoryRow
	byKey  map[repositoryKey]*repositoryRow
	todo   map[*repositoryRow]bool
	active *repositoryRow

	screen       []string // Lines above the cursor which can still be updated.
	width        int
	height       int
	stream       bool
	streamHeader bool
	shown        bool
	log          bytes.Buffer
	details      bytes.Buffer
	summary      string
	err          error
}

func newTerminalProgress(command string, o options, style humanStyle) *terminalProgress {
	if o.review || o.reviewStatus || o.refreshReviews {
		return nil
	}
	switch command {
	case "add", "bootstrap", "check", "cleanup", "clone", "create", "diff", "drop", "fetch",
		"list", "merge", "prune", "publish", "pull", "push", "recover", "refresh", "restore", "status":
	default:
		return nil
	}
	fd := int(os.Stdout.Fd())
	if o.json || os.Getenv("TERM") == "dumb" || !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return nil
	}
	stdout, outErr := os.Stdout.Stat()
	stderr, errErr := os.Stderr.Stat()
	if outErr != nil || errErr != nil || !os.SameFile(stdout, stderr) {
		return nil
	}
	size := func() (int, int, error) { return term.GetSize(fd) }
	if width, height, err := size(); err != nil || width < 2 || height < 2 {
		return nil
	}
	return &terminalProgress{
		out: os.Stdout, size: size,
		command: command, style: style, dry: o.dry, verbose: o.verbose,
	}
}

func (p *terminalProgress) setWorkspace(workspace string) {
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.workspace = workspace
	}
}

func (p *terminalProgress) columns() []tableColumn {
	columns := []tableColumn{{"Repository", 16}, {"State", 15}}
	switch {
	case p.dry:
		// Ordered effects and blockers appear below the repository table.
	case p.command == "status":
		columns = append(columns, tableColumn{"Branch", 16}, tableColumn{"Comparison target", 24}, tableColumn{"Ahead", 5}, tableColumn{"Behind", 6})
	case p.command == "list":
		columns = append(columns, tableColumn{"Workspace", 28}, tableColumn{"Branch", 16})
	case p.command == "push" || p.command == "pull" || p.command == "fetch" || p.command == "publish":
		columns = append(columns, tableColumn{"Branch", 24}, tableColumn{"Revision", 28})
	case p.command == "clone" || p.command == "bootstrap":
		columns = append(columns, tableColumn{"Branch", 16}, tableColumn{"Path", 45})
	case p.command == "diff":
		columns = append(columns, tableColumn{"Base", 12}, tableColumn{"Source", 12}, tableColumn{"Files", 7}, tableColumn{"Untracked", 9})
	case p.command == "check":
		columns = append(columns, tableColumn{"Origin", 55})
	case p.command == "create" || p.command == "add" || p.command == "restore":
		columns = append(columns, tableColumn{"Baseline", 12}, tableColumn{"Path", 46})
	case p.command == "refresh":
		columns = append(columns, tableColumn{"Baseline", 12}, tableColumn{"Source", 12})
	case p.command == "merge":
		columns = append(columns, tableColumn{"Source", 12}, tableColumn{"Target", 12})
	}
	return columns
}

func (p *terminalProgress) update(update ws.ProgressUpdate) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if update.Phase != "" {
		p.begin(update)
		return
	}
	row := p.byKey[repositoryKey{workspace: p.group, name: update.Repository}]
	if row == nil {
		return
	}
	row.state = update.State
	if update.State == "running" {
		p.active = row
		p.draw()
		return
	}
	delete(p.todo, row)
	p.applyUpdate(row, update.Result)
	if row.resultState != "" && update.Result == nil {
		row.state = row.resultState
	}
	p.active = row
	p.draw()
	if p.stream {
		p.commitRow(row)
	}
	p.active = nil
}

func (p *terminalProgress) begin(update ws.ProgressUpdate) {
	previous := p.phase
	alreadyStreaming := p.streamHeader
	p.phase = update.Phase
	if update.Workspace != "" {
		if p.command == "list" {
			p.group = update.Workspace
		} else {
			p.workspace = update.Workspace
		}
	}
	p.todo = make(map[*repositoryRow]bool)
	for _, name := range update.Repositories {
		if !p.verbose && p.command == "status" && containsRepository(update.Unselected, name) {
			continue
		}
		row := p.row(repositoryKey{workspace: p.group, name: name})
		p.todo[row] = true
	}
	p.draw()
	if alreadyStreaming && previous != "" && previous != p.phase {
		p.write(p.style.paint(semanticCyanBold, p.phase) + "\r\n")
	}
}

func containsRepository(names []string, name string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}

func (p *terminalProgress) row(key repositoryKey) *repositoryRow {
	if row := p.byKey[key]; row != nil {
		return row
	}
	if p.byKey == nil {
		p.byKey = make(map[repositoryKey]*repositoryRow)
	}
	row := &repositoryRow{key: key, state: "pending"}
	if key.workspace != "" {
		row.values = []string{filepath.Base(key.workspace)}
	}
	p.rows = append(p.rows, row)
	p.byKey[key] = row
	return row
}

// Write places complete log lines above the live rows. Hook output can arrive
// in chunks, so a partial line stays buffered until the next write or prompt.
func (p *terminalProgress) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.log.Write(data)
	if end := bytes.LastIndexByte(p.log.Bytes(), '\n'); end >= 0 {
		p.replace(nil)
		p.write(string(p.log.Next(end + 1)))
		p.draw()
	}
	return len(data), p.err
}

func (p *terminalProgress) flushLog() {
	if p.log.Len() > 0 {
		p.replace(nil)
		p.write(p.log.String())
		p.write("\n")
		p.log.Reset()
	}
}

func (p *terminalProgress) clear() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replace(nil)
	p.flushLog()
}

func (p *terminalProgress) resume() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.draw()
}

func (p *terminalProgress) finish(failed bool) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flushLog()
	if !p.shown {
		return p.err
	}
	for _, row := range p.rows {
		switch {
		case row.state == "running":
			row.state = "failed"
		case row.state == "pending", failed && p.todo[row]:
			row.state = "not run"
		}
	}
	p.draw()
	if p.stream {
		for _, row := range p.rows {
			p.active = row
			p.draw()
			p.commitRow(row)
		}
		p.active = nil
	}
	p.screen = nil // Leave the last painted lines on screen.
	color := semanticGreen
	summary := p.summary
	if failed {
		color = semanticRed
	}
	if summary == "" {
		state := "complete"
		if failed {
			state = "incomplete"
		}
		summary = commandLabel(p.command) + " " + state
		if p.dry {
			summary = "Dry run " + state
		}
	}
	p.write("\n" + p.style.paint(color, summary) + "\n")
	p.write(p.overflowDetails())
	p.write(p.details.String())
	return p.err
}

func (p *terminalProgress) draw() {
	if len(p.rows) == 0 {
		return
	}
	width, height, err := p.size()
	if err != nil || width < 2 || height < 2 {
		return
	}
	if p.shown && (p.width != width || p.height != height) {
		// A terminal may reflow scrollback on resize. Old cursor offsets no
		// longer identify our lines, so continue with one active row.
		p.screen = nil
		p.stream = true
		p.streamHeader = false
	}
	p.width, p.height = width, height
	p.shown = true
	title := commandLabel(p.command)
	if p.workspace != "" {
		title += " · " + filepath.Base(p.workspace)
	}
	if p.dry {
		title += " (dry run)"
	}
	if p.phase != "" && p.phase != p.command {
		title += " / " + p.phase
	}
	title = p.style.paint(semanticCyanBold, fitCell(title, width-1))
	columns := p.visibleColumns()
	lines := []string{title, p.header(columns)}
	if !p.stream && len(p.rows)+3 > height {
		p.stream = true
		p.startStream(lines, columns)
	}
	if p.stream {
		if !p.streamHeader {
			p.startStream(lines, columns)
		}
		if p.active != nil {
			if line := p.rowLine(p.active, columns); line != p.active.printed {
				p.replace([]string{line})
				return
			}
		}
		p.replace(nil)
		return
	}
	for _, row := range p.rows {
		lines = append(lines, p.rowLine(row, columns))
	}
	p.replace(lines)
}

func (p *terminalProgress) startStream(header []string, columns []tableColumn) {
	p.replace(header)
	p.screen = nil // The heading and columns now belong to scrollback.
	p.streamHeader = true
	for _, row := range p.rows {
		if row == p.active || row.state == "pending" || row.state == "running" {
			continue
		}
		if line := p.rowLine(row, columns); line != row.printed {
			p.write(line + "\r\n")
			row.printed = line
		}
	}
}

func (p *terminalProgress) commitRow(row *repositoryRow) {
	if len(p.screen) > 0 {
		row.printed = p.screen[0]
		p.screen = nil
	}
}

func (p *terminalProgress) write(text string) {
	if p.err == nil && text != "" {
		_, p.err = io.WriteString(p.out, text)
	}
}

// replace updates changed lines only. The cursor starts and ends at the left
// margin below the live lines, ready for additional rows or the final summary.
func (p *terminalProgress) replace(lines []string) {
	var frame strings.Builder
	before := len(p.screen)
	for i, old := range p.screen {
		text := ""
		if i < len(lines) {
			text = lines[i]
			if text == old {
				continue
			}
		}
		distance := before - i
		fmt.Fprintf(&frame, "\r\x1b[%dA\x1b[2K%s\r\x1b[%dB", distance, text, distance)
	}
	if len(lines) < before {
		fmt.Fprintf(&frame, "\r\x1b[%dA", before-len(lines))
	}
	for i := before; i < len(lines); i++ {
		frame.WriteString(lines[i] + "\r\n")
	}
	p.write(frame.String())
	p.screen = lines
}

func (p *terminalProgress) visibleColumns() []tableColumn {
	columns := p.columns()
	budget := p.width - 1
	for len(columns) > 2 && minimumTableWidth(columns) > budget {
		columns = columns[:len(columns)-1]
	}
	if minimumTableWidth(columns) > budget {
		if budget < 5 {
			return []tableColumn{{"Repository", budget}}
		}
		columns[0].width = (budget - 2) / 2
		columns[1].width = budget - 2 - columns[0].width
		return columns
	}
	width := 2 * (len(columns) - 1)
	for _, column := range columns {
		width += column.width
	}
	for width > budget {
		for i := len(columns) - 1; i >= 0 && width > budget; i-- {
			if columns[i].width > len(columns[i].label) {
				columns[i].width--
				width--
			}
		}
	}
	return columns
}

func minimumTableWidth(columns []tableColumn) int {
	width := 2 * (len(columns) - 1)
	for _, column := range columns {
		width += len(column.label)
	}
	return width
}

func (p *terminalProgress) header(columns []tableColumn) string {
	labels := make([]string, len(columns))
	for i, column := range columns {
		labels[i] = column.label
	}
	return p.style.paint(semanticCyanBold, formatCells(columns, labels, humanStyle{}, semanticNone))
}

func (p *terminalProgress) rowLine(row *repositoryRow, columns []tableColumn) string {
	values := append([]string{row.key.name, commandLabel(row.state)}, row.values...)
	color := statusColor(row.state)
	switch row.state {
	case "missing", "blocked", "skipped", "declined", "not run":
		color = semanticYellow
	case "fetched", "cloned", "validated", "updated", "pushed", "published", "already current", "authorized", "applied", "restored", "released":
		color = semanticGreen
	}
	return formatCells(columns, values, p.style, color)
}

func formatCells(columns []tableColumn, values []string, style humanStyle, stateColor semanticColor) string {
	var line strings.Builder
	for i, column := range columns {
		if i != 0 {
			line.WriteString("  ")
		}
		value := "—"
		if i < len(values) && values[i] != "" {
			value = fitCell(values[i], column.width)
		}
		if i == 1 {
			line.WriteString(style.paint(stateColor, value))
		} else {
			line.WriteString(value)
		}
		if i < len(columns)-1 {
			line.WriteString(strings.Repeat(" ", column.width-cellWidth(value)))
		}
	}
	return line.String()
}

func terminalCell(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
}

// Reserve two cells for non-ASCII characters that might be wide. The table
// uses ASCII labels, aside from its one-cell placeholder and clipping marker.
func cellWidth(text string) int {
	width := 0
	for _, r := range text {
		width += runeCellWidth(r)
	}
	return width
}

func runeCellWidth(r rune) int {
	if r < 128 || r == '—' || r == '…' || r == '→' || r == '·' {
		return 1
	}
	return 2
}

func fitCell(text string, width int) string {
	text = terminalCell(text)
	if cellWidth(text) <= width {
		return text
	}
	remaining := width - 1
	for i, r := range text {
		remaining -= runeCellWidth(r)
		if remaining < 0 {
			return text[:i] + "…"
		}
	}
	return text
}

func (p *terminalProgress) overflowDetails() string {
	columns := p.columns()
	visible := p.visibleColumns()
	var out strings.Builder
	for _, row := range p.rows {
		values := append([]string{row.key.name, commandLabel(row.state)}, row.values...)
		var truncated []string
		for i, value := range values {
			if value == "" || value == "—" || i >= len(columns) || (i < len(visible) && cellWidth(terminalCell(value)) <= visible[i].width) {
				continue
			}
			truncated = append(truncated, columns[i].label+" "+terminalCell(value))
		}
		if len(truncated) > 0 {
			name := row.key.name
			if row.key.workspace != "" {
				name = filepath.Base(row.key.workspace) + " / " + name
			}
			fmt.Fprintf(&out, "%s · %s\n", terminalCell(name), strings.Join(truncated, " · "))
		}
	}
	return out.String()
}
