package main

import (
	"bytes"
	"io"
	"sync"
)

// repoOutputQueue gives stdout to one write-mode repo at a time. Other repos
// keep running and buffer their output until their turn. Inspection still
// prints whole blocks in completion order.
type repoOutputQueue struct {
	mu     sync.Mutex
	stdout io.Writer
	live   bool
	queue  []*repoOutput // The first repo, if any, owns stdout.
}

type repoOutput struct {
	queue  *repoOutputQueue
	buffer bytes.Buffer
	done   bool
}

func (out *repoOutput) Write(p []byte) (int, error) {
	q := out.queue
	if !q.live || len(p) == 0 {
		return out.buffer.Write(p)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.queue) == 0 {
		q.queue = append(q.queue, out)
	}
	if q.queue[0] == out {
		return q.stdout.Write(p)
	}
	if out.buffer.Len() == 0 {
		q.queue = append(q.queue, out)
	}
	return out.buffer.Write(p)
}

func (out *repoOutput) finish() {
	q := out.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.live {
		out.buffer.WriteTo(q.stdout)
		return
	}
	out.done = true
	for len(q.queue) > 0 && q.queue[0].done {
		q.queue[0] = nil
		q.queue = q.queue[1:]
		if len(q.queue) > 0 {
			// Flush the new owner's backlog before it can write live.
			q.queue[0].buffer.WriteTo(q.stdout)
		}
	}
}
