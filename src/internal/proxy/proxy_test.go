package proxy

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const listBody = `[{"Id":"abc","Names":["/web"],"Image":"nginx","Command":"run --password=SECRET",
"State":"running","Status":"Up","Labels":{"com.docker.compose.project":"p","patrolon.group":"g","token":"SECRET",
"com.docker.compose.project.working_dir":"SECRET"},"Mounts":[{"Type":"bind","Source":"SECRET","Destination":"/d"}],
"NetworkSettings":{"Networks":{"n":{"IPAddress":"10.0.0.2","DriverOpts":{"k":"SECRET"}}}},"Extra":"SECRET"}]`

const inspectBody = `{"Id":"abc","Name":"/web","Path":"SECRET","Args":["SECRET"],
"State":{"Status":"running","Error":"SECRET","Health":{"Status":"healthy","Log":[{"Output":"SECRET"}]}},
"Config":{"Image":"nginx","Env":["A=SECRET"],"Cmd":["SECRET"],"Entrypoint":["SECRET"],
"Healthcheck":{"Test":["SECRET"]},"Labels":{"com.docker.compose.service":"web","x":"SECRET"}},
"HostConfig":{"Binds":["SECRET:/x"],"LogConfig":{"Config":{"splunk-token":"SECRET"}},"Memory":5},
"GraphDriver":{"Data":{"x":"SECRET"}}}`

const infoBody = `{"Name":"host","NCPU":4,"HttpProxy":"http://u:SECRET@p","Labels":["SECRET"],"RegistryConfig":{"Mirrors":["SECRET"]}}` //nolint:gosec // fake secret

const eventsBody = `{"Type":"container","Action":"exec_start: sh -c SECRET","status":"exec_start: sh -c SECRET",
"Actor":{"ID":"abc","Attributes":{"name":"web","execID":"1","token":"SECRET","patrolon.group":"g"}},"time":1}
{"Type":"container","Action":"health_status: unhealthy","Actor":{"ID":"abc","Attributes":{"name":"web"}},"time":2}
`

type upstream struct {
	mu   sync.Mutex
	seen []*http.Request
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.seen = append(u.seen, r.Clone(context.Background()))
	u.mu.Unlock()
	w.Header().Set("Api-Version", "1.47")
	w.Header().Set("Set-Cookie", "SECRET")
	path := r.URL.Path
	if strings.HasPrefix(path, "/v1.") {
		path = path[strings.IndexByte(path[1:], '/')+1:]
	}
	switch {
	case path == "/_ping":
		_, _ = io.WriteString(w, "OK")
	case path == "/containers/json":
		_, _ = io.WriteString(w, listBody)
	case path == "/containers/missing/json":
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"SECRET"}`)
	case path == "/containers/broken/json":
		_, _ = io.WriteString(w, `{"Config":{"Env":["SECRET"]`)
	case path == "/containers/redirect/json":
		http.Redirect(w, r, "/containers/abc/export", http.StatusMovedPermanently)
	case strings.HasSuffix(path, "/json"):
		_, _ = io.WriteString(w, inspectBody)
	case path == "/info":
		_, _ = io.WriteString(w, infoBody)
	case path == "/events":
		_, _ = io.WriteString(w, eventsBody)
	default:
		_, _ = io.WriteString(w, `{}`)
	}
}

func (u *upstream) requests() []*http.Request {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.seen
}

// start runs a fake daemon on a unix socket and the proxy in front of it.
func start(t *testing.T) (*upstream, *httptest.Server) {
	t.Helper()
	// Unix socket paths are length limited, so t.TempDir is too long on macOS.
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
	u := &upstream{}
	daemon := &httptest.Server{Listener: l, Config: &http.Server{Handler: u, ReadHeaderTimeout: time.Second}}
	daemon.Start()
	t.Cleanup(daemon.Close)
	p := httptest.NewServer(New(socket, Options{Labels: DefaultLabels}, slog.New(slog.DiscardHandler)))
	t.Cleanup(p.Close)
	return u, p
}

// raw writes the request line unchanged, bypassing client side path cleaning.
func raw(t *testing.T, addr, method, target, extra string) (*http.Response, string) {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = io.WriteString(conn, method+" "+target+" HTTP/1.1\r\nHost: x\r\nConnection: close\r\n"+extra+"\r\n")
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

func get(t *testing.T, p *httptest.Server, target string) (*http.Response, string) {
	t.Helper()
	return raw(t, p.Listener.Addr().String(), http.MethodGet, target, "")
}

func TestAllowed(t *testing.T) {
	_, p := start(t)
	for _, path := range []string{"/_ping", "/version", "/info", "/containers/json", "/containers/abc/json", "/containers/a.b_c-1/stats", "/events"} {
		for _, prefix := range []string{"", "/v1.47"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				res, body := raw(t, p.Listener.Addr().String(), method, prefix+path, "") //nolint:bodyclose // closed by the helper
				if res.StatusCode != http.StatusOK {
					t.Errorf("%s %s%s = %d", method, prefix, path, res.StatusCode)
				}
				if res.Header.Get("Set-Cookie") != "" || res.Header.Get("Api-Version") != "1.47" {
					t.Errorf("%s: unexpected headers %v", path, res.Header)
				}
				if strings.Contains(body, "SECRET") {
					t.Errorf("%s %s leaked: %s", method, path, body)
				}
			}
		}
	}
}

func TestDeniedPaths(t *testing.T) {
	u, p := start(t)
	targets := []string{
		"/", "/containers", "/containers/abc", "/images/json", "/volumes", "/networks", "/secrets", "/configs",
		"/containers/abc/export", "/containers/abc/logs", "/containers/abc/archive", "/containers/abc/top",
		"/containers/abc/changes", "/containers/abc/attach/ws", "/containers/abc/exec", "/exec/abc/json",
		"/images/abc/get", "/system/df", "/swarm", "/plugins", "/session", "/build",
		"/v1.47/containers/abc/export", "/v2.0/version", "/v1./version", "/v1.47", "/v1.47/v1.47/version",
		"//_ping", "/_ping/", "/version/..", "/./version", "/containers//json", "/containers/json/",
		"/containers/../json", "/containers/./json", "/containers/abc/../../images/json",
		"/containers/abc/export/../json", "/containers/abc/json/../export",
		"/containers/abc%2Fexport/json", "/containers/abc%2fjson", "/containers/%2e%2e/json", "/%5fping",
		"/containers/abc/%6a%73%6f%6e", "/containers/abc%252Fjson/json", "/containers/abc%00/json",
		"/containers/abc%3F/json", "/containers/abc;x/json", "/containers/abc\\..\\x/json", "/VERSION",
		"/containers/abc/json%0a", "/containers/abc/export?x=/json", "http://docker/containers/abc/export",
		"/containers/json?filters=%7B%22label%22%3A%5B%22token%3DSECRET%22%5D%7D",
		"/containers/json?filters=notjson", "/containers/json?all=1&all=0", "/containers/json?all=1;x=2",
		"/events?filters=" + url.QueryEscape(`{"event":["exec_start: sh"]}`),
		"/events?filters=" + url.QueryEscape(`{"label":["a"]}`),
	}
	for _, target := range targets {
		res, _ := get(t, p, target) //nolint:bodyclose // closed by the helper
		// The server itself rejects some malformed request lines with 400.
		if res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q = %d", target, res.StatusCode)
		}
	}
	if n := len(u.requests()); n != 0 {
		t.Fatalf("%d denied requests reached the daemon", n)
	}
}

func TestDeniedMethods(t *testing.T) {
	u, p := start(t)
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS", "TRACE", "CONNECT", "get"} {
		for _, path := range []string{"/_ping", "/containers/json", "/containers/abc/json"} {
			res, _ := raw(t, p.Listener.Addr().String(), method, path, "Content-Length: 0\r\n") //nolint:bodyclose // closed by the helper
			if res.StatusCode < 400 {
				t.Errorf("%s %s = %d", method, path, res.StatusCode)
			}
		}
	}
	if n := len(u.requests()); n != 0 {
		t.Fatalf("%d denied requests reached the daemon", n)
	}
}

func TestClientInputIsNotForwarded(t *testing.T) {
	u, p := start(t)
	raw(t, p.Listener.Addr().String(), http.MethodGet, "/containers/json?all=1&evil=1", //nolint:bodyclose // closed by the helper
		"Upgrade: tcp\r\nX-Registry-Auth: x\r\nX-HTTP-Method-Override: DELETE\r\nContent-Length: 4\r\n\r\nbody")
	seen := u.requests()
	if len(seen) != 1 {
		t.Fatalf("requests = %d", len(seen))
	}
	r := seen[0]
	if r.Method != http.MethodGet || r.URL.RawQuery != "all=1" || r.ContentLength > 0 {
		t.Fatalf("forwarded %s %q length %d", r.Method, r.URL.RawQuery, r.ContentLength)
	}
	for _, h := range []string{"Upgrade", "Connection", "X-Registry-Auth", "X-Http-Method-Override"} {
		if r.Header.Get(h) != "" {
			t.Errorf("header %s forwarded", h)
		}
	}
}

func TestAllowedFilters(t *testing.T) {
	u, p := start(t)
	res, _ := get(t, p, "/events?since=1&filters="+url.QueryEscape(`{"type":{"container":true},"event":["die","health_status: healthy"]}`)) //nolint:bodyclose // closed by the helper
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	got := u.requests()[0].URL.Query().Get("filters")
	if got != `{"event":["die","health_status: healthy"],"type":["container"]}` {
		t.Fatalf("filters = %s", got)
	}
}

func TestSanitizedBodies(t *testing.T) {
	_, p := start(t)
	tests := map[string][]string{
		"/containers/json":           {`"Id":"abc"`, `"com.docker.compose.project":"p"`, `"patrolon.group":"g"`, `"IPAddress":"10.0.0.2"`, `"Destination":"/d"`},
		"/v1.47/containers/abc/json": {`"com.docker.compose.service":"web"`, `"Status":"healthy"`, `"Memory":5`},
		"/info":                      {`"NCPU":4`},
		"/events":                    {`"Action":"exec_start"`, `"status":"exec_start"`, `"Action":"health_status: unhealthy"`, `"patrolon.group":"g"`, `"name":"web"`},
	}
	for target, want := range tests {
		_, body := get(t, p, target) //nolint:bodyclose // closed by the helper
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %s in %s", target, w, body)
			}
		}
		for _, bad := range []string{"SECRET", `"Env"`, `"Cmd"`, `"Args"`, `"Entrypoint"`, `"Command"`, "execID"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: contains %s: %s", target, bad, body)
			}
		}
	}
}

func TestUpstreamFailuresDoNotLeak(t *testing.T) {
	_, p := start(t)
	for target, status := range map[string]int{"/containers/missing/json": 404, "/containers/redirect/json": 301} {
		res, body := get(t, p, target) //nolint:bodyclose // closed by the helper
		if res.StatusCode != status || strings.Contains(body, "SECRET") || res.Header.Get("Location") != "" {
			t.Errorf("%s = %d %s", target, res.StatusCode, body)
		}
	}
	res, err := http.Get(p.URL + "/containers/broken/json") //nolint:noctx // test
	if err == nil {
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		t.Fatalf("broken upstream body returned %d %s", res.StatusCode, body)
	}
}

func TestDaemonDown(t *testing.T) {
	p := httptest.NewServer(New("/nonexistent.sock", Options{}, slog.New(slog.DiscardHandler)))
	defer p.Close()
	res, _ := get(t, p, "/_ping") //nolint:bodyclose // closed by the helper
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d", res.StatusCode)
	}
}

func TestSizeIsDropped(t *testing.T) {
	u, p := start(t)
	get(t, p, "/containers/json?all=1&size=1")  //nolint:bodyclose // closed by the helper
	get(t, p, "/containers/abc/json?size=true") //nolint:bodyclose // closed by the helper
	for _, r := range u.requests() {
		if r.URL.Query().Has("size") {
			t.Errorf("size forwarded: %s", r.URL)
		}
	}
}

func TestConcurrencyLimit(t *testing.T) {
	release := make(chan struct{})
	var active atomic.Int32
	h := New("/unused", Options{}, slog.New(slog.DiscardHandler))
	h.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		active.Add(1)
		<-release
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
	})
	serve := func(path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
		return w.Code
	}

	var wg sync.WaitGroup
	for range MaxRequests {
		wg.Go(func() { serve("/version") })
	}
	for range MaxStreams {
		wg.Go(func() { serve("/events") })
	}
	deadline := time.Now().Add(5 * time.Second)
	for active.Load() < MaxRequests+MaxStreams && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	for _, path := range []string{"/version", "/events"} {
		if code := serve(path); code != http.StatusServiceUnavailable {
			t.Errorf("%s over the limit = %d", path, code)
		}
	}
	close(release)
	wg.Wait()
	if code := serve("/version"); code != http.StatusOK {
		t.Errorf("after release = %d", code)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func FuzzAllow(f *testing.F) {
	for _, s := range []string{"/_ping", "/containers/a/json", "/containers/%2e%2e/export", "/v1.1/events"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, target string) {
		u, err := url.ParseRequestURI(target)
		if err != nil {
			return
		}
		_, _, reason := allow(&http.Request{Method: http.MethodGet, URL: u})
		if reason == "" && (strings.Contains(u.Path, "..") && strings.Contains(u.Path, "/../") || strings.Contains(u.Path, "%") || strings.Contains(u.Path, "//")) {
			t.Fatalf("allowed %q", target)
		}
	})
}
