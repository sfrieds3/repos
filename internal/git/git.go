// Package git runs Git commands for repos, both locally and over SSH.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/sfrieds3/repos/internal/config"
)

// SSHOptions are the options used for every non-interactive SSH call.
var SSHOptions = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=5"}

// gitEnvVars must never leak from the caller into a managed checkout.
var gitEnvVars = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_COMMON_DIR": true,
	"GIT_INDEX_FILE": true, "GIT_OBJECT_DIRECTORY": true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_NAMESPACE": true,
	"GIT_QUARANTINE_PATH": true, "GIT_PREFIX": true, "GIT_GRAFT_FILE": true,
	"GIT_SHALLOW_FILE": true,
}

// ErrTimeout is wrapped by commands that exceeded their deadline.
var ErrTimeout = errors.New("timed out")

// CommandError carries the stderr of a failed command.
type CommandError struct {
	Command string
	Stderr  string
	Err     error
}

func (e *CommandError) Error() string {
	if e.Stderr != "" {
		return e.Stderr
	}
	return fmt.Sprintf("%s exited: %v", e.Command, e.Err)
}

func (e *CommandError) Unwrap() error { return e.Err }

// Env returns the process environment with Git overrides removed and safe
// defaults added.
func Env() []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !gitEnvVars[key] {
			env = append(env, entry)
		}
	}
	return append(env,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_GRAFT_FILE="+os.DevNull,
		"LC_ALL=C",
	)
}

// Run executes one command and returns its stdout.
func Run(ctx context.Context, cwd string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = cwd
	cmd.Env = Env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", ErrTimeout
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = fmt.Sprintf("%s exited %v", args[0], err)
		}
		return "", &CommandError{Command: args[0], Stderr: message, Err: err}
	}
	return stdout.String(), nil
}

// CheckoutRun runs the checkout script in one checkout, over SSH when the
// checkout is remote. The script is shipped as arguments, not interpolated.
func CheckoutRun(ctx context.Context, checkout config.Checkout, args ...string) (string, error) {
	command := append([]string{"sh", "-c", checkoutScript, "repos", checkout.Path}, args...)
	if checkout.Host != "" {
		remote := QuoteArgs(command)
		args := append([]string{"ssh"}, SSHOptions...)
		command = append(args, "--", checkout.Host, remote)
	}
	return Run(ctx, "", 30*time.Second, command...)
}

// Snapshot is the live state of one checkout.
type Snapshot struct {
	Head      string
	Dirty     bool
	Operation string
	Shallow   bool
	Refs      map[string]string
	Occupied  map[string]bool
	Symbolic  map[string]bool
}

// UpdateBlocker explains why ref cannot be fast-forwarded here.
func (s Snapshot) UpdateBlocker(ref string, allowDirtyFastForward bool) string {
	if s.Head == ref {
		if s.Operation != "" {
			return s.Operation
		}
		if s.Dirty && !allowDirtyFastForward {
			return "dirty checkout"
		}
		return ""
	}
	if s.Occupied[ref] {
		return "checked out in another worktree"
	}
	return ""
}

// ReadSnapshot reads one checkout's head, dirty state, operation, and refs.
func ReadSnapshot(ctx context.Context, checkout config.Checkout) (Snapshot, error) {
	out, err := CheckoutRun(ctx, checkout, "snapshot")
	if err != nil {
		return Snapshot{}, err
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 4 {
		return Snapshot{}, fmt.Errorf("unexpected snapshot output")
	}
	state := Snapshot{
		Head:      lines[0],
		Dirty:     lines[1] != "",
		Operation: lines[2],
		Shallow:   lines[3] == "true",
		Refs:      map[string]string{},
		Occupied:  map[string]bool{},
		Symbolic:  map[string]bool{},
	}
	for _, row := range lines[4:] {
		if row == "" {
			continue
		}
		fields := strings.Split(row, "\t")
		if len(fields) != 4 {
			return Snapshot{}, fmt.Errorf("unexpected snapshot row %q", row)
		}
		ref, oid, busy, symref := fields[0], fields[1], fields[2], fields[3]
		state.Refs[ref] = oid
		if busy != "" {
			state.Occupied[ref] = true
		}
		if symref != "" {
			state.Symbolic[ref] = true
		}
	}
	return state, nil
}

// checkoutScript is shared by local and SSH checkouts. It keeps every Git
// command inside the configured checkout and never switches branches.
const checkoutScript = `
set -eu
unset GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE GIT_OBJECT_DIRECTORY
unset GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE GIT_QUARANTINE_PATH GIT_PREFIX
unset GIT_GRAFT_FILE GIT_SHALLOW_FILE
export GIT_TERMINAL_PROMPT=0 GIT_NO_REPLACE_OBJECTS=1 GIT_GRAFT_FILE=/dev/null
path=$1; shift
case "$path" in '~/'*) path="$HOME/${path#??}";; esac
cd "$path"
top=$(git rev-parse --show-toplevel)
if [ "$(cd "$top" && pwd -P)" != "$(pwd -P)" ]; then
    echo 'configured path is not a checkout root' >&2; exit 1
fi
if [ -z "${GIT_SSH_COMMAND+x}${GIT_SSH+x}" ] && ! git config --get core.sshCommand >/dev/null; then
    export GIT_SSH_COMMAND='ssh -o BatchMode=yes -o ConnectTimeout=5'
fi
operation() {
    for marker in MERGE_HEAD CHERRY_PICK_HEAD REVERT_HEAD rebase-merge rebase-apply sequencer BISECT_START; do
        if [ -e "$(git rev-parse --git-path "$marker")" ]; then
            printf 'Git operation in progress (%s)' "$marker"
            return
        fi
    done
}
changes() {
    git --no-optional-locks -c core.fsmonitor=false status --porcelain=v1 --untracked-files=all --ignore-submodules=none
}
hidden_entries() {
    git ls-files -v | grep -q '^[a-zS] '
}
head_ref() { git symbolic-ref --quiet HEAD || [ "$?" -eq 1 ]; }
case "$1" in
snapshot)
    head=$(head_ref); dirty=$(changes); op=$(operation); shallow=$(git rev-parse --is-shallow-repository)
    if [ -z "$op" ] && hidden_entries; then
        op='index has skip-worktree or assume-unchanged entries'
    fi
    printf '%s\n%s\n%s\n%s\n' "$head" "${dirty:+dirty}" "$op" "$shallow"
    git for-each-ref --format='%(refname)%09%(objectname)%09%(if)%(worktreepath)%(then)busy%(end)%09%(symref)' refs/heads
    ;;
advance)
    ref=$2; old=$3; target=$4; remote=$5; allow_dirty=$6
    fetch() {
        git fetch --no-tags --no-recurse-submodules --no-write-fetch-head --no-auto-gc --no-prune --no-prune-tags --refmap= -- "$@"
    }
    verify() {
        if git symbolic-ref --quiet "$ref" >/dev/null; then
            echo 'symbolic branch refs are not supported' >&2; exit 1
        fi
        if [ "$(git show-ref --verify --hash "$ref")" != "$old" ]; then
            echo 'branch moved since planning; rerun repos' >&2; exit 1
        fi
        head=$(head_ref)
        if [ "$head" = "$ref" ]; then
            op=$(operation)
            if [ -n "$op" ] || hidden_entries; then
                echo 'checkout has hidden index entries or a Git operation in progress' >&2; exit 1
            fi
            if [ "$allow_dirty" != true ]; then
                dirty=$(changes)
                if [ -n "$dirty" ]; then
                    echo 'dirty checkout' >&2; exit 1
                fi
            fi
        fi
    }
    verify
    if ! git cat-file -e "$target^{commit}" 2>/dev/null; then
        fetch "$remote" "$target"
    fi
    git merge-base --is-ancestor "$old" "$target"
    verify
    if [ "$head" = "$ref" ]; then
        [ "$(head_ref)" = "$ref" ] || { echo 'checkout switched branches; rerun repos' >&2; exit 1; }
        git -c submodule.recurse=false -c "branch.${ref#refs/heads/}.mergeOptions=" \
            merge --ff-only --no-autostash --no-overwrite-ignore "$target"
    else
        fetch . "$target:$ref"
    fi
    [ "$(git show-ref --verify --hash "$ref")" = "$target" ] || { echo 'branch did not reach planned tip' >&2; exit 1; }
    ;;
` + trackRemoteScript + `
publish)
    remote=$2; old=$3; target=$4; ref=$5; objects=$6
    export GIT_ALTERNATE_OBJECT_DIRECTORIES="$objects"
    # Use a lease as compare-and-swap only after proving the pinned update is a fast-forward.
    git merge-base --is-ancestor "$old" "$target"
    git -c "remote.$remote.mirror=false" push --no-follow-tags --recurse-submodules=no \
        "--force-with-lease=$ref:$old" -- "$remote" "$target:$ref"
    ;;
has-commit)
    GIT_NO_LAZY_FETCH=1 git cat-file -e "$2^{commit}"
    ;;
is-partial)
    if git config --get extensions.partialClone >/dev/null 2>&1 ||
        git config --get-regexp '^remote\..*\.promisor$' | grep -q true; then
        echo true
    else
        echo false
    fi
    ;;
object-dir)
    common=$(git rev-parse --git-common-dir)
    dir=$(cd "$common" && pwd -P)
    printf '%s\n' "$dir/objects"
    ;;
ssh-command) printf '%s\n' "${GIT_SSH_COMMAND-}"; git config --get core.sshCommand || [ "$?" -eq 1 ];;
*) git "$@";;
esac
`

// trackRemoteScript adds the remote-tracking operation to checkoutScript.
const trackRemoteScript = `
track)
    ref=$2; target=$3; remote=$4; remote_tip=$5
    [ "$(git show-ref --verify --hash "$ref")" = "$target" ] || { echo 'branch moved since advance; rerun repos' >&2; exit 1; }

    # Map the branch through this checkout's fetch refspecs, but write the
    # already-confirmed OID, not whatever a new fetch might observe.
    specs=$(git config --get-all "remote.$remote.fetch") || { [ "$?" -eq 1 ] && exit 0; exit 1; }
    match_source() {
        case "$1" in
            *\**)
                prefix=${1%%\**}; suffix=${1#*\*}
                case "$ref" in
                    "$prefix"*"$suffix") wildcard=${ref#"$prefix"}; wildcard=${wildcard%"$suffix"} ;;
                    *) return 1 ;;
                esac ;;
            *) [ "$ref" = "$1" ] || [ "${ref#refs/heads/}" = "$1" ] ;;
        esac
    }
    while IFS= read -r spec; do
        case "$spec" in
            ^*) if match_source "${spec#^}"; then exit 0; fi ;;
        esac
    done <<EOF
$specs
EOF
    while IFS= read -r spec; do
        spec=${spec#+}
        case "$spec" in
            ^*|*:) continue ;;
            *:refs/remotes/*) ;;
            *) continue ;;
        esac
        match_source "${spec%%:*}" || continue
        tracking=${spec#*:}
        case "$tracking" in *\**) tracking=${tracking%%\**}$wildcard${tracking#*\*} ;; esac
        # This is a fast-forward-only cache update, even for a forced refspec.
        # Never follow symbolic refs (for example a remote's HEAD alias).
        if git symbolic-ref --quiet "$tracking" >/dev/null; then continue; fi
        previous=$(git rev-parse --verify --quiet "$tracking") || [ "$?" -eq 1 ]
        if [ "$previous" = "$remote_tip" ]; then continue; fi
        if [ -n "$previous" ]; then
            git merge-base --is-ancestor "$previous" "$remote_tip" || { [ "$?" -eq 1 ] && continue; exit 1; }
        fi
        git update-ref --no-deref -m 'repos: advance remote-tracking ref' "$tracking" "$remote_tip" "$previous"
    done <<EOF
$specs
EOF
    ;;
`

// Quote renders one argument safe for a POSIX shell.
func Quote(value string) string {
	if value == "" {
		return "''"
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%_-+=:,./", r)) {
			return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
		}
	}
	return value
}

// QuoteArgs joins arguments into one shell command line.
func QuoteArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = Quote(arg)
	}
	return strings.Join(quoted, " ")
}
