package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/d1ys3nk0/ws/internal/ws"
)

func TestTerminalStatusStartsWithResultColumns(t *testing.T) {
	var terminal bytes.Buffer
	display := terminalProgress{
		out: &terminal, command: "status",
		size: func() (int, int, error) { return 100, 20, nil },
	}
	display.update(ws.ProgressUpdate{Phase: "inspect trees", Repositories: []string{"root", "api"}})
	for _, want := range []string{"Repository", "State", "Branch", "Comparison target", "Ahead", "Behind", "Pending", "—"} {
		if !strings.Contains(terminal.String(), want) {
			t.Fatalf("initial table missing %q: %q", want, terminal.String())
		}
	}
}

func TestTerminalStatusFillsRowsBeforeCompletion(t *testing.T) {
	var terminal bytes.Buffer
	display := terminalProgress{
		out: &terminal, command: "status",
		size: func() (int, int, error) { return 100, 20, nil },
	}
	display.update(ws.ProgressUpdate{
		Phase: "inspect trees", Repositories: []string{"root", "api", "unselected"},
		Unselected: []string{"unselected"},
	})
	if strings.Contains(terminal.String(), "unselected") {
		t.Fatal("an unselected repository should be hidden in nonverbose status")
	}
	terminal.Reset()
	display.update(ws.ProgressUpdate{Repository: "root", State: "running"})
	display.update(ws.ProgressUpdate{Repository: "root", State: "clean", Result: ws.TreeRepository{
		Name: "root", Available: true, Branch: "main", Cached: true, SyncTarget: "origin/main",
		TreeState: "clean", SyncState: "ahead", Ahead: 2,
	}})
	for _, want := range []string{"Running", "Clean", "main", "cached origin/main", "2"} {
		if !strings.Contains(terminal.String(), want) {
			t.Fatalf("repository update missing %q: %q", want, terminal.String())
		}
	}
	for _, removed := range []string{"Repository", "Comparison target", "api"} {
		if strings.Contains(terminal.String(), removed) {
			t.Fatalf("updating root rewrote %q: %q", removed, terminal.String())
		}
	}
	display.update(ws.ProgressUpdate{Repository: "api", State: "missing", Result: ws.TreeRepository{Name: "api", TreeState: "missing"}})
	terminal.Reset()
	if err := display.finish(true); err != nil {
		t.Fatal(err)
	}
	if got := terminal.String(); got != "\nStatus incomplete\n" {
		t.Fatalf("expected a footer below the preserved table, got %q", got)
	}
}

func TestTerminalProgressStreamsCompletedRowsAndUnreachedRepositories(t *testing.T) {
	var terminal bytes.Buffer
	display := terminalProgress{
		out: &terminal, command: "push",
		size: func() (int, int, error) { return 24, 4, nil },
	}
	display.update(ws.ProgressUpdate{Phase: "push", Repositories: []string{"api", "web", "root"}})
	initial := terminal.String()
	if !strings.Contains(initial, "Repository") || strings.Contains(initial, "Pending") {
		t.Fatalf("expected a heading and room for one active row: %q", initial)
	}
	display.update(ws.ProgressUpdate{Repository: "api", State: "running"})
	display.update(ws.ProgressUpdate{Repository: "api", State: "pushed", Result: ws.PushRepositoryResult{
		Name: "api", Trunk: "long-branch-name", Revision: "0123456789ab", Outcome: ws.PushPushed,
	}})
	display.update(ws.ProgressUpdate{Repository: "web", State: "running"})
	display.update(ws.ProgressUpdate{Repository: "web", State: "failed"})
	if err := display.finish(true); err != nil {
		t.Fatal(err)
	}
	got := terminal.String()
	for _, want := range []string{"Pushed", "Failed", "Not run", "long-branch-name", "0123456789ab", "Push incomplete"} {
		if !strings.Contains(got, want) {
			t.Fatalf("streamed result missing %q: %q", want, got)
		}
	}
	if strings.Count(got, "Repository") != 1 || strings.Count(got, "Pushed") != 1 {
		t.Fatalf("completed rows or headers were duplicated: %q", got)
	}
}

func TestTerminalProgressMovesBelowLogAndPrompt(t *testing.T) {
	var terminal bytes.Buffer
	display := terminalProgress{
		out: &terminal, command: "merge",
		size: func() (int, int, error) { return 80, 20, nil },
	}
	display.update(ws.ProgressUpdate{Phase: "merge-before", Repositories: []string{"root"}})
	display.update(ws.ProgressUpdate{Repository: "root", State: "running"})
	terminal.Reset()
	if _, err := display.Write([]byte("hook ")); err != nil {
		t.Fatal(err)
	}
	if terminal.Len() != 0 {
		t.Fatal("a partial hook line rewrote the table")
	}
	if _, err := display.Write([]byte("payload\n")); err != nil {
		t.Fatal(err)
	}
	got := terminal.String()
	logAt := strings.Index(got, "hook payload\n")
	if logAt < 0 || !strings.Contains(got[logAt:], "Running") {
		t.Fatalf("table didn't move below the complete hook line: %q", got)
	}
	display.clear()
	terminal.WriteString("Continue? [y/N] n\n")
	display.resume()
	if _, tail, found := strings.Cut(terminal.String(), "Continue? [y/N] n\n"); !found || !strings.Contains(tail, "Running") {
		t.Fatalf("table did not resume below the prompt: %q", terminal.String())
	}
}

func TestTerminalProgressKeepsRepositoryPositionsAcrossPhases(t *testing.T) {
	var terminal bytes.Buffer
	display := terminalProgress{
		out: &terminal, command: "merge",
		size: func() (int, int, error) { return 100, 20, nil },
	}
	display.update(ws.ProgressUpdate{Phase: "preflight", Repositories: []string{"root", "api"}})
	display.update(ws.ProgressUpdate{Repository: "root", State: "running"})
	display.update(ws.ProgressUpdate{Repository: "root", State: "validated"})
	terminal.Reset()
	display.update(ws.ProgressUpdate{Phase: "integrate trunks", Repositories: []string{"api", "root"}})
	if got := terminal.String(); !strings.Contains(got, "integrate trunks") || strings.Contains(got, "Repository") || strings.Contains(got, "root") {
		t.Fatalf("phase transition repainted the table instead of the heading: %q", got)
	}
	display.update(ws.ProgressUpdate{Repository: "api", State: "running"})
	display.update(ws.ProgressUpdate{Repository: "api", State: "failed"})
	if err := display.finish(true); err != nil {
		t.Fatal(err)
	}
	if got := terminal.String(); !strings.Contains(got, "Not run") || !strings.Contains(got, "Merge incomplete") {
		t.Fatalf("expected the unprocessed row and final summary: %q", got)
	}
}
