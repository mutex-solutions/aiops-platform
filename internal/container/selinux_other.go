// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package container

import "errors"

// A host that is not Linux has no SELinux, so a run labels nothing there.

func selinuxfs() bool { return false }

func getxattr(string) (string, error) { return "", errors.ErrUnsupported }

func setxattr(string, string) error { return errors.ErrUnsupported }
