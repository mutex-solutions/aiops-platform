// SPDX-License-Identifier: Apache-2.0

// Command silent is the process of the fixture acme/silent: it prints one line and never
// listens, until a termination signal.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx := make(chan os.Signal, 1)
	signal.Notify(ctx, os.Interrupt, syscall.SIGTERM)
	fmt.Println("silent: up, and no socket")
	<-ctx
}
