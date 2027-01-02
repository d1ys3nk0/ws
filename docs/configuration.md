# Configuration

Workspace Steward reads project-local `workspace.yml` from the canonical root checkout. The [configuration schema](../schema/workspace.schema.json) describes the file structure. Configuration version 1 declares the root trunk, child repositories, dependency order, and lifecycle hooks. State version 5 separately records each Managed Workspace and its custody.

```yaml
version: 1
root:
  trunk: main
  hooks:
    create-after:
      - id: prepare-root
        shell: ./scripts/prepare-workspace.sh
children:
  - name: api
    path: repos/api
    url: git@example.test:product/api.git
    trunk: main
    depends_on: []
```

Repository names are stable configuration identities. Paths are relative to the root. URLs and trunks must match existing canonical child checkouts. `ws pull` and `ws bootstrap` clone missing children at their configured trunks and preserve existing paths.

By default creation selects the root and every child. `--only api,web` selects exactly those children and `--except devtools` selects all other children. The root is always selected. Dependencies must be present in the selection.

Use `--root-only` to defer all children. Add them with `ws add --only api,web`. Include each dependency in the request unless it already belongs to the workspace. Repeating an existing selection succeeds without recreating worktrees. Expansion preserves existing edits. If a configured root `create-after` hook requires a clean checkout, save root changes before expanding.

## Managed paths

Reserve the top-level `.wt` directory in the root, including case variants. Keep it out of tracked trees and child paths. Workspace Steward checks the directory and its ancestors, rejects unsafe reuse and symlink aliases, and uses the canonical Git common directory's `info/exclude` for local exclusion. No tracked ignore file is required.

Valid Git branch names matching `^[a-z0-9][a-z0-9._-]{0,119}$` use the literal name unless the stem is a reserved device name. Other valid names, including names with slashes, use `.branch-` followed by the hexadecimal SHA-256 digest of the name. The Git branch retains the original spelling. Always consume the returned path.

## Remote reviews

Each repository uses its own origin and configured trunk. Authenticate the provider CLI for the origin host outside Workspace Steward. Keep credentials out of configuration, command arguments and hook output. See [review verification](automation.md#review-verification) for provider selection and cleanup requirements.

## Lifecycle hooks

Supported phases are `create-before`, `create-after`, `merge-before`, `merge-after`, `drop-before`, and `drop-after`. Hook definitions have a stable `id` and one configured runner. Hooks run in dependency order where required and are checkpointed individually for safe retry.

| Phase | Checkout |
| --- | --- |
| `create-before` | Canonical repository checkout |
| `create-after` | Managed Workspace checkout |
| `merge-before` | Managed Workspace checkout |
| `merge-after` | Canonical repository checkout after release |
| `drop-before` | Managed Workspace checkout |
| `drop-after` | Canonical repository checkout after release |

Available environment includes `WS_WORKSPACE_ID`, `WS_WORKSPACE_NAME`, `WS_ROOT`, `WS_ROOT_ORIGIN`, `WS_REPOSITORY_NAME`, `WS_REPOSITORY_PATH`, `WS_REPOSITORY_ORIGIN`, `WS_REPOSITORY_BASE`, and the selected repository inventory.

Hooks own their output: a successful hook must leave its checkout clean. Hooks must be idempotent because a process can stop after an external effect but before its completion checkpoint is persisted.

For an adopted external root, Workspace Steward records the initial root `HEAD` and creation timestamp before hooks. Root `create-before` may advance the canonical trunk; Workspace Steward then fast-forwards the still-clean external root before creating children from their configured trunks.

## Configuration drift

Workspace state records the selected repositories and executable hook definitions. Drift blocks lifecycle mutation until it is inspected and explicitly adopted with `ws recover <workspace-id> --adopt-config`. Repository identities, paths, origins, and trunks cannot be rebound through adoption.

Active state from versions before 5 is mutation-incompatible and must be finished with the previous binary. Completed version 4 records remain read-only.

## Executable rules

Optional `rules` entries name versioned manifests. Relative paths resolve from
this workspace root; absolute paths are also supported. Manifest files are read
only by `ws verify` and `ws rules`, so an unavailable external manifest does
not block lifecycle commands. The separate `schema/rules.schema.json` describes
manifest structure.

```yaml
rules:
  - name: conventions
    path: tools/conventions/rules.yaml
exceptions:
  - code: CNV-001
    path: docs/old-plan.md
    reason: Preserved historical artifact.
```

Exceptions identify an exact workspace-relative path and require a reason.
For a child, include its registered checkout path. `.` denotes the root.
Use `ws rules` or `ws rules CNV-001` to inspect rules, and `ws verify --json`
for structured results. `--select` and `--ignore` accept comma-separated rule
codes or three-letter prefixes; `--only` and `--except` select child names.
Unavailable selected checkouts cause exit 2, violations cause exit 1, and a
completed verification without error-severity findings exits 0. Unselected
repositories are listed separately.

Python checks execute with the invoking user's permissions. Use a trusted, user-managed
`PATH` for the Python and Git executables and keep user configuration outside the verified
worktree. Review the manifest
and referenced self-contained scripts, then authorize the displayed content digest
with `ws rules trust conventions`. Trust is stored outside the repository and
is invalidated by changes to covered content. Use `ws rules revoke conventions`
to revoke it. Declarative checks do not require trust or Python. Filename, path and file-content
checks inspect existing selected files; use a separate `paths-exist` rule when
files must exist.
