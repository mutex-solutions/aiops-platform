// SPDX-License-Identifier: Apache-2.0

// Command gitserver serves the tree that the controller of the estate follows, for reading alone, by
// `git http-backend` of the package Git of this machine (ADR-027 decision 5). A commit comes in on the
// machine itself, by the path of the repository.
//
//	gitserver --root <directory of the bare repositories> --listen <address>
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	root := flag.String("root", "", "the directory of the bare repositories")
	listen := flag.String("listen", "", "the address, which the nodes of the cluster reach")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *root, *listen); err != nil {
		fmt.Fprintln(os.Stderr, "gitserver:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, root, listen string) error {
	if !filepath.IsAbs(root) || listen == "" {
		return errors.New("usage: gitserver --root <absolute directory> --listen <address>")
	}
	out, err := exec.CommandContext(ctx, "git", "--exec-path").Output()
	if err != nil {
		return fmt.Errorf("git --exec-path: %w", err)
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: handler(root, filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")), ReadHeaderTimeout: 10 * time.Second}
	defer context.AfterFunc(ctx, func() { _ = srv.Close() })()
	if err := srv.Serve(l); ctx.Err() == nil {
		return err
	}
	return nil
}

// handler runs backend for the two requests of a fetch, and refuses every other one, a push among them.
func handler(root, backend string) http.Handler {
	h := &cgi.Handler{Path: backend, Dir: root, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}, InheritEnv: []string{"PATH"}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asks := r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/info/refs") && r.URL.RawQuery == "service=git-upload-pack"
		fetches := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-upload-pack")
		if !asks && !fetches {
			http.Error(w, "only a fetch is served", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}
