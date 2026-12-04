// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package remotehost

import (
	"fmt"
	"runtime"
)

// ownDir refuses the Unix socket form, which only the platforms that the build constraint
// unix name serve: on any other the host listens in the TLS form alone (ADR-041 decision
// 23; the owner answers of 2026-12-04 on group 1, under decision 35).
func ownDir(string) error {
	return fmt.Errorf("a Unix socket on %s: %s names a socket, a form served only on the platforms that the build constraint unix names", runtime.GOOS, envListen)
}
