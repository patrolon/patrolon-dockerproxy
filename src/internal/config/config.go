// Package config loads the proxy settings from the environment. Anything it
// does not understand is an error: a misspelt restriction must not be ignored.
package config

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/patrolon/patrolon-dockerproxy/src/internal/proxy"
)

// Config is the complete configuration.
type Config struct {
	Socket   string
	Network  string
	Address  string
	LogLevel slog.Level
	Labels   []string
	Policy   proxy.Policy
}

// DefaultLabels are the label keys passed through when none are configured.
var DefaultLabels = proxy.DefaultLabels

var variables = []string{
	"PROXY_SOCKET", "PROXY_LISTEN", "PROXY_ALLOWED_LABELS", "PROXY_LOG_LEVEL",
	"PROXY_DENY_ALL", "PROXY_DISABLE_ENDPOINTS",
	"PROXY_SHOW_CONTAINERS", "PROXY_HIDE_CONTAINERS", "PROXY_SHOW_LABELS", "PROXY_HIDE_LABELS",
	"PROXY_RATE_LIMIT", "PROXY_MAX_REQUESTS", "PROXY_MAX_STREAMS",
}

var (
	namePattern  = regexp.MustCompile(`\A(?:[a-zA-Z0-9][a-zA-Z0-9_.-]*\*?|\*)\z`)
	labelPattern = regexp.MustCompile(`\A[a-zA-Z0-9][a-zA-Z0-9_./-]*\*?\z`)
	// Docker sets these event attributes itself, so a label rule on them would
	// not mean the same for events as for the container list.
	reservedLabels = []string{"name", "image", "container", "exitCode", "signal", "execID", "execDuration", "oldName"}
)

// coversReserved reports whether a label key, or a prefix ending in "*",
// matches an attribute Docker sets itself.
func coversReserved(key string) bool {
	prefix, wildcard := strings.CutSuffix(key, "*")
	return slices.ContainsFunc(reservedLabels, func(r string) bool {
		return r == key || (wildcard && strings.HasPrefix(r, prefix))
	})
}

// Load reads environ, usually os.Environ(). Empty values count as unset.
func Load(environ []string) (Config, error) {
	env := map[string]string{}
	for _, entry := range environ {
		key, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(key, "PROXY_") && !strings.HasPrefix(key, "DOCKERPROXY_") {
			continue
		}
		if !slices.Contains(variables, key) {
			return Config{}, fmt.Errorf("unknown variable %s", key)
		}
		if value = strings.TrimSpace(value); value != "" {
			env[key] = value
		}
	}

	c := Config{Socket: "/var/run/docker.sock", Labels: DefaultLabels}
	if v := env["PROXY_SOCKET"]; v != "" {
		c.Socket = v
	}
	listen := env["PROXY_LISTEN"]
	if listen == "" {
		listen = "unix:///run/patrolon/docker.sock"
	}
	network, address, ok := strings.Cut(listen, "://")
	if !ok || address == "" || (network != "unix" && network != "tcp") {
		return Config{}, fmt.Errorf("PROXY_LISTEN: want unix:///path or tcp://host:port, got %q", listen)
	}
	c.Network, c.Address = network, address

	switch env["PROXY_LOG_LEVEL"] {
	case "", "info":
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "warn":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		return Config{}, fmt.Errorf("PROXY_LOG_LEVEL: want debug, info, warn or error, got %q", env["PROXY_LOG_LEVEL"])
	}

	switch env["PROXY_DENY_ALL"] {
	case "", "false":
	case "true":
		c.Policy.DenyAll = true
	default:
		return Config{}, fmt.Errorf("PROXY_DENY_ALL: want true or false, got %q", env["PROXY_DENY_ALL"])
	}

	list := func(key string, valid func(string) bool) ([]string, error) {
		if env[key] == "" {
			return nil, nil
		}
		var out []string
		for item := range strings.SplitSeq(env[key], ",") {
			item = strings.TrimSpace(item)
			if !valid(item) {
				return nil, fmt.Errorf("%s: invalid entry %q", key, item)
			}
			out = append(out, item)
		}
		return out, nil
	}

	var err error
	// "*" alone would pass every label, secrets included.
	labels, err := list("PROXY_ALLOWED_LABELS", labelPattern.MatchString)
	if err != nil {
		return Config{}, err
	}
	if labels != nil {
		c.Labels = labels
	}
	c.Policy.Disabled, err = list("PROXY_DISABLE_ENDPOINTS", func(s string) bool { return slices.Contains(proxy.Groups, s) })
	if err != nil {
		return Config{}, fmt.Errorf("%w; choose from %s", err, strings.Join(proxy.Groups, ", "))
	}

	for _, rules := range []struct {
		names, labels string
		out           *proxy.Rules
	}{
		{"PROXY_SHOW_CONTAINERS", "PROXY_SHOW_LABELS", &c.Policy.Containers.Show},
		{"PROXY_HIDE_CONTAINERS", "PROXY_HIDE_LABELS", &c.Policy.Containers.Hide},
	} {
		if rules.out.Names, err = list(rules.names, namePattern.MatchString); err != nil {
			return Config{}, err
		}
		entries, err := list(rules.labels, func(s string) bool {
			key, _, _ := strings.Cut(s, "=")
			return labelPattern.MatchString(key) && !coversReserved(key)
		})
		if err != nil {
			return Config{}, err
		}
		for _, entry := range entries {
			key, value, hasValue := strings.Cut(entry, "=")
			rules.out.Labels = append(rules.out.Labels, proxy.Label{Key: key, Value: value, HasValue: hasValue})
		}
	}

	for _, n := range []struct {
		key string
		max int
		out *int
	}{
		{"PROXY_RATE_LIMIT", 1_000_000, &c.Policy.RateLimit},
		{"PROXY_MAX_REQUESTS", proxy.MaxRequests, &c.Policy.MaxRequests},
		{"PROXY_MAX_STREAMS", proxy.MaxStreams, &c.Policy.MaxStreams},
	} {
		if env[n.key] == "" {
			continue
		}
		v, err := strconv.Atoi(env[n.key])
		if err != nil || v < 1 || v > n.max {
			return Config{}, fmt.Errorf("%s: want a number from 1 to %d, got %q", n.key, n.max, env[n.key])
		}
		*n.out = v
	}
	return c, nil
}
