package proxy

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeContainer struct{ id, name, label string }

var fleet = []fakeContainer{
	{"aaa111", "web", "public"},
	{"bbb222", "db-main", "secret"},
	{"ccc333", "api", "secret"},
}

// daemon resolves containers by id, id prefix or name, as Docker does.
type daemon struct {
	mu      sync.Mutex
	paths   []string
	queries []string
}

func (d *daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.paths = append(d.paths, r.URL.Path)
	d.queries = append(d.queries, r.URL.RawQuery)
	d.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1.47")
	find := func(ref string) *fakeContainer {
		for i, c := range fleet {
			if c.name == ref || strings.HasPrefix(c.id, ref) {
				return &fleet[i]
			}
		}
		return nil
	}
	var out []string
	switch {
	case path == "/containers/json":
		for _, c := range fleet {
			out = append(out, `{"Id":"`+c.id+`","Names":["/`+c.name+`"],"Labels":{"tier":"`+c.label+`"},"HostConfig":{"NetworkMode":"container:bbb222"}}`)
		}
		_, _ = io.WriteString(w, "["+strings.Join(out, ",")+"]")
	case path == "/info":
		_, _ = io.WriteString(w, `{"Name":"host","Containers":3,"ContainersRunning":3}`)
	case path == "/events":
		for _, c := range fleet {
			_, _ = io.WriteString(w, `{"Type":"container","Action":"start","Actor":{"ID":"`+c.id+`","Attributes":{"name":"`+c.name+`","tier":"`+c.label+`"}}}`+"\n")
			_, _ = io.WriteString(w, `{"Type":"network","Action":"connect","Actor":{"ID":"net","Attributes":{"name":"n","container":"`+c.id+`"}}}`+"\n")
		}
	case strings.HasPrefix(path, "/containers/"):
		ref, action, _ := strings.Cut(strings.TrimPrefix(path, "/containers/"), "/")
		c := find(ref)
		switch {
		case c == nil:
			w.WriteHeader(http.StatusNotFound)
		case action == "stats":
			_, _ = io.WriteString(w, `{"name":"/`+c.name+`"}`)
		default:
			_, _ = io.WriteString(w, `{"Id":"`+c.id+`","Name":"/`+c.name+`","Config":{"Labels":{"tier":"`+c.label+`"}}}`)
		}
	default:
		_, _ = io.WriteString(w, "OK")
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type fixture struct {
	daemon *daemon
	h      *Handler
	logs   *syncBuffer
}

func with(t *testing.T, p Policy, level slog.Level) *fixture {
	t.Helper()
	dir, err := os.MkdirTemp("", "dp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "d.sock")
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{}
	s := &httptest.Server{Listener: l, Config: &http.Server{Handler: d, ReadHeaderTimeout: time.Second}}
	s.Start()
	t.Cleanup(s.Close)
	logs := &syncBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: level}))
	return &fixture{daemon: d, logs: logs, h: New(socket, Options{Labels: DefaultLabels, Policy: p}, log)}
}

func (f *fixture) do(method, target string) (int, string) {
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), method, target, nil))
	return w.Code, w.Body.String()
}

func TestHiddenContainers(t *testing.T) {
	policies := map[string]Visibility{
		"hide by name":  {Hide: Rules{Names: []string{"db-*", "api"}}},
		"hide by label": {Hide: Rules{Labels: []Label{{Key: "tier", Value: "secret", HasValue: true}}}},
		"show by name":  {Show: Rules{Names: []string{"web"}}},
		"show by label": {Show: Rules{Labels: []Label{{Key: "tier", Value: "public", HasValue: true}}}},
		"hide wins": {
			Show: Rules{Labels: []Label{{Key: "tier"}}},
			Hide: Rules{Names: []string{"db-main", "api"}},
		},
	}
	for name, v := range policies {
		t.Run(name, func(t *testing.T) {
			f := with(t, Policy{Containers: v}, slog.LevelInfo)

			for _, target := range []string{"/containers/json?all=1", "/events"} {
				_, body := f.do(http.MethodGet, target)
				if !strings.Contains(body, "aaa111") || strings.Contains(body, "bbb222") || strings.Contains(body, "ccc333") {
					t.Errorf("%s = %s", target, body)
				}
			}
			// By name, id, id prefix, version prefix and method.
			for _, ref := range []string{"db-main", "bbb222", "bbb", "b", "api", "ccc333"} {
				for _, target := range []string{"/containers/" + ref + "/json", "/containers/" + ref + "/stats", "/v1.47/containers/" + ref + "/stats"} {
					for _, method := range []string{http.MethodGet, http.MethodHead} {
						code, body := f.do(method, target)
						missingCode, missingBody := f.do(method, "/containers/nope/json")
						if code != missingCode || body != missingBody || code != http.StatusNotFound {
							t.Errorf("%s %s = %d %s, missing = %d %s", method, target, code, body, missingCode, missingBody)
						}
					}
				}
			}
			for _, p := range f.daemon.paths {
				if strings.HasSuffix(p, "/stats") {
					t.Errorf("stats of a hidden container asked: %s", p)
				}
			}
			for _, target := range []string{"/containers/web/json", "/containers/aaa/stats", "/v1.47/containers/web/stats"} {
				if code, _ := f.do(http.MethodGet, target); code != http.StatusOK {
					t.Errorf("%s = %d", target, code)
				}
			}
			// What was checked is what is served: the full id.
			if last := f.daemon.paths[len(f.daemon.paths)-1]; last != "/v1.47/containers/aaa111/stats" {
				t.Errorf("served %s", last)
			}
			if _, body := f.do(http.MethodGet, "/info"); strings.Contains(body, "Containers") {
				t.Errorf("info counts hidden containers: %s", body)
			}
			if _, body := f.do(http.MethodGet, "/containers/json"); !strings.Contains(body, `"NetworkMode":"container"`) {
				t.Errorf("network mode names a container: %s", body)
			}
		})
	}
}

func TestNoRulesShowsEverything(t *testing.T) {
	f := with(t, Policy{}, slog.LevelInfo)
	_, list := f.do(http.MethodGet, "/containers/json")
	_, events := f.do(http.MethodGet, "/events")
	_, info := f.do(http.MethodGet, "/info")
	if !strings.Contains(list, "bbb222") || !strings.Contains(events, `"Type":"network"`) || !strings.Contains(info, `"Containers":3`) {
		t.Fatalf("%s %s %s", list, events, info)
	}
}

func TestDisabledAndDenyAll(t *testing.T) {
	targets := map[string]string{
		"version": "/version", "info": "/info", "containers": "/containers/json",
		"inspect": "/containers/web/json", "stats": "/containers/web/stats", "events": "/events",
	}
	for _, group := range Groups {
		f := with(t, Policy{Disabled: []string{group}}, slog.LevelInfo)
		for name, target := range targets {
			code, _ := f.do(http.MethodGet, "/v1.47"+target)
			if (code == http.StatusForbidden) != (name == group) {
				t.Errorf("disabled %s: %s = %d", group, name, code)
			}
		}
	}
	f := with(t, Policy{DenyAll: true}, slog.LevelInfo)
	for _, target := range append([]string{"/_ping"}, "/version", "/containers/json", "/events") {
		if code, _ := f.do(http.MethodGet, target); code != http.StatusForbidden {
			t.Errorf("deny all: %s = %d", target, code)
		}
	}
	if len(f.daemon.paths) != 0 {
		t.Errorf("daemon reached: %v", f.daemon.paths)
	}
}

// limit counts what the client may see, not what the daemon has.
func TestLimitAfterHiding(t *testing.T) {
	f := with(t, Policy{Containers: Visibility{Hide: Rules{Names: []string{"web"}}}}, slog.LevelInfo)
	_, body := f.do(http.MethodGet, "/containers/json?limit=1")
	if !strings.Contains(body, "bbb222") || strings.Contains(body, "ccc333") || strings.Contains(body, "aaa111") {
		t.Errorf("limit=1 = %s", body)
	}
	if got := f.daemon.queries[0]; got != "all=1" {
		t.Errorf("daemon asked %q", got)
	}
	for _, bad := range []string{"x", "1.5"} {
		if code, _ := f.do(http.MethodGet, "/containers/json?limit="+bad); code != http.StatusForbidden {
			t.Errorf("limit=%s = %d", bad, code)
		}
	}
	// Without rules the daemon applies it.
	f = with(t, Policy{}, slog.LevelInfo)
	f.do(http.MethodGet, "/containers/json?limit=1")
	if got := f.daemon.queries[0]; got != "limit=1" {
		t.Errorf("daemon asked %q", got)
	}
}

func TestStatsNeverStream(t *testing.T) {
	for _, v := range []Visibility{{}, {Hide: Rules{Names: []string{"api"}}}} {
		f := with(t, Policy{Containers: v}, slog.LevelInfo)
		for _, query := range []string{"", "?stream=true", "?stream=1&one-shot=true"} {
			f.do(http.MethodGet, "/containers/web/stats"+query)
			if got := f.daemon.queries[len(f.daemon.queries)-1]; !strings.Contains(got, "stream=false") {
				t.Errorf("%q asked %q", query, got)
			}
		}
	}
}

// A daemon that hangs does not keep the slot.
func TestSlowDaemonTimesOut(t *testing.T) {
	f := with(t, Policy{MaxRequests: 1}, slog.LevelInfo)
	f.h.timeout = 50 * time.Millisecond
	f.h.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	for range 3 {
		if code, _ := f.do(http.MethodGet, "/version"); code != http.StatusBadGateway {
			t.Fatalf("code = %d", code)
		}
	}
}

// endless is a response body that never finishes.
type endless struct{}

func (endless) Read(p []byte) (int, error) { return len(p), nil }
func (endless) Close() error               { return nil }

// events is an endless event stream.
type events struct{ rest []byte }

func (e *events) Read(p []byte) (int, error) {
	if len(e.rest) == 0 {
		e.rest = []byte(`{"Type":"container","Action":"start","Actor":{"ID":"a","Attributes":{"name":"` + strings.Repeat("x", 4096) + `"}}}`)
	}
	n := copy(p, e.rest)
	e.rest = e.rest[n:]
	return n, nil
}

// A client that does not read its answer does not keep the slot.
func TestSlowReaderIsDropped(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	h := New("/unused", Options{Policy: Policy{MaxRequests: 1, MaxStreams: 1}}, log)
	h.timeout = 200 * time.Millisecond
	h.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		var body io.ReadCloser = endless{}
		if r.URL.Path == "/events" {
			body = io.NopCloser(&events{})
		}
		return &http.Response{StatusCode: http.StatusOK, Body: body, Header: http.Header{}}, nil
	})
	server := httptest.NewServer(h)
	defer server.Close()

	for path, slots := range map[string]chan struct{}{"/version": h.requests, "/events": h.streams} {
		conn, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for len(slots) == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		for len(slots) != 0 {
			if time.Now().After(deadline) {
				t.Fatalf("%s holds its slot", path)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// The deadline of an earlier request does not cut a later event stream on the
// same connection.
func TestKeepAliveStreamAfterRequest(t *testing.T) {
	f := with(t, Policy{}, slog.LevelInfo)
	f.h.timeout = 100 * time.Millisecond
	release := make(chan struct{})
	f.h.transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		body, w := io.Pipe()
		go func() {
			if r.URL.Path == "/events" {
				<-release
				_, _ = io.WriteString(w, `{"Type":"container","Action":"start","Actor":{"ID":"late"}}`)
			} else {
				_, _ = io.WriteString(w, "{}")
			}
			_ = w.Close()
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: body, Header: http.Header{}}, nil
	})
	server := httptest.NewServer(f.h)
	defer server.Close()
	get := func(path string) string {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if path == "/events" {
			time.AfterFunc(3*f.h.timeout, func() { close(release) })
		}
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	get("/version")
	if body := get("/events"); !strings.Contains(body, "late") {
		t.Errorf("events = %q", body)
	}
}

func TestRateLimit(t *testing.T) {
	f := with(t, Policy{RateLimit: 2}, slog.LevelInfo)
	now := time.Unix(1000, 0)
	f.h.rate.now = func() time.Time { return now }
	want := []int{200, 200, 429}
	for i, code := range want {
		if got, _ := f.do(http.MethodGet, "/version"); got != code {
			t.Errorf("request %d = %d", i, got)
		}
	}
	if code, _ := f.do(http.MethodGet, "/_ping"); code != http.StatusOK {
		t.Errorf("ping is limited: %d", code)
	}
	now = now.Add(time.Minute)
	if code, _ := f.do(http.MethodGet, "/version"); code != http.StatusOK {
		t.Errorf("next minute = %d", code)
	}
}

func TestLimitsOnlyNarrow(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	h := New("/x", Options{Policy: Policy{MaxRequests: 1000, MaxStreams: 1000}}, log)
	if cap(h.requests) != MaxRequests || cap(h.streams) != MaxStreams {
		t.Errorf("raised to %d %d", cap(h.requests), cap(h.streams))
	}
	h = New("/x", Options{Policy: Policy{MaxRequests: 2, MaxStreams: 1}}, log)
	if cap(h.requests) != 2 || cap(h.streams) != 1 {
		t.Errorf("lowered to %d %d", cap(h.requests), cap(h.streams))
	}
}

// No policy permits what the built in list refuses.
func TestPolicyCannotWiden(t *testing.T) {
	f := with(t, Policy{Containers: Visibility{Show: Rules{Names: []string{"*"}}}}, slog.LevelInfo)
	for _, target := range []string{"/containers/web/export", "/containers/web/logs", "/images/json"} {
		if code, _ := f.do(http.MethodGet, target); code != http.StatusForbidden {
			t.Errorf("%s = %d", target, code)
		}
	}
	if code, _ := f.do(http.MethodPost, "/containers/web/json"); code != http.StatusForbidden {
		t.Errorf("POST = %d", code)
	}
}

func TestLogging(t *testing.T) {
	f := with(t, Policy{}, slog.LevelDebug)
	f.do(http.MethodGet, "/containers/json?filters=%7B%22name%22%3A%5B%22TOPSECRET%22%5D%7D")
	f.do(http.MethodGet, "/bad%0Aline?token=TOPSECRET")
	for range 100 {
		f.do(http.MethodPost, "/containers/create?x=TOPSECRET")
	}
	logs := f.logs.String()
	if strings.Contains(logs, "TOPSECRET") {
		t.Error("query value logged")
	}
	if !strings.Contains(logs, `"reason":"path"`) || !strings.Contains(logs, `"path":"/bad%0Aline"`) {
		t.Errorf("denial not logged: %s", logs)
	}
	if n := strings.Count(logs, `"request denied"`); n != linesPerMinute {
		t.Errorf("%d warnings", n)
	}
	if n := strings.Count(logs, `"msg":"request"`); n != 102 {
		t.Errorf("%d debug lines", n)
	}
	f.h.audit.flush()
	logs = f.logs.String()
	for _, want := range []string{`"allowed":{"containers":1}`, `"denied":{"method":100,"path":1}`, `"count":91`} {
		if !strings.Contains(logs, want) {
			t.Errorf("summary lacks %s", want)
		}
	}
}

func TestInfoLevelHidesRequests(t *testing.T) {
	f := with(t, Policy{}, slog.LevelInfo)
	f.do(http.MethodGet, "/version")
	if f.logs.String() != "" {
		t.Errorf("logged: %s", f.logs.String())
	}
}
