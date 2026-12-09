// SPDX-License-Identifier: Apache-2.0

package authoring

import "time"

// VerifyBound is the bound of the step suites of plugin verify of remote code, fixed in
// the code with no flag: once it passes, the runner container is stopped and removed and
// the step fails (ADR-061 decision 54, its note of 2026-12-07; ADR-041 decision 35, its
// addition of 2026-12-07; G3-D28).
var VerifyBound = 10 * time.Minute
