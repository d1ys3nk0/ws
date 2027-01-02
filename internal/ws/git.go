package ws

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func git(dir string, args ...string) (string, error) {
	out, err := gitRaw(dir, args...)
	return strings.TrimSpace(out), err
}

// gitRaw preserves NUL-delimited path output, including leading whitespace.
func gitRaw(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var out, errout bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errout
	if e := cmd.Run(); e != nil {
		publicArgs := make([]string, len(args))
		stderr := strings.TrimSpace(errout.String())
		for i, arg := range args {
			publicArgs[i] = publicGitURL(arg)
			if publicArgs[i] != arg {
				stderr = strings.ReplaceAll(stderr, arg, publicArgs[i])
			}
		}
		return "", fmt.Errorf("%s: %w", redactURLCredentials(fmt.Sprintf("git %s in %s: %s", strings.Join(publicArgs, " "), dir, stderr)), e)
	}
	return out.String(), nil
}

func clean(path string) error {
	for _, p := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply"} {
		v, e := git(path, "rev-parse", "--git-path", p)
		if e == nil {
			if !filepath.IsAbs(v) {
				v = filepath.Join(path, v)
			}
			if _, e = os.Stat(v); e == nil {
				return failure("interruption", "", fmt.Errorf("unfinished Git operation in %s; resolve it before retry", path))
			}
		}
	}
	s, e := git(path, "status", "--porcelain", "--untracked-files=all")
	if e != nil {
		return e
	}
	if s != "" {
		return failure("preflight", "", fmt.Errorf("dirty checkout %s; commit or preserve changes before retry", path))
	}

	return nil
}
func head(path string) (string, error)   { return git(path, "rev-parse", "HEAD") }
func branch(path string) (string, error) { return git(path, "symbolic-ref", "--short", "HEAD") }
func ancestor(path, a, b string) bool {
	_, e := git(path, "merge-base", "--is-ancestor", a, b)
	return e == nil
}
func discover(start string) (string, error) {
	p, e := filepath.Abs(start)
	if e != nil {
		return "", e
	}
	p, e = filepath.EvalSymlinks(p)
	if e != nil {
		return "", e
	}
	for {
		if _, e := os.Stat(filepath.Join(p, "workspace.yml")); e == nil {
			top, e := git(p, "rev-parse", "--show-toplevel")
			if e != nil {
				return "", e
			}
			if top != p {
				return "", fmt.Errorf("workspace.yml must be at Git root")
			}
			return p, nil
		}
		next := filepath.Dir(p)
		if next == p {
			return "", fmt.Errorf("workspace.yml not found above %s", start)
		}
		p = next
	}
}
func commonDir(root string) (string, error) {
	p, e := git(root, "rev-parse", "--git-common-dir")
	if e != nil {
		return "", e
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	return filepath.Clean(p), nil
}
func originRoot(root string) (string, error) {
	common, e := commonDir(root)
	if e != nil {
		return "", e
	}
	if filepath.Base(common) != ".git" {
		return "", fmt.Errorf("workspace requires a non-bare primary checkout")
	}
	return filepath.Dir(common), nil
}
func validateOrigin(path string, r Repository) error {
	return validateOriginFrom(path, r, "")
}

func validateOriginFrom(path string, r Repository, sourceDir string) error {
	if err := validateCheckoutRoot(path, r.Name); err != nil {
		return err
	}
	return validateOriginURL(path, r, sourceDir)
}

func validateCheckoutRoot(path, name string) error {
	top, e := git(path, "rev-parse", "--show-toplevel")
	if e != nil {
		return e
	}
	actual, e := filepath.EvalSymlinks(path)
	if e != nil {
		return e
	}
	if top != actual {
		return fmt.Errorf("repository %s: path is not a Git checkout root", name)
	}
	return nil
}

func validateOriginURL(path string, r Repository, sourceDir string) error {
	u, e := git(path, "remote", "get-url", "origin")
	if e != nil {
		return e
	}
	if u != r.URL && !sameRelativeOrigin(sourceDir, r.URL, u) {
		return fmt.Errorf("repository %s: origin mismatch: got %q, expected %q", r.Name, publicGitURL(u), publicGitURL(r.URL))
	}
	return nil
}

func sameRelativeOrigin(sourceDir, expected, actual string) bool {
	first, _, _ := strings.Cut(expected, "/")
	if sourceDir == "" || !filepath.IsAbs(actual) || filepath.IsAbs(expected) || strings.Contains(first, ":") || strings.Contains(expected, "://") {
		return false
	}
	expectedPath := sourceDir + string(filepath.Separator) + expected
	if actual == expectedPath {
		return true
	}
	expectedPath, err := filepath.EvalSymlinks(expectedPath)
	if err != nil {
		return false
	}
	actualPath, err := filepath.EvalSymlinks(actual)
	return err == nil && actualPath == expectedPath
}
