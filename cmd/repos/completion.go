package main

import (
	_ "embed"
	"errors"
	"io"
)

// Completion scripts are embedded so the binary can print them without the
// source tree: repos completion <shell>.
var (
	//go:embed _repos
	zshCompletion string
	//go:embed repos.bash
	bashCompletion string
	//go:embed repos.fish
	fishCompletion string
)

func cmdCompletion(args []string, stdout io.Writer) error {
	const help = "usage: repos completion (zsh|bash|fish)"
	if len(args) == 1 {
		var script string
		switch args[0] {
		case "zsh":
			script = zshCompletion
		case "bash":
			script = bashCompletion
		case "fish":
			script = fishCompletion
		case "-h", "--help":
			_, err := io.WriteString(stdout, help+"\n")
			return err
		}
		if script != "" {
			_, err := io.WriteString(stdout, script)
			return err
		}
	}
	return errors.New(help)
}
