// SPDX-License-Identifier: Apache-2.0

// Command quitter is the process of the fixture acme/quitter: it prints one line and
// exits 1 before it listens, as a process that misses its configuration does.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "quitter: config missing")
	os.Exit(1)
}
