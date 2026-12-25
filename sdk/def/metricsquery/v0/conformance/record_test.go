// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryreplay"
)

// TestRecord writes the corpus again from a live store, when AIOPS_ACC=1 asks for it.
// AIOPS_TEST_METRICSQUERY is the base of its API with a slash at the end, and
// AIOPS_TEST_METRICSQUERY_FROM gives the release and the digest of the server, with no name of it.
func TestRecord(t *testing.T) {
	queryreplay.Record(t, os.Getenv("AIOPS_TEST_METRICSQUERY"), "corpus/corpus.json", os.Getenv("AIOPS_TEST_METRICSQUERY_FROM"))
}
