// SPDX-License-Identifier: Apache-2.0

// Package independence holds the release to principle 9, an upstream is a plugin and never the product
// (00-decisions.md section 4.3; ADR-054): each shipped profile without each upstream bundle that it lists
// (check U4), one pillar whose harness is swapped live and back, and a tool in Python that a site installs as
// a remote plugin (08-profiles-roadmap-adrs.md section 2.2, S8b).
package independence
