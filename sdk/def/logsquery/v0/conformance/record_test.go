// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"os"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/internal/queryreplay"
)

// TestRecord writes the corpus again from a live store, when AIOPS_ACC=1 asks for it.
// AIOPS_TEST_LOGSQUERY is the base of its API with a slash at the end, and
// AIOPS_TEST_LOGSQUERY_FROM gives the release and the digest of the server, with no name of it.
// The store holds corpus/seed.json, sent in one push and then flushed to its chunks. It lists
// the patterns of recent lines alone, so to record later, move the times of the seed, of the
// corpus and of start to that hour.
func TestRecord(t *testing.T) {
	queryreplay.Record(t, os.Getenv("AIOPS_TEST_LOGSQUERY"), "corpus/corpus.json", os.Getenv("AIOPS_TEST_LOGSQUERY_FROM"))
}
