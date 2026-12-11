// SPDX-License-Identifier: Apache-2.0

package conformance

import "testing"

// RunPending runs the cases of operations 0.6 that the operations row and the fake do
// not pass yet (ADR-061 decisions 30 and 50; ADR-048 decision 41; G4-D15, G4-D43,
// G4-D49), outside Run, whose halves the statement of the row attests (ADR-060 decision
// 50): a case of Run that the row fails, marked or not, takes the suite out of that
// statement, and check 10 detaches the row from every aiopsctl. Each joins Run, with the
// suite revision raised (ADR-060 decision 10), in the commit whose code makes the row
// pass it (ADR-063 decision 29). Nothing here records a suite (deftest.Ran).
func RunPending(t *testing.T, mount Mount) {
	t.Run(caseNewRefusals, func(t *testing.T) { newRefusals(t, mount) })
	t.Run(caseNewPython, func(t *testing.T) { newPythonTemplate(t, mount) })
	t.Run(caseReportManifest, func(t *testing.T) { manifestInReport(t, mount) })
}
