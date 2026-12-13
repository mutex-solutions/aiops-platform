// SPDX-License-Identifier: Apache-2.0

package pyprobe

import "testing"

// TestStrayGoTest fails, so that a step 4 that runs the Go tests of a Python plugin
// reports this failure (ADR-061 decision 51).
func TestStrayGoTest(t *testing.T) {
	t.Fatal("step 4 ran a Go test of a Python plugin")
}
