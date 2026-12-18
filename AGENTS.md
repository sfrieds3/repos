# Working on repos

`repos` is a Go CLI that synchronizes committed Git history across a local checkout, a Git remote, and SSH checkouts. See [README.md](README.md) for configuration and behavior.

## Where things live

- `cmd/repos/`: CLI parsing, output, hooks entry points, completion scripts, and the end-to-end tests (`main_test.go`, `hooks_test.go`).
- `internal/config/`: TOML loading and validation, including `[repos.NAME.hooks]`.
- `internal/git/`: environment sanitizing, command execution, the shared checkout shell script, and snapshots.
- `internal/plan/`: tip comparison in a temporary bare graph repo, branch decisions, and rendering.
- `internal/sync/`: per-repo orchestration, applying plans, and running hooks.
- `internal/style/`: ANSI color detection and helpers.

## Invariants

- Never modify a managed checkout while inspecting it. Comparisons happen in the temporary graph repository; `status` and `plan` must not move refs or write `FETCH_HEAD`.
- Updates are fast-forward only and use leases as compare-and-swap. Keep the shell script's verification (`verify`) around every write.
- SSH invocations are non-interactive (`BatchMode=yes`, `ConnectTimeout=5`); the remote needs only Git and a POSIX shell.
- Hook commands are user-owned shell, not code to sanitize, but Git commands still run with a sanitized environment. Hooks stream output and never roll back Git updates.

## Checks

- `mise install` installs the pinned Go version. `just build`, `just test`, `just check`.
- Use Conventional Commit titles for PRs; release-please versions from the squash commit. `just hooks` enables the local commit-msg check.
