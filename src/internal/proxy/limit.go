package proxy

import (
	"sync"
	"time"
)

// window counts requests in fixed one minute windows.
type window struct {
	limit int // 0 is no limit
	now   func() time.Time

	mu    sync.Mutex
	start time.Time
	used  int
}

func (w *window) take() bool {
	if w.limit <= 0 {
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if now := w.now(); now.Sub(w.start) >= time.Minute {
		w.start, w.used = now, 0
	}
	if w.used >= w.limit {
		return false
	}
	w.used++
	return true
}
