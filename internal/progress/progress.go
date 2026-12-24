// Package progress draws one transient status line while repos are processed,
// and keeps it from mixing with regular output on the same terminal.
package progress

import (
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const (
	interval = 100 * time.Millisecond
	// Autowrap is off while drawing, so a long line is cut at the terminal edge
	// instead of spilling onto a row that clearing would miss.
	drawStart = "\r\x1b[2K\x1b[?7l"
	drawEnd   = "\x1b[?7h"
	clearLine = "\r\x1b[2K"
)

// Line is a live status line. A nil Line is valid and does nothing.
type Line struct {
	mu      sync.Mutex
	term    io.Writer
	total   int
	done    int
	tasks   []*Task // Active tasks, oldest first.
	frame   int
	drawn   bool
	midLine bool // Regular output stopped mid-line, so drawing would erase it.
	stop    chan struct{}
	stopped sync.WaitGroup
}

// Task is one repo's entry on the line. A nil Task is valid and does nothing.
type Task struct {
	line  *Line
	name  string
	phase string
}

// New starts a line on term for total repos. Call Close to remove it.
func New(term io.Writer, total int) *Line {
	l := &Line{term: term, total: total, stop: make(chan struct{})}
	l.stopped.Go(l.animate)
	return l
}

func (l *Line) animate() {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
			l.mu.Lock()
			l.frame = (l.frame + 1) % len(frames)
			l.draw()
			l.mu.Unlock()
		}
	}
}

// Close stops the animation and clears the line.
func (l *Line) Close() {
	if l == nil {
		return
	}
	close(l.stop)
	l.stopped.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clear()
}

// Start adds a repo to the line.
func (l *Line) Start(name string) *Task {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	task := &Task{line: l, name: name}
	l.tasks = append(l.tasks, task)
	l.draw()
	return task
}

// Phase describes what the repo is doing now.
func (t *Task) Phase(phase string) {
	if t == nil {
		return
	}
	t.line.mu.Lock()
	defer t.line.mu.Unlock()
	t.phase = phase
	t.line.draw()
}

// Done removes the repo from the line.
func (t *Task) Done() {
	if t == nil {
		return
	}
	l := t.line
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, task := range l.tasks {
		if task == t {
			l.tasks = append(l.tasks[:i], l.tasks[i+1:]...)
			l.done++
			break
		}
	}
	l.draw()
}

// Wrap returns a writer for regular output that shares the terminal with the
// line: the line is cleared before each write and redrawn after it.
func (l *Line) Wrap(w io.Writer) io.Writer {
	if l == nil {
		return w
	}
	return &writer{line: l, w: w}
}

type writer struct {
	line *Line
	w    io.Writer
}

func (w *writer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return w.w.Write(p)
	}
	l := w.line
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clear()
	n, err := w.w.Write(p)
	l.midLine = p[len(p)-1] != '\n'
	l.draw()
	return n, err
}

func (l *Line) clear() {
	if l.drawn {
		io.WriteString(l.term, clearLine)
		l.drawn = false
	}
}

func (l *Line) draw() {
	if l.midLine {
		return
	}
	if len(l.tasks) == 0 {
		l.clear()
		return
	}
	parts := make([]string, len(l.tasks))
	for i, task := range l.tasks {
		parts[i] = task.name
		if task.phase != "" {
			parts[i] += ": " + task.phase
		}
	}
	text := strings.Join(parts, " · ")
	if l.total > 1 {
		text = strconv.Itoa(l.done) + "/" + strconv.Itoa(l.total) + " done · " + text
	}
	io.WriteString(l.term, drawStart+frames[l.frame]+" "+text+drawEnd)
	l.drawn = true
}
