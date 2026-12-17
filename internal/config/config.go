// Package config loads and validates the repos TOML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	// DefaultRemote is the Git remote used when a repo does not name one.
	DefaultRemote = "origin"
	// DefaultHookTimeout bounds a post-sync hook.
	DefaultHookTimeout = 30 * time.Minute
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Checkout is one working copy of a repo: the local one or a named SSH box.
type Checkout struct {
	Name string
	Host string
	Path string
}

// Source names the checkout for display, host-prefixed when it is remote.
func (c Checkout) Source() string {
	if c.Host != "" {
		return c.Host + ":" + c.Path
	}
	return c.Path
}

// Hooks are commands run after pull or sync updates checkouts.
type Hooks struct {
	PostSync  []string
	When      string // "updated" (default) or "always"
	Checkouts []string
	Timeout   time.Duration
}

// Enabled reports whether any hook command is configured.
func (h Hooks) Enabled() bool { return len(h.PostSync) > 0 }

// Repo is one validated [repos.NAME] entry.
type Repo struct {
	Name                  string
	Remote                string
	Branches              []string
	Checkouts             []Checkout
	AllowDirtyFastForward bool
	Hooks                 Hooks
}

// Local returns the local checkout, always the first one.
func (r *Repo) Local() Checkout { return r.Checkouts[0] }

// Checkout finds a checkout by name.
func (r *Repo) Checkout(name string) (Checkout, bool) {
	for _, checkout := range r.Checkouts {
		if checkout.Name == name {
			return checkout, true
		}
	}
	return Checkout{}, false
}

// Config is the ordered set of configured repos.
type Config struct {
	Repos []*Repo
}

// Names returns the configured repo names in file order.
func (c *Config) Names() []string {
	names := make([]string, len(c.Repos))
	for i, repo := range c.Repos {
		names[i] = repo.Name
	}
	return names
}

// Repo finds a repo by name.
func (c *Config) Repo(name string) (*Repo, bool) {
	for _, repo := range c.Repos {
		if repo.Name == name {
			return repo, true
		}
	}
	return nil, false
}

// DefaultPath is $XDG_CONFIG_HOME/repos/config.toml or ~/.config/repos/config.toml.
func DefaultPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "repos", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "repos", "config.toml")
	}
	return filepath.Join(home, ".config", "repos", "config.toml")
}

// Expand resolves a leading ~/ against the current home directory.
func Expand(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

type rawConfig struct {
	Repos map[string]rawRepo `toml:"repos"`
}

type rawRepo struct {
	Local                 *string                `toml:"local"`
	Remote                *string                `toml:"remote"`
	Branches              []string               `toml:"branches"`
	Checkouts             map[string]rawCheckout `toml:"checkouts"`
	AllowDirtyFastForward bool                   `toml:"allow_dirty_fast_forward"`
	// hooks is either a command list or a table; decode it lazily.
	Hooks toml.Primitive `toml:"hooks"`
}

type rawCheckout struct {
	Host *string `toml:"host"`
	Path *string `toml:"path"`
}

type rawHooks struct {
	PostSync  []string `toml:"post_sync"`
	When      *string  `toml:"when"`
	Checkouts []string `toml:"checkouts"`
	Timeout   *int     `toml:"timeout"`
}

// Load reads and validates a configuration file.
func Load(path string) (*Config, error) {
	file, err := os.Open(Expand(path))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var raw rawConfig
	meta, err := toml.NewDecoder(file).Decode(&raw)
	if err != nil {
		return nil, err
	}
	if len(raw.Repos) == 0 {
		return nil, errors.New("configure at least one repo under [repos.NAME]")
	}
	cfg := &Config{}
	seen := map[string]bool{}
	for _, name := range repoOrder(meta, raw.Repos) {
		repo, err := parseRepo(name, raw.Repos[name], &meta)
		if err != nil {
			return nil, err
		}
		cfg.Repos = append(cfg.Repos, repo)
		seen[name] = true
	}
	// Checked after parsing so keys hidden behind toml.Primitive (hooks) count.
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		return nil, fmt.Errorf("unknown key: %s", undecoded[0])
	}
	return cfg, nil
}

// repoOrder preserves the file's declaration order of [repos.NAME] tables.
func repoOrder(meta toml.MetaData, repos map[string]rawRepo) []string {
	var order []string
	seen := map[string]bool{}
	for _, key := range meta.Keys() {
		if len(key) == 2 && key[0] == "repos" && !seen[key[1]] {
			if _, ok := repos[key[1]]; ok {
				order = append(order, key[1])
				seen[key[1]] = true
			}
		}
	}
	// Implicit tables may not appear in the key list; keep every repo, sorted.
	var rest []string
	for name := range repos {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	for i := 0; i < len(rest); i++ {
		for j := i + 1; j < len(rest); j++ {
			if rest[j] < rest[i] {
				rest[i], rest[j] = rest[j], rest[i]
			}
		}
	}
	return append(order, rest...)
}

func checkedName(value, label string) (string, error) {
	if !namePattern.MatchString(value) {
		return "", fmt.Errorf("invalid %s: %q", label, value)
	}
	return value, nil
}

func checkedPath(value, label string) (string, error) {
	if !strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "~/") ||
		strings.ContainsAny(value, "\x00\r\n") {
		return "", fmt.Errorf("%s must be an absolute or ~/ path", label)
	}
	return value, nil
}

func parseRepo(name string, raw rawRepo, meta *toml.MetaData) (*Repo, error) {
	if _, err := checkedName(name, "repo name"); err != nil {
		return nil, err
	}
	if raw.Local == nil {
		return nil, fmt.Errorf("%s.local is required", name)
	}
	local, err := checkedPath(*raw.Local, name+".local")
	if err != nil {
		return nil, err
	}
	remote := DefaultRemote
	if raw.Remote != nil {
		if remote, err = checkedName(*raw.Remote, name+".remote"); err != nil {
			return nil, err
		}
	}
	if len(raw.Branches) == 0 {
		return nil, fmt.Errorf("%s.branches must be a nonempty list of branch names", name)
	}
	branches := make([]string, 0, len(raw.Branches))
	seenBranch := map[string]bool{}
	for _, branch := range raw.Branches {
		if branch == "" || strings.HasPrefix(branch, "-") {
			return nil, fmt.Errorf("%s: invalid branch %q", name, branch)
		}
		if err := exec.Command("git", "check-ref-format", "refs/heads/"+branch).Run(); err != nil {
			return nil, fmt.Errorf("%s: invalid branch %q", name, branch)
		}
		if !seenBranch[branch] {
			branches = append(branches, branch)
			seenBranch[branch] = true
		}
	}
	repo := &Repo{
		Name:                  name,
		Remote:                remote,
		Branches:              branches,
		Checkouts:             []Checkout{{Name: "local", Path: Expand(local)}},
		AllowDirtyFastForward: raw.AllowDirtyFastForward,
	}
	reserved := map[string]bool{"local": true, remote: true}
	for label, entry := range raw.Checkouts {
		if _, err := checkedName(label, "checkout name"); err != nil {
			return nil, err
		}
		if reserved[label] {
			return nil, fmt.Errorf("%s: reserved checkout name %q", name, label)
		}
		if entry.Host == nil || entry.Path == nil {
			return nil, fmt.Errorf("%s.%s needs host and path", name, label)
		}
		host, err := checkedName(*entry.Host, name+"."+label+".host")
		if err != nil {
			return nil, err
		}
		path, err := checkedPath(*entry.Path, name+"."+label+".path")
		if err != nil {
			return nil, err
		}
		repo.Checkouts = append(repo.Checkouts, Checkout{Name: label, Host: host, Path: path})
	}
	// Map iteration is unordered; keep SSH checkouts in a stable, sorted order.
	sort.Slice(repo.Checkouts[1:], func(i, j int) bool {
		return repo.Checkouts[1+i].Name < repo.Checkouts[1+j].Name
	})

	if meta.IsDefined("repos", name, "hooks") {
		hooks, err := parseHooks(name, meta, raw.Hooks, repo.Checkouts)
		if err != nil {
			return nil, err
		}
		repo.Hooks = hooks
	}
	return repo, nil
}

// parseHooks accepts either a command list (hooks = ["cmd", ...]) or the full
// table form ([repos.NAME.hooks] with post_sync, when, checkouts, timeout).
func parseHooks(name string, meta *toml.MetaData, primitive toml.Primitive, checkouts []Checkout) (Hooks, error) {
	var commands []string
	if err := meta.PrimitiveDecode(primitive, &commands); err == nil {
		hooks := Hooks{When: "updated", Checkouts: []string{"local"}, Timeout: DefaultHookTimeout}
		for _, command := range commands {
			if strings.TrimSpace(command) == "" {
				return Hooks{}, fmt.Errorf("%s.hooks entries must be nonempty", name)
			}
		}
		hooks.PostSync = commands
		return hooks, nil
	}
	var raw rawHooks
	if err := meta.PrimitiveDecode(primitive, &raw); err != nil {
		return Hooks{}, fmt.Errorf("%s.hooks must be a list of commands or a table: %v", name, err)
	}
	return parseHooksTable(name, &raw, checkouts)
}

func parseHooksTable(name string, raw *rawHooks, checkouts []Checkout) (Hooks, error) {
	hooks := Hooks{When: "updated", Checkouts: []string{"local"}, Timeout: DefaultHookTimeout}
	for _, command := range raw.PostSync {
		if strings.TrimSpace(command) == "" {
			return Hooks{}, fmt.Errorf("%s.hooks.post_sync entries must be nonempty", name)
		}
		hooks.PostSync = append(hooks.PostSync, command)
	}
	if raw.When != nil {
		if *raw.When != "updated" && *raw.When != "always" {
			return Hooks{}, fmt.Errorf("%s.hooks.when must be \"updated\" or \"always\"", name)
		}
		hooks.When = *raw.When
	}
	if raw.Timeout != nil {
		if *raw.Timeout <= 0 {
			return Hooks{}, fmt.Errorf("%s.hooks.timeout must be a positive number of seconds", name)
		}
		hooks.Timeout = time.Duration(*raw.Timeout) * time.Second
	}
	if raw.Checkouts != nil {
		hooks.Checkouts = nil
		known := map[string]bool{}
		for _, checkout := range checkouts {
			known[checkout.Name] = true
		}
		seen := map[string]bool{}
		for _, checkout := range raw.Checkouts {
			if !known[checkout] {
				return Hooks{}, fmt.Errorf("%s.hooks.checkouts: unknown checkout %q", name, checkout)
			}
			if !seen[checkout] {
				hooks.Checkouts = append(hooks.Checkouts, checkout)
				seen[checkout] = true
			}
		}
		if len(hooks.Checkouts) == 0 {
			return Hooks{}, fmt.Errorf("%s.hooks.checkouts must name at least one checkout", name)
		}
	}
	return hooks, nil
}
