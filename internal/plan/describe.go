package plan

import (
	"fmt"
	"strings"

	"github.com/sfrieds3/repos/internal/config"
	"github.com/sfrieds3/repos/internal/git"
	"github.com/sfrieds3/repos/internal/style"
)

// Describe renders one branch's endpoints, blockers, or pending updates.
func Describe(repo *config.Repo, branch BranchPlan, snapshots map[string]git.Snapshot, upstream map[string]string, mode Mode, st style.Style) []string {
	name := strings.TrimPrefix(branch.Ref, "refs/heads/")
	lines := []string{"  " + st.Cyan(name, false)}
	diverged := mode != Pull && !branch.HasTarget && !branch.Incomplete && uniqueTips(branch.Tips) > 1
	names := append([]string{repo.Remote}, checkoutNames(repo)...)
	for _, endpoint := range names {
		state, hasState := snapshots[endpoint]
		oid, hasOID := branch.Tips[endpoint]
		count := branch.Counts[endpoint]
		var details []string
		if hasOID {
			details = append(details, st.Dim(short(oid)))
		} else {
			known := upstream != nil
			if endpoint != repo.Remote {
				known = hasState
			}
			label := "unavailable"
			if known {
				label = "branch missing"
			}
			details = append(details, st.Red(label, false))
		}
		if endpoint != repo.Remote {
			if _, ok := branch.Counts[endpoint]; ok {
				switch {
				case count.Ahead > 0 && count.Behind > 0:
					details = append(details, st.Red(fmt.Sprintf("+%d/-%d vs %s", count.Ahead, count.Behind, repo.Remote), false))
				case count.Ahead > 0:
					details = append(details, st.Cyan(fmt.Sprintf("+%d/-%d vs %s", count.Ahead, count.Behind, repo.Remote), false))
				case count.Behind > 0:
					details = append(details, st.Yellow(fmt.Sprintf("+%d/-%d vs %s", count.Ahead, count.Behind, repo.Remote), false))
				default:
					details = append(details, st.Green("matches "+repo.Remote, false))
				}
			}
		}
		if hasState && state.Head == branch.Ref {
			if state.Dirty {
				details = append(details, st.Yellow("dirty", false))
			} else {
				details = append(details, st.Dim("clean"))
			}
			if state.Operation != "" {
				details = append(details, st.Red(state.Operation, false))
			}
		} else if hasState && state.Occupied[branch.Ref] {
			details = append(details, st.Yellow("checked out in another worktree", false))
		}
		label := endpoint
		switch {
		case !hasOID || (count.Ahead > 0 && count.Behind > 0) || diverged:
			label = st.Red(endpoint, true)
		case contains(branch.Updates, endpoint):
			label = st.Yellow(endpoint, true)
		}
		lines = append(lines, fmt.Sprintf("    %s: %s", label, strings.Join(details, ", ")))
	}
	switch {
	case len(branch.Blockers) > 0:
		for _, reason := range branch.Blockers {
			lines = append(lines, "    "+st.Red("blocked: "+reason, false))
		}
	case len(branch.Updates) == 0:
		message := "in sync"
		if mode == Pull {
			message = "nothing to pull"
		}
		lines = append(lines, "    "+st.Green(message, false))
	case mode != Status:
		for _, endpoint := range branch.Updates {
			state, ok := snapshots[endpoint]
			dirty := ok && state.Head == branch.Ref && state.Dirty
			action := "would fast-forward "
			detail := " to " + short(branch.Target)
			if dirty {
				action = "would attempt fast-forward of "
				detail += " (dirty checkout)"
			}
			lines = append(lines, "    "+st.Yellow(action, false)+st.Yellow(endpoint, true)+st.Yellow(detail, false))
		}
	}
	return lines
}

func checkoutNames(repo *config.Repo) []string {
	names := make([]string, 0, len(repo.Checkouts))
	for _, checkout := range repo.Checkouts {
		names = append(names, checkout.Name)
	}
	return names
}

func uniqueTips(tips map[string]string) int {
	seen := map[string]bool{}
	for _, oid := range tips {
		seen[oid] = true
	}
	return len(seen)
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
