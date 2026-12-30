package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	reposync "github.com/sfrieds3/repos/internal/sync"
)

func TestListJSONDoesNotProbeCheckouts(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, "[repos.demo-app]\nlocal = \"~/missing\"\nbranches = [\"main\"]\n", false)
	t.Setenv("DEMO_OFFLINE", "box-a")
	equal(t, f.mustCLI("list", "--json"), fmt.Sprintf(`[{"name":"demo","local":%q},{"name":"demo-app","local":%q}]`+"\n", f.local, filepath.Join(f.home, "missing")))
	equal(t, f.mustCLI("list"), "demo\ndemo-app\n")
}

func TestStatusJSONShape(t *testing.T) {
	f := newFixture(t)
	t.Setenv("FORCE_COLOR", "1")
	out := f.mustCLI("status", "demo", "--checkout=box-b", "--json")
	equal(t, out, fmt.Sprintf(`[{"name":"demo","local":%q,"state":"in_sync","blockers":[],"branches":[{"name":"main","blockers":[],"checkouts":[{"name":"local","ahead":0,"behind":0,"dirty":false,"error":""},{"name":"box-b","ahead":0,"behind":0,"dirty":false,"error":""}]}]}]`+"\n", f.local))
	equal(t, f.mustCLI("status", "--pending", "--json"), "[]\n")
}

func TestStatusJSONPendingUsesRemoteCounts(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main", "other"}, "[repos.demo-app]\nlocal = \"~/demo\"\nbranches = [\"other\"]\n", false)
	for _, path := range []string{f.local, f.boxA, f.boxB} {
		f.git(path, "branch", "other")
	}
	f.git(f.local, "push", "origin", "other")
	f.commit(f.boxA, "remote change")
	f.git(f.boxA, "push", "origin", "main")
	f.commit(f.boxA, "box change")
	if err := os.WriteFile(filepath.Join(f.boxA, "tracked.txt"), []byte("uncommitted"), 0o644); err != nil {
		t.Fatal(err)
	}

	all := readJSONStatus(t, 0, "--json")
	equal(t, len(all), 2)
	equal(t, all[0].Name, "demo")
	equal(t, all[1].Name, "demo-app")
	equal(t, all[1].State, "in_sync")
	statuses := readJSONStatus(t, 0, "--json", "--pending")
	equal(t, len(statuses), 1)
	status := statuses[0]
	equal(t, status.Name, "demo")
	equal(t, status.State, "pending")
	equal(t, len(status.Branches), 2)
	main, other := status.Branches[0], status.Branches[1]
	equal(t, main.Name, "main")
	equal(t, main.Checkouts[0], reposync.CheckoutStatus{Name: "local", Behind: 1})
	equal(t, main.Checkouts[1], reposync.CheckoutStatus{Name: "box-a", Ahead: 1, Dirty: true})
	equal(t, other.Name, "other")
	equal(t, other.Checkouts[1], reposync.CheckoutStatus{Name: "box-a"})
	equal(t, f.mustCLI("status", "--json", "demo-app", "--pending"), "[]\n")
}

func TestStatusJSONDivergenceIsBlockedButSuccessful(t *testing.T) {
	f := newFixture(t)
	f.commit(f.local, "local change")
	f.commit(f.boxA, "box change")
	status := readJSONStatus(t, 0, "demo", "--pending", "--json")[0]
	equal(t, status.State, "blocked")
	branch := status.Branches[0]
	equal(t, branch.Checkouts[0], reposync.CheckoutStatus{Name: "local", Ahead: 1})
	equal(t, branch.Checkouts[1], reposync.CheckoutStatus{Name: "box-a", Ahead: 1})
	contains(t, branch.Blockers[0], "diverged histories")
}

func TestStatusJSONUnreachableCheckoutStillWritesJSON(t *testing.T) {
	f := newFixture(t)
	f.writeConfig([]string{"main"}, "[repos.demo-app]\nlocal = \"~/demo\"\nbranches = [\"main\"]\n", false)
	t.Setenv("DEMO_OFFLINE", "box-b")
	statuses := readJSONStatus(t, 1, "--json")
	equal(t, len(statuses), 2)
	status := statuses[0]
	equal(t, status.State, "blocked")
	contains(t, status.Blockers[0], "box-b: ")
	branch := status.Branches[0]
	equal(t, branch.Checkouts[0], reposync.CheckoutStatus{Name: "local"})
	contains(t, branch.Checkouts[2].Error, "demo host unavailable")
	equal(t, statuses[1].State, "in_sync")
	equal(t, len(readJSONStatus(t, 1, "demo", "--pending", "--json")), 1)
	equal(t, f.mustCLI("status", "--json", "demo", "--checkout", "box-a", "--pending"), "[]\n")
}

func TestStatusJSONIncompleteComparison(t *testing.T) {
	f := newFixture(t)
	f.git(f.boxA, "switch", "-c", "other")
	f.git(f.boxA, "symbolic-ref", "refs/heads/main", "refs/heads/other")
	status := readJSONStatus(t, 1, "demo", "--json")[0]
	equal(t, status.State, "blocked")
	branch := status.Branches[0]
	contains(t, branch.Blockers[0], "symbolic branch refs")
	equal(t, branch.Checkouts[0], reposync.CheckoutStatus{Name: "local", Error: "comparison incomplete"})
}

func TestJSONFlagScope(t *testing.T) {
	f := newFixture(t)
	for _, command := range []string{"plan", "pull", "sync"} {
		contains(t, f.failCLI(2, command, "demo", "--json"), "flag provided but not defined: -json")
	}
	contains(t, f.failCLI(2, "status", "--json", "--checkout", "box-a"), "--checkout requires a repo name")
}

func readJSONStatus(t *testing.T, wantCode int, args ...string) []reposync.RepoStatus {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"status"}, args...), &stdout, &stderr)
	if code != wantCode || stderr.Len() != 0 {
		t.Fatalf("status %v: exit %d (want %d), stderr: %s\nstdout: %s", args, code, wantCode, &stderr, &stdout)
	}
	var statuses []reposync.RepoStatus
	if err := json.Unmarshal(stdout.Bytes(), &statuses); err != nil {
		t.Fatalf("parse status %v: %v\nstdout: %s", args, err, &stdout)
	}
	return statuses
}
