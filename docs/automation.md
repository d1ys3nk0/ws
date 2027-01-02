# Automating Workspace Steward

## Unreleased changes and compatibility

New managed roots use the canonical checkout's `.wt/` directory. Existing version 5 sibling workspaces and adopted roots stay at their recorded paths. No migration command or directory move is needed. Read `workspace` from creation or use `ws path`. Automatic names now use a UTC time tag and a random suffix.

Configuration stays at version 1. Reserve the top-level `.wt` path before upgrading. Resolve any tracked content or configured child there deliberately. Workspace Steward refuses collisions. State version 5 gains optional checkpoints and new lifecycle values. Finish interrupted releases with the original writer when possible, then upgrade all writers together. Older binaries may reject new records or lack the safety checks described here. See [legacy recovery](recovery.md#legacy-boundary) for version 4.

Existing default pull, branch publication, immediate merge and immediate drop remain available. New synchronization, baseline checks, retained discard and provider verification are opt-in. The installer and release archive formats are unchanged.

## Pin a selection

Run `ws context --json` from a registered root, child or nested directory. This read-only observation checks Git registration and ownership. It creates no session. Use the complete response as the input to `--expect`. This Bash example uses jq to keep the ID across commands.

```bash
set -eu
ws pull --ff-only
snapshot=$(mktemp)
trap 'rm -f "$snapshot"' EXIT
ws context --json > "$snapshot"
created=$(ws create 270102143025-improve-auth --root-only --expect "$snapshot" --json)
id=$(printf '%s\n' "$created" | jq -er .workspace_id)
ws add "$id" --only api,web --expect "$snapshot" --json
ws status "$id" --json
```

The snapshot identifies the canonical root. Its `baselines` map covers every configured local trunk, including unselected children. A missing child has an empty value. Create checks selected repositories and add checks new ones. A missing or mismatched expected revision fails with `baseline_conflict`. Inspect the new revisions before accepting another snapshot. A retry of interrupted creation must respect the recorded pins. A snapshot neither locks the repositories nor fetches remote updates.

## Command results

Use `--json` and capture stdout and stderr separately. Each stdout report is a JSON object. No shell navigation is performed in JSON mode. Exit zero means the command succeeded. A nonzero exit can still include a partial report on stdout. Inspect the report before retrying. Early errors can leave stdout empty and write an `error` object to stderr alongside diagnostics. Branch on `error.code` and optional `repository`, `workspace_id`, `progress`, `checkpoint` and `next_action`. Treat message text as diagnostic. Ignore unknown fields and handle absent optional data.

Managed commands accept an exact ID or path as a positional selector, or use the current managed checkout. Repository keys are `root` and the configured child names. The branch name is never a selector.

| Command | Main JSON fields and meaning |
| --- | --- |
| `context` | `context` is `canonical` or `managed`. Read `canonical_root`, `repository`, `canonical_path`, `trunk`, `branch`, `head`, `selected` and `baselines`. Managed results add `workspace_id`, `name`, `workspace`, `managed_path` and `state`. |
| `status` | `context` retains `base` or `workspace`. Inspect `repositories`, managed `lifecycle.state`, `lifecycle.hooks`, `lifecycle.published`, `configuration_drift` and `cleanup`. |
| `list [--all]` | `workspaces[]` includes IDs, paths, names, states, counts and repository inspections. Use `--all` for finalized records. |
| `path` | `path` is the selected checkout directory. |
| `create [name]`, `add --only api,web` | `workspace_id`, `name`, absolute `workspace`, `root_custody`, `state` and the full `repositories[]` selection with `name`, `path`, `branch` and baseline `base`. |
| `diff [--committed] [--patch]` | `workspace_id`, `committed` and `repositories[]` with `base`, `source`, `files`, `commits`, `untracked` and optional `patch` or `error`. |
| `fetch` | `complete` and `repositories[]` with `name`, `outcome` and available `ref` and `revision`. Fetch updates remote references only. |
| `pull [--ff-only]` | `complete` and `repositories[]` with `outcome` of `cloned`, `updated`, `unchanged` or `failed`, available `before` and `after` revisions and failure `code` and `error`. Default pull rebases. |
| `push` | `complete` and `repositories[]` with `trunk`, `revision` and `outcome` of `pushed`, `unchanged` or `skipped`. Inspect publication errors for partial progress. |
| `sync` | `complete`, `pull`, `push` and `push_state` of `complete`, `skipped` or `failed`. A pull failure yields `pull_failed` and skips every push. A push failure yields `push_failed` with available `blocked` and `pending` details. |
| `refresh` | `workspace_id`, `state` and repository `base` and `source` after merging canonical trunks into managed branches. |
| `merge [--keep]` | `workspace_id`, `state`, `backups` and repository `merged`, `source` and `target`. |
| `publish` | `workspace_id` and `repositories[]` with published `name`, `ref` and `sha`. |
| `publish --review`, `publish --review-status`, `publish --refresh-reviews` | `workspace_id`, `state`, `published` by repository and `reviews[]` with provider, `repository`, `id`, `url`, `target_branch`, `source_revision`, `state`, `verification` and optional `integrated_revision`. |
| `drop [--keep]` | `workspace_id`, `state`, `backups` and repository `source` and `removed`. |
| `cleanup` | `workspace_id`, `state` and `complete`. Check `status` first for `cleanup.eligible`, `cleanup.blocker_code` and `cleanup.blockers`. |
| `check` | `clean`, `repositories` and `issues[]` with `repository`, `kind` and `detail`. Use `--config-only` for `valid` and `workspace`. |
| `recover` | `workspace_id`, `dry_run`, `hook` or `configuration_drift` and a `retry_command` when applicable. |

Use `--dry-run --json` on mutating commands to preview local effects. Operation plans report `steps`, `blockers`, optional `blocker_code` and `unverified`. A pending step has yet to run. Completed checkpoints survive retries. A blocked step requires intervention. Skipped actions have no effect. A dry run cannot predict remote changes or hook outcomes. Recovery previews have their own result shape.

## Review verification

Workspace Steward delegates API authentication to `gh api` for github.com and `glab api` for GitLab, including self-hosted GitLab. This reuses existing host credentials and keeps provider logic outside the Git engine. Other origin hosts are interpreted as GitLab. Use a standard host and project path with the same project for source and target. Git remotes using the secure shell transport assume HTTPS for the forge API. Fork reviews and GitHub Enterprise host selection are unsupported.

Use `ws publish --review [--title TEXT] [--description TEXT]` for changed repositories. Publication checks frozen revisions and processes dependencies before dependents and the root last. Retry with the same options after fixing authentication or a partial failure. Matching requests are reused. Inspect saved URLs and identifiers offline with `ws publish --review-status --json`.

Run `ws publish --refresh-reviews --json` to query providers and verify the configured remote trunks. A successful query can still report pending reviews. For each review the exact published, local and provider source revisions must agree. The provider must record a merge and the target must contain the reported squash commit, merge commit or source. Each unreviewed repository must already have its source reachable from the target. At least one recorded review is required for this route.

Open, closed without merge, missing and unverifiable requests cannot authorize removal. Refresh suspends prior remote eligibility until verification succeeds again. Local source and target proof refs survive cleanup. Status and cleanup use local evidence. Refresh again before cleanup if current remote evidence matters. Always require a separate cleanup decision.
