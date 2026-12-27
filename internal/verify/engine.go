package verify

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
)

// Run evaluates the selected rules against the selected targets.
func Run(ctx context.Context, req Request) (Result, error) {
	result := Result{Findings: []Diagnostic{}, Exceptions: []Diagnostic{}, Unavailable: []Target{}, Unselected: []Target{}, Errors: []string{}}
	if len(req.Manifests) == 0 {
		return result, fmt.Errorf("no rule sets configured")
	}
	rules := map[string]bool{}
	prefixes := map[string]bool{}
	for _, m := range req.Manifests {
		prefixes[m.Prefix] = true
		for _, r := range m.Rules {
			rules[r.Code] = true
		}
	}
	for _, s := range append(append([]string{}, req.Select...), req.Ignore...) {
		if !rules[s] && !prefixes[s] {
			return result, fmt.Errorf("unknown rule selector %q", s)
		}
	}
	for _, e := range req.Exceptions {
		if !rules[e.Code] || strings.TrimSpace(e.Reason) == "" || !validRelative(e.Path) {
			return result, fmt.Errorf("invalid exception for %q at %q", e.Code, e.Path)
		}
	}
	selected := map[string]bool{}
	for _, t := range req.Selected {
		selected[t.Name] = true
		if !t.Available {
			result.Unavailable = append(result.Unavailable, t)
		}
	}
	for _, t := range req.Repositories {
		if !selected[t.Name] {
			result.Unselected = append(result.Unselected, t)
		}
	}
	for _, m := range req.Manifests {
		for _, rule := range m.Rules {
			if len(req.Select) > 0 && !matchesSelector(req.Select, rule.Code, m.Prefix) || matchesSelector(req.Ignore, rule.Code, m.Prefix) {
				continue
			}
			for _, target := range req.Selected {
				if !target.Available || rule.Scope == "root" && !target.Root || rule.Scope == "children" && target.Root {
					continue
				}
				result.Evaluated++
				var findings []Finding
				var err error
				if rule.Check.Type == "python" {
					findings, err = RunPython(ctx, m.plan, PythonContext{Version: 1, WorkspaceRoot: req.WorkspaceRoot, Repositories: req.Repositories, Selected: req.Selected, Repository: target, Rule: rule})
				} else {
					findings, err = RunCheck(rule.Check, target)
				}
				if err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("%s (%s): %v", rule.Code, target.Name, err))
					continue
				}
				for _, f := range findings {
					if f.Path != "" && !validRelative(f.Path) {
						result.Errors = append(result.Errors, fmt.Sprintf("%s (%s): invalid finding path %q", rule.Code, target.Name, f.Path))
						continue
					}
					d := Diagnostic{Code: rule.Code, Severity: rule.Severity, Repository: target.Name, Finding: f}
					workspacePath := path.Join(target.RelativePath, f.Path)
					excepted := false
					for _, e := range req.Exceptions {
						if e.Code == rule.Code && e.Path == workspacePath {
							excepted = true
							break
						}
					}
					if excepted {
						result.Exceptions = append(result.Exceptions, d)
					} else {
						result.Findings = append(result.Findings, d)
					}
				}
			}
		}
	}
	sort.Slice(result.Findings, func(i, j int) bool { return diagnosticKey(result.Findings[i]) < diagnosticKey(result.Findings[j]) })
	sort.Slice(result.Exceptions, func(i, j int) bool { return diagnosticKey(result.Exceptions[i]) < diagnosticKey(result.Exceptions[j]) })
	sort.Slice(result.Unavailable, func(i, j int) bool { return result.Unavailable[i].Name < result.Unavailable[j].Name })
	sort.Slice(result.Unselected, func(i, j int) bool { return result.Unselected[i].Name < result.Unselected[j].Name })
	sort.Strings(result.Errors)
	return result, nil
}
func matchesSelector(ss []string, code, prefix string) bool {
	for _, s := range ss {
		if s == code || s == prefix {
			return true
		}
	}
	return false
}
func validRelative(p string) bool {
	return p != "" && !strings.Contains(p, "\\") && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}
func diagnosticKey(d Diagnostic) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%09d\x00%09d\x00%s", d.Code, d.Repository, d.Path, d.Line, d.Column, d.Message)
}
