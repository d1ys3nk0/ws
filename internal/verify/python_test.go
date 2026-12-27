package verify

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pythonFixture(t *testing.T, script string) string {
	t.Helper()
	root := t.TempDir()
	if script != "" {
		writePythonFixture(t, root, "check.py", script)
	}
	return root
}

func writePythonFixture(t *testing.T, root, file, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func pythonTrustFixture(t *testing.T) {
	t.Helper()
	config := t.TempDir()
	t.Setenv("HOME", config)
	t.Setenv("XDG_CONFIG_HOME", config)
}

func pythonFixturePlan(t *testing.T, root, manifest string, rule Rule) *pythonPlan {
	t.Helper()
	plan, err := loadPythonPlan("sample", filepath.Join(root, "rules.yaml"), []byte(manifest), []Rule{rule})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func pythonRequired(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
}

func TestPythonExecutionUsesReviewedSnapshot(t *testing.T) {
	pythonRequired(t)
	pythonTrustFixture(t)
	const script = `import json, sys
ctx = json.load(sys.stdin)
assert ctx["version"] == 1
assert ctx["repository"]["name"] == "root"
assert ctx["repositories"][0]["name"] == "root"
assert ctx["selected"][0]["name"] == "root"
assert ctx["rule"]["code"] == "TST-001"
json.dump([{"path": "README.md", "message": "reviewed", "line": 2, "column": 1, "remediation": "Add the heading"}], sys.stdout)
`
	root := pythonFixture(t, script)
	reused := pythonFixture(t, script)
	rule := Rule{Code: "TST-001", Check: Check{Type: "python", Path: "check.py"}}
	plan := pythonFixturePlan(t, root, "manifest", rule)
	other := pythonFixturePlan(t, reused, "manifest", rule)
	input := PythonContext{WorkspaceRoot: reused, Repository: Target{Name: "root", Path: reused}, Rule: rule}
	input.Repositories = []Target{input.Repository}
	input.Selected = []Target{input.Repository}

	if _, err := RunPython(context.Background(), other, input); err == nil || !strings.Contains(err.Error(), "ws rules trust sample") {
		t.Fatalf("untrusted execution returned %v", err)
	}
	if err := TrustManifest(plan); err != nil {
		t.Fatal(err)
	}
	if d, e := ManifestTrustDetails(plan), ManifestTrustDetails(other); d.Digest != e.Digest || d.Source == e.Source || len(d.Scripts) != 1 {
		t.Fatalf("unexpected trust details: %+v %+v", d, e)
	}

	writePythonFixture(t, reused, "check.py", "raise RuntimeError('replacement must never execute')")
	writePythonFixture(t, reused, "json.py", "raise RuntimeError('ambient modules must never execute')")
	t.Setenv("PYTHONPATH", reused)
	findings, err := RunPython(context.Background(), other, input)
	want := Finding{Path: "README.md", Message: "reviewed", Line: 2, Column: 1, Remediation: "Add the heading"}
	if err != nil || len(findings) != 1 || findings[0] != want {
		t.Fatalf("original snapshot produced %+v and %v", findings, err)
	}
	for _, changed := range []*pythonPlan{
		pythonFixturePlan(t, reused, "manifest", rule),
		pythonFixturePlan(t, root, "changed manifest", rule),
	} {
		if _, err := RunPython(context.Background(), changed, input); err == nil || !strings.Contains(err.Error(), "ws rules trust sample") {
			t.Fatalf("changed content returned %v", err)
		}
	}
	if err := RevokeManifest("sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := RunPython(context.Background(), plan, input); err == nil || !strings.Contains(err.Error(), "ws rules trust sample") {
		t.Fatalf("revoked content returned %v", err)
	}
}

func TestPythonInlineProtocol(t *testing.T) {
	pythonRequired(t)
	for _, test := range []struct {
		name, source, errorText string
	}{
		{name: "empty", source: "print('[]')"},
		{name: "nonzero", source: "raise RuntimeError('broken script')", errorText: "broken script"},
		{name: "malformed", source: "print('invalid JSON')", errorText: "invalid Python findings"},
		{name: "null", source: "print('null')", errorText: "invalid Python findings"},
		{name: "null finding", source: "print('[null]')", errorText: "message"},
		{name: "extra output", source: "print('[] []')", errorText: "invalid Python findings"},
		{name: "unknown fields", source: "print('[{\"message\":\"sample\",\"severity\":\"warning\"}]')", errorText: "severity"},
		{name: "invalid location", source: "print('[{\"message\":\"sample\",\"line\":-1}]')", errorText: "line"},
	} {
		t.Run(test.name, func(t *testing.T) {
			pythonTrustFixture(t)
			root := pythonFixture(t, "")
			rule := Rule{Code: "TST-001", Check: Check{Type: "python", Script: test.source}}
			plan := pythonFixturePlan(t, root, test.source, rule)
			if err := TrustManifest(plan); err != nil {
				t.Fatal(err)
			}
			findings, err := RunPython(context.Background(), plan, PythonContext{Repository: Target{Path: root}, Rule: rule})
			if test.errorText == "" {
				if err != nil || len(findings) != 0 {
					t.Fatalf("empty findings returned %+v and %v", findings, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.errorText) {
				t.Fatalf("got %v, want an error containing %q", err, test.errorText)
			}
		})
	}
}

func TestPythonTimeoutAndMissingInterpreter(t *testing.T) {
	pythonRequired(t)
	pythonTrustFixture(t)
	root := pythonFixture(t, "")
	source := "import time; time.sleep(60)"
	rule := Rule{Code: "TST-001", Check: Check{Type: "python", Script: source}}
	plan := pythonFixturePlan(t, root, source, rule)
	if err := TrustManifest(plan); err != nil {
		t.Fatal(err)
	}
	input := PythonContext{Repository: Target{Path: root}, Rule: rule}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := RunPython(ctx, plan, input); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := RunPython(context.Background(), plan, input); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("expected missing interpreter, got %v", err)
	}
}

func TestPythonScriptMustRemainInsideManifestDirectory(t *testing.T) {
	outside := pythonFixture(t, "print('[]')")
	root := pythonFixture(t, "")
	if err := os.Symlink(filepath.Join(outside, "check.py"), filepath.Join(root, "check.py")); err != nil {
		t.Fatal(err)
	}
	rule := Rule{Code: "TST-001", Check: Check{Type: "python", Path: "check.py"}}
	if _, err := loadPythonPlan("sample", filepath.Join(root, "rules.yaml"), []byte("manifest"), []Rule{rule}); err == nil {
		t.Fatal("accepted a symlink outside the manifest directory")
	}
}
