package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/sfrieds3/repos/internal/config"
)

func TestSharedCheckouts(t *testing.T) {
	local, other := t.TempDir(), t.TempDir()
	alias := filepath.Join(other, "alias")
	if err := os.Symlink(local, alias); err != nil {
		t.Fatal(err)
	}
	repos := []*config.Repo{
		{Checkouts: []config.Checkout{{Path: local}, {Host: "box", Path: "~/demo"}}},
		{Checkouts: []config.Checkout{{Path: other}, {Host: "box", Path: "~/demo-app"}}},
	}
	equal(t, sharedCheckouts(repos), false)
	repos[1].Checkouts[0].Path = alias
	equal(t, sharedCheckouts(repos), true)
	repos[1].Checkouts[0].Path = other
	repos[1].Checkouts[1].Path = "~/demo"
	equal(t, sharedCheckouts(repos), true)
}

func TestRepoOutputStreamsAndHandsOffWithoutInterleaving(t *testing.T) {
	var stdout bytes.Buffer
	q := repoOutputQueue{stdout: &stdout, live: true}
	first, second, third := repoOutput{queue: &q}, repoOutput{queue: &q}, repoOutput{queue: &q}

	io.WriteString(&first, "first start\n")
	io.WriteString(&second, "second start\n")
	io.WriteString(&third, "third complete\n")
	third.finish()
	equal(t, stdout.String(), "first start\n")

	io.WriteString(&first, "first end\n")
	first.finish()
	equal(t, stdout.String(), "first start\nfirst end\nsecond start\n")

	io.WriteString(&second, "second end\n")
	equal(t, stdout.String(), "first start\nfirst end\nsecond start\nsecond end\n")
	second.finish()
	equal(t, stdout.String(), "first start\nfirst end\nsecond start\nsecond end\nthird complete\n")
}
