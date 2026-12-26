// Command dockerproxy exposes a read only subset of the Docker API.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/patrolon/patrolon-dockerproxy/src/internal/config"
	"github.com/patrolon/patrolon-dockerproxy/src/internal/proxy"
)

// version is set at build time.
var version = "0.0.1"

func main() {
	healthcheck := flag.Bool("healthcheck", false, "ping the running proxy and exit")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	c, err := config.Load(os.Environ())
	if err == nil {
		if *healthcheck {
			err = check(ctx, c)
		} else {
			err = run(ctx, c, os.Stdout)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "dockerproxy:", err)
		os.Exit(1)
	}
}

// rules describes the restrictions in force. Label values are not logged.
func rules(r proxy.Rules) []string {
	out := []string{}
	for _, n := range r.Names {
		out = append(out, "name:"+n)
	}
	for _, l := range r.Labels {
		s := "label:" + l.Key
		if l.HasValue {
			s += "=***"
		}
		out = append(out, s)
	}
	return out
}

func run(ctx context.Context, c config.Config, out io.Writer) error {
	log := slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: c.LogLevel}))
	l, err := listen(ctx, c)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	handler := proxy.New(c.Socket, proxy.Options{Labels: c.Labels, Policy: c.Policy}, log)
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		// Its messages can quote what a client sent.
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug),
		// Cancelling ctx also ends the event and stats streams.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	log.Info("dockerproxy started", "version", version, "listen", c.Network+"://"+c.Address, "socket", c.Socket,
		"logLevel", c.LogLevel.String())
	p := c.Policy
	log.Info("effective rules", "denyAll", p.DenyAll, "disabled", p.Disabled,
		"show", rules(p.Containers.Show), "hide", rules(p.Containers.Hide), "labels", c.Labels,
		"ratePerMinute", p.RateLimit,
		"maxRequests", cmp.Or(p.MaxRequests, proxy.MaxRequests), "maxStreams", cmp.Or(p.MaxStreams, proxy.MaxStreams))
	if p.DenyAll {
		log.Warn("PROXY_DENY_ALL is set: every request is refused")
	}
	if c.Network == "tcp" {
		log.Warn("TCP has no authentication: anyone who reaches the port can use the proxy")
	}

	summaryCtx, stopSummary := context.WithCancel(context.WithoutCancel(ctx))
	summarized := make(chan struct{})
	go func() {
		handler.Run(summaryCtx)
		close(summarized)
	}()
	defer func() {
		stopSummary()
		<-summarized
	}()

	errc := make(chan error, 1)
	go func() { errc <- server.Serve(l) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("dockerproxy stopped")
	return nil
}

func listen(ctx context.Context, c config.Config) (net.Listener, error) {
	if c.Network == "unix" {
		// Remove a socket left by a previous run, and nothing else.
		if fi, err := os.Lstat(c.Address); err == nil && fi.Mode()&os.ModeSocket != 0 {
			if err := os.Remove(c.Address); err != nil {
				return nil, err
			}
		}
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, c.Network, c.Address)
	if err != nil {
		return nil, err
	}
	if c.Network == "unix" {
		if err := os.Chmod(c.Address, 0o660); err != nil { //nolint:gosec // shared with the client's group
			_ = l.Close()
			return nil, err
		}
	}
	return l, nil
}

// check is the container healthcheck: the image has no shell or curl.
func check(ctx context.Context, c config.Config) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			address := c.Address
			if c.Network == "tcp" {
				host, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
					host = "localhost"
				}
				address = net.JoinHostPort(strings.TrimSpace(host), port)
			}
			var d net.Dialer
			return d.DialContext(ctx, c.Network, address)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://dockerproxy/_ping", nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	want := http.StatusOK
	// Refusing is what a closed proxy is meant to do.
	if c.Policy.DenyAll {
		want = http.StatusForbidden
	}
	if res.StatusCode != want {
		return fmt.Errorf("ping: %s", res.Status)
	}
	return nil
}
