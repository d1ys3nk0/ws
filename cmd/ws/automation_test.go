package main

import (
	"os"
	"path/filepath"
	"testing"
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
