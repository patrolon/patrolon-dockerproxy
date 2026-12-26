package config

import (
	"log/slog"
	"testing"
)

func TestDefaults(t *testing.T) {
	c, err := Load([]string{"PATH=/bin", "HTTP_PROXY=http://p", "PROXY_HIDE_CONTAINERS=", "PROXY_DENY_ALL=  "})
	if err != nil {
		t.Fatal(err)
	}
	if c.Network != "unix" || c.Address != "/run/patrolon/docker.sock" || c.Socket != "/var/run/docker.sock" ||
		c.LogLevel != slog.LevelInfo || len(c.Labels) == 0 || c.Policy.DenyAll || c.Policy.Containers.Active() {
		t.Fatalf("%+v", c)
	}
}

func TestLoad(t *testing.T) {
	c, err := Load([]string{
		"PROXY_LISTEN=tcp://:2375", "PROXY_ALLOWED_LABELS=a, b*", "PROXY_LOG_LEVEL=debug", "PROXY_DENY_ALL=true",
		"PROXY_DISABLE_ENDPOINTS=stats,events", "PROXY_HIDE_CONTAINERS=db-*", "PROXY_SHOW_LABELS=tier=public,patrolon.show",
		"PROXY_RATE_LIMIT=600", "PROXY_MAX_REQUESTS=4", "PROXY_MAX_STREAMS=1",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := c.Policy
	if c.Address != ":2375" || len(c.Labels) != 2 || c.LogLevel != slog.LevelDebug || !p.DenyAll || len(p.Disabled) != 2 ||
		p.Containers.Hide.Names[0] != "db-*" || len(p.Containers.Show.Labels) != 2 || !p.Containers.Show.Labels[0].HasValue ||
		p.Containers.Show.Labels[1].HasValue || p.RateLimit != 600 || p.MaxRequests != 4 || p.MaxStreams != 1 {
		t.Fatalf("%+v", c)
	}
}

func TestPrefixRulesBesideReservedKeys(t *testing.T) {
	if _, err := Load([]string{"PROXY_HIDE_LABELS=com.*,patrolon.*=x,names", "PROXY_HIDE_CONTAINERS=shop-postgres-*"}); err != nil {
		t.Fatal(err)
	}
}

func TestFailClosed(t *testing.T) {
	for _, entry := range []string{
		"PROXY_HIDE_CONTAINER=x", "DOCKERPROXY_LISTEN=unix:///x", "PROXY_ALLOW_ENDPOINTS=logs",
		"PROXY_LISTEN=2375", "PROXY_LISTEN=udp://x", "PROXY_LISTEN=unix://",
		"PROXY_LOG_LEVEL=trace", "PROXY_LOG_LEVEL=INFO+4",
		"PROXY_DENY_ALL=1", "PROXY_DENY_ALL=yes",
		"PROXY_DISABLE_ENDPOINTS=images", "PROXY_DISABLE_ENDPOINTS=ping", "PROXY_DISABLE_ENDPOINTS=stats,",
		"PROXY_HIDE_CONTAINERS=/web", "PROXY_HIDE_CONTAINERS=a*b", "PROXY_SHOW_CONTAINERS=,",
		"PROXY_HIDE_LABELS==v", "PROXY_HIDE_LABELS=name=web", "PROXY_HIDE_LABELS=im*", "PROXY_SHOW_LABELS=exit*=1", "PROXY_HIDE_LABELS=n*", "PROXY_SHOW_LABELS=image",
		"PROXY_ALLOWED_LABELS=*",
		"PROXY_RATE_LIMIT=0", "PROXY_RATE_LIMIT=fast", "PROXY_MAX_REQUESTS=17", "PROXY_MAX_STREAMS=5", "PROXY_MAX_STREAMS=-1",
	} {
		if _, err := Load([]string{entry}); err == nil {
			t.Errorf("%q accepted", entry)
		}
	}
}
