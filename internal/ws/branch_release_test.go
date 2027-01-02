package ws

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanupRetryPreservesRecreatedManagedBranch(t *testing.T) {
	e := fixture(t, 0)
	e.Config.Root.Hooks = Hooks{HookDropBefore: {{ID: "gate", Shell: "true"}}}
	saveContractConfig(t, e)
	e, err := Open(e.Root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.Create("reused-after-removal")
	if err != nil {
		t.Fatal(err)
	}
	e.Keep = true
	if err := e.Drop(m); err != nil {
		t.Fatal(err)
	}
	r := &m.Repositories[0]
	m.State, r.Intent = StateDiscardFinalizing, IntentRemove
	m.Hooks["root/drop-before/gate"] = HookState{Status: "complete"}
	if err := e.store.save(m); err != nil {
		t.Fatal(err)
	}
	mustGit(t, r.Origin, "worktree", "remove", r.Path)
	if err := removeOwnedBranch(m, r); err != nil {
		t.Fatal(err)
	}
	// The first operation stopped before saving its completed manifest checkpoint.
	mustGit(t, r.Origin, "worktree", "add", "-b", m.Name, r.Path, r.Source)
	m, err = e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	plan := e.CleanupPlan(m)
	recordPending := false
	for _, step := range plan.Steps {
		if step.Repository != "root" {
			continue
		}
		switch step.Phase {
		case HookDropBefore, "cleanup":
			t.Errorf("preview planned an action on the recreated worktree: %+v", step)
		case "record-release":
			recordPending = step.Checkpoint == "pending"
		}
	}
	if !recordPending || len(plan.Blockers) != 0 || m.State != StateDiscardFinalizing || m.Repositories[0].Removed {
		t.Errorf("preview did not leave only a release record to update: %+v", plan)
	}
	if err := e.Cleanup(m); err != nil {
		t.Fatal(err)
	}
	if m.State != StateDropped {
		t.Fatalf("interrupted cleanup did not finalize: %s", m.State)
	}
	if current := mustGit(t, m.Workspace, "rev-parse", "HEAD"); current != r.Source {
		t.Fatalf("recreated worktree changed from %s to %s", r.Source, current)
	}
	if current := mustGit(t, m.Workspace, "symbolic-ref", "--short", "HEAD"); current != m.Name {
		t.Fatalf("recreated branch changed to %s", current)
	}
}

func TestCleanupRetryPreservesRecreatedExternalBranch(t *testing.T) {
	e := fixture(t, 0)
	path := filepath.Join(filepath.Dir(e.Root), "outside")
	mustGit(t, e.Root, "worktree", "add", "--detach", path, "HEAD")
	m, err := e.CreateExisting("external-release", path, "", "")
	if err != nil {
		t.Fatal(err)
	}
	e.Keep = true
	if err := e.Drop(m); err != nil {
		t.Fatal(err)
	}
	r := &m.Repositories[0]
	m.State, r.Intent = StateDiscardFinalizing, IntentRelease
	if err := e.store.save(m); err != nil {
		t.Fatal(err)
	}
	mustGit(t, r.Path, "checkout", "--detach")
	if err := removeOwnedBranch(m, r); err != nil {
		t.Fatal(err)
	}
	mustGit(t, r.Path, "checkout", "-b", m.Name, r.Source)
	put(t, filepath.Join(r.Path, "new-external-work.txt"), "preserve")
	m, err = e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err != nil {
		t.Fatal(err)
	}
	if current := mustGit(t, path, "symbolic-ref", "--short", "HEAD"); current != m.Name {
		t.Fatalf("cleanup detached the recreated external checkout: %s", current)
	}
	if data, err := os.ReadFile(filepath.Join(path, "new-external-work.txt")); err != nil || string(data) != "preserve" {
		t.Fatalf("cleanup changed the recreated external checkout: %q, %v", data, err)
	}
}
