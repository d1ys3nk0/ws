package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/d1ys3nk0/ws/internal/ws"
)

func TestTerminalProgressFitsAndKeepsCurrentRepositoryVisible(t *testing.T) {
	var stderr bytes.Buffer
	const width, height = 18, 4
	display := terminalProgress{
		out: &stderr, command: "push",
		size: func() (int, int, error) { return width, height, nil },
	}
	display.update(ws.ProgressUpdate{
		Phase: "push", Repositories: []string{"a-long-dependency", "api", "web", "root"},
	})
	initial := stderr.String()
	if !strings.Contains(initial, "pending") || strings.Contains(initial, "root") {
		t.Fatalf("unexpected initial window: %q", initial)
	}

	stderr.Reset()
	display.update(ws.ProgressUpdate{Repository: "root", State: "running"})
	paint := regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	lines := strings.Split(strings.TrimSpace(paint.ReplaceAllString(stderr.String(), "")), "\r\n")
	if len(lines) >= height || !strings.Contains(lines[len(lines)-1], "root  running") {
		t.Fatalf("active repository is outside the visible window: %q", lines)
	}
	for _, line := range lines {
		if len(line) >= width {
			t.Fatalf("row wraps in a %d-column terminal: %q", width, line)
		}
	}
}

func TestTerminalProgressKeepsLogsAndClearsBeforePrompt(t *testing.T) {
	var stderr bytes.Buffer
	display := terminalProgress{
		out: &stderr, command: "merge",
		size: func() (int, int, error) { return 80, 20, nil },
	}
	display.update(ws.ProgressUpdate{Phase: "merge-before", Repositories: []string{"root"}})
	display.update(ws.ProgressUpdate{Repository: "root", State: "running"})

	stderr.Reset()
	message := "hook payload\n"
	if _, err := display.Write([]byte(message)); err != nil {
		t.Fatal(err)
	}
	logged := stderr.String()
	logAt := strings.Index(logged, message)
	if logAt < 0 || !strings.Contains(logged[:logAt], "\x1b[2K") ||
		!strings.Contains(logged[logAt:], "root  running") {
		t.Fatalf("expected the display to move below the log: %q", logged)
	}

	stderr.Reset()
	display.clear()
	if !strings.Contains(stderr.String(), "\x1b[2K") || strings.Contains(stderr.String(), "running") {
		t.Fatalf("expected the list to clear before the prompt: %q", stderr.String())
	}
	stderr.Reset()
	display.resume()
	if !strings.Contains(stderr.String(), "root  running") {
		t.Fatalf("expected progress to resume after input: %q", stderr.String())
	}
}
