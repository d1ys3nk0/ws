package verify

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
)

// ValidateCheck validates the parameters of a declarative check.
func ValidateCheck(c Check) error {
	allowed := map[string]string{
		"paths-exist": "kind paths exclude", "paths-absent": "paths exclude",
		"filename": "pattern path paths include exclude", "path": "pattern path paths include exclude",
		"file-content": "pattern path paths include exclude", "file-contains-lines": "lines path paths include exclude",
		"git-tracked": "paths exclude", "git-untracked": "paths exclude", "git-ignored": "paths exclude",
		"repository-path": "pattern", "python": "path script",
	}
	fields, ok := allowed[c.Type]
	if !ok {
		return fmt.Errorf("unsupported check %q", c.Type)
	}
	has := func(name string) bool { return strings.Contains(" "+fields+" ", " "+name+" ") }
	for name, present := range map[string]bool{"kind": c.Kind != "", "pattern": c.Pattern != "", "path": c.Path != "", "script": c.Script != "", "paths": len(c.Paths) > 0, "include": len(c.Include) > 0, "exclude": len(c.Exclude) > 0, "lines": len(c.Lines) > 0} {
		if present && !has(name) {
			return fmt.Errorf("%s does not allow %s", c.Type, name)
		}
	}
	switch c.Type {
	case "python":
		if (c.Path == "") == (c.Script == "") {
			return fmt.Errorf("python requires exactly one of path or script")
		}
		if c.Path != "" && (hasMeta(c.Path) || !validRelative(c.Path)) {
			return fmt.Errorf("invalid python path %q", c.Path)
		}
		return nil
	case "paths-exist":
		if c.Kind != "file" && c.Kind != "directory" {
			return fmt.Errorf("paths-exist requires kind file or directory")
		}
		if len(c.Paths) == 0 {
			return fmt.Errorf("paths-exist requires paths")
		}
	case "paths-absent", "git-tracked", "git-untracked", "git-ignored":
		if len(c.Paths) == 0 {
			return fmt.Errorf("%s requires paths", c.Type)
		}
	case "filename", "path", "file-content", "repository-path":
		if c.Pattern == "" {
			return fmt.Errorf("%s requires pattern", c.Type)
		}
		if _, err := regexp.Compile(c.Pattern); err != nil {
			return fmt.Errorf("invalid pattern: %w", err)
		}
	case "file-contains-lines":
		if len(c.Lines) == 0 {
			return fmt.Errorf("file-contains-lines requires lines")
		}
	default:
		return fmt.Errorf("unsupported declarative check %q", c.Type)
	}
	for _, p := range append(append(append([]string{}, c.Paths...), c.Include...), c.Exclude...) {
		if err := validGlob(p); err != nil {
			return err
		}
	}
	if c.Path != "" {
		if err := validGlob(c.Path); err != nil {
			return err
		}
	}
	return nil
}
func validGlob(p string) error {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return fmt.Errorf("invalid relative pattern %q", p)
	}
	for _, s := range strings.Split(p, "/") {
		if s == "" || s == "." || s == ".." {
			return fmt.Errorf("invalid relative pattern %q", p)
		}
		if s != "**" {
			if _, err := path.Match(s, ""); err != nil {
				return fmt.Errorf("invalid pattern %q: %w", p, err)
			}
		}
	}
	return nil
}
func matchGlob(pattern, name string) bool {
	var match func([]string, []string) bool
	match = func(p, n []string) bool {
		if len(p) == 0 {
			return len(n) == 0
		}
		if p[0] == "**" {
			return match(p[1:], n) || (len(n) > 0 && match(p, n[1:]))
		}
		if len(n) == 0 {
			return false
		}
		ok, _ := path.Match(p[0], n[0])
		return ok && match(p[1:], n[1:])
	}
	return match(strings.Split(pattern, "/"), strings.Split(name, "/"))
}
func matches(patterns []string, name string) bool {
	for _, p := range patterns {
		if matchGlob(p, name) {
			return true
		}
	}
	return false
}
func hasMeta(p string) bool { return strings.ContainsAny(p, "*?[") }

// RunCheck executes a validated check against one repository.
func RunCheck(c Check, target Target) ([]Finding, error) {
	if err := ValidateCheck(c); err != nil {
		return nil, err
	}
	info, err := os.Lstat(target.Path)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("target is not a directory: %s", target.Path)
	}
	var findings []Finding
	add := func(p, m string) { findings = append(findings, Finding{Path: p, Message: m}) }
	if c.Type == "repository-path" {
		if !regexp.MustCompile(c.Pattern).MatchString(target.RelativePath) {
			add(".", "repository path does not match pattern")
		}
		return findings, nil
	}
	var entries []string
	err = nil
	if c.Type != "git-tracked" && c.Type != "git-untracked" {
		err = filepath.WalkDir(target.Path, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == target.Path {
				return nil
			}
			rel, e := filepath.Rel(target.Path, p)
			if e != nil {
				return e
			}
			rel = filepath.ToSlash(rel)
			for _, boundary := range target.Boundaries {
				if rel == boundary {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
			}
			if d.Type()&os.ModeSymlink != 0 {
				entries = append(entries, rel)
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				if _, e := os.Lstat(filepath.Join(p, ".git")); e == nil {
					return filepath.SkipDir
				} else if !os.IsNotExist(e) {
					return e
				}
			}
			entries = append(entries, rel)
			return nil
		})
	}
	if err != nil {
		return nil, err
	}
	sort.Strings(entries)
	selected := func(patterns []string) []string {
		var out []string
		for _, p := range entries {
			if matches(patterns, p) && !matches(c.Exclude, p) {
				out = append(out, p)
			}
		}
		return out
	}
	patterns := c.Include
	if len(patterns) == 0 {
		patterns = c.Paths
	}
	if len(patterns) == 0 && c.Path != "" {
		patterns = []string{c.Path}
	}
	switch c.Type {
	case "paths-exist":
		for _, p := range c.Paths {
			found := false
			for _, name := range selected([]string{p}) {
				info, e := os.Lstat(filepath.Join(target.Path, filepath.FromSlash(name)))
				if e != nil {
					return nil, e
				}
				if (c.Kind == "file" && info.Mode().IsRegular()) || (c.Kind == "directory" && info.IsDir()) {
					found = true
					break
				}
			}
			if !found {
				add(p, "required "+c.Kind+" is missing")
			}
		}
	case "paths-absent":
		for _, p := range selected(c.Paths) {
			add(p, "path must be absent")
		}
	case "filename", "path", "file-content", "file-contains-lines":
		if len(patterns) == 0 {
			patterns = []string{"**"}
		}
		re := (*regexp.Regexp)(nil)
		if c.Pattern != "" {
			re = regexp.MustCompile(c.Pattern)
		}
		for _, p := range selected(patterns) {
			info, e := os.Lstat(filepath.Join(target.Path, filepath.FromSlash(p)))
			if e != nil {
				return nil, e
			}
			if !info.Mode().IsRegular() {
				continue
			}
			switch c.Type {
			case "filename":
				if !re.MatchString(path.Base(p)) {
					add(p, "filename does not match pattern")
				}
			case "path":
				if !re.MatchString(p) {
					add(p, "path does not match pattern")
				}
			case "file-content", "file-contains-lines":
				root, e := os.OpenRoot(target.Path)
				if e != nil {
					return nil, e
				}
				f, e := root.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
				if e != nil {
					root.Close()
					return nil, e
				}
				stat, e := f.Stat()
				if e != nil || !stat.Mode().IsRegular() {
					f.Close()
					root.Close()
					return nil, fmt.Errorf("not a regular file: %s", p)
				}
				b, e := io.ReadAll(f)
				f.Close()
				root.Close()
				if e != nil {
					return nil, e
				}
				if c.Type == "file-content" {
					if !re.Match(b) {
						add(p, "file content does not match pattern")
					}
				} else {
					lines := map[string]bool{}
					s := bufio.NewScanner(strings.NewReader(string(b)))
					for s.Scan() {
						lines[s.Text()] = true
					}
					if e := s.Err(); e != nil {
						return nil, e
					}
					for _, line := range c.Lines {
						if !lines[line] {
							add(p, "required line is missing: "+line)
						}
					}
				}
			}
		}
	case "git-tracked", "git-untracked":
		cmd, err := gitCommand(target.Path, "ls-files", "-z")
		if err != nil {
			return nil, err
		}
		output, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git index inspection: %w", err)
		}
		var tracked []string
		for _, name := range strings.Split(string(output), "\x00") {
			if name == "" {
				continue
			}
			if !matches(c.Exclude, name) {
				tracked = append(tracked, name)
			}
		}
		for _, pattern := range c.Paths {
			found := false
			for _, name := range tracked {
				if matchGlob(pattern, name) {
					found = true
					if c.Type == "git-untracked" {
						add(name, "git state does not satisfy git-untracked")
					}
				}
			}
			if c.Type == "git-tracked" && !found {
				add(pattern, "git state does not satisfy git-tracked")
			}
		}
	case "git-ignored":
		for _, pattern := range c.Paths {
			names := selected([]string{pattern})
			if !hasMeta(pattern) && len(names) == 0 && !matches(c.Exclude, pattern) {
				blocked := false
				for _, boundary := range target.Boundaries {
					if pattern == boundary || strings.HasPrefix(pattern, boundary+"/") {
						blocked = true
						break
					}
				}
				if !blocked {
					names = []string{pattern}
				}
			}
			for _, p := range names {
				cmd, err := gitCommand(target.Path, "check-ignore", "-q", "--", p)
				if err != nil {
					return nil, err
				}
				e := cmd.Run()
				status := 0
				if e != nil {
					if x, ok := e.(*exec.ExitError); ok {
						status = x.ExitCode()
					} else {
						return nil, e
					}
				}
				if status != 0 && status != 1 {
					return nil, fmt.Errorf("git ignore inspection failed for %s", p)
				}
				if status != 0 {
					add(p, "git state does not satisfy git-ignored")
				}
			}
		}
	}
	return findings, nil
}

func gitCommand(dir string, args ...string) (*exec.Cmd, error) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return nil, fmt.Errorf("target has no Git repository: %w", err)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	return cmd, nil
}
