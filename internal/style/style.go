// Package style renders ANSI color when the output stream supports it.
package style

import (
	"os"
	"strings"
)

// Style wraps text in ANSI codes only when enabled.
type Style struct {
	Enabled bool
}

func (s Style) wrap(code, text string) string {
	if !s.Enabled {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// Bold renders bold text.
func (s Style) Bold(text string) string { return s.wrap("1", text) }

// Dim renders dim text.
func (s Style) Dim(text string) string { return s.wrap("2", text) }

// Red renders red text, optionally bold.
func (s Style) Red(text string, bold bool) string {
	if bold {
		return s.wrap("1;31", text)
	}
	return s.wrap("31", text)
}

// Green renders green text, optionally bold.
func (s Style) Green(text string, bold bool) string {
	if bold {
		return s.wrap("1;32", text)
	}
	return s.wrap("32", text)
}

// Yellow renders yellow text, optionally bold.
func (s Style) Yellow(text string, bold bool) string {
	if bold {
		return s.wrap("1;33", text)
	}
	return s.wrap("33", text)
}

// Cyan renders cyan text, optionally bold.
func (s Style) Cyan(text string, bold bool) string {
	if bold {
		return s.wrap("1;36", text)
	}
	return s.wrap("36", text)
}

// UseColor decides whether to color output written to file.
func UseColor(file *os.File) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if force := os.Getenv("FORCE_COLOR"); force != "" && force != "0" {
		return true
	}
	if force := os.Getenv("CLICOLOR_FORCE"); force != "" && force != "0" {
		return true
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// Strip removes ANSI escapes, for comparing colored and plain output in tests.
func Strip(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\x1b' && i+1 < len(text) && text[i+1] == '[' {
			i += 2
			for i < len(text) && (text[i] < '@' || text[i] > '~') {
				i++
			}
			continue
		}
		out.WriteByte(text[i])
	}
	return out.String()
}
