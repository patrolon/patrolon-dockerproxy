package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/patrolon/patrolon-dockerproxy/src/internal/config"
)

func TestRunServesAndStops(t *testing.T) {
	// Unix socket paths are length limited, so t.TempDir is too long on macOS.
	dir, err := os.MkdirTemp("", "dp")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	for name, tc := range map[string]struct {
		deny bool
		want string
	}{
		// No daemon behind the proxy, so the healthcheck reports 502.
		"open": {false, "ping: 502 Bad Gateway"},
		// A closed proxy is healthy.
		"deny all": {true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := config.Config{Socket: filepath.Join(dir, "none"), Network: "unix", Address: filepath.Join(dir, "p.sock")}
			c.Policy.DenyAll = tc.deny
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- run(ctx, c, io.Discard) }()

			deadline := time.Now().Add(3 * time.Second)
			for {
				err := check(ctx, c)
				got := ""
				if err != nil {
					got = err.Error()
				}
				if got == tc.want {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("healthcheck = %q", got)
				}
				time.Sleep(10 * time.Millisecond)
			}
			fi, err := os.Stat(c.Address)
			if err != nil || fi.Mode().Perm() != 0o660 {
				t.Fatalf("socket mode: %v %v", fi, err)
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
