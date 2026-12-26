// Package proxy is a read only, allow listed proxy for the Docker Engine API.
package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
)

// DefaultLabels are the label keys passed through when none are configured.
var DefaultLabels = []string{
	"com.docker.compose.project",
	"com.docker.compose.service",
	"patrolon.*",
}

const maxBody = 32 << 20

// A request that is not an event stream may take this long, including the time
// the client takes to read the answer, so that it cannot hold its slot for
// good. The same bounds each write of an event stream.
const requestTimeout = 30 * time.Second

// Headers copied from the daemon; Docker clients use them to negotiate.
var responseHeaders = []string{"Api-Version", "Docker-Experimental", "Ostype", "Server"}

// Options configure a Handler.
type Options struct {
	// Labels are the label keys passed through to the client.
	Labels []string
	Policy Policy
}

// Handler serves the filtered Docker API.
type Handler struct {
	transport http.RoundTripper
	labels    labelFilter
	policy    Policy
	log       *slog.Logger
	audit     *audit
	rate      window
	requests  chan struct{}
	streams   chan struct{}
	timeout   time.Duration
}

// New returns a handler that reaches the daemon through the unix socket.
func New(socket string, o Options, log *slog.Logger) *Handler {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableCompression: true,
	}
	// A policy can lower the built in limits, never raise them.
	limit := func(wanted, builtin int) int {
		if wanted > 0 && wanted < builtin {
			return wanted
		}
		return builtin
	}
	return &Handler{
		transport: transport, labels: o.Labels, policy: o.Policy, log: log,
		audit:    newAudit(log),
		timeout:  requestTimeout,
		rate:     window{limit: o.Policy.RateLimit, now: time.Now},
		requests: make(chan struct{}, limit(o.Policy.MaxRequests, MaxRequests)),
		streams:  make(chan struct{}, limit(o.Policy.MaxStreams, MaxStreams)),
	}
}

// Run writes the request summary every minute until ctx ends.
func (h *Handler) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			h.audit.flush()
			return
		case <-ticker.C:
			h.audit.flush()
		}
	}
}

type status struct {
	http.ResponseWriter
	code int
}

func (s *status) WriteHeader(code int) {
	s.code = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap lets the response controller flush.
func (s *status) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	sw := &status{ResponseWriter: w, code: http.StatusOK}
	defer func() {
		h.log.Debug("request", "method", clip(r.Method), "path", clip(r.URL.EscapedPath()),
			"status", sw.code, "duration", time.Since(start))
	}()
	h.serve(sw, r)
}

func (h *Handler) deny(w http.ResponseWriter, r *http.Request, code int, reason, message string) {
	h.audit.deny(r, reason)
	writeError(w, code, message)
}

const forbidden = "forbidden by patrolon dockerproxy"

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	ep, query, reason := allow(r)
	if h.policy.DenyAll {
		// The healthcheck pings often; that is not worth a warning.
		if reason == "" && ep == endpointPing {
			writeError(w, http.StatusForbidden, forbidden)
			return
		}
		h.deny(w, r, http.StatusForbidden, "deny_all", forbidden)
		return
	}
	if reason != "" {
		h.deny(w, r, http.StatusForbidden, reason, forbidden)
		return
	}
	if slices.Contains(h.policy.Disabled, groups[ep]) {
		h.deny(w, r, http.StatusForbidden, "disabled", forbidden)
		return
	}
	if ep != endpointPing && !h.rate.take() {
		w.Header().Set("Retry-After", "60")
		h.deny(w, r, http.StatusTooManyRequests, "rate_limit", "rate limit exceeded")
		return
	}
	slots := h.requests
	if ep == endpointEvents {
		slots = h.streams
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		w.Header().Set("Retry-After", "1")
		h.deny(w, r, http.StatusServiceUnavailable, "concurrency", "too many concurrent requests")
		return
	}

	// Set for every request: a deadline outlives it on a reused connection.
	// The error means the writer has no connection to bound, as in tests.
	var deadline time.Time
	if ep != endpointEvents {
		ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
		defer cancel()
		r = r.WithContext(ctx)
		deadline, _ = ctx.Deadline()
	}
	_ = http.NewResponseController(w).SetWriteDeadline(deadline)

	// The daemon would apply limit before hidden containers are removed, so
	// the proxy applies it afterwards.
	limit := 0
	if ep == endpointList && h.policy.Containers.Active() {
		query, limit = takeLimit(query)
	}

	path := r.URL.Path
	if h.policy.Containers.Active() && (ep == endpointInspect || ep == endpointStats) {
		var ok bool
		if path, ok = h.resolve(w, r, path); !ok {
			return
		}
	}
	h.audit.allow(groups[ep])
	h.forward(w, r, ep, path, query, limit)
}

// request is always new: no client header or body reaches the daemon.
func (h *Handler) request(ctx context.Context, method, path, query string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker", nil)
	if err != nil {
		return nil, err
	}
	req.URL.Path = path
	req.URL.RawQuery = query
	// RoundTrip does not follow redirects.
	return h.transport.RoundTrip(req)
}

// resolve looks up the container named in path and returns the path with its
// full id, so that what is checked is what is served. A hidden container is
// answered like a missing one.
func (h *Handler) resolve(w http.ResponseWriter, r *http.Request, path string) (string, bool) {
	before, rest, _ := strings.Cut(path, "/containers/")
	ref, action, _ := strings.Cut(rest, "/")
	res, err := h.request(r.Context(), http.MethodGet, before+"/containers/"+ref+"/json", "")
	if err != nil {
		h.audit.failure("docker unreachable", r, err)
		writeError(w, http.StatusBadGateway, "docker daemon unreachable")
		return "", false
	}
	defer func() { _ = res.Body.Close() }()
	notFound := func() (string, bool) {
		writeError(w, http.StatusNotFound, http.StatusText(http.StatusNotFound))
		return "", false
	}
	if res.StatusCode >= http.StatusInternalServerError {
		writeError(w, res.StatusCode, http.StatusText(res.StatusCode))
		return "", false
	}
	if res.StatusCode != http.StatusOK {
		return notFound()
	}
	var c inspect
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(&c); err != nil {
		h.audit.failure("response failed", r, err)
		writeError(w, http.StatusBadGateway, "invalid daemon response")
		return "", false
	}
	if !h.policy.Containers.Visible(strings.TrimPrefix(c.Name, "/"), c.Config.Labels) {
		h.audit.deny(r, "hidden_container")
		return notFound()
	}
	id := before + "/containers/" + c.ID + "/" + action
	if _, ok := matchPath(id); !ok {
		return notFound()
	}
	return id, true
}

func (h *Handler) forward(w http.ResponseWriter, r *http.Request, ep endpoint, path, query string, limit int) {
	res, err := h.request(r.Context(), r.Method, path, query)
	if err != nil {
		h.audit.failure("docker unreachable", r, err)
		writeError(w, http.StatusBadGateway, "docker daemon unreachable")
		return
	}
	defer func() { _ = res.Body.Close() }()

	for _, k := range responseHeaders {
		if v := res.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	if res.StatusCode != http.StatusOK {
		// Daemon error messages may quote container configuration.
		writeError(w, res.StatusCode, http.StatusText(res.StatusCode))
		return
	}
	if ep == endpointPing {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	if r.Method == http.MethodHead {
		return
	}
	// A client that went away is not a failure; running out of time is.
	if err := h.copyBody(w, ep, res.Body, limit); err != nil && !errors.Is(r.Context().Err(), context.Canceled) {
		h.audit.failure("response failed", r, err)
		// Abort so the client does not take a partial body as complete.
		panic(http.ErrAbortHandler)
	}
}

// allow checks a request against the built in list and returns why not.
func allow(r *http.Request) (ep endpoint, query, reason string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return 0, "", "method"
	}
	// Any percent encoding makes the two forms differ or leaves a "%".
	if r.URL.EscapedPath() != r.URL.Path {
		return 0, "", "path"
	}
	ep, ok := matchPath(r.URL.Path)
	if !ok {
		return 0, "", "path"
	}
	query, ok = sanitizeQuery(ep, r.URL.RawQuery)
	if !ok {
		return ep, "", "query"
	}
	return ep, query, ""
}

func (h *Handler) copyBody(w http.ResponseWriter, ep endpoint, body io.Reader, limit int) error {
	visibility := h.policy.Containers
	switch ep {
	case endpointList:
		return rewrite(w, body, func(items *[]listItem) {
			*items = slices.DeleteFunc(*items, func(c listItem) bool {
				return !visibility.Visible(primaryName(c.Names), c.Labels)
			})
			if limit > 0 && len(*items) > limit {
				*items = (*items)[:limit]
			}
			for i := range *items {
				c := &(*items)[i]
				c.Labels = h.labels.apply(c.Labels)
				c.HostConfig.NetworkMode = h.networkMode(c.HostConfig.NetworkMode)
			}
		})
	case endpointInspect:
		return rewrite(w, body, func(c *inspect) {
			c.Config.Labels = h.labels.apply(c.Config.Labels)
			c.HostConfig.NetworkMode = h.networkMode(c.HostConfig.NetworkMode)
		})
	case endpointInfo:
		return rewrite(w, body, func(i *info) {
			// The totals would count hidden containers.
			if visibility.Active() {
				i.Containers, i.ContainersRunning, i.ContainersPaused, i.ContainersStopped = nil, nil, nil, nil
			}
		})
	case endpointEvents:
		return h.copyEvents(w, body)
	default: // ping, version, stats carry no configuration.
		_, err := io.Copy(flusher{w}, body)
		return err
	}
}

// primaryName skips the names that links add, such as "/app/db".
func primaryName(names []string) string {
	for _, n := range names {
		if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
			return n
		}
	}
	return ""
}

// networkMode hides which container's network is shared.
func (h *Handler) networkMode(mode string) string {
	if h.policy.Containers.Active() && strings.HasPrefix(mode, "container:") {
		return "container"
	}
	return mode
}

func rewrite[T any](w io.Writer, body io.Reader, clean func(*T)) error {
	var v T
	if err := json.NewDecoder(io.LimitReader(body, maxBody)).Decode(&v); err != nil {
		// Nothing was written yet; fail closed.
		return err
	}
	clean(&v)
	return json.NewEncoder(w).Encode(v)
}

func (h *Handler) copyEvents(w http.ResponseWriter, body io.Reader) error {
	out := flusher{w}
	control := http.NewResponseController(w)
	// Send the headers before the first event arrives.
	if err := control.Flush(); err != nil {
		return err
	}
	dec := json.NewDecoder(body)
	enc := json.NewEncoder(out)
	for {
		var e event
		if err := dec.Decode(&e); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		// With hidden containers only container events pass: network and
		// volume events name containers that cannot be checked.
		if v := h.policy.Containers; v.Active() &&
			(e.Type != "container" || !v.Visible(e.Actor.Attributes["name"], e.Actor.Attributes)) {
			continue
		}
		// A client that stops reading must not keep the stream slot.
		_ = control.SetWriteDeadline(time.Now().Add(h.timeout))
		if err := enc.Encode(h.labels.event(e)); err != nil {
			return err
		}
	}
}

// flusher sends every write immediately, for streaming endpoints.
type flusher struct{ w http.ResponseWriter }

func (f flusher) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err != nil {
		return n, err
	}
	return n, http.NewResponseController(f.w).Flush()
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
}
