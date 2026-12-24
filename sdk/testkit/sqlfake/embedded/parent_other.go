// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package embedded

import "syscall"

// No platform but Linux has an archive yet.
func endsWithParent() *syscall.SysProcAttr { return nil }
