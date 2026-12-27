package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/d1ys3nk0/ws/internal/verify"
	"github.com/d1ys3nk0/ws/internal/ws"
)

type verificationExit struct{ code int }

func (e verificationExit) Error() string { return "verification did not complete successfully" }
func splitSelectors(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}
func runVerification(e *ws.Engine, cwd, command, arg string, o options) error {
	if command == "rules" && arg == "revoke" {
		if !regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`).MatchString(o.ruleActionName) {
			return verificationExitMessage{fmt.Errorf("invalid rule set name %q", o.ruleActionName)}
		}
		return verify.RevokeManifest(o.ruleActionName)
	}
	root, manifests, registry, selected, exceptions, err := e.VerificationContext(cwd, o.only, o.except)
	if err != nil {
		return verificationExitMessage{err}
	}
	if command == "rules" {
		if arg == "trust" || arg == "revoke" {
			if o.ruleActionName == "" {
				return verificationExitMessage{fmt.Errorf("ws rules %s requires a rule set name", arg)}
			}
			for _, m := range manifests {
				if m.Name == o.ruleActionName {
					if arg == "revoke" {
						return verify.RevokeManifest(m.Name)
					}
					d := m.TrustDetails()
					fmt.Fprintf(os.Stderr, "Source: %q\nScripts: %q\nDigest: %s\nTrusted Python runs with your permissions. Trust this content? [y/N] ", d.Source, d.Scripts, d.Digest)
					if !stdinIsTerminal() {
						return verificationExitMessage{fmt.Errorf("trust requires an interactive terminal")}
					}
					answer, _ := bufio.NewReader(commandInput).ReadString('\n')
					if !strings.EqualFold(strings.TrimSpace(answer), "y") && !strings.EqualFold(strings.TrimSpace(answer), "yes") {
						return verificationExitMessage{fmt.Errorf("trust declined")}
					}
					return m.Trust()
				}
			}
			return verificationExitMessage{fmt.Errorf("unknown rule set %q", o.ruleActionName)}
		}
		if o.ruleActionName != "" {
			return verificationExitMessage{fmt.Errorf("unexpected rule argument")}
		}
		if arg != "" {
			for _, m := range manifests {
				for _, r := range m.Rules {
					if r.Code == arg {
						if o.json {
							return renderJSON(os.Stdout, r)
						}
						fmt.Fprintf(os.Stdout, "%s %s [%s] %s\n%s\n", r.Code, r.Slug, r.Severity, r.Description, r.Docs)
						return nil
					}
				}
			}
			return verificationExitMessage{fmt.Errorf("unknown rule %q", arg)}
		}
		if o.json {
			return renderJSON(os.Stdout, manifests)
		}
		for _, m := range manifests {
			fmt.Fprintf(os.Stdout, "%s (%s): %s\n", m.Name, m.Prefix, m.Description)
			for _, r := range m.Rules {
				fmt.Fprintf(os.Stdout, "  %s  %s  %s\n", r.Code, r.Slug, r.Description)
			}
		}
		return nil
	}
	result, err := verify.Run(context.Background(), verify.Request{WorkspaceRoot: root, Manifests: manifests, Repositories: registry, Selected: selected, Select: splitSelectors(o.selectRules), Ignore: splitSelectors(o.ignoreRules), Exceptions: exceptions})
	if err != nil {
		return verificationExitMessage{err}
	}
	if o.json {
		if err := renderJSON(os.Stdout, result); err != nil {
			return verificationExitMessage{err}
		}
	} else {
		for _, d := range result.Findings {
			location := d.Path
			if d.Line > 0 {
				location += fmt.Sprintf(":%d", d.Line)
				if d.Column > 0 {
					location += fmt.Sprintf(":%d", d.Column)
				}
			}
			fmt.Fprintf(os.Stdout, "%s %s %s:%s: %s\n", d.Severity, d.Code, d.Repository, location, d.Message)
			if d.Remediation != "" {
				fmt.Fprintf(os.Stdout, "  remediation: %s\n", d.Remediation)
			}
		}
		for _, d := range result.Exceptions {
			fmt.Fprintf(os.Stdout, "exception %s %s:%s: %s\n", d.Code, d.Repository, d.Path, d.Message)
		}
		for _, t := range result.Unselected {
			fmt.Fprintf(os.Stdout, "unselected: %s\n", t.Name)
		}
		for _, t := range result.Unavailable {
			fmt.Fprintf(os.Stdout, "unavailable: %s (%s)\n", t.Name, t.Path)
		}
		for _, msg := range result.Errors {
			fmt.Fprintf(os.Stdout, "error: %s\n", msg)
		}
		fmt.Fprintf(os.Stdout, "Evaluated %d; findings %d; exceptions %d; unavailable %d; errors %d\n", result.Evaluated, len(result.Findings), len(result.Exceptions), len(result.Unavailable), len(result.Errors))
	}
	if len(result.Unavailable) > 0 || len(result.Errors) > 0 {
		return verificationExit{2}
	}
	for _, d := range result.Findings {
		if d.Severity == "error" {
			return verificationExit{1}
		}
	}
	return nil
}

type verificationExitMessage struct{ error }
