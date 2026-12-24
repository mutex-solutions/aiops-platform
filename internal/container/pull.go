// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"regexp"
	"time"
)

var (
	// Stale matches the refusal of a pull whose bytes are not those of the digest. They may
	// be those of an earlier pull: containerd keeps what a refused pull wrote under a name
	// that holds the digest alone, and the next pull of that digest from any registry
	// commits it, or appends to it, until a collection has removed it. So such a refusal
	// says nothing of the registry before the engine had the time to collect.
	Stale = regexp.MustCompile(`unexpected commit (digest|size) |writer offset \d+ exceeds expected size `)
	// Transient matches a registry that limits its callers and a fault of the network.
	Transient = regexp.MustCompile(`(?i)too ?many ?requests|pull rate limit|connection re(fused|set by peer)|i/o timeout|TLS handshake timeout|unexpected EOF|` +
		`no such host|name resolution|network is unreachable|no route to host|Client\.Timeout exceeded`)
)

// Pull runs pull, and again after a pause where its error matches again, five times in
// all; the last error is the answer. The pauses make 7.5 s together. containerd waits
// between two collections for 49 times their mean duration, and for 0.25 s at the least,
// so that is enough where one takes 150 ms, as on a slow disk.
func Pull(ctx context.Context, again *regexp.Regexp, pull func() error) error {
	for pause := 500 * time.Millisecond; pause <= 4*time.Second; pause *= 2 {
		err := pull()
		if err == nil || !again.MatchString(err.Error()) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
	return pull()
}

// pullImage pulls ref with prog, and again as Pull does.
func (r Runtime) pullImage(ctx context.Context, prog, ref string, again *regexp.Regexp) error {
	return Pull(ctx, again, func() error {
		_, err := r.run(ctx, Cmd{Name: prog, Args: []string{"pull", ref}})
		return err
	})
}
