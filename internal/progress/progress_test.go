package progress

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// screen records terminal and regular output in one stream. Line serializes
// every write, so it needs no lock of its own.
type screen struct{ bytes.Buffer }

// visible replays clears, leaving what a terminal would show.
func (s *screen) visible() string {
	text := strings.NewReplacer("\x1b[?7l", "", "\x1b[?7h", "").Replace(s.String())
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if at := strings.LastIndex(line, clearLine); at >= 0 {
			lines[i] = line[at+len(clearLine):]
		}
	}
	return strings.Join(lines, "\n")
}

// freeze stops the animation so assertions can read the screen.
func freeze(l *Line) {
	close(l.stop)
	l.stopped.Wait()
}

func TestLineStaysBelowOutput(t *testing.T) {
	var term screen
	l := New(&term, 2)
	freeze(l)
	out := l.Wrap(&term)
	demo := l.Start("demo")
	demo.Phase("reading checkouts")
	other := l.Start("other")
	io.WriteString(out, "demo\n")
	want := "demo\n" + frames[l.frame] + " 0/2 done · demo: reading checkouts · other"
	if got := term.visible(); got != want {
		t.Fatalf("screen = %q, want %q", got, want)
	}
	demo.Done()
	other.Done()
	if got := term.visible(); got != "demo\n" {
		t.Fatalf("screen = %q, want the line cleared", got)
	}
}

func TestLineKeepsPartialOutput(t *testing.T) {
	var term screen
	l := New(&term, 1)
	freeze(l)
	out := l.Wrap(&term)
	task := l.Start("demo")
	task.Phase("running hook in local")
	io.WriteString(out, "downloading")
	task.Phase("still running")
	if got := term.visible(); got != "downloading" {
		t.Fatalf("screen = %q, want the partial line untouched", got)
	}
	io.WriteString(out, " done\n")
	if got := term.visible(); !strings.HasPrefix(got, "downloading done\n") || !strings.HasSuffix(got, "demo: still running") {
		t.Fatalf("screen = %q, want the line redrawn after the newline", got)
	}
}

func TestNilLine(t *testing.T) {
	var l *Line
	var out bytes.Buffer
	task := l.Start("demo")
	task.Phase("reading checkouts")
	task.Done()
	l.Close()
	if l.Wrap(&out) != &out {
		t.Fatal("a nil line must not wrap output")
	}
}
