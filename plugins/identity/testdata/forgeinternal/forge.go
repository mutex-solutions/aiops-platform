// SPDX-License-Identifier: Apache-2.0

// Package forgeinternal does not compile: the Go toolchain closes the constructor of a
// caller to it (TestACallerCannotBeBuiltOutside).
package forgeinternal

import "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0/internal"

var _ = internal.New("acme", "mallory", true)
