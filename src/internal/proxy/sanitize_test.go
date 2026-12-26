package proxy

import (
	"maps"
	"testing"
)

// Labels share the attribute map with daemon values; a label named like one of
// those must not pass on events where the daemon does not set it.
func TestEventAttributesDoNotLeakLabels(t *testing.T) {
	all := map[string]string{
		"name": "web", "image": "nginx", "exitCode": "SECRET", "signal": "SECRET",
		"container": "SECRET", "token": "SECRET",
	}
	tests := []struct {
		typ, action string
		extra, want map[string]string
	}{
		{"container", "start", nil, map[string]string{"name": "web", "image": "nginx"}},
		{"container", "die", map[string]string{"exitCode": "1"}, map[string]string{"name": "web", "image": "nginx", "exitCode": "1"}},
		{"container", "die", nil, map[string]string{"name": "web", "image": "nginx"}},
		{"container", "kill", map[string]string{"signal": "15"}, map[string]string{"name": "web", "image": "nginx", "signal": "15"}},
		{"container", "stop", map[string]string{"signal": "15", "exitCode": "1"}, map[string]string{"name": "web", "image": "nginx"}},
		{"image", "pull", nil, map[string]string{"name": "web"}},
		{"volume", "create", nil, map[string]string{"name": "web"}},
		{"network", "connect", map[string]string{"container": "abc"}, map[string]string{"name": "web", "container": "abc"}},
	}
	for _, tc := range tests {
		in := maps.Clone(all)
		maps.Copy(in, tc.extra)
		got := labelFilter(nil).event(event{Type: tc.typ, Action: tc.action, Actor: actor{Attributes: in}}).Actor.Attributes
		if !maps.Equal(got, tc.want) {
			t.Errorf("%s %s = %v, want %v", tc.typ, tc.action, got, tc.want)
		}
	}
}
