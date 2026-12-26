package proxy

import (
	"slices"
	"strings"
)

// Policy holds the operator's restrictions. It can only take away from the
// built in read only allow list; no value of it permits anything more.
type Policy struct {
	// DenyAll refuses every request.
	DenyAll bool
	// Disabled names endpoint groups to refuse, see Groups.
	Disabled []string
	// Containers hides containers from list, inspect, stats and events.
	Containers Visibility
	// RateLimit is the number of requests served per minute, 0 for no limit.
	// Pings do not count.
	RateLimit int
	// MaxRequests and MaxStreams lower the built in concurrency limits.
	MaxRequests int
	MaxStreams  int
}

// Built in concurrency limits. Event streams live long, so they have their own
// slots and cannot starve other requests.
const (
	MaxRequests = 16
	MaxStreams  = 4
)

var groups = map[endpoint]string{
	endpointPing:    "ping",
	endpointVersion: "version",
	endpointInfo:    "info",
	endpointList:    "containers",
	endpointInspect: "inspect",
	endpointStats:   "stats",
	endpointEvents:  "events",
}

// Groups are the endpoint groups that can be disabled. Ping stays, as the
// healthcheck needs it; DenyAll refuses it too.
var Groups = []string{"version", "info", "containers", "inspect", "stats", "events"}

// Label is a rule for a container label. Key may end in "*"; without HasValue
// any value matches.
type Label struct {
	Key      string
	Value    string
	HasValue bool
}

// Rules selects containers by name, which may end in "*", or by label.
type Rules struct {
	Names  []string
	Labels []Label
}

func (r Rules) empty() bool { return len(r.Names) == 0 && len(r.Labels) == 0 }

func (r Rules) match(name string, labels map[string]string) bool {
	if slices.ContainsFunc(r.Names, func(p string) bool { return matches(p, name) }) {
		return true
	}
	for _, rule := range r.Labels {
		for k, v := range labels {
			if matches(rule.Key, k) && (!rule.HasValue || rule.Value == v) {
				return true
			}
		}
	}
	return false
}

func matches(pattern, s string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(s, prefix)
	}
	return pattern == s
}

// Visibility shows the containers matching Show, or all when Show is empty,
// except those matching Hide.
type Visibility struct {
	Show Rules
	Hide Rules
}

// Active reports whether any container can be hidden.
func (v Visibility) Active() bool { return !v.Show.empty() || !v.Hide.empty() }

// Visible decides for one container. An unknown name is hidden when rules
// exist, as they could not be applied to it.
func (v Visibility) Visible(name string, labels map[string]string) bool {
	if !v.Active() {
		return true
	}
	if name == "" || v.Hide.match(name, labels) {
		return false
	}
	return v.Show.empty() || v.Show.match(name, labels)
}
