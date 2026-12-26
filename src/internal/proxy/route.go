package proxy

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type endpoint int

const (
	endpointPing endpoint = iota
	endpointVersion
	endpointInfo
	endpointList
	endpointInspect
	endpointStats
	endpointEvents
)

// The whole escaped path must match. An id starts with an alphanumeric, so
// "." and ".." never match, and "%" is not part of any class.
var routePattern = regexp.MustCompile(`\A(?:/v1\.[0-9]{1,3})?/(?:(_ping|version|info|events|containers/json)|containers/[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}/(json|stats))\z`)

func matchPath(path string) (endpoint, bool) {
	m := routePattern.FindStringSubmatch(path)
	if m == nil {
		return 0, false
	}
	switch {
	case m[1] == "_ping":
		return endpointPing, true
	case m[1] == "version":
		return endpointVersion, true
	case m[1] == "info":
		return endpointInfo, true
	case m[1] == "events":
		return endpointEvents, true
	case m[1] == "containers/json":
		return endpointList, true
	case m[2] == "json":
		return endpointInspect, true
	default:
		return endpointStats, true
	}
}

var allowedParams = map[endpoint][]string{
	endpointList:   {"all", "limit", "filters"},
	endpointStats:  {"stream", "one-shot"},
	endpointEvents: {"since", "until", "filters"},
}

// takeLimit removes limit from a sanitized list query. Docker counts stopped
// containers towards a limit, so all of them are asked for.
func takeLimit(query string) (string, int) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return query, 0
	}
	limit, err := strconv.Atoi(values.Get("limit"))
	values.Del("limit")
	if err != nil || limit <= 0 {
		return values.Encode(), 0
	}
	values.Set("all", "1")
	return values.Encode(), limit
}

// Label filters are excluded: they would let a client probe hidden label values.
var allowedFilters = map[endpoint][]string{
	endpointList:   {"id", "name", "status", "health"},
	endpointEvents: {"type", "event", "container"},
}

// sanitizeQuery drops unknown parameters and rejects malformed or disallowed ones.
func sanitizeQuery(ep endpoint, raw string) (string, bool) {
	in, err := url.ParseQuery(raw)
	if err != nil {
		return "", false
	}
	out := url.Values{}
	for _, key := range allowedParams[ep] {
		values, ok := in[key]
		if !ok {
			continue
		}
		if len(values) != 1 {
			return "", false
		}
		value := values[0]
		if key == "limit" {
			if _, err := strconv.Atoi(value); err != nil {
				return "", false
			}
		}
		if key == "filters" {
			if value, ok = sanitizeFilters(ep, value); !ok {
				return "", false
			}
		}
		out.Set(key, value)
	}
	// A stream of stats would hold a request slot for as long as it likes.
	if ep == endpointStats {
		out.Set("stream", "false")
	}
	return out.Encode(), true
}

func sanitizeFilters(ep endpoint, raw string) (string, bool) {
	// Docker accepts both {"k":["v"]} and {"k":{"v":true}}.
	var filters map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &filters); err != nil {
		return "", false
	}
	out := map[string][]string{}
	for key, data := range filters {
		if !slices.Contains(allowedFilters[ep], key) {
			return "", false
		}
		var values []string
		if err := json.Unmarshal(data, &values); err != nil {
			var set map[string]bool
			if err := json.Unmarshal(data, &set); err != nil {
				return "", false
			}
			for v, on := range set {
				if on {
					values = append(values, v)
				}
			}
		}
		// "exec_start: <command>" as an event filter would probe commands.
		if key == "event" && slices.ContainsFunc(values, func(v string) bool {
			return strings.Contains(v, ":") && !strings.HasPrefix(v, "health_status:")
		}) {
			return "", false
		}
		out[key] = values
	}
	b, err := json.Marshal(out)
	return string(b), err == nil
}
