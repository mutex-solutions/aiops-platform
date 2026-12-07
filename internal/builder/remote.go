// SPDX-License-Identifier: Apache-2.0

package builder

import "github.com/mutex-solutions/aiops-platform/boot"

// RemoteBinary is the binary that drives a remote process, suites/runtime-remote.test
// (ADR-044 decisions 31 and 41). A definition name holds no hyphen, so it is the suite
// binary of no registry.
const RemoteBinary = "runtime-remote"

// RemoteSuiteTest returns the test file of suites/runtime-remote.test from d, the signed
// manifest that the run is judged against (ADR-044 decisions 42 and 44; G3-D41). A
// stand-in: it writes no file yet.
func RemoteSuiteTest(d boot.Distribution) ([]byte, error) { return nil, nil }
