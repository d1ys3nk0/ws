package ws

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerificationUsesManagedWorktreePolicyAndRegistry(t *testing.T) {
	e := fixture(t, 2)
	m, err := e.Create("verify-test")
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(m.Workspace, "workspace.yml")
	b, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, []byte("\nrules:\n  - name: local\n    path: rules.yaml\n")...)
	if err = os.WriteFile(configPath, b, 0644); err != nil {
		t.Fatal(err)
	}
	rules := "version: 1\nname: local\nprefix: LOC\nrules:\n  - code: LOC-001\n    slug: file\n    description: File exists\n    scope: root\n    check:\n      type: paths-exist\n      kind: file\n      paths: [readme]\n"
	if err = os.WriteFile(filepath.Join(m.Workspace, "rules.yaml"), []byte(rules), 0644); err != nil {
		t.Fatal(err)
	}
	root, manifests, registry, selected, _, err := e.VerificationContext(m.Workspace, "repo0", "")
	if err != nil {
		t.Fatal(err)
	}
	if root != m.Workspace || len(manifests) != 1 || len(registry) != 3 || len(selected) != 2 || selected[1].Name != "repo0" || !selected[1].Available {
		t.Fatalf("root=%s manifests=%+v registry=%+v selected=%+v", root, manifests, registry, selected)
	}
	if !strings.HasPrefix(manifests[0].Path, m.Workspace+string(filepath.Separator)) {
		t.Fatalf("manifest from wrong worktree: %s", manifests[0].Path)
	}
	if len(e.ConfigurationDrift(m)) != 0 {
		t.Fatal("rule configuration affected lifecycle drift")
	}
}
