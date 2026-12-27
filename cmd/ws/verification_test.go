package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/d1ys3nk0/ws/internal/verify"
)

func TestVerifyCLIReportsFindingsAndUnavailable(t *testing.T) {
	root := cliWorkspace(t)
	cfg := "version: 1\nroot:\n  trunk: main\nchildren:\n  - name: child\n    path: repositories/child\n    url: example\n    trunk: main\nrules:\n  - name: sample\n    path: rules.yaml\n"
	manifest := "version: 1\nname: sample\nprefix: ABC\nrules:\n  - code: ABC-001\n    slug: required\n    description: Required file\n    scope: root\n    check:\n      type: paths-exist\n      kind: file\n      paths: [required]\n"
	for name, data := range map[string]string{"workspace.yml": cfg, "rules.yaml": manifest} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	result, err := runJSON[verify.Result](t, "--workspace", root, "verify", "--json")
	if err == nil || len(result.Findings) != 1 || len(result.Unavailable) != 1 {
		t.Fatalf("result %+v, error %v", result, err)
	}
	result, err = runJSON[verify.Result](t, "--workspace", root, "verify", "--json", "--except", "child")
	if err == nil || len(result.Findings) != 1 || len(result.Unselected) != 1 || len(result.Unavailable) != 0 {
		t.Fatalf("result %+v, error %v", result, err)
	}
	if err := os.WriteFile(filepath.Join(root, "required"), []byte("ok"), 0644); err != nil {
		t.Fatal(err)
	}
	result, err = runJSON[verify.Result](t, "--workspace", root, "verify", "--json", "--except", "child")
	if err != nil || len(result.Findings) != 0 {
		t.Fatalf("result %+v, error %v", result, err)
	}
	out, err := runOutput(t, "--workspace", root, "rules", "ABC-001")
	if err != nil || !strings.Contains(out, "ABC-001") {
		t.Fatalf("%q %v", out, err)
	}
}
func TestVerifyMissingConfigurationIsExplicit(t *testing.T) {
	root := cliWorkspace(t)
	_, err := runOutput(t, "--workspace", root, "verify")
	if err == nil || !strings.Contains(err.Error(), "no rule sets configured") {
		t.Fatalf("%v", err)
	}
}

func TestRevokeWithoutManifestAndVerifyParseFailure(t *testing.T) {
	root := cliWorkspace(t)
	if err := os.WriteFile(filepath.Join(root, "workspace.yml"), []byte("version: 1\nroot:\n  trunk: main\nchildren: []\nrules:\n  - name: sample\n    path: missing.yaml\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := runOutput(t, "--workspace", root, "rules", "revoke", "sample"); err != nil {
		t.Fatalf("revoke missing manifest: %v", err)
	}
	if got := runMain([]string{"--workspace", root, "verify", "--no-such-option"}); got != 2 {
		t.Fatalf("exit %d, want 2", got)
	}
}

func TestTrustDisplayQuotesControlCharacters(t *testing.T) {
	root := cliWorkspace(t)
	name := "rules\nforged.yaml"
	config := "version: 1\nroot:\n  trunk: main\nchildren: []\nrules:\n  - name: sample\n    path: \"rules\\nforged.yaml\"\n"
	manifest := "version: 1\nname: sample\nprefix: ABC\nrules:\n  - code: ABC-001\n    slug: required\n    description: Required file\n    scope: root\n    check:\n      type: paths-exist\n      kind: file\n      paths: [required]\n"
	if err := os.WriteFile(filepath.Join(root, "workspace.yml"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	oldTerminal, oldInput := stdinIsTerminal, commandInput
	stdinIsTerminal = func() bool { return true }
	commandInput = strings.NewReader("n\n")
	defer func() { stdinIsTerminal = oldTerminal; commandInput = oldInput }()
	_, stderr, _ := runCapturedOutput(t, "--workspace", root, "rules", "trust", "sample")
	if !strings.Contains(stderr, `rules\nforged.yaml`) || strings.Contains(stderr, "rules\nforged.yaml") {
		t.Fatalf("unescaped trust display %q", stderr)
	}
}
