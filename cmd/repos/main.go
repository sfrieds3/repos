// Command repos synchronizes committed Git history between a local checkout,
// a named Git remote, and zero or more SSH checkouts.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/sfrieds3/repos/internal/config"
	"github.com/sfrieds3/repos/internal/plan"
	"github.com/sfrieds3/repos/internal/progress"
	"github.com/sfrieds3/repos/internal/style"
	reposync "github.com/sfrieds3/repos/internal/sync"
)

// version is set at release time with -X main.version.
var version = "dev"

const usageText = `repos synchronizes committed Git history across checkouts.

Usage:
  repos [--config FILE] list [--json]
  repos [--config FILE] status [REPO] [--checkout NAME] [--pending] [--json]
  repos [--config FILE] plan [REPO] [--checkout NAME]
  repos [--config FILE] pull (REPO|--all) [--checkout NAME] [--no-hooks]
  repos [--config FILE] sync (REPO|--all) [--checkout NAME] [--no-hooks]
  repos completion (zsh|bash|fish)
  repos version

Config: $XDG_CONFIG_HOME/repos/config.toml (default ~/.config/repos/config.toml)
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if version == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			version = strings.TrimPrefix(info.Main.Version, "v")
		}
	}
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	errStyle := style.Style{Enabled: style.UseColor(os.Stderr)}

	globals := flag.NewFlagSet("repos", flag.ContinueOnError)
	globals.SetOutput(stderr)
	configPath := globals.String("config", config.DefaultPath(), "config file")
	globals.Usage = func() { fmt.Fprint(stderr, usageText) }
	if err := globals.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if globals.NArg() == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	command, rest := globals.Arg(0), globals.Args()[1:]

	if command == "completion" {
		if err := cmdCompletion(rest, stdout); err != nil {
			fmt.Fprintf(stderr, "repos: %v\n", err)
			return 2
		}
		return 0
	}
	if command == "version" {
		fmt.Fprintln(stdout, "repos "+version)
		return 0
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, errStyle.Red("repos: "+err.Error(), false))
		return 1
	}
	if command == "list" {
		return runList(cfg, rest, stdout, stderr)
	}
	mode := plan.Mode(command)
	switch mode {
	case plan.Status, plan.Plan, plan.Pull, plan.Sync:
	default:
		fmt.Fprintf(stderr, "repos: unknown command %q\n", command)
		return 2
	}
	return runCommand(ctx, cfg, mode, rest, stdout, stderr)
}

type scope struct {
	repo        string
	all         bool
	checkout    string
	noHooks     bool
	pendingOnly bool
	json        bool
}

func runCommand(ctx context.Context, cfg *config.Config, mode plan.Mode, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("repos "+string(mode), flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usageText) }
	var opts scope
	flags.StringVar(&opts.checkout, "checkout", "", "include only this named box, plus local and the Git remote")
	if mode == plan.Status {
		flags.BoolVar(&opts.json, "json", false, "write JSON to stdout")
		flags.BoolVar(&opts.pendingOnly, "pending", false, "show only repos with pending updates or blockers")
	}
	write := mode == plan.Pull || mode == plan.Sync
	if write {
		flags.BoolVar(&opts.all, "all", false, "apply to all configured repos")
		flags.BoolVar(&opts.noHooks, "no-hooks", false, "skip post-sync hooks")
	}
	// Flags may follow the repo name, as argparse allowed: repos sync demo --checkout box-a.
	flagArgs, positional := splitArgs(args)
	if err := flags.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(positional) > 1 {
		fmt.Fprintf(stderr, "repos: %s accepts at most one repo\n", mode)
		return 2
	}
	if len(positional) == 1 {
		opts.repo = positional[0]
	}
	if write && (opts.repo == "") == !opts.all {
		fmt.Fprintf(stderr, "repos: %s requires exactly one repo or --all\n", mode)
		return 2
	}
	if opts.checkout != "" && opts.repo == "" {
		fmt.Fprintln(stderr, "repos: --checkout requires a repo name")
		return 2
	}
	repos, err := selectedRepos(cfg, opts)
	if err != nil {
		fmt.Fprintln(stderr, style.Style{Enabled: style.UseColor(os.Stderr)}.Red("repos: "+err.Error(), false))
		return 1
	}
	if opts.json {
		return runStatusJSON(ctx, repos, opts.pendingOnly, stdout, stderr)
	}
	return runText(ctx, mode, repos, opts, stdout, stderr)
}

const inspectionWorkers = 6

func runText(ctx context.Context, mode plan.Mode, repos []*config.Repo, opts scope, stdout, stderr io.Writer) int {
	st := style.Style{Enabled: style.UseColor(os.Stdout)}
	var line *progress.Line // Stays nil, and silent, unless on a terminal.
	process := func(repo *config.Repo, out io.Writer) bool {
		emit := func(line string) { fmt.Fprintln(out, line) }
		task := line.Start(repo.Name)
		defer task.Done()
		return reposync.Process(ctx, repo, reposync.Options{Mode: mode, Style: st, Emit: emit, Out: out, NoHooks: opts.noHooks, PendingOnly: opts.pendingOnly, Progress: task.Phase})
	}
	workers := inspectionWorkers
	write := mode.Write()
	if write {
		workers = 3 // Keep concurrent write and SSH load lower than for inspection.
		if sharedCheckouts(repos) {
			workers = 1
		}
	}
	if interactive(stdout, stderr) {
		line = progress.New(stderr, len(repos))
	}
	results := processRepos(repos, workers, write, line.Wrap(stdout), process)
	line.Close()
	for _, ok := range results {
		if !ok {
			return 1
		}
	}
	return 0
}

// interactive reports whether progress can be drawn. Both streams must be
// terminals: with stdout piped to a pager, the line would corrupt its screen.
func interactive(stdout, stderr io.Writer) bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	for _, w := range []io.Writer{stdout, stderr} {
		file, ok := w.(*os.File)
		if !ok {
			return false
		}
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}

// sharedCheckouts detects configured overlap, including symlinks to the same
// local checkout. SSH aliases and other remote path spellings are not resolved.
func sharedCheckouts(repos []*config.Repo) bool {
	if len(repos) < 2 {
		return false
	}
	owners := make(map[[2]string]*config.Repo)
	for _, repo := range repos {
		for _, checkout := range repo.Checkouts {
			path := checkout.Path
			if checkout.Host == "" {
				if real, err := filepath.EvalSymlinks(path); err == nil {
					path = real
				}
			}
			key := [2]string{checkout.Host, filepath.Clean(path)}
			if owner := owners[key]; owner != nil && owner != repo {
				return true
			}
			owners[key] = repo
		}
	}
	return false
}

// processRepos limits active repo operations independently of which repo owns stdout.
func processRepos(repos []*config.Repo, workers int, live bool, stdout io.Writer, process func(*config.Repo, io.Writer) bool) []bool {
	results := make([]bool, len(repos))
	if workers == 1 || len(repos) <= 1 {
		for i, repo := range repos {
			results[i] = process(repo, stdout)
		}
		return results
	}
	output := repoOutputQueue{stdout: stdout, live: live}
	forEachRepo(repos, workers, func(i int, repo *config.Repo) {
		out := repoOutput{queue: &output}
		results[i] = process(repo, &out)
		out.finish()
	})
	return results
}

func forEachRepo(repos []*config.Repo, workers int, visit func(int, *config.Repo)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, workers)
	for i, repo := range repos {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			visit(i, repo)
		})
	}
	wg.Wait()
}

// splitArgs separates flags from positional arguments. --checkout is the only
// flag that takes a separate value; everything else is boolean or --name=value.
func splitArgs(args []string) (flags, positional []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return flags, append(positional, args[i+1:]...)
		case strings.HasPrefix(arg, "-") && arg != "-":
			flags = append(flags, arg)
			if arg == "--checkout" && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		default:
			positional = append(positional, arg)
		}
	}
	return flags, positional
}

// selectedRepos resolves the repo and optional checkout scope.
func selectedRepos(cfg *config.Config, opts scope) ([]*config.Repo, error) {
	if opts.repo == "" {
		return cfg.Repos, nil
	}
	repo, ok := cfg.Repo(opts.repo)
	if !ok {
		return nil, fmt.Errorf("unknown repo '%s'", opts.repo)
	}
	if opts.checkout == "" {
		return []*config.Repo{repo}, nil
	}
	checkout, ok := repo.Checkout(opts.checkout)
	if !ok || checkout.Host == "" {
		return nil, fmt.Errorf("%s: unknown SSH checkout '%s'", repo.Name, opts.checkout)
	}
	scoped := *repo
	scoped.Checkouts = []config.Checkout{repo.Local(), checkout}
	return []*config.Repo{&scoped}, nil
}
