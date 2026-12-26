package proxy

import (
	"log/slog"
	"maps"
	"net/http"
	"sync"
)

// At most this many warnings and errors are written per minute, so that a flood
// of bad requests cannot fill the disk. The rest are only counted.
const linesPerMinute = 10

type audit struct {
	log *slog.Logger

	mu               sync.Mutex
	allowed, denied  map[string]int
	warnings, errors int
	suppressed       int
}

func newAudit(log *slog.Logger) *audit {
	return &audit{log: log, allowed: map[string]int{}, denied: map[string]int{}}
}

// clip bounds client controlled values. The JSON handler escapes them.
func clip(s string) string {
	if len(s) > 200 {
		return s[:200] + "..."
	}
	return s
}

func (a *audit) allow(group string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.allowed[group]++
}

// deny records a refused request. Query values are never logged.
func (a *audit) deny(r *http.Request, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.denied[reason]++
	if a.warnings >= linesPerMinute {
		a.suppressed++
		return
	}
	a.warnings++
	a.log.Warn("request denied", "reason", reason, "method", clip(r.Method), "path", clip(r.URL.EscapedPath()))
}

func (a *audit) failure(message string, r *http.Request, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.errors >= linesPerMinute {
		a.suppressed++
		return
	}
	a.errors++
	a.log.Error(message, "path", clip(r.URL.EscapedPath()), "error", err)
}

// flush writes the summary of the past minute and starts the next.
func (a *audit) flush() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.allowed) > 0 || len(a.denied) > 0 {
		a.log.Info("request summary", "allowed", maps.Clone(a.allowed), "denied", maps.Clone(a.denied))
	}
	if a.suppressed > 0 {
		a.log.Warn("log lines suppressed", "count", a.suppressed)
	}
	clear(a.allowed)
	clear(a.denied)
	a.warnings, a.errors, a.suppressed = 0, 0, 0
}
