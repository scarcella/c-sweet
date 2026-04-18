package main

import (
	"strings"
	"sync"
)

// RingBuf is a thread-safe fixed-capacity ring buffer for terminal output.
type RingBuf struct {
	mu   sync.Mutex
	buf  []byte
	cap  int
	head int // next write position
	full bool
}

func NewRingBuf(capacity int) *RingBuf {
	return &RingBuf{
		buf: make([]byte, capacity),
		cap: capacity,
	}
}

func (r *RingBuf) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := len(p)
	if n >= r.cap {
		// data is larger than buffer — keep only the tail
		copy(r.buf, p[n-r.cap:])
		r.head = 0
		r.full = true
		return n, nil
	}

	// how much fits before wrap
	space := r.cap - r.head
	if n <= space {
		copy(r.buf[r.head:], p)
	} else {
		copy(r.buf[r.head:], p[:space])
		copy(r.buf, p[space:])
	}

	r.head = (r.head + n) % r.cap
	if !r.full && r.head < n {
		// we wrapped — buffer is now full
		r.full = true
	}
	return n, nil
}

// String returns the buffered content in order.
func (r *RingBuf) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.full {
		return string(r.buf[:r.head])
	}
	// content is from head..end + start..head
	result := make([]byte, r.cap)
	tail := r.cap - r.head
	copy(result, r.buf[r.head:])
	copy(result[tail:], r.buf[:r.head])
	return string(result)
}

// Lines returns up to n most recent lines from the buffer.
func (r *RingBuf) Lines(n int) []string {
	s := r.String()
	lines := strings.Split(s, "\n")
	// trim trailing empty line from split
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
