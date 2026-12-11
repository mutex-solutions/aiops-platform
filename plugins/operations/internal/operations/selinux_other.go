// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package operations

import "errors"

// A host that is not Linux has no SELinux, so the library labels nothing there.

func selinuxfs() bool { return false }

func getLabel(string) (string, error) { return "", errors.ErrUnsupported }

func setLabel(string, string) error { return errors.ErrUnsupported }
