package ws

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscardRetainsCommittedWorkForExplicitCleanup(t *testing.T) {
	e := fixture(t, 1)
	m, err := e.Create("retained-discard")
	if err != nil {
		t.Fatal(err)
	}
	child := m.Repositories[1]
	commitFile(t, child.Path, "feature.txt", "discarded")
	source := mustGit(t, child.Path, "rev-parse", "HEAD")
	base := mustGit(t, child.Origin, "rev-parse", "HEAD")

	if plan := e.CleanupPlan(m); len(plan.Blockers) == 0 {
		t.Fatal("cleanup permits a workspace without authorization")
	}
	e.Keep = true
	if plan := e.Plan("drop", m); len(plan.Blockers) != 0 || len(plan.Steps) != 1 || plan.Steps[0].Phase != "authorize-discard" {
		t.Fatalf("unexpected retained discard plan: %+v", plan)
	}
	if plan := e.CleanupPlan(m); len(plan.Blockers) == 0 {
		t.Fatal("drop preview authorized cleanup")
	}
	draft := filepath.Join(child.Path, "untracked.txt")
	put(t, draft, "preserve untracked work")
	if err := e.Drop(m); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(draft); err != nil || string(got) != "preserve untracked work" {
		t.Fatalf("retention changed untracked work: %q, %v", got, err)
	}
	if plan := e.CleanupPlan(m); len(plan.Blockers) == 0 {
		t.Fatal("discard authorized deleting untracked work")
	}
	if err := os.Remove(draft); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, child.Path, "rev-parse", "HEAD"); got != source {
		t.Fatalf("retention changed source from %s to %s", source, got)
	}
	if err := e.Drop(m); err != nil {
		t.Fatal("repeated authorization:", err)
	}

	e.Keep = false
	m, err = e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if plan := e.CleanupPlan(m); len(plan.Blockers) != 0 {
		t.Fatalf("authorized cleanup blocked: %v", plan.Blockers)
	}
	if err := e.Drop(m); err == nil {
		t.Fatal("plain drop bypassed deferred cleanup")
	}

	commitFile(t, child.Path, "later.txt", "preserve new work")
	if plan := e.CleanupPlan(m); len(plan.Blockers) == 0 {
		t.Fatal("cleanup preview missed a new commit")
	}
	if err := e.Cleanup(m); err == nil {
		t.Fatal("cleanup accepted a new commit")
	}
	if _, err := os.Stat(filepath.Join(child.Path, "later.txt")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, child.Path, "reset", "--hard", source)
	put(t, filepath.Join(child.Path, "untracked.txt"), "preserve untracked work")
	if err := e.Cleanup(m); err == nil {
		t.Fatal("cleanup accepted an untracked file")
	}
	if err := os.Remove(filepath.Join(child.Path, "untracked.txt")); err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err != nil {
		t.Fatal("repeated cleanup:", err)
	}
	if _, err := os.Stat(m.Workspace); !os.IsNotExist(err) {
		t.Fatalf("workspace remains: %v", err)
	}
	if got := mustGit(t, child.Origin, "rev-parse", "HEAD"); got != base {
		t.Fatalf("discard changed canonical trunk from %s to %s", base, got)
	}
	if branches := mustGit(t, child.Origin, "branch", "--list", m.Name); strings.TrimSpace(branches) != "" {
		t.Fatalf("discarded branch remains: %q", branches)
	}
}

func TestRetainedDiscardResumesAfterChildRemoval(t *testing.T) {
	e := fixture(t, 1)
	gate := filepath.Join(t.TempDir(), "allow")
	t.Setenv("WS_TEST_DISCARD_GATE", gate)
	e.Config.Children[0].Hooks = Hooks{HookDropAfter: {{ID: "gate", Shell: `test -f "$WS_TEST_DISCARD_GATE"`}}}
	saveContractConfig(t, e)
	e, err := Open(e.Root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.Create("retained-retry")
	if err != nil {
		t.Fatal(err)
	}
	child := m.Repositories[1]
	e.Keep = true
	if err := e.Drop(m); err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err == nil {
		t.Fatal("drop-after hook should fail during cleanup")
	}
	if _, err := os.Stat(m.Workspace); err != nil {
		t.Fatal("root was removed before child finished:", err)
	}
	if _, err := os.Stat(child.Path); !os.IsNotExist(err) {
		t.Fatalf("child should already be removed: %v", err)
	}
	m, err = e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	put(t, gate, "yes")
	if err := e.Cleanup(m); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Workspace); !os.IsNotExist(err) {
		t.Fatalf("retry left root present: %v", err)
	}
}

func TestRetainedCleanupResumesDetachedExternalRoot(t *testing.T) {
	e := fixture(t, 0)
	external := filepath.Join(filepath.Dir(e.Root), "external-retained")
	mustGit(t, e.Root, "worktree", "add", "--detach", external, "HEAD")
	m, err := e.CreateExisting("retained-external", external, "", "")
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, external, "retained.txt", "keep external checkout")
	source := mustGit(t, external, "rev-parse", "HEAD")
	hook := filepath.Join(t.TempDir(), "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, external, "config", "core.hooksPath", filepath.Dir(hook))
	e.Keep = true
	if err := e.Drop(m); err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err == nil {
		t.Fatal("interrupted detach should surface the checkout hook failure")
	}
	if branches := mustGit(t, e.Root, "branch", "--list", m.Name); strings.TrimSpace(branches) == "" {
		t.Fatal("branch was deleted before detach checkpoint recovered")
	}
	m, err = e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, external, "rev-parse", "HEAD"); got != source {
		t.Fatalf("external checkout source changed from %s to %s", source, got)
	}
	if branches := mustGit(t, e.Root, "branch", "--list", m.Name); strings.TrimSpace(branches) != "" {
		t.Fatalf("workspace-owned branch remains: %q", branches)
	}
}

func TestRetainedCleanupDoesNotDeleteReattachedBranch(t *testing.T) {
	e := fixture(t, 0)
	m, err := e.Create("retained-ref")
	if err != nil {
		t.Fatal(err)
	}
	e.Keep = true
	if err := e.Drop(m); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(e.Root, ".git", "refs", "heads", m.Name+".lock")
	put(t, lock, "")
	if err := e.Cleanup(m); err == nil {
		t.Fatal("expected ref lock to interrupt cleanup")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.Workspace); !os.IsNotExist(err) {
		t.Fatalf("checkout was not removed before ref cleanup failed: %v", err)
	}
	replacement := filepath.Join(filepath.Dir(e.Root), "reattached")
	mustGit(t, e.Root, "worktree", "add", replacement, m.Name)
	m, err = e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err == nil {
		t.Fatal("retry accepted a branch now checked out elsewhere")
	}
	if got := mustGit(t, replacement, "branch", "--show-current"); got != m.Name {
		t.Fatalf("unrelated checkout branch changed: %q", got)
	}
	mustGit(t, replacement, "checkout", "--detach")
	if err := e.Cleanup(m); err != nil {
		t.Fatal("retry after preserving checkout:", err)
	}
	if _, err := os.Stat(replacement); err != nil {
		t.Fatal("retry removed unrelated checkout:", err)
	}
}
