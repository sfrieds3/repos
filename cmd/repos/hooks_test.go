package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (f *fixture) path(parts ...string) string {
	return filepath.Join(append([]string{f.root}, parts...)...)
}

func fileExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	return err == nil
}

func TestPostSyncHookRunsOnlyForUpdatedCheckouts(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
post_sync = ['echo "$REPOS_CHECKOUT:$REPOS_UPDATED" >> "$HOME/hooks.log"']
`, false)

	f.mustCLI("sync", "demo")
	if fileExists(t, filepath.Join(f.home, "hooks.log")) {
		t.Fatal("hook ran with nothing to update")
	}

	f.commit(f.boxA, "box change")
	f.mustCLI("sync", "demo")
	log := readFile(t, filepath.Join(f.home, "hooks.log"))
	contains(t, log, "local:main")
	equal(t, strings.Count(log, "\n"), 1)
	if fileExists(t, filepath.Join(f.root, "box-b", "hooks.log")) {
		t.Fatal("hook ran for a checkout not in hooks.checkouts")
	}

	f.mustCLI("sync", "demo")
	equal(t, readFile(t, filepath.Join(f.home, "hooks.log")), log)
}

func TestPostSyncHookEnvironment(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
post_sync = ['printf "%s|%s|%s|%s|%s\n" "$REPOS_REPO" "$REPOS_CHECKOUT" "$REPOS_MODE" "$REPOS_BRANCHES" "$REPOS_UPDATED" > "$HOME/hook-env"']
`, false)
	f.commit(f.boxA, "box change")
	f.mustCLI("sync", "demo")
	equal(t, readFile(t, filepath.Join(f.home, "hook-env")), "demo|local|sync|main|main\n")
}

func TestPostSyncHookRunsOncePerCheckoutForSeveralBranches(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{f.local, f.boxA, f.boxB} {
		f.git(path, "branch", "work/demo")
	}
	f.git(f.local, "push", "origin", "work/demo")
	f.git(f.boxA, "switch", "work/demo")
	f.commit(f.boxA, "feature on box")
	f.git(f.boxA, "push", "origin", "work/demo")
	f.commit(f.boxB, "main change")
	f.writeConfig([]string{"main", "work/demo"}, `
[repos.demo.hooks]
post_sync = ['echo "$REPOS_UPDATED" >> "$HOME/hooks.log"']
`, false)

	f.mustCLI("sync", "demo")
	equal(t, readFile(t, filepath.Join(f.home, "hooks.log")), "main work/demo\n")
}

func TestPostSyncHookFailureDoesNotRollBackGitUpdates(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
post_sync = ['exit 3', 'echo second >> "$HOME/second.log"']
`, false)
	target := f.commit(f.boxA, "box change")

	out := f.failCLI(1, "sync", "demo")
	contains(t, out, "hook failed: exit 3")
	if fileExists(t, filepath.Join(f.home, "second.log")) {
		t.Fatal("hooks after a failure should not run")
	}
	for _, path := range []string{f.origin, f.local, f.boxB} {
		equal(t, f.oid(path, "refs/heads/main"), target)
	}
}

func TestNoHooksSkipsPostSyncHooks(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
post_sync = ['echo ran > "$HOME/hooks.log"']
`, false)
	f.commit(f.boxA, "box change")
	f.mustCLI("sync", "demo", "--no-hooks")
	if fileExists(t, filepath.Join(f.home, "hooks.log")) {
		t.Fatal("--no-hooks still ran the hook")
	}
}

func TestHooksWhenAlwaysRunsWithoutUpdates(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
when = "always"
post_sync = ['echo ran > "$HOME/hooks.log"']
`, false)
	f.mustCLI("sync", "demo")
	equal(t, readFile(t, filepath.Join(f.home, "hooks.log")), "ran\n")
}

func TestPlanPreviewsHooksWithoutRunningThem(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
post_sync = ['echo ran > "$HOME/hooks.log"']
`, false)
	f.commit(f.boxA, "box change")
	out := f.mustCLI("plan", "demo")
	contains(t, out, "would run hook in local: echo ran")
	if fileExists(t, filepath.Join(f.home, "hooks.log")) {
		t.Fatal("plan ran a hook")
	}
}

func TestHookRunsInSelectedRemoteCheckout(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
checkouts = ["box-b"]
post_sync = ['echo "$REPOS_CHECKOUT:$REPOS_UPDATED" > "$HOME/hooks.log"']
`, false)
	f.commit(f.boxA, "box change")
	out := f.mustCLI("sync", "demo")
	contains(t, out, `  hook in box-b: echo "$REPOS_CHECKOUT:$REPOS_UPDATED" > "$HOME/hooks.log"`+"\n")
	equal(t, readFile(t, filepath.Join(f.root, "box-b", "hooks.log")), "box-b:main\n")
	if fileExists(t, filepath.Join(f.home, "hooks.log")) {
		t.Fatal("hook ran in a checkout not listed in hooks.checkouts")
	}
}

func TestHookOutputIsIndentedUnderItsHeader(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, `
[repos.demo.hooks]
post_sync = ['printf "one\n\ntwo"', 'echo second']
`, false)
	f.commit(f.boxA, "box change")
	out := f.mustCLI("sync", "demo")
	want := "  hook: printf \"one\\n\\ntwo\"\n    one\n\n    two\n  hook: echo second\n    second\n"
	contains(t, out, want)
}

func TestHooksListShorthandUsesDefaults(t *testing.T) {
	f := newFixture(t)
	f.write(`[repos.demo]
local = "~/demo"
branches = ["main"]
hooks = ['echo "$REPOS_MODE:$REPOS_UPDATED" > "$HOME/hooks.log"']

[repos.demo.checkouts.box-a]
host = "box-a"
path = "~/demo's repo"

[repos.demo.checkouts.box-b]
host = "box-b"
path = "~/demo"
`)
	f.commit(f.boxA, "box change")
	f.mustCLI("sync", "demo")
	equal(t, readFile(t, filepath.Join(f.home, "hooks.log")), "sync:main\n")
}
