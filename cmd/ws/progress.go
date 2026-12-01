package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/d1ys3nk0/ws/internal/ws"
	"golang.org/x/term"
)

type repositoryRow struct {
	name  string
	state string
}

type terminalProgress struct {
	mu          sync.Mutex
	out         io.Writer
	size        func() (int, int, error)
	style       humanStyle
	command     string
	phase       string
	rows        []repositoryRow
	indices     map[string]int
	longestName int
	focus       int
	drawn       int
}

func newTerminalProgress(command string, jsonOutput bool, style humanStyle) *terminalProgress {
	fd := int(os.Stderr.Fd())
	if jsonOutput || os.Getenv("TERM") == "dumb" || !term.IsTerminal(fd) {
		return nil
	}
	return &terminalProgress{
		out: os.Stderr, size: func() (int, int, error) { return term.GetSize(fd) },
		command: command, style: style,
	}
}

func (p *terminalProgress) update(update ws.ProgressUpdate) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if update.Phase != "" {
		p.phase = update.Phase
		p.rows = make([]repositoryRow, len(update.Repositories))
		p.indices = make(map[string]int, len(p.rows))
		p.longestName = 0
		p.focus = 0
		for i, name := range update.Repositories {
			p.rows[i] = repositoryRow{name: name, state: "pending"}
			p.indices[name] = i
			p.longestName = max(p.longestName, len(name))
		}
	} else if i, ok := p.indices[update.Repository]; ok {
		p.rows[i].state = update.State
		p.focus = i
	}
	p.refresh(true)
}

// Write leaves existing log lines in the scrollback above the live list.
func (p *terminalProgress) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refresh(false)
	n, err := p.out.Write(data)
	if err == nil && len(data) > 0 && data[len(data)-1] == '\n' {
		p.refresh(true)
	}
	return n, err
}

func (p *terminalProgress) erase(frame *strings.Builder) {
	if p.drawn == 0 {
		return
	}
	fmt.Fprintf(frame, "\r\x1b[%dA", p.drawn)
	for range p.drawn {
		frame.WriteString("\x1b[2K\x1b[1B")
	}
	fmt.Fprintf(frame, "\x1b[%dA", p.drawn)
	p.drawn = 0
}

func (p *terminalProgress) draw(frame *strings.Builder) {
	width, height, err := p.size()
	if err != nil || width < 2 || height < 2 || len(p.rows) == 0 {
		return
	}
	line := func(text string, color semanticColor) {
		// All labels and registered repository names are ASCII. Reserve the
		// final column to avoid the terminal's automatic wrap.
		fmt.Fprint(frame, p.style.paint(color, text[:min(len(text), width-1)]), "\r\n")
		p.drawn++
	}
	title := p.command
	if p.phase != p.command {
		title += " / " + p.phase
	}
	slots := 1
	if height > 2 {
		slots = min(len(p.rows), height-2)
		if slots < len(p.rows) {
			title += fmt.Sprintf(" (%d/%d)", p.focus+1, len(p.rows))
		}
		line(title, semanticCyanBold)
	}
	first := min(max(0, p.focus-slots+1), len(p.rows)-slots)
	visible := p.rows[first : first+slots]
	// Leave room for a typical outcome even when a repository name is long.
	nameWidth := min(p.longestName, width-14)
	for _, row := range visible {
		color := semanticGreen
		switch row.state {
		case "pending", "not selected":
			color = semanticNone
		case "running", "blocked", "skipped", "declined", "target changed", "missing", "changed":
			color = semanticYellow
		case "failed", "issues":
			color = semanticRed
		}
		if width < 18 {
			line(row.state+"  "+row.name, color)
			continue
		}
		name := row.name[:min(len(row.name), nameWidth)]
		line(fmt.Sprintf("%-*s  %s", nameWidth, name, row.state), color)
	}
}

// clear suspends the list for final output and user input. The next update
// redraws it if the operation continues.
func (p *terminalProgress) clear() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refresh(false)
}

func (p *terminalProgress) resume() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refresh(true)
}

// refresh is called with the display lock held.
func (p *terminalProgress) refresh(draw bool) {
	var frame strings.Builder
	p.erase(&frame)
	if draw {
		p.draw(&frame)
	}
	if frame.Len() > 0 {
		_, _ = io.WriteString(p.out, frame.String())
	}
}
