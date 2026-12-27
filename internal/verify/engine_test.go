package verify

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestManifestRejectsDuplicateSlugs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rules.yaml")
	data := `version: 1
name: example
prefix: EXM
rules:
  - code: EXM-001
    slug: duplicate
    description: First
    scope: root
    check: {type: paths-exist, paths: [one], kind: file}
  - code: EXM-002
    slug: duplicate
    description: Second
    scope: root
    check: {type: paths-exist, paths: [two], kind: file}
`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifests([]ManifestRef{{Name: "example", Path: p}}); err == nil {
		t.Fatal("duplicate slug accepted")
	}
}

func TestRunReportsExceptionsAndUnavailableTargets(t *testing.T) {
	root := t.TempDir()
	m := Manifest{Prefix: "EXM", Rules: []Rule{{Code: "EXM-001", Scope: "all", Severity: "error", Check: Check{Type: "paths-exist", Kind: "file", Paths: []string{"required"}}}}}
	rootTarget := Target{Name: "root", Path: root, RelativePath: ".", Root: true, Available: true}
	missing := Target{Name: "child", Path: filepath.Join(root, "child"), RelativePath: "child"}
	unselected := Target{Name: "other", RelativePath: "other"}
	result, err := Run(context.Background(), Request{WorkspaceRoot: root, Manifests: []Manifest{m}, Repositories: []Target{rootTarget, missing, unselected}, Selected: []Target{rootTarget, missing}, Exceptions: []Exception{{Code: "EXM-001", Path: "required", Reason: "historic"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Findings) != 0 || len(result.Exceptions) != 1 || len(result.Unavailable) != 1 || len(result.Unselected) != 1 || result.Evaluated != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestRepositoryPathExceptionUsesWorkspacePathOnce(t *testing.T) {
	root := t.TempDir()
	target := Target{Name: "child", Path: root, RelativePath: "repositories/child", Available: true}
	m := Manifest{Prefix: "EXM", Rules: []Rule{{Code: "EXM-001", Severity: "error", Scope: "children", Check: Check{Type: "repository-path", Pattern: "^elsewhere"}}}}
	r, err := Run(context.Background(), Request{Manifests: []Manifest{m}, Selected: []Target{target}, Exceptions: []Exception{{Code: "EXM-001", Path: "repositories/child", Reason: "allowed"}}})
	if err != nil || len(r.Exceptions) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestManifestRejectsPresentEmptyCheckParameter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rules.yaml")
	data := `version: 1
name: example
prefix: EXM
rules:
  - code: EXM-001
    slug: python
    description: Example
    scope: root
    check:
      type: python
      path: ""
      script: "print('[]')"
`
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifests([]ManifestRef{{Name: "example", Path: p}}); err == nil {
		t.Fatal("accepted empty path")
	}
}
