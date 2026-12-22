// SPDX-License-Identifier: Apache-2.0

package embedded

import "syscall"

// endsWithParent has the kernel stop the server when the test process ends without a
// stop, as a test past its deadline does.
func endsWithParent() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGQUIT}
}
