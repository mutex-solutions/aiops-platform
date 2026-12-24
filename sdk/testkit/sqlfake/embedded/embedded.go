// SPDX-License-Identifier: Apache-2.0

// Package embedded is the engine of sqlfake for a machine with no container runtime and
// no AIOPS_TEST_DSN (ADR-064 decision 37): a PostgreSQL server of the caller's own, from
// the binaries of an archive that this machine fetches from its publisher, once, by
// digest. They are never linked, shipped or mirrored. Only test code imports it.
package embedded

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

// serverEnv is all that the programs of the archive get: a PG* variable of the caller
// would change the server, and LD_LIBRARY_PATH wins over the libraries of the archive.
var serverEnv = []string{"LC_ALL=C", "TZ=UTC"}

// Start runs a PostgreSQL 16.15 of its own in a new directory and returns the DSN of its
// superuser. The server listens on a Unix socket in a directory of this user alone, and
// on no port, since it trusts whoever reaches it. stop ends it and removes the directory.
func Start(ctx context.Context) (dsn string, stop func(context.Context) error, err error) {
	a, err := pinned(runtime.GOOS + "/" + runtime.GOARCH)
	if err != nil {
		return "", nil, err
	}
	if os.Geteuid() == 0 {
		return "", nil, errors.New("PostgreSQL does not run as root: run as another user, or set AIOPS_TEST_DSN")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", nil, fmt.Errorf("the place of the fetched binaries: %w", err)
	}
	install, err := fetch(ctx, filepath.Join(cache, "aiops", "postgresql"), a)
	if err != nil {
		return "", nil, err
	}
	return run(ctx, filepath.Join(install, a.dir, "bin"))
}

// run makes a cluster with the programs in bin and starts its server.
//
// ponytail: one cluster per call, about a second of initdb; share one per process if the
// suites get slow.
func run(ctx context.Context, bin string) (string, func(context.Context) error, error) {
	dir, err := os.MkdirTemp("", "aiops-pg-")
	if err != nil {
		return "", nil, err
	}
	data, sock, log := filepath.Join(dir, "data"), filepath.Join(dir, "s"), filepath.Join(dir, "log")
	fail := func(err error) (string, func(context.Context) error, error) {
		return "", nil, errors.Join(err, os.RemoveAll(dir))
	}
	if path := filepath.Join(sock, ".s.PGSQL.5432"); len(path) > 107 { // sun_path, less its NUL
		return fail(fmt.Errorf("the path of the socket, %s, has %d bytes, and a system takes 107: set a shorter TMPDIR", path, len(path)))
	}
	if err := os.Mkdir(sock, 0o700); err != nil {
		return fail(err)
	}
	initdb := exec.CommandContext(ctx, filepath.Join(bin, "initdb"), "-D", data, "-U", "postgres", "-A", "trust", "-E", "UTF8", "--no-locale", "--no-sync")
	initdb.Env = serverEnv
	if out, err := initdb.CombinedOutput(); err != nil {
		return fail(fmt.Errorf("%s, which needs glibc 2.36 or later: %w\n%s", initdb.Path, err, out))
	}
	out, err := os.Create(log)
	if err != nil {
		return fail(err)
	}
	defer out.Close()
	server := exec.Command(filepath.Join(bin, "postgres"), "-D", data, "-k", sock,
		"-c", "listen_addresses=", "-c", "fsync=off", "-c", "max_connections=200")
	server.Env, server.Stdout, server.Stderr, server.SysProcAttr = serverEnv, out, out, endsWithParent()
	started, done := make(chan error, 1), make(chan struct{})
	var ended error // of the server, once done is closed
	go func() {
		runtime.LockOSThread() // and never unlocked: endsWithParent follows the thread that starts the server
		defer close(done)
		err := server.Start()
		started <- err
		if err == nil {
			ended = server.Wait()
		}
	}()
	if err := <-started; err != nil {
		return fail(err)
	}
	stop := sync.OnceValue(func() error {
		var errs []error
		select {
		case <-done:
			errs = append(errs, errors.New("the server ended before it was stopped"))
		default:
		}
		// The fast shutdown, then the immediate one, then the end that the server cannot refuse.
		for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGKILL} {
			_ = server.Process.Signal(sig) // a server that has ended takes none
			select {
			case <-done:
			case <-time.After(10 * time.Second):
			}
		}
		<-done
		if errs = append(errs, ended); errors.Join(errs...) != nil {
			text, _ := os.ReadFile(log)
			errs = append(errs, fmt.Errorf("its log ends with:\n%s", text[max(0, len(text)-4096):]))
		}
		return errors.Join(append(errs, os.RemoveAll(dir))...)
	})
	dsn := "postgres://postgres@localhost:5432/postgres?" + url.Values{"host": {sock}, "sslmode": {"disable"}}.Encode()
	ready, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		conn, err := pgx.Connect(ready, dsn)
		if err == nil {
			_ = conn.Close(ready)
			// The caller's context may have ended when it stops the server, which takes 30 s at most.
			return dsn, func(context.Context) error { return stop() }, nil
		}
		select {
		case <-done:
		case <-ready.Done():
		case <-time.After(20 * time.Millisecond):
			continue
		}
		return "", nil, errors.Join(fmt.Errorf("the server does not answer: %w", err), stop())
	}
}
