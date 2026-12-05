// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"errors"
)

// Pair makes the key pairs of the remote plugin id in the home dir, in one write under
// its lock, and writes nothing outside that home (ADR-041 decision 27).
func Pair(ctx context.Context, dir, id string) error {
	h, err := Library{}.home(dir)
	if err == nil {
		_, err = h.Write(ctx, Write{Command: "pair " + id, Plan: func() ([]Change, error) { return h.pairs(id) }})
	}
	return err
}

// pairs stands for the one function that makes a pair (ADR-041 decisions 20 and 27)
// until it is written.
func (h Home) pairs(string) ([]Change, error) {
	return nil, errors.New("the one function that makes a pair is not written")
}
