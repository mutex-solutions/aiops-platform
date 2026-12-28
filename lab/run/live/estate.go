// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// The commands of a session on the host. A change runs in the unit config-apply.service, so its lines have
// a neutral actor, and what the runner only reads leaves none (ADR-027 decision 3). The script comes in on
// standard input and is stored nowhere on the host.
const (
	reads   = "sudo -n sh -s"
	changes = "sudo -n systemd-run --quiet --collect --wait --pipe --unit=config-apply --description='Apply the configuration of the site' sh -s"
)

// estate is the shop with its host.
type estate struct {
	cluster *cluster
	host    *host
	cases   string    // the directory of the cases
	log     io.Writer // what the scripts say
}

// lacks says what the case needs and the estate has not, "" for nothing.
func (e *estate) lacks(c eval.Case) string {
	for _, need := range c.Needs {
		if need == "cluster" && e.cluster == nil || need == "host" && e.host == nil {
			return need
		}
	}
	return ""
}

// work is one case on the estate, with a clone of the tree for the scripts that change it.
type work struct {
	*estate
	eval.Case
	dir string
}

func (e *estate) on(ctx context.Context, c eval.Case) (*work, error) {
	dir, err := os.MkdirTemp("", "shop-")
	if err != nil {
		return nil, err
	}
	w := &work{estate: e, Case: c, dir: dir}
	if c.Path == "git" {
		if err := w.clone(ctx); err != nil {
			return nil, errors.Join(err, w.end())
		}
	}
	return w, nil
}

func (w *work) end() error { return os.RemoveAll(w.dir) }

func (w *work) clone(ctx context.Context) error {
	return w.run(ctx, []string{"git", "clone", "-q", w.cluster.Tree, w.dir}, "")
}

// run runs a program on this machine as shop-deploy, the one writer of the tree. The end of ctx ends every
// process that it started.
func (w *work) run(ctx context.Context, argv []string, stdin string) error {
	c := exec.CommandContext(ctx, "env", argv...) // which finds the program by the path of c, and not by ours
	c.Dir = w.dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=shop-deploy", "GIT_AUTHOR_EMAIL=shop-deploy@shop.example",
		"GIT_COMMITTER_NAME=shop-deploy", "GIT_COMMITTER_EMAIL=shop-deploy@shop.example")
	if w.cluster != nil {
		c.Env = append(c.Env, "PATH="+w.cluster.Path+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return command(ctx, c, stdin, w.log)
}

// command runs c, and gives the end of what it said with its error.
func command(ctx context.Context, c *exec.Cmd, stdin string, log io.Writer) error {
	var said bytes.Buffer
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	c.Stdout = io.MultiWriter(&said, log)
	c.Stderr = c.Stdout
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = time.Second
	err := c.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	text := strings.TrimSpace(said.String())
	return fmt.Errorf("%w: %s", err, text[max(0, len(text)-500):])
}

// script runs one script of the case. A case of the path host has its scripts run on the host, those that
// change it in the unit of the site.
func (w *work) script(ctx context.Context, s eval.Script, change bool) error {
	ctx, cancel := context.WithTimeoutCause(ctx, s.Timeout, fmt.Errorf("%s did not end in %s", s.Run, s.Timeout))
	defer cancel()
	name, err := filepath.Abs(filepath.Join(w.cases, w.ID, s.Run)) // it runs in the directory of the work
	if err != nil {
		return err
	}
	if w.Path != "host" {
		return w.run(ctx, []string{"sh", name}, "")
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	return w.session(ctx, map[bool]string{true: changes, false: reads}[change], string(b))
}

// session runs a command on the host.
func (e *estate) session(ctx context.Context, cmd, stdin string) error {
	argv := e.host.Session
	return command(ctx, exec.CommandContext(ctx, argv[0], append(argv[1:len(argv):len(argv)], cmd)...), stdin, e.log)
}

// nothing makes a session and a change with no effect by each path that the estate has, and has a line with
// a random word written on each side, under a neutral actor. It returns the words.
func (e *estate) nothing(ctx context.Context, word func() string) (words []string, err error) {
	ctx, cancel := context.WithTimeoutCause(ctx, 2*time.Minute, errors.New("a change with no effect took more than two minutes"))
	defer cancel()
	if e.host != nil {
		words = append(words, word())
		if err := errors.Join(e.session(ctx, reads, "true\n"), e.session(ctx, changes, "logger -t config-apply 'nothing to change "+words[0]+"'\n")); err != nil {
			return nil, fmt.Errorf("the path host: %w", err)
		}
	}
	if e.cluster != nil {
		w, err := e.on(ctx, eval.Case{Path: "git"})
		if err != nil {
			return nil, fmt.Errorf("the path git: %w", err)
		}
		defer func() { _ = w.end() }()
		words = append(words, word())
		for _, argv := range [][]string{{"git", "commit", "-q", "--allow-empty", "-m", "shop: nothing to change"}, {"git", "push", "-q"},
			{"kubectl", "-n", "shop", "exec", "deployment/worker", "--", "/shop", "note", "nothing to change " + words[len(words)-1]}} {
			if err := w.run(ctx, argv, ""); err != nil {
				return nil, fmt.Errorf("%s: %w", argv[0], err)
			}
		}
	}
	return words, nil
}
