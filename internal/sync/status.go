package sync

import (
	"context"
	"slices"

	"github.com/sfrieds3/repos/internal/config"
	"github.com/sfrieds3/repos/internal/plan"
)

const InSync = "in_sync"

// RepoStatus is the structured status of one repo, in configuration order.
type RepoStatus struct {
	Name     string         `json:"name"`
	Local    string         `json:"local"`
	State    string         `json:"state"`
	Blockers []string       `json:"blockers"`
	Branches []BranchStatus `json:"branches"`
}

type BranchStatus struct {
	Name      string           `json:"name"`
	Blockers  []string         `json:"blockers"`
	Checkouts []CheckoutStatus `json:"checkouts"`
}

type CheckoutStatus struct {
	Name   string `json:"name"`
	Ahead  int    `json:"ahead"`
	Behind int    `json:"behind"`
	Dirty  bool   `json:"dirty"`
	Error  string `json:"error"`
}

// ReadStatus produces structured status and reports the same success as text
// status. A blocked repo isn't necessarily a failed inspection.
func ReadStatus(ctx context.Context, repo *config.Repo) (RepoStatus, bool) {
	view, err := inspect(ctx, repo, Options{Mode: plan.Status})
	if err != nil {
		view.failures = append(view.failures, err.Error())
		// Preserve the configured branch/checkout shape even without a graph.
		view.branches = make([]plan.BranchPlan, len(repo.Branches))
		for i, name := range repo.Branches {
			view.branches[i].Ref = "refs/heads/" + name
		}
	} else {
		defer view.close()
	}
	status := RepoStatus{
		Name: repo.Name, Local: repo.Local().Path, State: view.statusState(),
		Blockers: append([]string{}, view.failures...),
		Branches: make([]BranchStatus, 0, len(repo.Branches)),
	}
	for i, branch := range view.branches {
		item := BranchStatus{
			Name: repo.Branches[i], Blockers: append([]string{}, branch.Blockers...),
			Checkouts: make([]CheckoutStatus, 0, len(repo.Checkouts)),
		}
		for _, checkout := range repo.Checkouts {
			item.Checkouts = append(item.Checkouts, view.checkoutStatus(branch, checkout.Name))
		}
		status.Branches = append(status.Branches, item)
	}
	return status, view.statusOK()
}

func (v inspection) statusState() string {
	if !v.statusOK() || anyBlocked(v.branches) {
		return "blocked"
	}
	if slices.ContainsFunc(v.branches, needsAttention) {
		return "pending"
	}
	return InSync
}

func (v inspection) checkoutStatus(branch plan.BranchPlan, name string) CheckoutStatus {
	snapshot := v.snapshots[name]
	count, compared := branch.Counts[name]
	item := CheckoutStatus{
		Name: name, Ahead: count.Ahead, Behind: count.Behind,
		Dirty: snapshot.Head == branch.Ref && snapshot.Dirty,
	}
	switch {
	case v.checkoutErrors[name] != nil:
		item.Error = v.checkoutErrors[name].Error()
	case snapshot.Refs[branch.Ref] == "":
		item.Error = "branch missing"
	case v.upstream == nil:
		item.Error = "Git remote unavailable"
	case v.upstream[branch.Ref] == "":
		item.Error = "branch missing on Git remote"
	case !compared:
		item.Error = "comparison incomplete"
	}
	return item
}
