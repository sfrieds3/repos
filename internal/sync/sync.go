// Package sync orchestrates inspection, planned updates, and post-sync hooks
// for one configured repo.
package sync

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sfrieds3/repos/internal/config"
	"github.com/sfrieds3/repos/internal/git"
	"github.com/sfrieds3/repos/internal/plan"
	"github.com/sfrieds3/repos/internal/style"
)

// Options controls one repo's run.
type Options struct {
	Mode        plan.Mode
	Style       style.Style
	Emit        func(string)
	Out         io.Writer
	NoHooks     bool
	PendingOnly bool               // Status only: omit repos with no updates or blockers.
	Progress    func(phase string) // Optional: reports the step now running.
}

func (o Options) progress(phase string) {
	if o.Progress != nil {
		o.Progress(phase)
	}
}

// Updates records which branches moved in each checkout.
type Updates map[string][]string

// branchWorkers and checkoutWorkers bound concurrency inside one repo, so a
// multi-repo run does not open an unbounded number of Git connections.
const (
	branchWorkers   = 4
	checkoutWorkers = 4
)

// Process inspects one repo and, in a write mode, applies its plan and hooks.
// It reports whether the run succeeded.
func Process(ctx context.Context, repo *config.Repo, opts Options) bool {
	st := opts.Style
	refs := make([]string, 0, len(repo.Branches))
	for _, branch := range repo.Branches {
		refs = append(refs, "refs/heads/"+branch)
	}
	snapshots, url, upstream, failures := collect(ctx, repo, refs, opts)
	scratch, err := os.MkdirTemp("", "repos-")
	if err != nil {
		opts.Emit("  " + st.Red(fmt.Sprintf("cannot create scratch directory: %v", err), false))
		return false
	}
	defer os.RemoveAll(scratch)
	// Write modes keep the unborrowed graph: publishing must not depend on
	// objects that only a partial local clone could lazily supply.
	graph := plan.NewGraph(repo, filepath.Join(scratch, "graph.git"), plan.GraphOptions{
		Borrow: !opts.Mode.Write(),
	})
	opts.progress("comparing commits")
	// Branches are independent; the graph serializes the few shared writes
	// (one-time init, per-import refs) so imports can overlap.
	branches := make([]plan.BranchPlan, len(refs))
	var branchGroup sync.WaitGroup
	branchSlots := make(chan struct{}, branchWorkers)
	for i, ref := range refs {
		branchGroup.Add(1)
		branchSlots <- struct{}{}
		go func(i int, ref string) {
			defer branchGroup.Done()
			defer func() { <-branchSlots }()
			branches[i] = plan.Build(ctx, repo, ref, snapshots, url, upstream, graph, failures, opts.Mode)
		}(i, ref)
	}
	branchGroup.Wait()
	if (opts.Mode == plan.Plan || opts.Mode == plan.Sync) && !anyBlocked(branches) {
		var publishing []int
		for i, branch := range branches {
			if contains(branch.Updates, repo.Remote) {
				publishing = append(publishing, i)
			}
		}
		if len(publishing) > 0 {
			opts.progress("checking push URL")
			var pushFailures []string
			if err := pushURL(ctx, repo, url); err != nil {
				pushFailures = append(pushFailures, "publish: "+err.Error())
			}
			for _, i := range publishing {
				branches[i].Blockers = append(branches[i].Blockers, pushFailures...)
			}
		}
	}
	if opts.PendingOnly && len(failures) == 0 && !slices.ContainsFunc(branches, needsAttention) {
		return true
	}
	opts.Emit(st.Bold(repo.Name))
	for _, branch := range branches {
		for _, line := range plan.Describe(repo, branch, snapshots, upstream, opts.Mode, st) {
			opts.Emit(line)
		}
	}
	blocked := anyBlocked(branches)
	if opts.Mode == plan.Plan && !blocked {
		for _, line := range hookPreview(repo, branches, st) {
			opts.Emit(line)
		}
	}
	ok := true
	if opts.Mode.Write() {
		if blocked {
			opts.Emit("  " + st.Yellow("no changes made for this repo", false))
		} else {
			updates, err := apply(ctx, repo, branches, graph, url, opts)
			if err != nil {
				opts.Emit("  " + st.Red(fmt.Sprintf("%s stopped: %v; earlier updates are not rolled back", opts.Mode, err), false))
				ok = false
			}
			if !opts.NoHooks && !runHooks(ctx, repo, opts, updates) {
				ok = false
			}
		}
	}
	if opts.Mode == plan.Status {
		return len(failures) == 0 && !anyIncomplete(branches)
	}
	return !blocked && ok
}

func collect(ctx context.Context, repo *config.Repo, refs []string, opts Options) (map[string]git.Snapshot, string, map[string]string, []string) {
	opts.progress("reading checkouts")
	// Snapshots are read-only and independent per checkout, so overlap them.
	type snapshotResult struct {
		state git.Snapshot
		err   error
	}
	results := make([]snapshotResult, len(repo.Checkouts))
	var group sync.WaitGroup
	slots := make(chan struct{}, checkoutWorkers)
	for i, checkout := range repo.Checkouts {
		group.Add(1)
		slots <- struct{}{}
		go func(i int, checkout config.Checkout) {
			defer group.Done()
			defer func() { <-slots }()
			results[i].state, results[i].err = git.ReadSnapshot(ctx, checkout)
		}(i, checkout)
	}
	group.Wait()
	var failures []string
	snapshots := map[string]git.Snapshot{}
	for i, checkout := range repo.Checkouts {
		if results[i].err != nil {
			failures = append(failures, checkout.Name+": "+results[i].err.Error())
			continue
		}
		snapshots[checkout.Name] = results[i].state
	}
	var url string
	var upstream map[string]string
	if _, ok := snapshots[repo.Local().Name]; ok {
		url, _ = probe(&failures, repo.Remote, func() (string, error) {
			out, err := git.CheckoutRun(ctx, repo.Local(), "remote", "get-url", "--", repo.Remote)
			return strings.TrimRight(out, "\n"), err
		})
		if url != "" {
			opts.progress("querying " + repo.Remote)
			upstream, _ = probe(&failures, repo.Remote, func() (map[string]string, error) {
				return originTips(ctx, repo, refs)
			})
		}
	}
	return snapshots, url, upstream, failures
}

func originTips(ctx context.Context, repo *config.Repo, refs []string) (map[string]string, error) {
	args := append([]string{"ls-remote", "--refs", "--", repo.Remote}, refs...)
	out, err := git.CheckoutRun(ctx, repo.Local(), args...)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, ref := range refs {
		wanted[ref] = true
	}
	tips := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		oid, ref, ok := strings.Cut(line, "\t")
		if ok && wanted[ref] {
			tips[ref] = oid
		}
	}
	return tips, nil
}

func pushURL(ctx context.Context, repo *config.Repo, url string) error {
	out, err := git.CheckoutRun(ctx, repo.Local(), "remote", "get-url", "--push", "--all", "--", repo.Remote)
	if err != nil {
		return err
	}
	var urls []string
	if trimmed := strings.TrimRight(out, "\n"); trimmed != "" {
		urls = strings.Split(trimmed, "\n")
	}
	if len(urls) != 1 || urls[0] != url {
		return fmt.Errorf("%s: publishing requires one push URL matching the fetch URL", repo.Remote)
	}
	return nil
}

func apply(ctx context.Context, repo *config.Repo, branches []plan.BranchPlan, graph *plan.Graph, url string, opts Options) (Updates, error) {
	emit, st := opts.Emit, opts.Style
	updates := Updates{}
	var changed []plan.BranchPlan
	for _, branch := range branches {
		if len(branch.Updates) > 0 {
			changed = append(changed, branch)
		}
	}
	for _, branch := range changed {
		if contains(branch.Updates, repo.Remote) {
			if err := pushURL(ctx, repo, url); err != nil {
				return updates, err
			}
			break
		}
	}
	for _, branch := range changed {
		ref, target := branch.Ref, branch.Target
		name := strings.TrimPrefix(ref, "refs/heads/")
		old := branch.Tips[repo.Remote]
		opts.progress(fmt.Sprintf("verifying %s on %s", name, repo.Remote))
		tips, err := originTips(ctx, repo, []string{ref})
		if err != nil {
			return updates, err
		}
		if tips[ref] != old {
			return updates, fmt.Errorf("%s: %s moved since planning; rerun repos", repo.Remote, ref)
		}
		remoteTip := old
		if contains(branch.Updates, repo.Remote) {
			opts.progress(fmt.Sprintf("publishing %s to %s", name, repo.Remote))
			if _, err := git.CheckoutRun(ctx, repo.Local(), "publish", repo.Remote, old, target, ref, filepath.Join(graph.Path(), "objects")); err != nil {
				return updates, err
			}
			emit("  " + st.Green(fmt.Sprintf("published %s to %s: %s → %s", name, repo.Remote, short(old), short(target)), false))
			updates[repo.Remote] = append(updates[repo.Remote], name)
			remoteTip = target // A successful leased publish confirms the new remote tip.
		}
		for _, checkout := range repo.Checkouts {
			if !contains(branch.Updates, checkout.Name) {
				continue
			}
			old := branch.Tips[checkout.Name]
			allowDirty := "false"
			if repo.AllowDirtyFastForward {
				allowDirty = "true"
			}
			opts.progress(fmt.Sprintf("updating %s %s", checkout.Name, name))
			if _, err := git.CheckoutRun(ctx, checkout, "advance", ref, old, target, repo.Remote, allowDirty); err != nil {
				return updates, fmt.Errorf("%s: could not update %s: %v", checkout.Name, ref, err)
			}
			emit("  " + st.Green(fmt.Sprintf("updated %s %s: %s → %s", checkout.Name, name, short(old), short(target)), false))
			updates[checkout.Name] = append(updates[checkout.Name], name)
			if _, err := git.CheckoutRun(ctx, checkout, "track", ref, target, repo.Remote, remoteTip); err != nil {
				return updates, fmt.Errorf("%s: could not update remote-tracking refs for %s: %v", checkout.Name, ref, err)
			}
		}
	}
	return updates, nil
}

// updatedBranches records which branches moved in each checkout.
func updatedBranches(branches []plan.BranchPlan) Updates {
	updates := Updates{}
	for _, branch := range branches {
		name := strings.TrimPrefix(branch.Ref, "refs/heads/")
		for _, checkout := range branch.Updates {
			updates[checkout] = append(updates[checkout], name)
		}
	}
	return updates
}

// hookPreview lists the hooks a sync or pull would run, without running them.
func hookPreview(repo *config.Repo, branches []plan.BranchPlan, st style.Style) []string {
	hooks := repo.Hooks
	if !hooks.Enabled() {
		return nil
	}
	updates := updatedBranches(branches)
	var lines []string
	for _, checkout := range repo.Checkouts {
		if !contains(hooks.Checkouts, checkout.Name) {
			continue
		}
		if hooks.When != "always" && len(updates[checkout.Name]) == 0 {
			continue
		}
		for _, command := range hooks.PostSync {
			lines = append(lines, "    "+st.Dim(fmt.Sprintf("would run hook in %s: %s", checkout.Name, command)))
		}
	}
	return lines
}

// runHooks runs post-sync commands in every eligible checkout that moved (or
// in every eligible checkout when when = "always").
func runHooks(ctx context.Context, repo *config.Repo, opts Options, updates Updates) bool {
	hooks := repo.Hooks
	if !hooks.Enabled() {
		return true
	}
	ok := true
	for _, checkout := range repo.Checkouts {
		if !contains(hooks.Checkouts, checkout.Name) {
			continue
		}
		branches := updates[checkout.Name]
		if hooks.When != "always" && len(branches) == 0 {
			continue
		}
		for _, command := range hooks.PostSync {
			opts.Emit("  " + opts.Style.Dim("hook in "+checkout.Name+": "+command))
			opts.progress("running hook in " + checkout.Name)
			if err := runHook(ctx, repo, checkout, command, opts.Mode, branches, hooks.Timeout, opts.Out); err != nil {
				opts.Emit("  " + opts.Style.Red(fmt.Sprintf("hook failed: %s: %v", command, err), false))
				ok = false
				break
			}
		}
	}
	return ok
}

func runHook(ctx context.Context, repo *config.Repo, checkout config.Checkout, command string, mode plan.Mode, branches []string, timeout time.Duration, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	values := []struct{ key, value string }{
		{"REPOS_REPO", repo.Name},
		{"REPOS_CHECKOUT", checkout.Name},
		{"REPOS_MODE", string(mode)},
		{"REPOS_BRANCHES", strings.Join(repo.Branches, " ")},
		{"REPOS_UPDATED", strings.Join(branches, " ")},
	}
	var cmd *exec.Cmd
	if checkout.Host != "" {
		assignments := make([]string, 0, len(values))
		for _, item := range values {
			assignments = append(assignments, item.key+"="+git.Quote(item.value))
		}
		// Export first: assignments prefixed to one command are not visible to its own expansions.
		script := "cd " + remotePath(checkout.Path) + " || exit 1; export " + strings.Join(assignments, " ") + "; " + command
		args := append([]string{"ssh"}, append(append([]string{}, git.SSHOptions...), "--", checkout.Host, script)...)
		cmd = exec.CommandContext(ctx, args[0], args[1:]...)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Dir = checkout.Path
		env := os.Environ()
		for _, item := range values {
			env = append(env, item.key+"="+item.value)
		}
		cmd.Env = env
	}
	cmd.Stdin = nil
	hookOut := newIndentWriter(out, "    ")
	cmd.Stdout, cmd.Stderr = hookOut, hookOut
	// Kill the whole process group so a timed-out install does not keep running.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	err := cmd.Run()
	if newlineErr := hookOut.ensureNewline(); err == nil {
		err = newlineErr
	}
	if ctx.Err() == context.DeadlineExceeded {
		return git.ErrTimeout
	}
	return err
}

// indentWriter keeps hook output visually nested under its "hook:" header by
// prefixing every line. Empty lines stay empty so output has no trailing spaces.
type indentWriter struct {
	w      io.Writer
	prefix string
	start  bool
}

func newIndentWriter(w io.Writer, prefix string) *indentWriter {
	return &indentWriter{w: w, prefix: prefix, start: true}
}

func (iw *indentWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if iw.start && p[0] != '\n' {
			if _, err := io.WriteString(iw.w, iw.prefix); err != nil {
				return total, err
			}
			iw.start = false
		}
		end := bytes.IndexByte(p, '\n') + 1
		if end == 0 {
			end = len(p)
		}
		n, err := iw.w.Write(p[:end])
		total += n
		if p[end-1] == '\n' {
			iw.start = true
		}
		if err != nil {
			return total, err
		}
		p = p[end:]
	}
	return total, nil
}

// ensureNewline terminates a line left open by hook output, so the next
// header does not run into it.
func (iw *indentWriter) ensureNewline() error {
	if iw.start {
		return nil
	}
	iw.start = true
	_, err := io.WriteString(iw.w, "\n")
	return err
}

// remotePath quotes a checkout path for a remote shell, expanding a leading ~
// from the remote $HOME.
func remotePath(path string) string {
	if strings.HasPrefix(path, "~/") {
		return `"$HOME"/` + git.Quote(path[2:])
	}
	return git.Quote(path)
}

func probe[T any](failures *[]string, label string, fn func() (T, error)) (T, bool) {
	value, err := fn()
	if err != nil {
		var zero T
		*failures = append(*failures, label+": "+err.Error())
		return zero, false
	}
	return value, true
}

func needsAttention(branch plan.BranchPlan) bool {
	return len(branch.Updates) > 0 || len(branch.Blockers) > 0 || branch.Incomplete
}

func anyBlocked(branches []plan.BranchPlan) bool {
	for _, branch := range branches {
		if len(branch.Blockers) > 0 {
			return true
		}
	}
	return false
}

func anyIncomplete(branches []plan.BranchPlan) bool {
	for _, branch := range branches {
		if branch.Incomplete {
			return true
		}
	}
	return false
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func short(oid string) string {
	if len(oid) > 12 {
		return oid[:12]
	}
	return oid
}
