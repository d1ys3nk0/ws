package ws

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoverExternalRootCreateBefore(t *testing.T) {
	e := fixture(t, 1)
	e.Config.Root.Hooks = Hooks{HookCreateBefore: {{ID: "gate", Shell: "false"}}}
	saveContractConfig(t, e)
	e, err := Open(e.Root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(filepath.Dir(e.Root), "harness owner's checkout")
	mustGit(t, e.Root, "worktree", "add", "--detach", external, "HEAD")
	initial := mustGit(t, external, "rev-parse", "HEAD")
	const name = "topic/$HOME"
	e.RootOnly = true
	m, err := e.CreateExisting(name, external, "", "")
	if err == nil || m == nil {
		t.Fatal("expected the external root to be retained after the create-before hook failed")
	}
	key := "root/create-before/gate"
	outcome := m.Hooks[key]
	outcome.Status = "running"
	m.Hooks[key] = outcome
	if err := e.store.save(m); err != nil {
		t.Fatal(err)
	}
	e.DryRun = true
	preview, err := e.Recover(m.WorkspaceID, e.Root, key, true)
	if err != nil {
		t.Fatal(err)
	}
	want := "ws create 'topic/$HOME' --root-only --existing-root '" +
		strings.ReplaceAll(external, "'", "'\\''") + "' --workspace '" + e.Root + "'"
	if preview.RetryCommand != want {
		t.Fatalf("retry command = %q, want %q", preview.RetryCommand, want)
	}
	e.DryRun = false
	if _, err := e.Recover(m.WorkspaceID, e.Root, key, true); err != nil {
		t.Fatal("authorize after preview:", err)
	}

	e.Config.Root.Hooks[HookCreateBefore][0].Shell = "true"
	saveContractConfig(t, e)
	adoption, err := e.AdoptConfiguration(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if adoption.RetryCommand != want {
		t.Fatalf("retry command after adoption = %q, want %q", adoption.RetryCommand, want)
	}
	e.RootOnly = true
	commitFile(t, external, "new-work", "preserve new commits")
	newHead := mustGit(t, external, "rev-parse", "HEAD")
	if _, err := e.CreateExisting(name, external, "", ""); err == nil {
		t.Fatal("retry accepted a changed external checkout")
	}
	if got := mustGit(t, external, "rev-parse", "HEAD"); got != newHead {
		t.Fatalf("retry changed external HEAD from %s to %s", newHead, got)
	}
	mustGit(t, external, "reset", "--hard", initial)
	resumed, err := e.CreateExisting(name, external, "", "")
	if err != nil {
		t.Fatal("resume external root:", err)
	}
	if resumed.State != StateReady || resumed.WorkspaceID != m.WorkspaceID {
		t.Fatalf("existing root did not resume: %s (%s)", resumed.WorkspaceID, resumed.State)
	}
	if child := filepath.Join(external, "repo0"); len(resumed.Repositories) != 1 {
		t.Fatalf("root-only recovery unexpectedly included %s", child)
	} else if _, err := os.Stat(child); !os.IsNotExist(err) {
		t.Fatalf("root-only recovery created a child: %v", err)
	}
}

func TestRecoverRetainedDiscardRetriesCleanup(t *testing.T) {
	e := fixture(t, 0)
	e.Config.Root.Hooks = Hooks{HookDropAfter: {{ID: "gate", Shell: "false"}}}
	saveContractConfig(t, e)
	e, err := Open(e.Root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.Create("retained-discard-recovery")
	if err != nil {
		t.Fatal(err)
	}
	e.Keep = true
	if err := e.Drop(m); err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err == nil {
		t.Fatal("expected the retained discard cleanup hook to fail")
	}
	key := "root/drop-after/gate"
	outcome := m.Hooks[key]
	outcome.Status = "running"
	m.Hooks[key] = outcome
	if err := e.store.save(m); err != nil {
		t.Fatal(err)
	}
	recovery, err := e.Recover(m.WorkspaceID, e.Root, key, true)
	if err != nil {
		t.Fatal(err)
	}
	want := "ws cleanup " + m.WorkspaceID + " --workspace '" + e.Root + "'"
	if recovery.RetryCommand != want {
		t.Fatalf("retry command = %q, want %q", recovery.RetryCommand, want)
	}
	e.Config.Root.Hooks[HookDropAfter][0].Shell = "true"
	e = adoptionLocalConfig(t, e)
	adoption, err := e.AdoptConfiguration(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if adoption.RetryCommand != want {
		t.Fatalf("retry command after adoption = %q, want %q", adoption.RetryCommand, want)
	}
	m, err = e.Select(m.WorkspaceID, e.Root)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Cleanup(m); err != nil {
		t.Fatal(err)
	}
}

func TestExternalRootResumesFastForwardAfterCompletedBeforeHook(t *testing.T) {
	e := fixture(t, 0)
	commitFile(t, e.Root, ".gitignore", "/generated\n")
	log := filepath.Join(t.TempDir(), "gate-count")
	t.Setenv("WS_TEST_EXTERNAL_HOOK_LOG", log)
	script := `test "$WS_WORKSPACE_NAME" = "resumable-external"; printf 'generated release file\n' > generated; git add -f generated; git commit -m 'generate release file'; printf 'ran\n' >> "$WS_TEST_EXTERNAL_HOOK_LOG"`
	e.Config.Root.Hooks = Hooks{HookCreateBefore: {{ID: "generate", Shell: script}}}
	saveContractConfig(t, e)
	e, err := Open(e.Root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(filepath.Dir(e.Root), "blocked-external")
	mustGit(t, e.Root, "worktree", "add", "--detach", external, "HEAD")
	obstruction := filepath.Join(external, "generated")
	put(t, obstruction, "user content")
	m, err := e.CreateExisting("resumable-external", external, "", "")
	if err == nil || m == nil || !strings.Contains(err.Error(), "advance external root after create-before") {
		t.Fatalf("expected ignored content to block the external fast-forward: %v", err)
	}
	if got, err := os.ReadFile(obstruction); err != nil || string(got) != "user content" {
		t.Fatalf("ignored external file was overwritten: %q, %v", got, err)
	}
	if err := os.Remove(obstruction); err != nil {
		t.Fatal(err)
	}
	resumed, err := e.CreateExisting(m.Name, external, "", "")
	if err != nil || resumed.State != StateReady || resumed.WorkspaceID != m.WorkspaceID {
		t.Fatalf("external root did not finish after removing the obstruction: %v", err)
	}
	if ran, err := os.ReadFile(log); err != nil || string(ran) != "ran\n" {
		t.Fatalf("completed create-before hook repeated: %q, %v", ran, err)
	}
	if got, err := os.ReadFile(obstruction); err != nil || string(got) != "generated release file\n" {
		t.Fatalf("external checkout did not fast-forward: %q, %v", got, err)
	}
}
