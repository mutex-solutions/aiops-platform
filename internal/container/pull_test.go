// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// What Docker 29.10 and containerd 2.4 answer to a pull.
const (
	// the ingest that a refused pull left, of the same size as the image manifest and of
	// another, where the first pull after it and the next ones differ
	staleDigest = `exit status 1: failed commit on ref "manifest-sha256:202b": commit failed: unexpected commit digest sha256:c09a, expected sha256:202b: failed precondition`
	staleSize   = `exit status 1: failed commit on ref "manifest-sha256:202b": commit failed: unexpected commit size 44, expected 41: failed precondition`
	staleOffset = `exit status 1: writer offset 44 exceeds expected size 41: failed precondition`
	limited     = `exit status 1: Error response from daemon: unknown: failed to resolve reference "docker.io/library/registry@sha256:82f6": unexpected status from HEAD request to https://registry-1.docker.io/v2/library/registry/manifests/sha256:82f6: 429 Too Many Requests`
	limitedText = `exit status 1: Error response from daemon: error from registry: You have reached your unauthenticated pull rate limit. https://www.docker.com/increase-rate-limit`
	cut         = `exit status 1: Error response from daemon: failed to copy: read tcp 192.0.2.7:4711->198.51.100.9:443: read: connection reset by peer`
	absent      = `exit status 1: Error response from daemon: failed to resolve reference "docker.io/library/registry@sha256:82f6": docker.io/library/registry@sha256:82f6: not found`
)

// pulls is a runtime that holds no image until a pull of it passes, which the first of
// fails do not: each fails with its text, and the last one for good where forever is set.
type pulls struct {
	next    Exec
	fails   []string
	forever bool
	ran     int
	held    bool
}

func (p *pulls) exec(ctx context.Context, c Cmd) ([]byte, error) {
	switch {
	case len(c.Args) > 1 && c.Args[0] == "image" && c.Args[1] == "inspect" && !p.held:
		return nil, errors.New("exit status 1: Error response from daemon: No such image: " + c.Args[len(c.Args)-1])
	case len(c.Args) > 0 && c.Args[0] == "pull":
		if p.ran++; p.ran <= len(p.fails) || p.forever {
			return nil, errors.New(p.fails[min(p.ran, len(p.fails))-1])
		}
		p.held = true
	}
	return p.next(ctx, c)
}

// A pull that the engine refused leaves its bytes under a name that holds the digest
// alone, and the next pull of that digest, from whatever registry, is refused for them
// until the engine collects them. So the pull of a unit and of a kernel image tries again
// for a while, and a registry that serves other bytes stays refused.
func TestAPullOutlivesTheBytesOfARefusedOne(t *testing.T) {
	for _, c := range []struct {
		name    string
		fails   []string
		forever bool
		ran     int
	}{
		{"the same size", []string{staleDigest, staleDigest}, false, 3},
		{"another size", []string{staleSize, staleOffset, staleOffset, staleOffset}, false, 5},
		{"a changed copy", []string{staleDigest}, true, 5},
		{"no such image", []string{absent}, true, 1},
		{"a spent limit", []string{limited}, true, 1},
		{"no route", []string{cut}, true, 1},
	} {
		for name, pull := range map[string]func(*testing.T, *pulls) error{
			"unit": func(t *testing.T, p *pulls) error {
				w := newWorld(t)
				w.held, p.next = true, w.exec
				_, err := Runtime{Exec: p.exec}.Unit(t.Context(), launch.UnitRequest{Home: w.home, ID: caseID, Action: "pull"})
				return err
			},
			"boot": func(t *testing.T, p *pulls) error {
				f := newRunner(t)
				f.failRun, p.next = true, f.exec // the case ends after the pull
				_, err := Runtime{Exec: p.exec}.Boot(t.Context(), launch.BootRequest{Action: "start", Image: runnerRef, Home: t.TempDir(), Profile: "smoke"})
				if err != nil && strings.Contains(err.Error(), "no subuid ranges found") {
					return nil
				}
				return err
			},
		} {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p, start := &pulls{fails: c.fails, forever: c.forever}, time.Now()
					err := pull(t, p)
					if p.ran != c.ran || (err != nil) != c.forever || err != nil && !strings.Contains(err.Error(), c.fails[len(c.fails)-1]) {
						t.Errorf("%d pulls, %v; want %d, and refused %t", p.ran, err, c.ran, c.forever)
					}
					if d := time.Since(start); d > 10*time.Second {
						t.Errorf("the pull took %v", d)
					}
				})
			})
		}
	}
}

// The image of a test store comes from a public registry, whose limit or a cut
// connection the next try outlives; no other answer is asked for twice.
func TestThePullOfAStoreOutlivesALimitAndACutConnection(t *testing.T) {
	for _, c := range []struct {
		name    string
		fails   []string
		forever bool
		ran     int
	}{
		{"passing", []string{limited, limitedText, cut}, false, 4},
		{"spent", []string{limitedText}, true, 5},
		{"no such image", []string{absent}, true, 1},
		{"a changed copy", []string{staleDigest}, true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &pulls{next: (&storeFake{}).exec, fails: c.fails, forever: c.forever}
				_, err := Runtime{Exec: p.exec}.StartStore(t.Context(), StoreRequest{NetworkOnly: true})
				if p.ran != c.ran || (err != nil) != c.forever || err != nil && !strings.Contains(err.Error(), c.fails[len(c.fails)-1]) {
					t.Errorf("%d pulls, %v; want %d, and refused %t", p.ran, err, c.ran, c.forever)
				}
			})
		})
	}
}
