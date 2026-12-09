// SPDX-License-Identifier: Apache-2.0

package container

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// The part Boot of the toolbox and the runner container of Suite (ADR-061 decisions 47,
// 55, 76 and 78 to 85; ADR-047 decisions 14, 15 and 69; G3-D10, G3-D14, G3-D37, G3-D40),
// which stand in until they are built (lane V3 of group 3).

// The fixed paths of the runner container (ADR-061 decision 82): the run directory, the
// one writable bind, and the directory of the binary, bound read-only outside /aiops.
const (
	RunMount   = "/run/aiops"
	SuiteMount = "/aiops-suite"
	// SuiteBinary is the name of the binary that drives a remote process in its directory.
	SuiteBinary = "runtime-remote.test"
)

// errNotBuilt is the answer of Boot and Run until they are built.
var errNotBuilt = errors.New("this part of the toolbox of aiopsctl is not built yet")

// kernelName is the name of the kernel container that Boot makes for a home, and on
// Podman of its network too: aiops-kernel- and the first 16 hexadecimal digits of the
// SHA-256 of the absolute path of the home (ADR-047 decision 69, its note of 2026-12-07;
// G3-D11).
func kernelName(home string) string {
	sum := sha256.Sum256([]byte(home))
	return "aiops-kernel-" + hex.EncodeToString(sum[:8])
}

// Boot is one action on the kernel container of a home (ADR-061 decisions 47 and 55).
func (r Runtime) Boot(context.Context, launch.BootRequest) (launch.BootState, error) {
	return launch.BootState{}, errNotBuilt
}

// Runner is a run of the binary that drives a remote process in a runner container, the
// form of Suite of plugin verify: the kernel image of the home by its reference of a
// registry, the network of the unit that the binary dials, the binary, the files of the
// run directory by their fixed names, and the tests that it runs.
type Runner struct {
	Image, Network string
	Binary         []byte
	Files          map[string][]byte
	Test           string
}

// Run runs q in a runner container and returns the report that the binary wrote.
func (r Runtime) Run(context.Context, Runner) (launch.SuiteReport, error) {
	return launch.SuiteReport{}, errNotBuilt
}
