package ws

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/d1ys3nk0/ws/internal/verify"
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

func TestVerificationRejectsWrongManagedRootBranch(t *testing.T) {
	e := fixture(t, 0)
	m, err := e.Create("verify-custody")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(m.Workspace, "workspace.yml")
	b, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, []byte("\nrules:\n  - name: local\n    path: rules.yaml\n")...)
	if err = os.WriteFile(config, b, 0644); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(m.Workspace, "rules.yaml"), "version: 1\nname: local\nprefix: LOC\nrules:\n  - code: LOC-001\n    slug: file\n    description: File exists\n    scope: root\n    check:\n      type: paths-exist\n      kind: file\n      paths: [readme]\n")
	mustGit(t, m.Workspace, "checkout", "-b", "wrong-branch")
	_, _, _, selected, _, err := e.VerificationContext(m.Workspace, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if selected[0].Available {
		t.Fatal("accepted managed root with wrong branch")
	}
}

func TestManagedExplicitUnselectedChildIsUnavailable(t *testing.T) {
	e := fixture(t, 2)
	m, err := e.CreateSelected("verify-partial", "repo0", "")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(m.Workspace, "workspace.yml")
	b, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, []byte("\nrules:\n  - name: local\n    path: rules.yaml\n")...)
	if err = os.WriteFile(config, b, 0644); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(m.Workspace, "rules.yaml"), "version: 1\nname: local\nprefix: LOC\nrules:\n  - code: LOC-001\n    slug: file\n    description: File exists\n    scope: root\n    check:\n      type: paths-exist\n      kind: file\n      paths: [readme]\n")
	_, _, _, selected, _, err := e.VerificationContext(m.Workspace, "repo1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 || selected[1].Name != "repo1" || selected[1].Available {
		t.Fatalf("explicit target omitted or available: %+v", selected)
	}
	_, _, _, selected, _, err = e.VerificationContext(m.Workspace, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 2 || selected[1].Name != "repo0" {
		t.Fatalf("default selection: %+v", selected)
	}
}

func TestVerificationChecksExternalRootCustody(t *testing.T) {
	e := fixture(t, 0)
	external := filepath.Join(filepath.Dir(e.Root), "external-root")
	mustGit(t, e.Root, "worktree", "add", "--detach", external, "HEAD")
	m, err := e.CreateExisting("external-check", external, "", "")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(external, "workspace.yml")
	b, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, []byte("\nrules:\n  - name: local\n    path: rules.yaml\n")...)
	if err = os.WriteFile(config, b, 0644); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(external, "rules.yaml"), "version: 1\nname: local\nprefix: LOC\nrules:\n  - code: LOC-001\n    slug: file\n    description: File exists\n    scope: root\n    check:\n      type: paths-exist\n      kind: file\n      paths: [readme]\n")
	_, _, _, selected, _, err := e.VerificationContext(m.Workspace, "", "")
	if err != nil || !selected[0].Available {
		t.Fatalf("valid external root: %+v %v", selected, err)
	}
	mustGit(t, external, "checkout", "-b", "wrong-external")
	_, _, _, selected, _, err = e.VerificationContext(m.Workspace, "", "")
	if err != nil || selected[0].Available {
		t.Fatalf("wrong branch: %+v %v", selected, err)
	}
}

func TestVerificationSkipsManagedWorktreeContainerFromCanonicalRoot(t *testing.T) {
	e := fixture(t, 0)
	config := filepath.Join(e.Root, "workspace.yml")
	b, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	put(t, config, string(b)+"\nrules:\n  - name: local\n    path: rules.yaml\n")
	put(t, filepath.Join(e.Root, "rules.yaml"), "version: 1\nname: local\nprefix: LOC\nrules:\n  - code: LOC-001\n    slug: file\n    description: No worktree container\n    scope: root\n    check:\n      type: paths-absent\n      paths: [.wt]\n")
	mustGit(t, e.Root, "add", "--", "workspace.yml", "rules.yaml")
	mustGit(t, e.Root, "commit", "-m", "configure verification")
	if _, err := e.Create("verify-boundary"); err != nil {
		t.Fatal(err)
	}
	_, manifests, _, selected, _, err := e.VerificationContext(e.Root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	findings, err := verify.RunCheck(manifests[0].Rules[0].Check, selected[0])
	if err != nil || len(findings) != 0 {
		t.Fatalf("canonical verification visited managed state: %+v, %v", findings, err)
	}
}
