package verify

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInvalidCheck(t *testing.T) {
	for _, c := range []Check{{Type: "filename", Pattern: "["}, {Type: "paths-exist", Kind: "file", Paths: []string{"../outside"}}, {Type: "paths-exist", Kind: "bogus", Paths: []string{"x"}}} {
		if ValidateCheck(c) == nil {
			t.Fatalf("accepted invalid check: %+v", c)
		}
	}
}
func TestDeclarativeChecks(t *testing.T) {
	dir := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		name := filepath.Join(dir, p)
		if e := os.MkdirAll(filepath.Dir(name), 0755); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(name, []byte(s), 0644); e != nil {
			t.Fatal(e)
		}
	}
	write("docs/good.md", "alpha\nbeta\n")
	write("docs/nested/Bad.md", "wrong\n")
	write(".gitignore", "ignored\n")
	write("ignored", "x")
	write("boundary/Bad.md", "outside\n")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("git: %v: %s", e, b)
		}
	}
	git("init", "-q")
	git("add", "docs/good.md", ".gitignore")
	target := Target{Path: dir, RelativePath: "repositories/app", Boundaries: []string{"boundary"}}
	cases := []struct {
		name string
		c    Check
		want int
	}{
		{"exist pass", Check{Type: "paths-exist", Kind: "file", Paths: []string{"docs/good.md"}}, 0}, {"exist fail", Check{Type: "paths-exist", Kind: "directory", Paths: []string{"missing"}}, 1},
		{"absent pass", Check{Type: "paths-absent", Paths: []string{"nope"}}, 0}, {"absent fail", Check{Type: "paths-absent", Paths: []string{"docs/**/Bad.md"}}, 1},
		{"filename pass exclusions and boundary", Check{Type: "filename", Pattern: `^[a-z.]+$`, Include: []string{"**/*.md"}, Exclude: []string{"docs/nested/**"}}, 0}, {"filename fail", Check{Type: "filename", Pattern: `^[a-z.]+$`, Include: []string{"**/*.md"}}, 1},
		{"path pass", Check{Type: "path", Pattern: `^docs/`, Include: []string{"**/*.md"}}, 0}, {"path fail", Check{Type: "path", Pattern: `^other/`, Include: []string{"docs/good.md"}}, 1},
		{"lines pass", Check{Type: "file-contains-lines", Paths: []string{"docs/good.md"}, Lines: []string{"alpha"}}, 0}, {"lines fail", Check{Type: "file-contains-lines", Paths: []string{"docs/good.md"}, Lines: []string{"alp"}}, 1},
		{"content pass", Check{Type: "file-content", Paths: []string{"docs/good.md"}, Pattern: "alpha"}, 0}, {"content fail", Check{Type: "file-content", Paths: []string{"docs/good.md"}, Pattern: "gamma"}, 1},
		{"tracked pass", Check{Type: "git-tracked", Paths: []string{"docs/good.md"}}, 0}, {"tracked fail", Check{Type: "git-tracked", Paths: []string{"docs/nested/Bad.md"}}, 1},
		{"untracked pass", Check{Type: "git-untracked", Paths: []string{"docs/nested/Bad.md"}}, 0}, {"untracked fail", Check{Type: "git-untracked", Paths: []string{"docs/good.md"}}, 1},
		{"ignored pass", Check{Type: "git-ignored", Paths: []string{"ignored"}}, 0}, {"ignored fail", Check{Type: "git-ignored", Paths: []string{"docs/nested/Bad.md"}}, 1},
		{"repository pass", Check{Type: "repository-path", Pattern: `^repositories/[^/]+$`}, 0}, {"repository fail", Check{Type: "repository-path", Pattern: `^elsewhere/`}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, e := RunCheck(tc.c, target)
			if e != nil {
				t.Fatal(e)
			}
			if len(got) != tc.want {
				t.Fatalf("got %+v, want %d findings", got, tc.want)
			}
		})
	}
}

func TestDeletedTrackedPathStillAppearsInIndex(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = dir
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("init: %v: %s", e, b)
	}
	if e := os.WriteFile(filepath.Join(dir, "tracked"), []byte("x"), 0644); e != nil {
		t.Fatal(e)
	}
	cmd = exec.Command("git", "add", "tracked")
	cmd.Dir = dir
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("add: %v: %s", e, b)
	}
	if e := os.Remove(filepath.Join(dir, "tracked")); e != nil {
		t.Fatal(e)
	}
	findings, e := RunCheck(Check{Type: "git-untracked", Paths: []string{"**"}}, Target{Path: dir})
	if e != nil {
		t.Fatal(e)
	}
	if len(findings) != 1 || findings[0].Path != "tracked" {
		t.Fatalf("index entry omitted: %+v", findings)
	}
}

func TestAbsentDetectsSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink("missing", filepath.Join(root, "forbidden")); err != nil {
		t.Fatal(err)
	}
	findings, err := RunCheck(Check{Type: "paths-absent", Paths: []string{"forbidden"}}, Target{Path: root})
	if err != nil || len(findings) != 1 {
		t.Fatalf("findings=%v err=%v", findings, err)
	}
}

func TestGitIndexIncludesRegisteredChild(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"add", "repositories/child/file"}} {
		if args[0] == "add" {
			os.MkdirAll(filepath.Join(dir, "repositories/child"), 0755)
			os.WriteFile(filepath.Join(dir, "repositories/child/file"), []byte("x"), 0644)
		}
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("%s: %v", b, e)
		}
	}
	got, err := RunCheck(Check{Type: "git-untracked", Paths: []string{"repositories/**"}}, Target{Path: dir, Boundaries: []string{"repositories/child"}})
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
}
func TestGitDoesNotDiscoverParentRepository(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "child")
	os.Mkdir(child, 0755)
	if _, err := RunCheck(Check{Type: "git-tracked", Paths: []string{"x"}}, Target{Path: child}); err == nil {
		t.Fatal("accepted parent repository")
	}
}

func TestCheckRejectsSymlinkRoot(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if _, err := RunCheck(Check{Type: "paths-exist", Kind: "file", Paths: []string{"x"}}, Target{Path: link}); err == nil {
		t.Fatal("accepted symlink target")
	}
}
