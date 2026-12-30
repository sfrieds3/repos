package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/sfrieds3/repos/internal/config"
	reposync "github.com/sfrieds3/repos/internal/sync"
)

func runList(cfg *config.Config, args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 0:
		for _, name := range cfg.Names() {
			fmt.Fprintln(stdout, name)
		}
	case len(args) == 1 && args[0] == "--json":
		type listedRepo struct {
			Name  string `json:"name"`
			Local string `json:"local"`
		}
		entries := make([]listedRepo, 0, len(cfg.Repos))
		for _, repo := range cfg.Repos {
			entries = append(entries, listedRepo{Name: repo.Name, Local: repo.Local().Path})
		}
		return writeJSON(stdout, stderr, entries)
	default:
		fmt.Fprint(stderr, usageText)
		return 2
	}
	return 0
}

func runStatusJSON(ctx context.Context, repos []*config.Repo, pendingOnly bool, stdout, stderr io.Writer) int {
	statuses := make([]reposync.RepoStatus, len(repos))
	succeeded := make([]bool, len(repos))
	forEachRepo(repos, inspectionWorkers, func(i int, repo *config.Repo) {
		statuses[i], succeeded[i] = reposync.ReadStatus(ctx, repo)
	})
	if pendingOnly {
		statuses = slices.DeleteFunc(statuses, func(s reposync.RepoStatus) bool { return s.State == reposync.InSync })
	}
	if writeJSON(stdout, stderr, statuses) != 0 || slices.Contains(succeeded, false) {
		return 1
	}
	return 0
}

func writeJSON(stdout, stderr io.Writer, value any) int {
	if err := json.NewEncoder(stdout).Encode(value); err != nil {
		fmt.Fprintf(stderr, "repos: write JSON: %v\n", err)
		return 1
	}
	return 0
}
