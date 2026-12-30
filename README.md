# repos

<p align="center"><img src=".github/repos-avatar.svg" width="144" height="144" alt="repos: checkouts syncing with a Git remote"></p>

<p align="center">
  <a href="https://github.com/sfrieds3/repos/actions/workflows/ci.yml"><img src="https://github.com/sfrieds3/repos/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/sfrieds3/repos/releases"><img src="https://img.shields.io/github/v/release/sfrieds3/repos" alt="Latest release"></a>
  <img src="https://img.shields.io/github/go-mod/go-version/sfrieds3/repos" alt="Go version">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/sfrieds3/repos" alt="License"></a>
</p>

Synchronize **committed Git history** between a local checkout, a named Git remote, and zero or more SSH checkouts.

`repos` treats the Git remote as the meeting point. It reads live branch tips from every configured checkout, compares the commits in a temporary bare repository (never in your working copies), and only then fast-forwards what can move cleanly. It never switches branches, stashes edits, creates branches, or rewrites history.

## Install

```sh
go install github.com/sfrieds3/repos/cmd/repos@latest
```

It's a single static Go binary with no cgo. Each release attaches Linux and macOS binaries (amd64 and arm64), so another machine can fetch one with `gh release download -R sfrieds3/repos -p 'repos_linux_amd64.tar.gz'`.

Requirements: Git 2.40+ and OpenSSH locally. The SSH checkouts need Git and a POSIX shell, not `repos`.

## Configure

Create `~/.config/repos/config.toml` (or use `$XDG_CONFIG_HOME/repos/config.toml` or `repos --config FILE`):

```toml
[repos.demo]
local = "~/code/demo"
remote = "origin"          # Git remote name; defaults to origin
branches = ["main"]        # Only these existing branches are managed

[repos.demo.checkouts.box-a]
host = "box-a"             # Same destination as `ssh box-a`
path = "~/code/demo"       # ~ expands on this box, not the laptop

[repos.demo.checkouts.box-b]
host = "box-b"
path = "~/src/demo"
```

Optional keys under `[repos.demo]`:

- `allow_dirty_fast_forward = true` lets `pull` and `sync` attempt fast-forwards with local edits. Git still refuses updates that would overwrite them, and `repos` still blocks in-progress Git operations and hidden index entries.

### Post-sync hooks

The short form is a list of commands, run in the local checkout only after it moved:

```toml
[repos.demo]
local = "~/code/demo"
branches = ["main"]
hooks = ["mise install", "pnpm install --frozen-lockfile"]
```

The table form adds control:

```toml
[repos.demo.hooks]
post_sync = ["mise install", "pnpm install --frozen-lockfile"]
when = "updated"          # default; "always" runs even when nothing moved
checkouts = ["local"]     # default; name SSH checkouts to run there too
timeout = 1800            # seconds per command; default 30 minutes
```

Hooks run after `pull` or `sync` applies updates, in each selected checkout, once per checkout (not once per branch), and only after that checkout moved unless `when = "always"`. A failing hook stops the rest of that repo's hook list and makes `repos` exit 1, but Git updates already made are not rolled back.

Each hook runs through `sh -c` in the checkout, with output streamed and these variables in its environment:

| Variable | Value |
| --- | --- |
| `REPOS_REPO` | configured repo name |
| `REPOS_CHECKOUT` | checkout the hook runs in (`local`, `box-a`, ...) |
| `REPOS_MODE` | `pull` or `sync` |
| `REPOS_BRANCHES` | every managed branch, space-separated |
| `REPOS_UPDATED` | branches updated in this checkout, space-separated |

`repos plan` previews which hooks would run and `--no-hooks` skips them.

## Commands

```sh
repos list                                    # List configured repo names without contacting any checkout
repos list --json                             # List names and local paths as JSON
repos status                                  # Check all configured repos live
repos status --pending                        # Show only repos with pending updates or blockers
repos status demo                             # Show one repo's tips and ahead/behind counts
repos status demo --checkout box-a --pending --json  # Show scoped, pending or blocked status as JSON
repos plan demo                               # Preview sync without changing any checkout
repos pull demo                               # Fast-forward from origin, never push
repos pull --all                              # Pull for all configured repos
repos sync demo                               # Apply a fresh plan for all of demo's checkouts
repos sync demo --checkout box-a               # Include only local, origin, and box-a
repos sync --all                              # Explicit opt-in to writes across all repos
repos completion zsh                          # Print a completion script
```

On a terminal, `status`, `plan`, `pull`, and `sync` show a progress line on stderr with each active repo's current step. It's omitted with `--json`, when stdout or stderr is redirected or piped, or when `TERM=dumb`.

`status` and `plan` read live refs; if tips differ, they compare commits in a temporary Git repository, never in your checkouts. `status` exits 1 if a probe or ancestry comparison is incomplete; observed divergence or a dirty checkout alone doesn't make `status` fail. `plan`, `pull`, and `sync` exit 1 if an included repo is blocked.

`status --pending` omits repos whose included branches are already in sync and have no blockers. It shows the full status of any repo with pending fast-forwards or blockers (including divergence and probe failures), and keeps the same exit codes as `status`.

`list --json` writes a JSON array of configured repos without probing their checkouts:

```json
[{"name":"demo","local":"/abs/path"}]
```

`status --json` writes a JSON array even when a `REPO` argument selects just one entry. `--checkout NAME` limits it to local and the named SSH checkout (still compared against the Git remote), and `--pending` filters out `in_sync` entries, producing `[]` if none remain.

```json
[{"name":"demo","local":"/abs/path","state":"in_sync","blockers":[],"branches":[{"name":"main","blockers":[],"checkouts":[{"name":"local","ahead":0,"behind":0,"dirty":false,"error":""}]}]}]
```

`local` is the expanded absolute checkout path. `state` is `in_sync` when no updates or blockers are found, `pending` when fast-forwards are available without blockers, or `blocked` when no safe update can be planned (for example, divergence, an unreachable endpoint, or an incomplete comparison). Repo-level `blockers` report probe or setup failures; branch-level `blockers` report what prevents that branch from syncing. `ahead` and `behind` are relative to the configured Git remote, which is not itself a checkout entry. An unavailable comparison has zero counts and a nonempty `error`. `dirty` applies to the branch checked out in that worktree. Exit codes are unchanged: `status` can write valid JSON and exit 1 after an incomplete inspection, or report observed divergence as `blocked` and exit 0. Configuration and argument errors are reported on stderr before JSON output is produced.

`pull` fast-forwards the configured branches in local and SSH checkouts to the named Git remote. It leaves checkout branches that are already ahead alone, and a diverged branch blocks the repo. It never pushes. Use `pull demo --checkout box-a` to include only local, the Git remote, and `box-a`.

`sync` can publish committed work from any included checkout, but only when one existing tip is a descendant of every other tip. It doesn't create branches, reconcile divergent histories, stash edits, or switch branches. It can fast-forward an inactive branch without touching the checkout's files, unless that branch is checked out in another worktree. By default, a dirty destination blocks the repo before writes, as do busy destinations, missing branches, and unreachable included endpoints.

Publishing uses the laptop's named Git remote and requires one push URL matching its fetch URL. A box that needs new objects fetches them from the same named remote in its own Git config and needs its own read access. When `pull` or `sync` advances a checkout branch, `repos` also updates matching remote-tracking refs according to that checkout's fetch refspecs, using the confirmed Git remote tip. Existing tracking refs are only fast-forwarded; symbolic refs are left alone. SSH uses your aliases and normal host-key verification; set up non-interactive auth in advance. No agent forwarding is requested by `repos`.

`pull --all` and `sync --all` process up to three independent repos at once. Output stays grouped by repo: one repo streams at a time, and other repos buffer their output until it's their turn. A failure in one repo doesn't stop the others, but the command exits nonzero. Configured checkouts with matching hosts and paths (including local symlinks) make the batch run serially. For entries that share Git state through other aliases, linked worktrees, or a common upstream, run them separately if they need to be updated in a particular order.

Updates across hosts are not atomic. If a later update fails, earlier successful updates stay in place; run `status` and retry after fixing the blocker. Avoid switching branches or running other Git writes on the same checkouts while a pull or sync is running.

## Zsh completion

```zsh
source <(repos completion zsh)
```

Or cache it once at shell startup, so completion never spawns `repos` interactively:

```zsh
mkdir -p ~/.cache/zsh/completions
repos completion zsh > ~/.cache/zsh/completions/_repos
fpath=(~/.cache/zsh/completions $fpath)
```

Bash and fish scripts are available with `repos completion bash` and `repos completion fish`.

## Develop

`mise install` installs the pinned Go version. `just build` builds `bin/repos`, `just test` runs the suite, and `just check` runs formatting, vet, race tests, and the cross-compile check that CI runs. The tests drive real Git repositories through an SSH transport double, so they need no network or remote hosts. `just hooks` enables the local `commit-msg` check, and CI validates every commit in a pull request.
