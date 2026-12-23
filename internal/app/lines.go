package app

import (
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

const keepLines = 200

// Line is a line of the log.
type Line struct {
	Time int64  `json:"time"` // ms since 1970
	Text string `json:"text"`
}

// Lines is a log that remembers its last lines.
type Lines struct {
	out io.Writer // may be nil

	mu     sync.Mutex
	recent []Line
}

// Write takes one line, as log.Logger writes them.
func (l *Lines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recent = append(l.recent, Line{time.Now().UnixMilli(), strings.TrimSpace(string(b))})
	if n := len(l.recent) - keepLines; n > 0 {
		l.recent = slices.Delete(l.recent, 0, n)
	}
	if l.out != nil {
		return l.out.Write(b)
	}
	return len(b), nil
}

// Recent is the last lines, the oldest first.
func (l *Lines) Recent() []Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Line{}, l.recent...)
}
