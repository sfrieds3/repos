// Package plan compares branch tips across a repo's checkouts and the Git
// remote, and decides what could fast-forward.
//
// Nothing here writes to a managed checkout: tips are compared in a temporary
// bare graph repository.
package plan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sfrieds3/repos/internal/config"
	"github.com/sfrieds3/repos/internal/git"
)

// Mode is the repos subcommand being executed.
type Mode string

const (
	Status Mode = "status"
	Plan   Mode = "plan"
	Pull   Mode = "pull"
	Sync   Mode = "sync"
)

// Write reports whether the mode modifies checkouts.
func (m Mode) Write() bool { return m == Pull || m == Sync }

// Source is one endpoint holding a branch tip.
type Source struct {
	Name string
	URL  string
	OID  string
}

// Count is a commit distance: commits only in the left tip, only in the right.
type Count struct {
	Ahead  int
	Behind int
}

// BranchPlan is the decision for one branch.
type BranchPlan struct {
	Ref        string
	Tips       map[string]string
	Counts     map[string]Count
	Target     string
	HasTarget  bool
	Blockers   []string
	Updates    []string
	Incomplete bool
}

// Graph is a private bare repository used to compare commits without touching
// any checkout.
type Graph struct {
	repo       *config.Repo
	path       string
	opts       GraphOptions
	initOnce   sync.Once
	initErr    error
	seq        atomic.Uint64
	format     string
	alternates bool
}

// GraphOptions tunes what an inspection graph downloads.
type GraphOptions struct {
	// Borrow lets the graph read objects from the local checkout through an
	// alternates file, so tips already present locally need no fetch.
	Borrow bool
}

// NewGraph returns a graph backed by a temporary bare repo at path.
func NewGraph(repo *config.Repo, path string, opts GraphOptions) *Graph {
	return &Graph{repo: repo, path: path, opts: opts}
}

// Path is the bare repository on disk.
func (g *Graph) Path() string { return g.path }

// borrow points the graph's object store at the local checkout through an
// alternates file, so tips that already exist there are usable without a
// fetch. Best effort: on any failure the graph just fetches normally.
func (g *Graph) borrow(ctx context.Context) {
	if !g.opts.Borrow || g.repo.Local().Host != "" {
		return
	}
	// A partial clone can lack objects for commits it still names, so its
	// object store is not a safe source for ancestry comparisons.
	partial, err := git.CheckoutRun(ctx, g.repo.Local(), "is-partial")
	if err != nil || strings.TrimSpace(partial) != "false" {
		return
	}
	out, err := git.CheckoutRun(ctx, g.repo.Local(), "object-dir")
	if err != nil {
		return
	}
	dir := strings.TrimSpace(out)
	// The alternates file is line-oriented: a multiline or relative path
	// would silently point the graph somewhere unexpected.
	if dir == "" || strings.ContainsAny(dir, "\r\n") || !filepath.IsAbs(dir) {
		return
	}
	info := filepath.Join(g.path, "objects", "info")
	if err := os.MkdirAll(info, 0o777); err != nil {
		return
	}
	if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(dir+"\n"), 0o666); err == nil {
		g.alternates = true
	}
}

func (g *Graph) git(ctx context.Context, args ...string) (string, error) {
	return git.Run(ctx, g.repo.Local().Path, 30*time.Second,
		append([]string{"git", "--git-dir=" + g.path}, args...)...)
}

var fetchOptions = []string{
	"--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
	"--no-auto-gc", "--no-prune", "--no-prune-tags", "--refmap=",
}

// borrowed reports whether oid can be used without a fetch because the local
// checkout already has it. The probe deliberately reads the checkout's own
// object store, not the graph's: objects another branch fetched are in the
// graph too, and skipping validation for them would make the outcome depend on
// worker scheduling. Lazy fetching is disabled so inspection never writes.
func (g *Graph) borrowed(ctx context.Context, oid string) bool {
	if !g.alternates || g.repo.Local().Host != "" {
		return false
	}
	_, err := git.CheckoutRun(ctx, g.repo.Local(), "has-commit", oid)
	return err == nil
}

// ensure initializes the graph repository exactly once, even when several
// branches import tips concurrently.
func (g *Graph) ensure(ctx context.Context, source Source) error {
	g.initOnce.Do(func() {
		format := "sha1"
		if len(source.OID) == 64 {
			format = "sha256"
		}
		if _, err := git.Run(ctx, "", 30*time.Second, "git", "init", "--bare", "--template=", "--object-format="+format, g.path); err != nil {
			g.initErr = err
			return
		}
		g.format = format
		g.borrow(ctx)
	})
	if g.initErr != nil {
		return g.initErr
	}
	format := "sha1"
	if len(source.OID) == 64 {
		format = "sha256"
	}
	if g.format != format {
		return fmt.Errorf("mixed object formats across endpoints; use one hash algorithm everywhere")
	}
	return nil
}

// ImportTip makes one tip available in the graph, fetching it if needed. It is
// safe to call from several branches at once: each import uses its own ref.
func (g *Graph) ImportTip(ctx context.Context, ref string, source Source) error {
	if err := g.ensure(ctx, source); err != nil {
		return err
	}
	if g.borrowed(ctx, source.OID) {
		return nil
	}
	args := []string{"fetch"}
	ssh := git.QuoteArgs(append([]string{"ssh"}, git.SSHOptions...))
	if source.Name == g.repo.Remote {
		out, err := git.CheckoutRun(ctx, g.repo.Local(), "ssh-command")
		if err != nil {
			return err
		}
		envCommand, rest, _ := strings.Cut(strings.TrimRight(out, "\n"), "\n")
		configCommand, _, _ := strings.Cut(rest, "\n")
		switch {
		case envCommand != "":
			ssh = envCommand
		case configCommand != "":
			ssh = configCommand
		case os.Getenv("GIT_SSH") != "":
			ssh = ""
		}
	} else if checkout, ok := g.repo.Checkout(source.Name); ok && checkout.Host != "" {
		// Managed SSH checkouts require Git, not a standalone git-upload-pack on PATH.
		args = append(args, "--upload-pack=git upload-pack")
	}
	if ssh != "" {
		args = append([]string{"-c", "core.sshCommand=" + ssh}, args...)
	}
	args = append(args, fetchOptions...)
	importRef := fmt.Sprintf("refs/repos/import/%d", g.seq.Add(1))
	args = append(args, "--", source.URL, "+"+ref+":"+importRef)
	if _, err := g.git(ctx, args...); err != nil {
		return err
	}
	oid, err := g.git(ctx, "rev-parse", importRef)
	if err != nil {
		return err
	}
	if strings.TrimSpace(oid) != source.OID {
		return fmt.Errorf("%s: branch moved during inspection; rerun repos", source.Name)
	}
	return nil
}

// Distance counts commits unique to each tip.
func (g *Graph) Distance(ctx context.Context, left, right string) (Count, error) {
	out, err := g.git(ctx, "rev-list", "--left-right", "--count", left+"..."+right)
	if err != nil {
		return Count{}, err
	}
	var count Count
	if _, err := fmt.Sscanf(strings.TrimSpace(out), "%d\t%d", &count.Ahead, &count.Behind); err != nil {
		return Count{}, fmt.Errorf("unexpected rev-list output %q", strings.TrimSpace(out))
	}
	return count, nil
}

// probe runs one inspection step, recording its failure instead of aborting.
func probe[T any](failures *[]string, label string, fn func() (T, error)) (T, bool) {
	value, err := fn()
	if err != nil {
		var zero T
		*failures = append(*failures, label+": "+err.Error())
		return zero, false
	}
	return value, true
}

// OrderedNames lists endpoints in display order: the Git remote, then checkouts.
func OrderedNames(repo *config.Repo, tips map[string]string) []string {
	names := make([]string, 0, len(tips))
	if _, ok := tips[repo.Remote]; ok {
		names = append(names, repo.Remote)
	}
	for _, checkout := range repo.Checkouts {
		if _, ok := tips[checkout.Name]; ok {
			names = append(names, checkout.Name)
		}
	}
	return names
}

// BranchSources gathers every endpoint that has the branch, and every
// endpoint that should have it but does not.
func BranchSources(repo *config.Repo, ref string, snapshots map[string]git.Snapshot, url string, upstream map[string]string) ([]Source, []string) {
	var sources []Source
	var missing []string
	if upstream != nil {
		if oid, ok := upstream[ref]; ok {
			sources = append(sources, Source{Name: repo.Remote, URL: url, OID: oid})
		} else {
			missing = append(missing, repo.Remote)
		}
	}
	for _, checkout := range repo.Checkouts {
		state, ok := snapshots[checkout.Name]
		if !ok {
			continue
		}
		if oid, ok := state.Refs[ref]; ok {
			sources = append(sources, Source{Name: checkout.Name, URL: checkout.Source(), OID: oid})
		} else {
			missing = append(missing, checkout.Name)
		}
	}
	return sources, missing
}

// Compare imports tips into the graph and returns pairwise distances.
func Compare(ctx context.Context, graph *Graph, ref string, sources []Source) (map[[2]string]Count, error) {
	unique := make([]Source, 0, len(sources))
	seen := map[string]bool{}
	distances := map[[2]string]Count{}
	for _, source := range sources {
		oid := source.OID
		if !seen[oid] {
			// Retain the first source for each tip, in inspection order.
			unique = append(unique, source)
			seen[oid] = true
			distances[[2]string{oid, oid}] = Count{}
		}
	}
	if len(unique) < 2 {
		return distances, nil
	}
	for _, source := range unique {
		if err := graph.ImportTip(ctx, ref, source); err != nil {
			return nil, err
		}
	}
	for i, source := range unique {
		for _, other := range unique[i+1:] {
			left, right := source.OID, other.OID
			count, err := graph.Distance(ctx, left, right)
			if err != nil {
				return nil, err
			}
			distances[[2]string{left, right}] = count
			distances[[2]string{right, left}] = Count{Ahead: count.Behind, Behind: count.Ahead}
		}
	}
	return distances, nil
}

// Build decides what can happen to one branch.
func Build(ctx context.Context, repo *config.Repo, ref string, snapshots map[string]git.Snapshot, url string, upstream map[string]string, graph *Graph, failures []string, mode Mode) BranchPlan {
	sources, missing := BranchSources(repo, ref, snapshots, url, upstream)
	tips := map[string]string{}
	for _, source := range sources {
		tips[source.Name] = source.OID
	}
	blockers := append([]string{}, failures...)
	for _, name := range missing {
		blockers = append(blockers, name+": branch missing (not created automatically)")
	}
	branch := BranchPlan{Ref: ref, Tips: tips, Counts: map[string]Count{}, Blockers: blockers}
	var symbolic []string
	for _, checkout := range repo.Checkouts {
		if state, ok := snapshots[checkout.Name]; ok && state.Symbolic[ref] {
			symbolic = append(symbolic, checkout.Name)
		}
	}
	if len(symbolic) > 0 {
		for _, name := range symbolic {
			branch.Blockers = append(branch.Blockers, name+": symbolic branch refs are not supported")
		}
		branch.Incomplete = true
		return branch
	}
	for _, checkout := range repo.Checkouts {
		if state, ok := snapshots[checkout.Name]; ok && state.Shallow {
			branch.Blockers = append(branch.Blockers, "shallow checkout; ancestry cannot be verified reliably")
			branch.Incomplete = true
			return branch
		}
	}
	distances, ok := probe(&branch.Blockers, "compare tips", func() (map[[2]string]Count, error) {
		return Compare(ctx, graph, ref, sources)
	})
	if !ok {
		branch.Incomplete = true
		return branch
	}
	order := OrderedNames(repo, tips)
	origin, hasOrigin := tips[repo.Remote]
	if hasOrigin {
		for _, name := range order {
			branch.Counts[name] = distances[[2]string{tips[name], origin}]
		}
	}
	if mode == Pull {
		if hasOrigin {
			branch.Target, branch.HasTarget = origin, true
		}
		for _, name := range order {
			count := branch.Counts[name]
			if count.Behind > 0 && count.Ahead == 0 {
				branch.Updates = append(branch.Updates, name)
			}
		}
		for _, name := range order {
			count := branch.Counts[name]
			if count.Ahead > 0 && count.Behind > 0 {
				branch.Blockers = append(branch.Blockers, fmt.Sprintf("%s: diverged from %s; cannot fast-forward", name, repo.Remote))
			}
		}
	} else {
		for _, name := range order {
			oid := tips[name]
			eligible := true
			for _, other := range order {
				if distances[[2]string{tips[other], oid}].Ahead != 0 {
					eligible = false
					break
				}
			}
			if eligible {
				branch.Target, branch.HasTarget = oid, true
				break
			}
		}
		for _, name := range order {
			if branch.HasTarget && tips[name] != branch.Target {
				branch.Updates = append(branch.Updates, name)
			}
		}
		if !branch.HasTarget && len(tips) > 0 {
			branch.Blockers = append(branch.Blockers, "diverged histories; no tip can fast-forward every endpoint")
		}
	}
	for _, name := range branch.Updates {
		if state, ok := snapshots[name]; ok {
			if why := state.UpdateBlocker(ref, repo.AllowDirtyFastForward); why != "" {
				branch.Blockers = append(branch.Blockers, name+": "+why)
			}
		}
	}
	return branch
}
