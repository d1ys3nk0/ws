package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/d1ys3nk0/ws/internal/ws"
)

var version = "0.0.1-dev"
var commit = "unknown"

var stdinIsTerminal = func() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
var commandInput io.Reader = os.Stdin

type incompleteResultError struct{ command string }

func (e incompleteResultError) Error() string {
	return e.command + " found unresolved workspace issues"
}

func run(args []string) (runErr error) {
	opts, command, arg, err := parseArguments(args)
	if err != nil {
		return err
	}
	if opts.help {
		fmt.Fprint(os.Stderr, commandHelp(command))
		return nil
	}
	workspace, only, except, message, skipHooks := opts.workspace, opts.only, opts.except, opts.message, opts.skipHooks
	color, jsonOutput, dry, force, skipGitHooks := opts.color, opts.json, opts.dry, opts.force, opts.skipHookGit
	stdoutStyle := humanStyle{enabled: colorEnabled(color, stdoutIsTerminal(), jsonOutput)}
	stderrStyle := humanStyle{enabled: colorEnabled(color, stderrIsTerminal(), jsonOutput)}
	progress := newTerminalProgress(command, opts, stdoutStyle)
	defer func() {
		finishErr := progress.finish(runErr != nil)
		if runErr == nil {
			runErr = finishErr
		}
	}()
	var reportProgress ws.ProgressFunc
	var logOutput io.Writer = os.Stderr
	if progress != nil {
		reportProgress = progress.update
		logOutput = progress
	}
	output := func(result any) error {
		if progress.accept(result) {
			return nil
		}
		if jsonOutput {
			return renderJSON(os.Stdout, result)
		}
		return renderHumanStyled(os.Stdout, result, stdoutStyle)
	}
	if command == "version" {
		return output(versionResult{Version: version, Commit: commit})
	}
	cwd, err := os.Getwd()
	if err != nil && workspace == "" {
		return err
	}
	if command == "clone" {
		result, cloneErr := ws.CloneWithProgress(cwd, arg, opts.destination, reportProgress)
		if progress.accept(result) {
			return cloneErr
		}
		if !jsonOutput {
			for _, r := range result.Repositories {
				fmt.Fprintf(os.Stderr, "  %s: %s %s (trunk %s)\n", r.Name, r.Outcome, r.Path, r.Trunk)
			}
		}
		if cloneErr != nil {
			if !jsonOutput && result.Root != "" {
				_ = output(result)
			}
			return cloneErr
		}
		if !jsonOutput && result.Warning != "" {
			fmt.Fprintln(os.Stderr, stderrStyle.paint(semanticYellow, "Warning:")+" "+result.Warning)
		}
		return output(result)
	}
	if workspace == "" {
		workspace = cwd
	}
	if command == "shell" {
		return printShell(arg)
	}
	if command == "init" {
		result, err := ws.Init(workspace, opts.trunk, dry)
		if err != nil {
			return err
		}
		return output(result)
	}
	if command == "_complete" && (arg == "commands" || strings.HasPrefix(arg, "flags:")) {
		return complete(nil, arg)
	}
	if command == "_integrate-adapter" {
		return runIntegrationAdapter(arg, opts.adapterPath)
	}
	engine, err := ws.Open(workspace, logOutput)
	if err != nil {
		return &ws.Error{Code: "configuration", Err: err}
	}
	if command == "verify" || command == "rules" {
		return runVerification(engine, workspace, command, arg, opts)
	}
	engine.Progress = reportProgress
	progress.setWorkspace(engine.Root)
	if progress != nil {
		switch command {
		case "bootstrap", "fetch", "publish":
			// Their operation logs repeat the data already shown in the table.
			engine.Out = nil
		}
	}
	engine.DryRun = dry
	engine.Keep = opts.keep
	engine.RootOnly = opts.rootOnly
	if opts.expect != "" {
		data, err := os.ReadFile(opts.expect)
		if err != nil {
			return err
		}
		var snapshot ws.CheckoutContext
		if err := json.Unmarshal(data, &snapshot); err != nil {
			return fmt.Errorf("read context snapshot: %w", err)
		}
		if snapshot.CanonicalRoot != engine.Root || snapshot.Baselines == nil {
			return &ws.Error{Code: "baseline_conflict", Err: fmt.Errorf("expected a context snapshot for %s", engine.Root)}
		}
		engine.Expected = snapshot.Baselines
	}
	engine.Style = func(semantic ws.LogSemantic, text string) string {
		color := semanticNone
		switch semantic {
		case ws.LogContext:
			color = semanticCyanBold
		case ws.LogChanged, ws.LogWarning:
			color = semanticYellow
		case ws.LogSuccess:
			color = semanticGreen
		case ws.LogFailure:
			color = semanticRed
		}
		return stderrStyle.paint(color, text)
	}
	engine.Force = force && command != "merge"
	engine.IgnoreHookFailures = opts.ignoreHookFailures
	engine.SkipHookGitHooks = skipGitHooks
	if command == "integrate" {
		result, integrateErr := integrateHarness(engine.Root, arg, opts.remove, dry)
		if integrateErr != nil {
			return integrateErr
		}
		return output(result)
	}
	if skipHooks != "" {
		phases, parseErr := parseMergeHookPhases(skipHooks)
		if parseErr != nil {
			return parseErr
		}
		engine.SkipMergeHooks = phases
	}
	if handled, err := runExtended(engine, command, arg, workspace, cwd, opts, output, progress.setWorkspace); handled {
		return err
	}
	var result any
	switch command {
	case "_complete":
		return complete(engine, arg)
	case "path", "switch":
		path, pathErr := engine.Path(arg, workspace, opts.base)
		if pathErr != nil {
			return pathErr
		}
		if command == "switch" && !opts.noCD && !jsonOutput {
			if err := navigate(path); err != nil {
				return err
			}
		}
		if jsonOutput {
			return output(pathResult{Path: path})
		}
		fmt.Fprintln(os.Stdout, path)
		return nil
	case "recover":
		if opts.adoptConfig {
			result, err = engine.AdoptConfiguration(arg, workspace)
		} else {
			result, err = engine.Recover(arg, workspace, opts.retryHook, opts.acknowledge)
		}
	case "list":
		result, err = inspectList(engine, workspace, opts.all, opts.verbose)
	case "context":
		result, err = engine.Context(workspace)
	case "status":
		result, err = inspectStatus(engine, arg, workspace, opts.verbose)
	case "check":
		if opts.configOnly {
			result = validateResult{Valid: true, Workspace: engine.Root}
		} else {
			result, err = engine.Check()
		}
	case "prune":
		var report ws.PruneReport
		if dry {
			report, err = engine.PruneDryRun()
		} else {
			preview, previewErr := engine.PruneDryRun()
			if previewErr != nil {
				return previewErr
			}
			for _, issue := range preview.RemainingIssues {
				if issue.Kind == ws.IssueInspectionError {
					if outputErr := output(preview); outputErr != nil {
						return outputErr
					}
					return incompleteResultError{command: "prune"}
				}
			}
			if !stdinIsTerminal() {
				return fmt.Errorf("prune requires an interactive terminal; use --dry-run for a non-interactive audit")
			}
			reader := bufio.NewReader(commandInput)
			confirm := func(action ws.PruneAction) bool {
				progress.clear()
				fmt.Fprintf(os.Stderr, "%s %s in repository %s? [y/N] ", stderrStyle.paint(semanticYellow, pruneActionPrompt(action.Action)), action.Target, action.Repository)
				answer, _ := reader.ReadString('\n')
				progress.resume()
				answer = strings.TrimSpace(answer)
				return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")
			}
			err = engine.Mutate(func() error {
				var pruneErr error
				report, pruneErr = engine.Prune(confirm)
				return pruneErr
			})
		}
		if err == nil {
			result = report
		}
	case "sync", "bootstrap", "fetch", "pull", "push", "create", "refresh", "merge", "drop":
		var m *ws.Manifest
		selector := arg
		if command == "refresh" || command == "merge" || command == "drop" {
			m, err = engine.Select(selector, workspace)
			if err != nil {
				return err
			}
			progress.setWorkspace(m.Workspace)
			selector = workspaceIdentity(m)
		}
		if command == "merge" {
			if message != "" {
				if err := ws.ValidateMergeMessage(message); err != nil {
					return err
				}
			}
			if m.MergeMessage != "" && message != "" && message != m.MergeMessage {
				return fmt.Errorf("merge already started with message %q; retries must reuse it", m.MergeMessage)
			}
		}
		if dry {
			if command == "create" {
				var plan ws.OperationPlan
				if opts.existingRoot != "" {
					plan, err = engine.CreateExistingPlan(arg, opts.existingRoot, only, except)
				} else {
					plan, err = engine.CreatePlanSelected(arg, only, except)
				}
				if err != nil {
					return err
				}
				if err := output(newDryRunResult(plan)); err != nil {
					return err
				}
				if len(plan.Blockers) > 0 {
					return incompleteResultError{command: command}
				}
				return nil
			}
			var plan ws.OperationPlan
			if command == "sync" {
				plan = engine.SyncPlan()
			} else {
				plan = engine.Plan(command, m)
				if opts.ffOnly {
					for i, step := range plan.Steps {
						if step.Phase == "pull" && step.Checkpoint == "pending" {
							plan.Steps[i].Effect = strings.Replace(step.Effect, "rebase", "fast-forward only on", 1)
						}
					}
				}
			}
			if err := output(newDryRunResult(plan)); err != nil {
				return err
			}
			if len(plan.Blockers) > 0 {
				return incompleteResultError{command: command}
			}
			return nil
		}
		var fetched fetchResult
		if command == "fetch" && jsonOutput {
			engine.Progress = fetched.record
		}
		var pulled []ws.PullRepositoryResult
		var pushed []ws.PushRepositoryResult
		err = engine.Mutate(func() error {
			if command == "refresh" || command == "merge" || command == "drop" {
				m, err = engine.Select(selector, workspace)
				if err != nil {
					return err
				}
			}
			switch command {
			case "bootstrap":
				return engine.Bootstrap()
			case "fetch":
				return engine.Fetch()
			case "sync":
				pulled, err = engine.Pull()
				if err != nil {
					return err
				}
				// Pull can update workspace.yml. Resolve the push exactly as a new invocation would.
				next, openErr := ws.Open(engine.Root, nil)
				if openErr != nil {
					return openErr
				}
				pushed, err = next.Push()
				return err
			case "pull":
				if opts.ffOnly {
					pulled, err = engine.PullFastForward()
				} else {
					pulled, err = engine.Pull()
				}
				return err
			case "push":
				if !jsonOutput {
					engine.Out = nil
				}
				pushed, err = engine.Push()
				return err
			case "create":
				if opts.existingRoot != "" {
					m, err = engine.CreateExisting(arg, opts.existingRoot, only, except)
				} else {
					m, err = engine.CreateSelected(arg, only, except)
				}
				return err
			case "refresh":
				return engine.Refresh(m)
			case "merge":
				return engine.Merge(m, message)
			case "drop":
				return engine.Drop(m)
			}
			return nil
		})
		if !opts.noCD && !jsonOutput {
			if command == "create" && err == nil && m != nil {
				if navErr := navigate(m.Workspace); navErr != nil {
					return navErr
				}
			}
			if (command == "merge" || command == "drop") && m != nil && withinPath(cwd, m.Workspace) {
				if _, statErr := os.Stat(cwd); os.IsNotExist(statErr) {
					if navErr := navigate(engine.Root); navErr != nil && err == nil {
						err = navErr
					}
				}
			}
		}
		if command == "fetch" && jsonOutput && len(fetched.Repositories) > 0 {
			fetched.commandResult = commandResult{Command: command, Complete: err == nil, Workspace: engine.Root}
			if err != nil {
				fetched.Code = "fetch_failed"
				fetched.Error = err.Error()
			}
			if outErr := output(fetched); outErr != nil {
				return outErr
			}
			if err != nil {
				return incompleteResultError{command: command}
			}
			return nil
		}
		if command == "sync" && len(pulled) > 0 {
			report := syncResult{commandResult: commandResult{Command: command, Complete: err == nil, Workspace: engine.Root}, Pull: pulled, Push: pushed, PushState: "complete"}
			if err != nil {
				report.Error = err.Error()
				report.Code = "push_failed"
				report.PushState = "failed"
				for _, row := range pulled {
					if row.Outcome == ws.PullFailed {
						report.PushState = "skipped"
						report.Code = "pull_failed"
						break
					}
				}
				var pub *ws.PublicationError
				if errors.As(err, &pub) {
					report.Blocked = pub.Blocked
					report.Pending = pub.Pending
				}
			}
			if outErr := output(report); outErr != nil {
				return outErr
			}
			if err != nil {
				return incompleteResultError{command: command}
			}
			return nil
		}
		if command == "pull" && len(pulled) > 0 {
			report := pullResult{
				commandResult: commandResult{Command: command, Complete: err == nil, Workspace: engine.Root},
				Repositories:  pulled,
			}
			if outputErr := output(report); outputErr != nil {
				return outputErr
			}
			if !report.Complete {
				return incompleteResultError{command: command}
			}
			return nil
		}
		if command == "push" && progress.accept(pushResult{repositories: pushed, complete: err == nil}) {
			if err != nil {
				return operationFailure(command, m, err)
			}
			return nil
		}
		if err != nil {
			if command == "push" && !jsonOutput && len(pushed) > 0 {
				_ = renderPushTree(os.Stdout, engine.Root, pushed, false, stdoutStyle)
			}
			return operationFailure(command, m, err)
		}
		if command == "push" && !jsonOutput {
			return renderPushTree(os.Stdout, engine.Root, pushed, true, stdoutStyle)
		}
		switch command {
		case "push":
			result = struct {
				commandResult
				Repositories []ws.PushRepositoryResult `json:"repositories"`
			}{commandResult{Command: command, Complete: true, Workspace: engine.Root}, pushed}
		case "create":
			if m != nil {
				result = newCreateResult(m)
			}
		case "merge":
			if m != nil {
				result = newMergeResult(m)
			}
		case "refresh":
			if m != nil {
				result = newRefreshResult(m)
			}
		case "drop":
			if m != nil {
				result = newDropResult(m)
			}
		default:
			result = commandResult{Command: command, Complete: err == nil, Workspace: engine.Root}
		}
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	if err != nil {
		return err
	}
	if err = output(result); err != nil {
		return err
	}
	switch value := result.(type) {
	case inspectionResult:
		if inspectionFailed(value.Repositories) {
			return incompleteResultError{command: "status"}
		}
	case overviewResult:
		for _, c := range value.Workspaces {
			if inspectionFailed(c.Inspection) {
				return incompleteResultError{command: "list"}
			}
		}
	case ws.AuditReport:
		if !value.Clean {
			return incompleteResultError{command: "check"}
		}
	case ws.PruneReport:
		if !value.Complete {
			return incompleteResultError{command: "prune"}
		}
	}
	return nil
}

func parseMergeHookPhases(value string) (map[string]bool, error) {
	result := map[string]bool{}
	for _, phase := range strings.Split(value, ",") {
		if phase == "" || phase != strings.TrimSpace(phase) {
			return nil, fmt.Errorf("--skip-hooks contains a blank or whitespace-padded phase")
		}
		if phase != ws.HookMergeBefore && phase != ws.HookMergeAfter {
			return nil, fmt.Errorf("--skip-hooks contains unsupported phase %q", phase)
		}
		if result[phase] {
			return nil, fmt.Errorf("--skip-hooks contains duplicate phase %s", phase)
		}
		result[phase] = true
	}
	return result, nil
}

func pruneActionPrompt(action string) string {
	switch action {
	case ws.PruneReset:
		return "Discard tracked and untracked changes from"
	case ws.PruneRemoveWorktree:
		return "Delete unexpected worktree"
	case ws.PruneDeleteBranch:
		return "Delete unexpected branch"
	default:
		return "Apply prune action to"
	}
}

func requestsJSON(args []string) bool {
	jsonOutput := false
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--json" || arg == "-json" {
			jsonOutput = true
			continue
		}
		for _, prefix := range []string{"--json=", "-json="} {
			if strings.HasPrefix(arg, prefix) {
				value, err := strconv.ParseBool(strings.TrimPrefix(arg, prefix))
				if err != nil {
					return true
				}
				jsonOutput = value
			}
		}
	}
	return jsonOutput
}

func runMain(args []string) int {
	if err := run(args); err != nil {
		var vexit verificationExit
		if errors.As(err, &vexit) {
			return vexit.code
		}
		var vmessage verificationExitMessage
		if errors.As(err, &vmessage) {
			writeErrorStyled(os.Stderr, requestsJSON(args), vmessage.error, humanStyle{})
			return 2
		}
		var incomplete incompleteResultError
		if errors.As(err, &incomplete) {
			return 1
		}
		jsonOutput := requestsJSON(args)
		style := humanStyle{enabled: colorEnabled(parseRequestedColorMode(args), stderrIsTerminal(), jsonOutput)}
		writeErrorStyled(os.Stderr, jsonOutput, err, style)
		_, command, _, parseErr := parseArguments(args)
		if (parseErr == nil && (command == "verify" || command == "rules")) || (parseErr != nil && verificationCommand(args)) {
			return 2
		}
		return 1
	}
	return 0
}

func main() {
	os.Exit(runMain(os.Args[1:]))
}

// verificationCommand recognizes the command even when flag parsing failed.
func verificationCommand(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "verify" || arg == "rules" {
			return true
		}
		if arg == "--workspace" || arg == "--color" {
			i++
		}
	}
	return false
}
