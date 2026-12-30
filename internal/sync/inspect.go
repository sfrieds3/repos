package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/sfrieds3/repos/internal/config"
	"github.com/sfrieds3/repos/internal/git"
	"github.com/sfrieds3/repos/internal/plan"
)

// inspection holds the live observations and branch plans shared by all modes.
// On success its temporary graph must be closed after rendering or applying it.
type inspection struct {
	snapshots      map[string]git.Snapshot
	checkoutErrors map[string]error
	url            string
	upstream       map[string]string
	failures       []string
	branches       []plan.BranchPlan
	graph          *plan.Graph
}

func (v inspection) close() { os.RemoveAll(filepath.Dir(v.graph.Path())) }

func (v inspection) statusOK() bool { return len(v.failures) == 0 && !anyIncomplete(v.branches) }

func inspect(ctx context.Context, repo *config.Repo, opts Options) (inspection, error) {
	refs := make([]string, 0, len(repo.Branches))
	for _, branch := range repo.Branches {
		refs = append(refs, "refs/heads/"+branch)
	}
	view := collect(ctx, repo, refs, opts)
	scratch, err := os.MkdirTemp("", "repos-")
	if err != nil {
		return view, fmt.Errorf("cannot create scratch directory: %w", err)
	}
	// Write modes keep the unborrowed graph: publishing must not depend on
	// objects that only a partial local clone could lazily supply.
	view.graph = plan.NewGraph(repo, filepath.Join(scratch, "graph.git"), plan.GraphOptions{
		Borrow: !opts.Mode.Write(),
	})
	opts.progress("comparing commits")
	// Branches are independent; the graph serializes the few shared writes
	// (one-time init, per-import refs) so imports can overlap.
	view.branches = make([]plan.BranchPlan, len(refs))
	var branchGroup sync.WaitGroup
	branchSlots := make(chan struct{}, branchWorkers)
	for i, ref := range refs {
		branchGroup.Add(1)
		branchSlots <- struct{}{}
		go func(i int, ref string) {
			defer branchGroup.Done()
			defer func() { <-branchSlots }()
			view.branches[i] = plan.Build(ctx, repo, ref, view.snapshots, view.url, view.upstream, view.graph, view.failures, opts.Mode)
		}(i, ref)
	}
	branchGroup.Wait()
	return view, nil
}

func collect(ctx context.Context, repo *config.Repo, refs []string, opts Options) inspection {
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
	view := inspection{snapshots: map[string]git.Snapshot{}, checkoutErrors: map[string]error{}}
	for i, checkout := range repo.Checkouts {
		if results[i].err != nil {
			view.checkoutErrors[checkout.Name] = results[i].err
			view.failures = append(view.failures, checkout.Name+": "+results[i].err.Error())
			continue
		}
		view.snapshots[checkout.Name] = results[i].state
	}
	if _, ok := view.snapshots[repo.Local().Name]; ok {
		view.url, _ = probe(&view.failures, repo.Remote, func() (string, error) {
			out, err := git.CheckoutRun(ctx, repo.Local(), "remote", "get-url", "--", repo.Remote)
			return strings.TrimRight(out, "\n"), err
		})
		if view.url != "" {
			opts.progress("querying " + repo.Remote)
			view.upstream, _ = probe(&view.failures, repo.Remote, func() (map[string]string, error) {
				return originTips(ctx, repo, refs)
			})
		}
	}
	return view
}
