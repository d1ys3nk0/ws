package main

import (
	"flag"
	"fmt"
	"github.com/d1ys3nk0/ws/internal/ws"
	"io"
	"strings"
)

type commandDefinition struct {
	name, arguments, description string
	options                      []string
	min, max                     int
}

var commands = []commandDefinition{
	{"verify", "", "Verify configured workspace rules.", []string{"only", "except", "select", "ignore"}, 0, 0},
	{"rules", "[code|trust name|revoke name]", "Inspect and authorize configured rules.", nil, 0, 2},
	{"add", "[workspace]", "Expand a managed workspace with selected repositories.", []string{"only", "expect", "dry-run"}, 0, 1},
	{"diff", "[workspace]", "Inspect a combined managed workspace diff.", []string{"only", "stat", "committed", "patch"}, 0, 1},
	{"publish", "[workspace]", "Publish branches or manage remote reviews, children before root.", []string{"dry-run", "review", "title", "description", "review-status", "refresh-reviews"}, 0, 1},
	{"export", "[workspace]", "Export a portable managed workspace snapshot.", nil, 0, 1},
	{"restore", "<snapshot-file>", "Restore exact snapshot revisions without hooks.", []string{"name", "fetch", "dry-run"}, 1, 1},
	{"cleanup", "[workspace]", "Finalize retained integration or discard after safety checks.", []string{"dry-run", "no-cd"}, 0, 1},
	{"create", "[name]", "Create a managed workspace from local trunks or an existing root.", []string{"root-only", "expect", "existing-root", "only", "except", "dry-run", "no-cd"}, 0, 1},
	{"integrate", "<codex|claude|opencode>", "Install or remove project-local harness integration.", []string{"dry-run", "remove"}, 1, 1},
	{"switch", "[workspace]", "Enter a managed workspace or the base workspace.", []string{"base", "no-cd"}, 0, 1},
	{"context", "", "Resolve the current checkout and canonical trunk revisions.", nil, 0, 0},
	{"status", "[workspace]", "Inspect working trees, divergence, and operation progress.", []string{"verbose"}, 0, 1},
	{"list", "", "List active managed workspaces and their working state.", []string{"all", "verbose"}, 0, 0},
	{"refresh", "[workspace]", "Merge local trunks into a managed workspace.", []string{"dry-run"}, 0, 1},
	{"merge", "[workspace]", "Integrate a managed workspace, remove worktrees, and finalize.", []string{"keep", "dry-run", "message", "ignore-hook-failures", "skip-hooks", "skip-hook-git-hooks", "no-cd"}, 0, 1},
	{"drop", "[workspace]", "Discard the workspace or retain it for later cleanup.", []string{"keep", "dry-run", "force", "f", "no-cd"}, 0, 1},
	{"fetch", "", "Update cached remote trunk refs.", []string{"dry-run"}, 0, 0},
	{"sync", "", "Pull all canonical trunks, then push only if every pull succeeds.", []string{"dry-run"}, 0, 0},
	{"pull", "", "Clone missing children and update canonical trunks by rebase.", []string{"dry-run", "ff-only"}, 0, 0},
	{"push", "", "Publish child trunks, then the root trunk.", []string{"dry-run"}, 0, 0},
	{"clone", "<remote> [destination]", "Clone a root and its configured child repositories.", nil, 1, 2},
	{"init", "", "Create minimal configuration in a canonical Git checkout.", []string{"trunk", "dry-run"}, 0, 0},
	{"bootstrap", "", "Clone missing configured repositories.", []string{"dry-run"}, 0, 0},
	{"check", "", "Audit configuration, ownership, and Git resources.", []string{"config-only"}, 0, 0},
	{"prune", "", "Interactively remove unexpected Git resources.", []string{"dry-run"}, 0, 0},
	{"recover", "[workspace]", "Authorize retry of an inspected interrupted hook.", []string{"adopt-config", "retry-hook", "acknowledge-effects", "dry-run"}, 0, 1},
	{"path", "[workspace]", "Print the absolute checkout path.", []string{"base"}, 0, 1},
	{"shell", "init <bash|zsh>", "Print shell integration and completions.", nil, 2, 2},
	{"version", "", "Print version and source commit.", nil, 0, 0},
	{"_integrate-adapter", "<codex|claude|opencode> [path]", "", nil, 1, 2},
	{"_complete", "[kind]", "", nil, 0, 1},
}
var optionDescriptions = map[string]string{
	"review":               "Publish changed branches and open or reuse GitHub/GitLab reviews",
	"title":                "TEXT  Title for new reviews (defaults to branch name)",
	"description":          "TEXT  Description for new reviews",
	"review-status":        "Show recorded reviews without contacting a forge",
	"refresh-reviews":      "Check remote integration and retain verified worktrees for cleanup",
	"root-only":            "Create just the root worktree under .wt or adopt an external root",
	"expect":               "FILE  Require selected local trunks to match ws context --json",
	"ff-only":              "Allow only fast-forwards and unchanged local-ahead trunks",
	"select":               "CODES  Select rule codes or prefixes",
	"ignore":               "CODES  Ignore rule codes or prefixes",
	"name":                 "NAME  Git branch name for the restored workspace",
	"fetch":                "Fetch missing snapshot objects from trusted origins",
	"stat":                 "Show tracked diff statistics (default)",
	"committed":            "Compare baseline to HEAD",
	"patch":                "Include tracked patches",
	"keep":                 "Retain worktrees for later explicit cleanup",
	"adopt-config":         "Adopt inspected execution configuration without running hooks",
	"workspace":            "PATH  Effective workspace context (default: current directory)",
	"existing-root":        "PATH  Adopt a harness-created linked root worktree",
	"remove":               "Remove the exact Workspace Steward-managed integration",
	"json":                 "Emit structured JSON",
	"color":                "MODE  auto, always, or never",
	"help":                 "Show command help",
	"dry-run":              "Preview ordered effects and local blockers without mutation",
	"only":                 "NAMES  Select exact comma-separated children",
	"except":               "NAMES  Exclude comma-separated children",
	"message":              "SUBJECT  Squash commit subject",
	"ignore-hook-failures": "Continue after clean lifecycle hook command failures",
	"skip-hooks":           "PHASES  Skip merge-before and/or merge-after",
	"skip-hook-git-hooks":  "Disable Git hooks only inside merge lifecycle hooks",
	"force":                "Back up and discard working content",
	"f":                    "Alias for --force",
	"no-cd":                "Do not change the invoking shell directory",
	"verbose":              "Show paths, checkpoints, and recovery detail",
	"all":                  "Include completed managed workspaces",
	"config-only":          "Validate configuration without inspecting child checkouts",
	"base":                 "Select the canonical workspace",
	"retry-hook":           "KEY  Exact repository/phase/id of an interrupted hook",
	"acknowledge-effects":  "Confirm external hook effects have been inspected",
	"trunk":                "BRANCH  Existing local trunk (default: current branch)",
}

const helpText = "Workspace Steward manages one workspace across multiple Git repositories.\n\nUsage: ws [global options] <command> [arguments]\n"

func globalOptions(command string) []string {
	if command == "clone" {
		return []string{"json", "color", "help"}
	}
	return []string{"workspace", "json", "color", "help"}
}

func commandHelp(command string) string {
	var b strings.Builder
	if command == "" {
		b.WriteString(helpText)
		for i, c := range commands {
			if c.description == "" {
				continue
			}
			if i == 0 {
				b.WriteString("\nEveryday workflow:\n")
			}
			if c.name == "clone" {
				b.WriteString("\nSetup and maintenance:\n")
			}
			fmt.Fprintf(&b, "  %-12s %-20s %s\n", c.name, c.arguments, c.description)
		}
	} else {
		for _, c := range commands {
			if c.name == command {
				fmt.Fprintf(&b, "Usage: ws %s %s\n\n%s\n\nOptions:\n", c.name, c.arguments, c.description)
				for _, o := range c.options {
					prefix := "--"
					if len(o) == 1 {
						prefix = "-"
					}
					fmt.Fprintf(&b, "  %-26s %s\n", prefix+o, optionDescriptions[o])
				}
			}
		}
	}
	b.WriteString("\nGlobal options:\n")
	for _, o := range globalOptions(command) {
		prefix := "--"
		if len(o) == 1 {
			prefix = "-"
		}
		fmt.Fprintf(&b, "  %-26s %s\n", prefix+o, optionDescriptions[o])
	}
	if command != "" && command != "clone" {
		b.WriteString("\nWorkspace selectors accept an exact workspace ID or path. Omitted selectors use\n--workspace, otherwise the current directory. Flags may follow arguments.\n")
	}
	switch command {
	case "create":
		b.WriteString("\nws create 270102143025-improve-auth --root-only\nOmit the name to generate a UTC time tag. Add children later with ws add --only api,web.\n")
	case "pull":
		b.WriteString("\nws pull --ff-only --json\nLeave local-ahead trunks intact and report divergence without rebasing.\n")
	case "sync":
		b.WriteString("\nws sync --dry-run --json\nA failed pull skips the entire push phase. Completed updates remain in place.\n")
	case "drop":
		b.WriteString("\nws drop --keep\nRecord discard without removing worktrees. Inspect ws status --json before cleanup.\n")
	case "publish":
		b.WriteString("\nws publish --review --title \"Improve authentication\"\nUse --review-status offline or --refresh-reviews to verify remote integration.\n")
	case "merge":
		b.WriteString("\nExample: ws merge ws-0123456789abcdef0123456789abcdef --message \"feat: improve search\"\nMerge integrates locally, then cleans up and runs finalization hooks.\n--keep retains integrated worktrees until ws cleanup; cleanup blocks on ignored\nfiles. Repair a failure and rerun the same command to resume.\n")
	}
	return b.String()
}

type options struct {
	workspace, existingRoot, only, except, expect                        string
	selectRules, ignoreRules, ruleActionName                             string
	message, skipHooks, retryHook, trunk, name, adapterPath, destination string
	title, description                                                   string
	color                                                                colorMode

	review, reviewStatus, refreshReviews                               bool
	rootOnly, ffOnly, stat, committed, patch, keep, adoptConfig, fetch bool
	json, dry, force, remove, skipHookGit, ignoreHookFailures, noCD    bool
	verbose, all, configOnly, base, acknowledge, help                  bool
}

func parseArguments(args []string) (options, string, string, error) {
	o := options{color: colorAuto}
	fs := flag.NewFlagSet("ws", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	for name, p := range map[string]*string{
		"title":         &o.title,
		"description":   &o.description,
		"expect":        &o.expect,
		"select":        &o.selectRules,
		"ignore":        &o.ignoreRules,
		"name":          &o.name,
		"workspace":     &o.workspace,
		"existing-root": &o.existingRoot,
		"only":          &o.only,
		"except":        &o.except,
		"message":       &o.message,
		"skip-hooks":    &o.skipHooks,
		"retry-hook":    &o.retryHook,
		"trunk":         &o.trunk,
	} {
		fs.StringVar(p, name, "", optionDescriptions[name])
	}
	for name, p := range map[string]*bool{
		"review":               &o.review,
		"review-status":        &o.reviewStatus,
		"refresh-reviews":      &o.refreshReviews,
		"root-only":            &o.rootOnly,
		"ff-only":              &o.ffOnly,
		"stat":                 &o.stat,
		"committed":            &o.committed,
		"patch":                &o.patch,
		"keep":                 &o.keep,
		"adopt-config":         &o.adoptConfig,
		"fetch":                &o.fetch,
		"json":                 &o.json,
		"dry-run":              &o.dry,
		"force":                &o.force,
		"f":                    &o.force,
		"remove":               &o.remove,
		"skip-hook-git-hooks":  &o.skipHookGit,
		"ignore-hook-failures": &o.ignoreHookFailures,
		"no-cd":                &o.noCD,
		"verbose":              &o.verbose,
		"all":                  &o.all,
		"config-only":          &o.configOnly,
		"base":                 &o.base,
		"acknowledge-effects":  &o.acknowledge,
		"help":                 &o.help,
	} {
		fs.BoolVar(p, name, false, optionDescriptions[name])
	}
	fs.Var(&o.color, "color", optionDescriptions["color"])
	flags, pos := []string{}, []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flags = append(flags, arg)
			name := strings.TrimLeft(strings.SplitN(arg, "=", 2)[0], "-")
			f := fs.Lookup(name)
			if f != nil && !strings.Contains(arg, "=") {
				if _, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok {
					i++
					if i == len(args) {
						return o, "", "", fmt.Errorf("--%s requires a value", name)
					}
					flags = append(flags, args[i])
				}
			}
		} else {
			pos = append(pos, arg)
		}
	}
	if err := fs.Parse(flags); err != nil {
		return o, "", "", err
	}
	if len(pos) == 0 {
		if o.help || len(args) == 0 {
			o.help = true
			return o, "", "", nil
		}
		return o, "", "", fmt.Errorf("command required; run ws --help")
	}
	command := pos[0]
	var def *commandDefinition
	for i := range commands {
		if commands[i].name == command {
			def = &commands[i]
			break
		}
	}
	if def == nil {
		return o, command, "", fmt.Errorf("unknown command %q", command)
	}
	if o.help {
		return o, command, "", nil
	}
	if len(pos)-1 < def.min || len(pos)-1 > def.max {
		return o, command, "", fmt.Errorf("usage: ws %s %s", command, def.arguments)
	}
	allowed := map[string]bool{"h": true}
	for _, name := range globalOptions(command) {
		allowed[name] = true
	}
	for _, name := range def.options {
		allowed[name] = true
	}
	var validation error
	fs.Visit(func(f *flag.Flag) {
		if !allowed[f.Name] {
			validation = fmt.Errorf("--%s is not supported by %s", f.Name, command)
		}
	})
	if validation != nil {
		return o, command, "", validation
	}
	if fs.Lookup("only").Value.String() != "" && fs.Lookup("except").Value.String() != "" {
		return o, command, "", fmt.Errorf("--only and --except are mutually exclusive")
	}
	fs.Visit(func(f *flag.Flag) {
		if (f.Name == "expect" || f.Name == "only" || f.Name == "except" || f.Name == "select" || f.Name == "ignore" || f.Name == "skip-hooks") && f.Value.String() == "" {
			validation = fmt.Errorf("--%s requires a nonblank value", f.Name)
		}
	})
	if validation != nil {
		return o, command, "", validation
	}
	arg := ""
	if len(pos) > 1 {
		arg = pos[1]
	}
	if command == "rules" && len(pos) == 3 {
		o.ruleActionName = pos[2]
	}
	if command == "shell" {
		if o.json {
			return o, command, arg, fmt.Errorf("shell init does not support --json")
		}
		if arg != "init" {
			return o, command, "", fmt.Errorf("usage: ws shell init bash|zsh")
		}
		arg = pos[2]
	}
	if command == "clone" && len(pos) == 3 {
		o.destination = pos[2]
		if o.destination == "" {
			return o, command, arg, fmt.Errorf("clone destination must not be empty")
		}
	}
	if command == "_integrate-adapter" && len(pos) == 3 {
		o.adapterPath = pos[2]
	}
	if o.base && arg != "" {
		return o, command, arg, fmt.Errorf("--base and a managed workspace selector are mutually exclusive")
	}
	if command == "recover" && o.adoptConfig && (o.retryHook != "" || o.acknowledge) {
		return o, command, arg, fmt.Errorf("--adopt-config is mutually exclusive with hook retry options")
	}
	if command == "restore" && o.name == "" {
		return o, command, arg, fmt.Errorf("restore requires --name")
	}
	if o.review && (o.reviewStatus || o.refreshReviews) || o.reviewStatus && o.refreshReviews {
		return o, command, arg, fmt.Errorf("choose only one review operation")
	}
	if !o.review && (o.title != "" || o.description != "") {
		return o, command, arg, fmt.Errorf("--title and --description require --review")
	}
	if o.keep && o.force {
		return o, command, arg, fmt.Errorf("--keep and --force are mutually exclusive")
	}
	if command == "add" && o.only == "" {
		return o, command, arg, fmt.Errorf("add requires --only")
	}
	if command == "recover" && o.retryHook == "" && !o.adoptConfig {
		return o, command, arg, fmt.Errorf("recover requires --retry-hook repository/phase/id")
	}
	if o.skipHooks != "" {
		if _, err := parseMergeHookPhases(o.skipHooks); err != nil {
			return o, command, arg, err
		}
	}
	if o.message != "" {
		if err := ws.ValidateMergeMessage(o.message); err != nil {
			return o, command, arg, err
		}
	}
	return o, command, arg, nil
}
