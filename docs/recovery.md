# Recovery

Workspace Steward records lifecycle checkpoints in the Git common directory. Start with `ws list --all --json` and `ws status <workspace-id> --json`. Keep the ID for retries, especially when a path has been released or reused.

## Lifecycle and interruptions

| State | Action |
| --- | --- |
| `creating` | Retry creation with the recorded name, original selection and any external root. Use the generated name from the record if the first request omitted it. |
| `ready` | Inspect, edit, add repositories, publish or choose an integration or discard operation. |
| `expanding`, `refreshing`, `restoring` | Repair the reported blocker and retry the original operation. Expansion requires the same requested child set. |
| `merging` | Inspect the frozen revisions and retry merge with the recorded options. |
| `integrated`, `discarded`, `remote-integrated` | Worktrees are retained. Check eligibility before authorizing cleanup. |
| `merge-finalizing`, `discard-finalizing`, `remote-finalizing`, `dropping` | Resume the command that started release. Use `cleanup` for retained workspaces. |
| `dropped` | Release is complete. Read `lifecycle.disposition` in status for the outcome. |

Recovery can be required in any interrupted phase. Inspect repository intents, errors, hooks and configuration drift alongside the state. Review changed hook definitions before using `ws recover <workspace-id> --adopt-config`. Inspect the returned retry command before running it.

The canonical workspace lock coordinates Workspace Steward writers. It cannot lock unrelated Git clients or make independent repositories atomic. Stop conflicting external operations before retrying. After a partial sync, inspect each pull result, resolve or abort interrupted rebases, then retry. Earlier successful updates and publications remain in place. A failed pull phase prevents every push in that sync.

## Harness adoption

For a detached external root, Workspace Steward completes all non-mutating validation and child collision checks, persists the Workspace ID, Workspace Name, origin revision, and branch custody, and only then creates the root branch. A stopped process can therefore resume without inventing a second identity or leaving an untracked branch.

Repeated harness startup and resume events are safe: the adapter ignores the canonical checkout, no-ops for a ready managed path, and resumes an interrupted `creating` record for that exact root path.

If automatic detached-root naming collides, Workspace Steward does not append a suffix. Choose a stable name explicitly:

```sh
ws create <name> --existing-root <cwd>
```

If an external root disappears before release, restore the registered linked worktree at its recorded path and retry. Workspace Steward never treats premature disappearance as successful cleanup. After merge, drop, or cleanup marks the root released, harness deletion is valid.

## Hook interruption

A failed hook preserves its status and error. A hook recorded as running may have produced external effects; inspect those effects before authorizing retry with:

```sh
ws recover <workspace-id> --retry-hook <repository/phase/id> --acknowledge-effects
```

Configuration adoption and hook retry are separate operations. Use `--dry-run` where supported.

## Merge and cleanup

Merge freezes source and target revisions before changing trunks. It integrates children in dependency order and the root last, then releases worktrees. Retry preserves the recorded merge subject and does not duplicate completed integration.

`ws merge --keep` records retention before local integration. Cleanup checks source revisions and the reachability of integration commits. For remote squash integration, use [review verification](automation.md#review-verification). A failed refresh blocks removal until evidence is verified again.

`ws drop --keep` records the discard decision and current revisions without removing files or running release hooks. It can retain dirty files. Repeating the command cannot replace the original decision with a newer revision. It cannot be combined with `--force`.

Inspect `cleanup.eligible`, `cleanup.blocker_code` and `cleanup.blockers` with `ws status <workspace-id> --json`. Preview `ws cleanup <workspace-id> --dry-run --json` before running it without the preview flag. Eligibility is a point-in-time check. Cleanup rechecks ownership, revisions, checkout state and evidence. Preserve new commits and any tracked edits, untracked or ignored files outside the affected worktrees before restoring the recorded state. Inspect locked worktrees and unexpected nested checkouts individually. External root directories and externally owned branches are never removed.

Branch release and its completion marker share a Git ref transaction. After an interruption, a `record-release` plan step updates the manifest without deleting a replacement checkout or branch. Older releases lack that marker. Inspect manually if a branch was recreated during a previous binary's interrupted cleanup.

`drop --force` is destructive to workspace content but creates filesystem and Git recovery evidence first. Inspect the dry run and affected resources before confirming.

## Legacy boundary

State version 5 is a hard cut. Active version 4 workspaces, interrupted legacy creation, and legacy synchronization journals must be completed or abandoned with the legacy VCM binary. Version 5 permits exact read-only inspection of completed version 4 history by legacy tag or path; it never mutates that history.
