package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSSH ignores ssh options and runs commands in $DEMO_ROOT/<host> as HOME.
// DEMO_OFFLINE blocks all commands; DEMO_NO_FETCH blocks only fetches.
// Box hosts expose only the Git subcommand; home acts as a configured Git remote.
const fakeSSH = `#!/bin/sh
while [ $# -gt 0 ]; do
    case $1 in
        -o|-p|-l) shift 2 ;;
        -G) exit 0 ;;
        --) shift ;;
        -*) shift ;;
        *) host=$1; shift; break ;;
    esac
done
if [ "$host" = "$DEMO_OFFLINE" ]; then
    echo 'demo host unavailable' >&2
    exit 1
fi
case "$host:$*" in
    "$DEMO_NO_FETCH":git-upload-pack\ *|"$DEMO_NO_FETCH":git\ upload-pack\ *)
        echo 'unexpected demo fetch' >&2; exit 1 ;;
esac
HOME="$DEMO_ROOT/$host"
export HOME
cd "$HOME" || exit 1
case "$host:$*" in
    box-*:git-upload-pack\ *)
        echo 'git-upload-pack is not on the checkout PATH' >&2
        exit 127 ;;
    home:git\ upload-pack\ *)
        echo 'configured remote expected the default upload-pack command' >&2
        exit 1 ;;
    home:git-upload-pack\ *) exec sh -c "git ${*#git-}" ;;
esac
exec sh -c "$*"
`

// fixture is one disposable repo set: an origin plus three checkouts.
type fixture struct {
	t                                     *testing.T
	root, home, cwd                       string
	local, origin, boxA, boxB, configPath string
	baseOID                               string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		t:      t,
		root:   root,
		home:   filepath.Join(root, "home"),
		cwd:    filepath.Join(root, "unrelated"),
		local:  filepath.Join(root, "home", "demo"),
		origin: filepath.Join(root, "origin.git"),
		boxA:   filepath.Join(root, "box-a", "demo's repo"),
		boxB:   filepath.Join(root, "box-b", "demo"),
	}
	for _, dir := range []string{f.home, f.cwd, filepath.Join(root, "bin")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ssh := filepath.Join(root, "bin", "ssh")
	if err := os.WriteFile(ssh, []byte(fakeSSH), 0o755); err != nil {
		t.Fatal(err)
	}

	// Drop ambient Git and color settings before pinning the test environment.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "GIT_") || key == "NO_COLOR" || key == "FORCE_COLOR" || key == "CLICOLOR_FORCE" {
			unsetenv(t, key)
		}
	}
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.home, "config"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_SSH_VARIANT", "ssh")
	t.Setenv("GIT_AUTHOR_NAME", "Demo")
	t.Setenv("GIT_COMMITTER_NAME", "Demo")
	t.Setenv("GIT_AUTHOR_EMAIL", "demo@example.com")
	t.Setenv("GIT_COMMITTER_EMAIL", "demo@example.com")
	t.Setenv("PATH", filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DEMO_ROOT", root)

	f.git(root, "init", "--bare", "--initial-branch=main", f.origin)
	f.git(root, "clone", f.origin, f.local)
	f.baseOID = f.base()
	f.git(f.local, "push", "origin", "main")
	for _, box := range []string{f.boxA, f.boxB} {
		if err := os.MkdirAll(filepath.Dir(box), 0o755); err != nil {
			t.Fatal(err)
		}
		f.git(filepath.Dir(box), "clone", f.origin, box)
	}
	f.configPath = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "repos", "config.toml")
	if err := os.MkdirAll(filepath.Dir(f.configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f.writeConfig([]string{"main"}, "", false)
	return f
}

// unsetenv removes key for the test and restores it afterwards.
func unsetenv(t *testing.T, key string) {
	t.Helper()
	old, ok := os.LookupEnv(key)
	os.Unsetenv(key)
	t.Cleanup(func() {
		if ok {
			os.Setenv(key, old)
		} else {
			os.Unsetenv(key)
		}
	})
}

func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		f.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

func (f *fixture) base() string {
	f.t.Helper()
	return f.commitFile(f.local, "base", "tracked.txt")
}

func (f *fixture) commit(dir, note string) string {
	f.t.Helper()
	return f.commitFile(dir, note, "tracked.txt")
}

func (f *fixture) commitFile(dir, note, name string) string {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(note), 0o644); err != nil {
		f.t.Fatal(err)
	}
	f.git(dir, "add", "--", name)
	f.git(dir, "commit", "-m", note)
	return f.git(dir, "rev-parse", "HEAD")
}

func (f *fixture) oid(dir, ref string) string {
	f.t.Helper()
	return f.git(dir, "rev-parse", ref)
}

func (f *fixture) writeConfig(branches []string, extra string, allowDirty bool) {
	f.t.Helper()
	quoted := make([]string, len(branches))
	for i, branch := range branches {
		quoted[i] = fmt.Sprintf("%q", branch)
	}
	var body strings.Builder
	fmt.Fprintf(&body, "[repos.demo]\nlocal = \"~/demo\"\nremote = \"origin\"\nbranches = [%s]\n", strings.Join(quoted, ", "))
	if allowDirty {
		body.WriteString("allow_dirty_fast_forward = true\n")
	}
	body.WriteString("[repos.demo.checkouts.box-a]\nhost = \"box-a\"\npath = \"~/demo's repo\"\n")
	body.WriteString("[repos.demo.checkouts.box-b]\nhost = \"box-b\"\npath = \"~/demo\"\n")
	body.WriteString(extra)
	f.write(body.String())
}

func (f *fixture) write(content string) {
	f.t.Helper()
	if err := os.WriteFile(f.configPath, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// cli runs repos in-process and returns combined output and the exit code.
func (f *fixture) cli(args ...string) (string, int) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return stdout.String() + stderr.String(), code
}

// cliEnv runs a command with temporary environment overrides.
func (f *fixture) cliEnv(env map[string]string, args ...string) (string, int) {
	saved := map[string]string{}
	present := map[string]bool{}
	for key, value := range env {
		old, ok := os.LookupEnv(key)
		saved[key], present[key] = old, ok
		os.Setenv(key, value)
	}
	out, code := f.cli(args...)
	for key := range env {
		if present[key] {
			os.Setenv(key, saved[key])
		} else {
			os.Unsetenv(key)
		}
	}
	return out, code
}

func (f *fixture) mustEnv(env map[string]string, args ...string) string {
	f.t.Helper()
	out, code := f.cliEnv(env, args...)
	if code != 0 {
		f.t.Fatalf("repos %v exited %d:\n%s", args, code, out)
	}
	return out
}

func (f *fixture) failEnv(want int, env map[string]string, args ...string) string {
	f.t.Helper()
	out, code := f.cliEnv(env, args...)
	if code != want {
		f.t.Fatalf("repos %v exited %d, want %d:\n%s", args, code, want, out)
	}
	return out
}

func (f *fixture) mustCLI(args ...string) string {
	f.t.Helper()
	out, code := f.cli(args...)
	if code != 0 {
		f.t.Fatalf("repos %v exited %d:\n%s", args, code, out)
	}
	return out
}

func (f *fixture) failCLI(want int, args ...string) string {
	f.t.Helper()
	out, code := f.cli(args...)
	if code != want {
		f.t.Fatalf("repos %v exited %d, want %d:\n%s", args, code, want, out)
	}
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func contains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("output does not contain %q:\n%s", want, got)
	}
}

func notContains(t *testing.T, got, want string) {
	t.Helper()
	if strings.Contains(got, want) {
		t.Fatalf("output unexpectedly contains %q:\n%s", want, got)
	}
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestStatusUsesGitUploadPackOnlyForSSHCheckouts(t *testing.T) {
	f := newFixture(t)
	// Both SSH tips must be fetched: neither is in the local object store.
	f.commit(f.boxA, "origin change")
	f.git(f.boxA, "push", "origin", "main")
	f.git(f.local, "remote", "set-url", "origin", "home:"+f.origin)
	target := f.commit(f.boxA, "box change")

	status := f.mustCLI("status", "demo")
	contains(t, status, "box-a: "+target[:12]+", +1/-0 vs origin")
}

func TestStatusAllAndPlanDoNotMoveRefsOrWriteFetchHead(t *testing.T) {
	f := newFixture(t)
	target := f.commit(f.boxA, "box change")
	f.writeConfig([]string{"main"}, "[repos.demo-app]\nlocal = \"~/demo\"\nbranches = [\"main\"]\n", false)
	paths := []string{f.local, f.boxA, f.boxB, f.origin}
	before := map[string]string{}
	indexes := map[string]int64{}
	for _, path := range paths {
		before[path] = f.git(path, "show-ref")
	}
	for _, path := range paths[:len(paths)-1] {
		info, err := os.Stat(filepath.Join(path, ".git/index"))
		if err != nil {
			t.Fatal(err)
		}
		indexes[path] = info.ModTime().UnixNano()
	}

	f.mustCLI("status", "--json")
	status := f.mustCLI("status")
	contains(t, status, "demo-app")
	contains(t, status, "box-a: "+target[:12]+", +1/-0 vs origin")
	pending := f.mustCLI("status", "--pending")
	contains(t, pending, "demo\n")
	contains(t, pending, "box-a: "+target[:12]+", +1/-0 vs origin")
	notContains(t, pending, "demo-app")
	equal(t, f.mustCLI("status", "demo", "--checkout", "box-b", "--pending"), "")
	plan := f.mustCLI("plan", "demo")
	contains(t, plan, "would fast-forward origin")
	contains(t, plan, "would fast-forward box-b")
	notContains(t, plan, "demo-app")

	for _, path := range paths {
		equal(t, f.git(path, "show-ref"), before[path])
	}
	for _, path := range paths[:len(paths)-1] {
		info, err := os.Stat(filepath.Join(path, ".git/index"))
		if err != nil {
			t.Fatal(err)
		}
		equal(t, info.ModTime().UnixNano(), indexes[path])
		if _, err := os.Stat(filepath.Join(path, ".git/FETCH_HEAD")); !os.IsNotExist(err) {
			t.Fatalf("%s wrote FETCH_HEAD", path)
		}
	}
}

func TestStatusPendingKeepsProbeFailuresVisible(t *testing.T) {
	f := newFixture(t)
	equal(t, f.mustCLI("status", "--pending"), "")
	t.Setenv("DEMO_OFFLINE", "box-b")
	status := f.failCLI(1, "status", "demo", "--pending")
	contains(t, status, "demo\n")
	contains(t, status, "box-b: unavailable")
}

func TestPublishSSHTipAndFastForwardEveryCheckout(t *testing.T) {
	f := newFixture(t)
	target := f.commit(f.boxA, "box change")
	out := f.mustCLI("sync", "demo")
	contains(t, out, "published main to origin")
	for _, path := range []string{f.local, f.boxA, f.boxB, f.origin} {
		equal(t, f.oid(path, "refs/heads/main"), target)
	}
	for _, path := range []string{f.local, f.boxA, f.boxB} {
		equal(t, readFile(t, filepath.Join(path, "tracked.txt")), "box change")
	}
	for _, path := range []string{f.local, f.boxB} {
		equal(t, f.oid(path, "refs/remotes/origin/main"), target)
	}
	contains(t, f.mustCLI("sync", "demo"), "in sync")
}

func TestExistingOriginTipAdvancesInactiveBranchesWithoutSwitching(t *testing.T) {
	f := newFixture(t)
	ref := "refs/heads/work/demo"
	for _, path := range []string{f.local, f.boxA, f.boxB} {
		f.git(path, "branch", "work/demo")
	}
	f.git(f.local, "push", "origin", "work/demo")
	f.git(f.boxA, "switch", "work/demo")
	target := f.commit(f.boxA, "feature on box")
	f.git(f.boxA, "push", "origin", "work/demo")
	f.writeConfig([]string{"main", "work/demo"}, "", false)

	f.mustCLI("sync", "--all")
	for _, path := range []string{f.local, f.boxA, f.boxB, f.origin} {
		equal(t, f.oid(path, ref), target)
	}
	for _, path := range []string{f.local, f.boxB} {
		equal(t, f.git(path, "branch", "--show-current"), "main")
		equal(t, readFile(t, filepath.Join(path, "tracked.txt")), "base")
	}
}

func TestPullAdvancesInactiveBranchesAndLeavesAheadCheckoutAlone(t *testing.T) {
	f := newFixture(t)
	ref := "refs/heads/work/demo"
	for _, path := range []string{f.local, f.boxA, f.boxB} {
		f.git(path, "branch", "work/demo")
	}
	f.git(f.boxA, "switch", "work/demo")
	target := f.commit(f.boxA, "published change")
	f.git(f.boxA, "push", "origin", "work/demo")
	ahead := f.commit(f.boxA, "unpublished change")
	f.writeConfig([]string{"work/demo"}, "", false)

	f.mustCLI("pull", "--all")
	for _, path := range []string{f.local, f.boxB} {
		equal(t, f.oid(path, ref), target)
		equal(t, f.oid(path, "refs/remotes/origin/work/demo"), target)
		equal(t, f.git(path, "branch", "--show-current"), "main")
		equal(t, readFile(t, filepath.Join(path, "tracked.txt")), "base")
	}
	equal(t, f.oid(f.boxA, ref), ahead)
	equal(t, f.oid(f.origin, ref), target)
	contains(t, f.mustCLI("pull", "demo"), "nothing to pull")
}

func TestPullUsesCheckoutFetchMappings(t *testing.T) {
	f := newFixture(t)
	f.write(`[repos.demo]
local = "~/demo"
remote = "upstream"
branches = ["main"]
[repos.demo.checkouts.box-a]
host = "box-a"
path = "~/demo's repo"
[repos.demo.checkouts.box-b]
host = "box-b"
path = "~/demo"
`)
	for _, path := range []string{f.local, f.boxA, f.boxB} {
		f.git(path, "remote", "add", "upstream", f.origin)
	}
	mapped := "refs/remotes/mirror/pinned-main"
	f.git(f.local, "config", "remote.upstream.fetch", "+refs/heads/*:refs/remotes/mirror/pinned-*")
	f.git(f.local, "update-ref", mapped, f.baseOID)
	f.git(f.boxA, "config", "--add", "remote.upstream.fetch", "^refs/heads/main")
	target := f.commit(f.boxB, "published change")
	f.git(f.boxB, "push", "origin", "main")
	ahead := f.commit(f.boxB, "checkout-only change")

	f.mustCLI("status", "demo")
	f.mustCLI("plan", "demo")
	equal(t, f.oid(f.local, mapped), f.baseOID)
	f.mustCLI("pull", "demo")
	equal(t, f.oid(f.local, "HEAD"), target)
	equal(t, f.oid(f.local, mapped), target)
	equal(t, f.oid(f.local, "refs/remotes/origin/main"), f.baseOID)
	equal(t, f.oid(f.boxA, "HEAD"), target)
	equal(t, f.git(f.boxA, "for-each-ref", "refs/remotes/upstream"), "")
	equal(t, f.oid(f.boxB, "HEAD"), ahead)
	equal(t, f.oid(f.origin, "refs/heads/main"), target)
	for _, path := range []string{f.local, f.boxA, f.boxB} {
		if _, err := os.Stat(filepath.Join(path, ".git/FETCH_HEAD")); !os.IsNotExist(err) {
			t.Fatalf("%s wrote FETCH_HEAD", path)
		}
	}
}

func TestPullLeavesNonFastForwardAndSymbolicTrackingRefsAlone(t *testing.T) {
	f := newFixture(t)
	tracking := "refs/remotes/origin/main"
	alias := "refs/remotes/origin/alias"
	f.git(f.local, "switch", "-c", "other")
	diverged := f.commit(f.local, "unrelated change")
	f.git(f.local, "switch", "main")
	f.git(f.local, "update-ref", tracking, diverged)
	f.git(f.local, "symbolic-ref", alias, "refs/heads/other")
	f.git(f.local, "config", "--add", "remote.origin.fetch", "+refs/heads/main:"+alias)
	target := f.commit(f.boxA, "published change")
	f.git(f.boxA, "push", "origin", "main")

	f.mustCLI("pull", "demo")
	equal(t, f.oid(f.local, "HEAD"), target)
	equal(t, f.oid(f.local, tracking), diverged)
	equal(t, f.git(f.local, "symbolic-ref", alias), "refs/heads/other")
	equal(t, f.oid(f.local, alias), diverged)
}

func TestPullBlocksDivergenceUnlessCheckoutIsExcluded(t *testing.T) {
	f := newFixture(t)
	target := f.commit(f.boxA, "published change")
	f.git(f.boxA, "push", "origin", "main")
	diverged := f.commit(f.boxB, "unpublished change")

	contains(t, f.failCLI(1, "pull", "demo"), "box-b: diverged from origin")
	equal(t, f.oid(f.local, "refs/heads/main"), f.baseOID)
	equal(t, f.oid(f.origin, "refs/heads/main"), target)

	f.mustCLI("pull", "demo", "--checkout", "box-a")
	equal(t, f.oid(f.local, "refs/heads/main"), target)
	equal(t, readFile(t, filepath.Join(f.local, "tracked.txt")), "published change")
	equal(t, f.oid(f.boxB, "refs/heads/main"), diverged)
	equal(t, f.oid(f.origin, "refs/heads/main"), target)
}

func TestListListsNamesWithoutProbingCheckouts(t *testing.T) {
	f := newFixture(t)
	t.Setenv("DEMO_OFFLINE", "box-a")
	equal(t, f.mustCLI("list"), "demo\n")
	alternate := filepath.Join(f.root, "another config.toml")
	if err := os.WriteFile(alternate, []byte("[repos.demo-app]\nlocal = \"~/missing\"\nbranches = [\"main\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	equal(t, f.mustCLI("--config", alternate, "list"), "demo-app\n")
}

func TestDivergedTipsDoNotPublishOrUpdate(t *testing.T) {
	f := newFixture(t)
	local := f.commit(f.local, "laptop change")
	box := f.commit(f.boxA, "box change")
	contains(t, f.mustCLI("status"), "diverged histories")
	contains(t, f.mustCLI("status", "--pending"), "diverged histories")
	contains(t, f.failCLI(1, "plan"), "diverged histories")
	contains(t, f.failCLI(1, "sync", "demo"), "no changes made")
	equal(t, f.oid(f.local, "refs/heads/main"), local)
	equal(t, f.oid(f.boxA, "refs/heads/main"), box)
	equal(t, f.oid(f.origin, "refs/heads/main"), f.baseOID)
	equal(t, f.oid(f.boxB, "refs/heads/main"), f.baseOID)
}

func TestPlanSkipsFetchFromDuplicateTipSource(t *testing.T) {
	f := newFixture(t)
	published := f.commit(f.boxA, "published change")
	f.git(f.boxA, "push", "origin", "main")
	f.commit(f.boxB, "unpublished change")
	diverged := f.commit(f.boxB, "another unpublished change")
	t.Setenv("DEMO_NO_FETCH", "box-a")

	out := f.failCLI(1, "plan")
	contains(t, out, "box-a: "+published[:12]+", matches origin")
	contains(t, out, "box-b: "+diverged[:12]+", +2/-1 vs origin")
	contains(t, out, "diverged histories; no tip can fast-forward every endpoint")
}

func TestOfflineBoxBlocksDefaultSyncButCanBeExplicitlyExcluded(t *testing.T) {
	f := newFixture(t)
	target := f.commit(f.local, "laptop change")
	t.Setenv("DEMO_OFFLINE", "box-b")
	status := f.failCLI(1, "status")
	contains(t, status, "box-b: unavailable")
	contains(t, f.failCLI(1, "sync", "demo"), "no changes made")
	equal(t, f.oid(f.origin, "refs/heads/main"), f.baseOID)
	f.mustCLI("sync", "demo", "--checkout", "box-a")
	equal(t, f.oid(f.origin, "refs/heads/main"), target)
	equal(t, f.oid(f.boxA, "refs/heads/main"), target)
	equal(t, f.oid(f.boxB, "refs/heads/main"), f.baseOID)
}

func TestDirtyDestinationBlocksRepoAndPreservesEdits(t *testing.T) {
	f := newFixture(t)
	f.commit(f.local, "laptop change")
	untracked := filepath.Join(f.boxB, "untracked.txt")
	if err := os.WriteFile(untracked, []byte("unsaved"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.boxB, "tracked.txt"), []byte("edited locally"), 0o644); err != nil {
		t.Fatal(err)
	}
	contains(t, f.failCLI(1, "sync", "demo"), "box-b: dirty checkout")
	equal(t, f.oid(f.origin, "refs/heads/main"), f.baseOID)
	equal(t, readFile(t, untracked), "unsaved")
	equal(t, readFile(t, filepath.Join(f.boxB, "tracked.txt")), "edited locally")
}

func TestDirtyFastForwardPreservesCompatibleEdits(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, "", true)
	target := f.commitFile(f.local, "laptop change", "incoming.txt")
	if err := os.WriteFile(filepath.Join(f.boxA, "tracked.txt"), []byte("edited locally"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.boxA, "untracked.txt"), []byte("unsaved"), 0o644); err != nil {
		t.Fatal(err)
	}

	plan := f.mustCLI("plan", "demo", "--checkout", "box-a")
	contains(t, plan, "would attempt fast-forward of box-a to "+target[:12]+" (dirty checkout)")
	equal(t, f.oid(f.boxA, "refs/heads/main"), f.baseOID)
	equal(t, f.oid(f.origin, "refs/heads/main"), f.baseOID)
	f.mustCLI("sync", "demo", "--checkout", "box-a")

	equal(t, f.oid(f.origin, "refs/heads/main"), target)
	equal(t, f.oid(f.boxA, "refs/heads/main"), target)
	equal(t, f.oid(f.boxB, "refs/heads/main"), f.baseOID)
	equal(t, readFile(t, filepath.Join(f.boxA, "tracked.txt")), "edited locally")
	equal(t, readFile(t, filepath.Join(f.boxA, "untracked.txt")), "unsaved")
	equal(t, readFile(t, filepath.Join(f.boxA, "incoming.txt")), "laptop change")
}

func TestDirtyFastForwardRefusesOverlappingEdits(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, "", true)
	target := f.commit(f.local, "upstream change")
	f.git(f.local, "push", "origin", "main")
	f.git(f.boxA, "config", "merge.autostash", "true")
	if err := os.WriteFile(filepath.Join(f.boxA, "tracked.txt"), []byte("edited locally"), 0o644); err != nil {
		t.Fatal(err)
	}

	out := f.failCLI(1, "pull", "demo")
	contains(t, out, "pull stopped: box-a:")
	contains(t, out, "would be overwritten")
	equal(t, f.oid(f.origin, "refs/heads/main"), target)
	equal(t, f.oid(f.boxA, "refs/heads/main"), f.baseOID)
	equal(t, readFile(t, filepath.Join(f.boxA, "tracked.txt")), "edited locally")
	equal(t, f.git(f.boxA, "stash", "list"), "")
}

func TestIgnoredCollisionPreservesFileAndReportsPartialSuccess(t *testing.T) {
	f := newFixture(t)
	exclude := filepath.Join(f.boxA, ".git/info/exclude")
	file, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(file, "\nignored.txt")
	file.Close()
	if err := os.WriteFile(filepath.Join(f.boxA, "ignored.txt"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := f.commitFile(f.local, "new tracked file", "ignored.txt")

	out := f.failCLI(1, "sync", "demo")
	contains(t, out, "published main to origin")
	contains(t, out, "sync stopped: box-a:")
	equal(t, readFile(t, filepath.Join(f.boxA, "ignored.txt")), "keep me")
	equal(t, f.oid(f.boxA, "refs/heads/main"), f.baseOID)
	equal(t, f.oid(f.origin, "refs/heads/main"), target)
	equal(t, f.oid(f.boxB, "refs/heads/main"), f.baseOID)
}

func TestBranchInOtherWorktreeIsBlocked(t *testing.T) {
	f := newFixture(t)
	f.git(f.boxA, "switch", "-c", "other")
	other := filepath.Join(filepath.Dir(f.boxA), "demo-linked")
	f.git(f.boxA, "worktree", "add", other, "main")
	f.commit(f.local, "laptop change")
	contains(t, f.failCLI(1, "sync", "demo"), "box-a: checked out in another worktree")
	equal(t, f.oid(f.origin, "refs/heads/main"), f.baseOID)
}

func TestMissingBranchIsNeverCreated(t *testing.T) {
	f := newFixture(t)
	f.git(f.boxB, "switch", "-c", "other")
	f.git(f.boxB, "branch", "-d", "main")
	f.commit(f.local, "laptop change")
	contains(t, f.failCLI(1, "sync", "demo"), "box-b: branch missing")
	equal(t, f.oid(f.origin, "refs/heads/main"), f.baseOID)
}

func TestSymbolicBranchDoesNotMoveItsTarget(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{f.local, f.boxB} {
		f.git(path, "branch", "alias")
	}
	f.git(f.local, "push", "origin", "alias")
	f.git(f.boxA, "symbolic-ref", "refs/heads/alias", "refs/heads/main")
	f.git(f.local, "switch", "alias")
	f.commit(f.local, "alias change")
	f.writeConfig([]string{"alias"}, "", false)

	contains(t, f.failCLI(1, "sync", "demo"), "box-a: symbolic branch refs")
	equal(t, f.oid(f.origin, "refs/heads/alias"), f.baseOID)
	equal(t, f.oid(f.boxA, "refs/heads/main"), f.baseOID)
}

func TestHiddenIndexEntriesBlockCheckedOutDestination(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, "", true)
	f.commit(f.local, "laptop change")
	f.git(f.boxA, "update-index", "--assume-unchanged", "tracked.txt")
	if err := os.WriteFile(filepath.Join(f.boxA, "tracked.txt"), []byte("hidden edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	contains(t, f.failCLI(1, "sync", "demo"), "box-a: index has skip-worktree or assume-unchanged")
	equal(t, f.oid(f.origin, "refs/heads/main"), f.baseOID)
	equal(t, readFile(t, filepath.Join(f.boxA, "tracked.txt")), "hidden edit")
}

func TestPublishUsesNamedRemoteAndRespectsExplicitPushURL(t *testing.T) {
	f := newFixture(t)
	different := filepath.Join(f.root, "different.git")
	f.git(f.root, "clone", "--bare", f.origin, different)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(f.home, "gitconfig"))
	f.git(f.local, "config", "--global", "url."+different+".pushInsteadOf", f.origin)
	f.git(f.local, "config", "remote.origin.pushurl", f.origin)
	f.git(f.local, "config", "remote.origin.mirror", "true")
	target := f.commit(f.boxA, "box change")

	f.mustCLI("sync", "demo")
	equal(t, f.oid(f.origin, "refs/heads/main"), target)
	equal(t, f.oid(different, "refs/heads/main"), f.baseOID)
}

func TestPublishDoesNotRecreateOriginBranchDeletedDuringPush(t *testing.T) {
	f := newFixture(t)
	f.commit(f.local, "laptop change")
	receive := filepath.Join(f.root, "demo-receive-pack")
	script := "#!/bin/sh\nset -eu\ngit --git-dir=\"$1\" update-ref -d refs/heads/main\nexec git receive-pack \"$1\"\n"
	if err := os.WriteFile(receive, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f.git(f.local, "config", "remote.origin.receivepack", receive)

	contains(t, f.failCLI(1, "sync", "demo"), "stale info")
	equal(t, f.git(f.origin, "for-each-ref", "refs/heads/main"), "")
	equal(t, f.oid(f.boxA, "refs/heads/main"), f.baseOID)
	equal(t, f.oid(f.boxB, "refs/heads/main"), f.baseOID)
}

func TestSyncAndCheckoutRequireExplicitScope(t *testing.T) {
	f := newFixture(t)
	for _, command := range []string{"pull", "sync"} {
		contains(t, f.failCLI(2, command), "requires exactly one repo or --all")
	}
	contains(t, f.failCLI(1, "status", "demo", "--checkout", "box"), "unknown SSH checkout")
	for _, command := range []string{"plan", "pull", "sync"} {
		contains(t, f.failCLI(2, command, "demo", "--pending"), "flag provided but not defined: -pending")
	}
}

func TestColorOutputRespectsForceColorAndNoColor(t *testing.T) {
	f := newFixture(t)
	target := f.commit(f.boxA, "box change")
	plainStatus := f.mustCLI("status")
	plainPlan := f.mustCLI("plan", "demo")
	notContains(t, plainStatus, "\x1b[")
	notContains(t, plainPlan, "\x1b[")

	forced := map[string]string{"FORCE_COLOR": "1"}
	equal(t, f.mustEnv(forced, "list"), "demo\n")
	coloredStatus := f.mustEnv(forced, "status")
	coloredPlan := f.mustEnv(forced, "plan", "demo")
	contains(t, coloredStatus, "\x1b[")
	contains(t, coloredPlan, "\x1b[")
	equal(t, stripColor(coloredStatus), plainStatus)
	equal(t, stripColor(coloredPlan), plainPlan)

	for _, endpoint := range []string{"origin", "local", "box-b"} {
		contains(t, coloredStatus, "    \x1b[1;33m"+endpoint+"\x1b[0m:")
		contains(t, coloredPlan, "    \x1b[1;33m"+endpoint+"\x1b[0m:")
		contains(t, coloredPlan, "\x1b[33mwould fast-forward \x1b[0m\x1b[1;33m"+endpoint+"\x1b[0m\x1b[33m to "+target[:12]+"\x1b[0m")
	}
	contains(t, coloredStatus, "    box-a:")
	contains(t, coloredPlan, "    box-a:")

	suppressed := f.mustEnv(map[string]string{"FORCE_COLOR": "1", "NO_COLOR": "1"}, "status")
	notContains(t, suppressed, "\x1b[")
	equal(t, suppressed, plainStatus)

	coloredSync := f.mustEnv(forced, "sync", "demo")
	contains(t, coloredSync, "\x1b[")
	strippedSync := stripColor(coloredSync)
	contains(t, strippedSync, "published main to origin")
	contains(t, strippedSync, "updated local main")

	plainErr := f.failCLI(1, "status", "missing")
	coloredErr := f.failEnv(1, forced, "status", "missing")
	notContains(t, plainErr, "\x1b[")
	contains(t, coloredErr, "\x1b[31mrepos: unknown repo 'missing'\x1b[0m")
	equal(t, stripColor(coloredErr), plainErr)
}

func TestColorHighlightsUnavailableMissingAndDivergedEndpointsInRed(t *testing.T) {
	f := newFixture(t)
	forced := map[string]string{"FORCE_COLOR": "1"}
	t.Setenv("DEMO_OFFLINE", "box-b")
	plainOffline := f.failCLI(1, "status")
	coloredOffline := f.failEnv(1, forced, "status")
	contains(t, coloredOffline, "    \x1b[1;31mbox-b\x1b[0m: \x1b[31munavailable\x1b[0m")
	equal(t, stripColor(coloredOffline), plainOffline)
	t.Setenv("DEMO_OFFLINE", "")

	f.git(f.boxB, "switch", "-c", "other")
	f.git(f.boxB, "branch", "-d", "main")
	plainMissing := f.mustCLI("status", "demo")
	coloredMissing := f.mustEnv(forced, "status", "demo")
	contains(t, coloredMissing, "    \x1b[1;31mbox-b\x1b[0m: \x1b[31mbranch missing\x1b[0m")
	equal(t, stripColor(coloredMissing), plainMissing)

	f.git(f.boxB, "switch", "main")
	f.commit(f.local, "laptop change")
	f.commit(f.boxA, "box change")
	plainDiverged := f.mustCLI("status", "demo")
	coloredDiverged := f.mustEnv(forced, "status", "demo")
	for _, endpoint := range []string{"origin", "local", "box-a", "box-b"} {
		contains(t, coloredDiverged, "    \x1b[1;31m"+endpoint+"\x1b[0m:")
	}
	equal(t, stripColor(coloredDiverged), plainDiverged)
}

func TestStaleRebaseHeadDoesNotBlockButRebaseMergeDoes(t *testing.T) {
	f := newFixture(t)
	target := f.commit(f.local, "laptop change")
	if err := os.WriteFile(filepath.Join(f.boxA, ".git/REBASE_HEAD"), []byte(f.baseOID+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	notContains(t, f.mustCLI("status", "demo"), "Git operation in progress")
	f.mustCLI("sync", "demo")
	equal(t, f.oid(f.boxA, "refs/heads/main"), target)

	next := f.commit(f.local, "second change")
	if err := os.Mkdir(filepath.Join(f.boxA, ".git/rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	contains(t, f.mustCLI("status", "demo"), "Git operation in progress (rebase-merge)")
	contains(t, f.failCLI(1, "sync", "demo"), "box-a: Git operation in progress (rebase-merge)")
	equal(t, f.oid(f.origin, "refs/heads/main"), target)
	equal(t, f.oid(f.boxA, "refs/heads/main"), target)
	equal(t, f.oid(f.local, "refs/heads/main"), next)
}

// stripColor removes ANSI SGR escapes.
func stripColor(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\x1b' && i+1 < len(text) && text[i+1] == '[' {
			i += 2
			for i < len(text) && (text[i] < '@' || text[i] > '~') {
				i++
			}
			continue
		}
		out.WriteByte(text[i])
	}
	return out.String()
}
