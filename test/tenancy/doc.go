// SPDX-License-Identifier: Apache-2.0

// Package tenancy is the exit of S4a (ADR-065, "Exit, made checkable"; 08-profiles-roadmap-adrs.md
// section 2.1), one test for each line:
//
//   - N1, TestFirstBootCreatesDefaultOnce: the first boot makes the tenant default and the
//     listener of tenant/create runs once, also after a second boot; and on the release itself
//     the shipped profile dev makes default, whose administrators admin-api answers.
//   - N2, TestTwoTreesOnBoundViewsOnly: a plugin of tenant scope is ACTIVE in two trees, has the
//     bound keys alone, and neither tree reads what the other wrote.
//   - N3, TestNoHandleSeesZeroRows: a transaction with no handle sees no row of any tenant table
//     of the release.
//   - N4, TestAFailedGenerationIsRestoredAndAudited: a generation with a failing row, and one
//     with a failing copy in the tree of one tenant, is restored, and every verdict is on the
//     chain of the platform.
//   - N5, TestASecondProcessFailsReadiness: a second process on the database of the first is not
//     ready and names composer.
//
// Each runs built binaries with the real providers of aiops-base on a database of its own: the
// release, cmd/aiops, where the line speaks of what ships, and the test distribution where it
// needs a toy. make s4a-exit runs them, and fails where one skips.
package tenancy
