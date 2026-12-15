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
	"strings"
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
	repo        *config.Repo
	path        string
	initialized bool
}

// NewGraph returns a graph backed by a temporary bare repo at path.
func NewGraph(repo *config.Repo, path string) *Graph {
	return &Graph{repo: repo, path: path}
}

// Path is the bare repository on disk.
func (g *Graph) Path() string { return g.path }

func (g *Graph) git(ctx context.Context, args ...string) (string, error) {
	return git.Run(ctx, g.repo.Local().Path, 30*time.Second,
		append([]string{"git", "--git-dir=" + g.path}, args...)...)
}

var fetchOptions = []string{
	"--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
	"--no-auto-gc", "--no-prune", "--no-prune-tags", "--refmap=",
}

// ImportTip makes one tip available in the graph, fetching it if needed.
func (g *Graph) ImportTip(ctx context.Context, ref string, source Source) error {
	if !g.initialized {
		format := "sha1"
		if len(source.OID) == 64 {
			format = "sha256"
		}
		if _, err := git.Run(ctx, "", 30*time.Second, "git", "init", "--bare", "--template=", "--object-format="+format, g.path); err != nil {
			return err
		}
		g.initialized = true
	}
	if _, err := g.git(ctx, "cat-file", "-e", source.OID+"^{commit}"); err == nil {
		return nil
	}
	ssh := git.QuoteArgs(append([]string{"ssh"}, append(append([]string{}, git.SSHOptions...), "--")...))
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
	}
	args := []string{"fetch"}
	if ssh != "" {
		args = append([]string{"-c", "core.sshCommand=" + ssh}, args...)
	}
	args = append(args, fetchOptions...)
	args = append(args, "--", source.URL, "+"+ref+":refs/repos/import")
	if _, err := g.git(ctx, args...); err != nil {
		return err
	}
	oid, err := g.git(ctx, "rev-parse", "refs/repos/import")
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
	oids := make([]string, 0, len(sources))
	seen := map[string]bool{}
	for _, source := range sources {
		if !seen[source.OID] {
			oids = append(oids, source.OID)
			seen[source.OID] = true
		}
	}
	distances := map[[2]string]Count{}
	for _, oid := range oids {
		distances[[2]string{oid, oid}] = Count{}
	}
	if len(oids) < 2 {
		return distances, nil
	}
	for _, source := range sources {
		if err := graph.ImportTip(ctx, ref, source); err != nil {
			return nil, err
		}
	}
	for i, left := range oids {
		for _, right := range oids[i+1:] {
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
