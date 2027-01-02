package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/d1ys3nk0/ws/internal/ws"
)

func TestSyncPullBarrier(t *testing.T) {
	source := cliCleanWorkspace(t)
	dir := filepath.Dir(source)
	child := cloneSource(t, dir, "service")
	if err := os.WriteFile(filepath.Join(source, ".gitignore"), []byte("/repos/\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeCloneConfig(t, source, "version: 1\nroot:\n  trunk: main\nchildren:\n  - name: service\n    path: repos/service\n    url: "+child+"\n    trunk: main\n  - name: other\n    path: repos/other\n    url: "+cloneSource(t, dir, "other")+"\n    trunk: main\n")
	root := filepath.Join(dir, "manual")
	extendedGit(t, dir, "clone", source, root)
	work := filepath.Join(root, "repos/service")
	runSync := func(want bool, flags ...string) {
		t.Helper()
		report, err := runJSON[struct {
			Complete   bool
			Pull, Push []struct{ Name, Outcome string }
		}](t, append([]string{"sync", "--workspace", root, "--json"}, flags...)...)
		if (err == nil) != want || report.Complete != want || len(report.Pull) != 3 || want && len(report.Push) != 3 || !want && len(report.Push) != 0 {
			t.Fatalf("sync %+v %v", report, err)
		}
	}
	plan, err := runJSON[dryRunResult](t, "sync", "--dry-run", "--json", "--workspace", root)
	if err != nil || len(plan.Steps) != 6 {
		t.Fatalf("preview %+v %v", plan, err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatal("preview cloned child")
	}
	runSync(true)
	before := extendedGit(t, work, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(work, "local"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cloneCommit(t, work)
	dirty := filepath.Join(root, "untracked")
	if err := os.WriteFile(dirty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	runSync(false)
	if extendedGit(t, child, "rev-parse", "HEAD") != before {
		t.Fatal("published despite pull failure")
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "remote"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cloneCommit(t, child)
	extendedGit(t, work, "config", "user.name", "Test")
	extendedGit(t, work, "config", "user.email", "test@example.invalid")
	extendedGit(t, work, "config", "commit.gpgsign", "false")
	extendedGit(t, child, "config", "receive.denyCurrentBranch", "refuse")
	report, err := runJSON[syncResult](t, "sync", "--workspace", root, "--json")
	if err == nil || report.Code != "push_failed" || report.Blocked != "service" || len(report.Pending) != 2 {
		t.Fatalf("push rejection %+v %v", report, err)
	}
	extendedGit(t, child, "config", "receive.denyCurrentBranch", "updateInstead")
	runSync(true)
	for _, file := range []string{"remote", "local"} {
		if _, err := os.Stat(filepath.Join(child, file)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFastForwardOnly(t *testing.T) {
	source := cliCleanWorkspace(t)
	root := filepath.Join(filepath.Dir(source), "manual")
	extendedGit(t, filepath.Dir(root), "clone", source, root)
	pull := func(ok bool) {
		t.Helper()
		report, err := runJSON[pullResult](t, "pull", "--ff-only", "--json", "--workspace", root)
		if (err == nil) != ok || report.Complete != ok || len(report.Repositories) != 1 {
			t.Fatalf("%+v %v", report, err)
		}
	}
	cloneCommit(t, source)
	pull(true)
	remote := extendedGit(t, source, "rev-parse", "HEAD")
	if extendedGit(t, root, "rev-parse", "HEAD") != remote {
		t.Fatal("did not fast forward")
	}
	cloneCommit(t, root)
	local := extendedGit(t, root, "rev-parse", "HEAD")
	pull(true)
	if extendedGit(t, source, "rev-parse", "HEAD") != remote {
		t.Fatal("published local trunk")
	}
	if err := os.WriteFile(filepath.Join(source, "remote"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cloneCommit(t, source)
	pull(false)
	if extendedGit(t, root, "rev-parse", "HEAD") != local {
		t.Fatal("rewrote divergent trunk")
	}
	extendedGit(t, root, "checkout", "-b", "unexpected")
	pull(false)
}

func TestContextSnapshotIsReadOnly(t *testing.T) {
	root := cliCleanWorkspace(t)
	report, err := runJSON[struct {
		Context, Repository, Head string
		Baselines                 map[string]string
	}](t, "context", "--workspace", root, "--json", "--color=always")
	if err != nil || report.Context != "canonical" || report.Repository != "root" || report.Baselines["root"] != extendedGit(t, root, "rev-parse", "HEAD") {
		t.Fatalf("context %+v %v", report, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "ws")); !os.IsNotExist(err) {
		t.Fatal("inspection initialized state")
	}
}

func TestHarnessIgnoresCanonicalChildAndManagedSubdirectories(t *testing.T) {
	root, m := cliManagedWorkspaceWithChild(t)
	for _, path := range []string{filepath.Join(root, "repos/api"), filepath.Join(m.Workspace, "repos/api")} {
		nested := filepath.Join(path, "nested")
		if err := os.MkdirAll(nested, 0755); err != nil {
			t.Fatal(err)
		}
		for _, harness := range []string{"claude", "opencode"} {
			if err := runIntegrationAdapter(harness, nested); err != nil {
				t.Fatalf("%s at %s: %v", harness, nested, err)
			}
		}
	}
}

func TestRootOnlySnapshotAndExpansion(t *testing.T) {
	root, _ := cliManagedWorkspaceWithChild(t)
	snapshot := filepath.Join(t.TempDir(), "context.json")
	save := func() {
		out, _, err := runCapturedOutput(t, "context", "--workspace", root, "--json")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(snapshot, []byte(out), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	create := func() (createResult, error) {
		return runJSON[createResult](t, "create", "--root-only", "--workspace", root, "--json", "--expect", snapshot)
	}
	cloneCommit(t, root)
	var conflict *ws.Error
	if _, err := create(); !errors.As(err, &conflict) || conflict.Code != "baseline_conflict" {
		t.Fatalf("expected baseline conflict: %v", err)
	}
	save()
	m, err := create()
	if err != nil || len(m.Repositories) != 1 || m.Workspace != filepath.Join(root, ".wt", m.Name) {
		t.Fatalf("create %+v %v", m, err)
	}
	child := filepath.Join(root, "repos/api")
	cloneCommit(t, child)
	plan, err := runJSON[dryRunResult](t, "add", "--only", "api", "--workspace", m.Workspace, "--expect", snapshot, "--json", "--dry-run")
	if err == nil || len(plan.Blockers) == 0 || plan.BlockerCode != "baseline_conflict" {
		t.Fatal("missed changed child baseline")
	}
	save()
	added, err := runJSON[createResult](t, "add", "--only", "api", "--workspace", m.Workspace, "--expect", snapshot, "--json")
	if err != nil || len(added.Repositories) != 2 || added.Repositories[1].Base != extendedGit(t, child, "rev-parse", "HEAD") {
		t.Fatalf("add %+v %v", added, err)
	}
}

func TestCanonicalMutationExcludesSyncAndIntegration(t *testing.T) {
	root, m := cliManagedWorkspaceWithChild(t)
	e, err := ws.Open(root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Mutate(func() error {
		for _, command := range []string{"sync", "merge"} {
			_, _, err := runCapturedOutput(t, command, "--json", "--workspace", m.Workspace)
			if err == nil || !strings.Contains(err.Error(), "mutation already in progress") {
				t.Fatalf("%s escaped lock: %v", command, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRetainedDiscardEligibility(t *testing.T) {
	root, m := cliManagedWorkspaceWithChild(t)
	inspect := func(eligible bool) {
		t.Helper()
		report, err := runJSON[struct {
			Cleanup struct {
				Eligible bool
				Blockers []string
			}
		}](t, "status", "--workspace", m.Workspace, "--json")
		if err != nil || report.Cleanup.Eligible != eligible || !eligible && len(report.Cleanup.Blockers) == 0 {
			t.Fatalf("cleanup: %+v %v", report, err)
		}
	}
	inspect(false)
	report, err := runJSON[dropResult](t, "drop", "--keep", "--json", "--workspace", m.Workspace)
	if err != nil || report.State != "discarded" {
		t.Fatalf("drop: %+v %v", report, err)
	}
	inspect(true)
	dirty := filepath.Join(m.Workspace, "later")
	if err := os.WriteFile(dirty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	inspect(false)
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := runJSON[commandResult](t, "cleanup", m.WorkspaceID, "--workspace", root, "--json"); err != nil {
			t.Fatal(err)
		}
	}
	finalized, err := runJSON[inspectionResult](t, "status", m.WorkspaceID, "--workspace", root, "--json")
	if err != nil || finalized.Lifecycle == nil || finalized.Lifecycle.State != "dropped" || finalized.Cleanup.Eligible {
		t.Fatalf("finalized: %+v %v", finalized.Lifecycle, err)
	}
}

func TestReviewCommandsOffline(t *testing.T) {
	root, m := cliManagedWorkspaceWithChild(t)
	plan, err := runJSON[dryRunResult](t, "publish", "--review", "--title", "Review", "--description", "Details", "--dry-run", "--workspace", m.Workspace, "--json")
	if err != nil || len(plan.Steps) != 2 || len(plan.Unverified) == 0 {
		t.Fatalf("review plan %+v %v", plan, err)
	}
	for _, flag := range []string{"--review-status", "--refresh-reviews"} {
		report, err := runJSON[struct {
			State   string
			Reviews []ws.Review
		}](t, "publish", m.WorkspaceID, flag, "--workspace", root, "--json")
		if err != nil || report.State != "ready" || len(report.Reviews) != 0 {
			t.Fatalf("review status %+v %v", report, err)
		}
	}
	if _, _, err := runCapturedOutput(t, "publish", "--workspace", root, "--title", "oops", "--json"); err == nil {
		t.Fatal("accepted review text without review mode")
	}
}

func TestExternalRootPreviewDescribesAdoption(t *testing.T) {
	root, _ := cliManagedWorkspaceWithChild(t)
	external := filepath.Join(filepath.Dir(root), "external")
	extendedGit(t, root, "worktree", "add", "--detach", external, "HEAD")
	plan, err := runJSON[dryRunResult](t, "create", "--root-only", "--existing-root", external, "--workspace", root, "--json", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range plan.Steps {
		if step.Repository == "root" && step.Phase == "adopt" && step.Checkpoint == "pending" && step.Target == external {
			return
		}
	}
	t.Fatalf("no pending adoption: %+v", plan)
}

func TestFetchPartialJSON(t *testing.T) {
	root, _ := cliManagedWorkspaceWithChild(t)
	if err := os.Rename(filepath.Join(root, "repos/api"), filepath.Join(root, "repos/unavailable")); err != nil {
		t.Fatal(err)
	}
	report, err := runJSON[struct {
		Complete     bool
		Code         string
		Repositories []struct{ Name, Outcome string }
	}](t, "fetch", "--json", "--workspace", root)
	if err == nil || report.Complete || report.Code != "fetch_failed" || len(report.Repositories) != 2 || report.Repositories[0].Outcome != "complete" || report.Repositories[1].Outcome != "failed" {
		t.Fatalf("partial fetch %+v %v", report, err)
	}
}

func TestAutomationHelpAndCompletions(t *testing.T) {
	for command, example := range map[string]string{"create": "ws create 270102143025-improve-auth --root-only", "publish": "ws publish --review", "pull": "ws pull --ff-only", "drop": "ws drop --keep"} {
		if !strings.Contains(commandHelp(command), example) {
			t.Errorf("missing example for %s", command)
		}
		output, err := runOutput(t, "_complete", "flags:"+command)
		if err != nil || !strings.Contains(output, strings.Fields(example)[len(strings.Fields(example))-1]) {
			t.Errorf("%s completions %q %v", command, output, err)
		}
	}
}
