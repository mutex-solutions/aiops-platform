// SPDX-License-Identifier: Apache-2.0

package infra

import loaddriver "github.com/mutex-solutions/aiops-platform/test/dist/plugins/load-driver"

// Providers lists the ids of the rows that the restart case restarts: every infrastructure
// provider of S3 (ADR-064 decision 40). restart-full.yml and the Makefile have a job and a
// turn for each.
func Providers() []string { return loaddriver.Providers() }
