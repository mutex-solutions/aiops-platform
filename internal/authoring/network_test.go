// SPDX-License-Identifier: Apache-2.0

package authoring

import "testing"

// A container on the run network receives the network URLs of the stores, not the host's
// loopback ones; the local path keeps the loopback URLs, and an explicit one wins
// (ADR-064 decision 37).
func TestContainerTestInputs(t *testing.T) {
	const loopback = "postgres://postgres@127.0.0.1:49153/postgres?sslmode=disable"
	const networkDSN = "postgres://postgres@aiops-store-postgres-abc:5432/postgres?sslmode=disable"
	const loopbackS3 = "http://id:secret@127.0.0.1:49154/aiops-test"
	t.Setenv("AIOPS_TEST_DSN", loopback)
	t.Setenv("AIOPS_TEST_S3", loopbackS3)
	t.Setenv("AIOPS_TEST_NETWORK", "aiops-run-abc")
	t.Setenv("AIOPS_TEST_NETWORK_DSN", networkDSN)
	t.Setenv("AIOPS_TEST_NETWORK_S3", "")
	if in := containerTestInputs(stores{}); in.dsn != networkDSN || in.network != "aiops-run-abc" {
		t.Errorf("environment inputs = %+v; want the network DSN and run network", in)
	}
	if in := containerTestInputs(stores{dsn: "postgres://explicit/db", network: "operator-net"}); in.dsn != "postgres://explicit/db" || in.network != "operator-net" {
		t.Errorf("explicit inputs = %+v; want them unchanged", in)
	}
	if in := containerTestInputs(stores{network: "other-net"}); in.dsn != loopback || in.s3 != loopbackS3 {
		t.Errorf("stores with an operator network = %+v; want the host fallback", in)
	}
	t.Setenv("AIOPS_TEST_NETWORK", "")
	t.Setenv("AIOPS_TEST_NETWORK_DSN", "")
	if in := containerTestInputs(stores{}); in != (stores{dsn: loopback, s3: loopbackS3}) {
		t.Errorf("no network inputs = %+v; want the loopback URLs and no network", in)
	}
}

// The object store follows the same rule on its own, whatever the database does.
func TestContainerInputsChooseTheNetworkS3(t *testing.T) {
	const loopback, inside = "http://id:secret@127.0.0.1:49154/aiops-test", "http://id:secret@aiops-store-object-store-abc:8333/aiops-test"
	t.Setenv("AIOPS_TEST_DSN", "")
	t.Setenv("AIOPS_TEST_NETWORK_DSN", "")
	t.Setenv("AIOPS_TEST_S3", loopback)
	t.Setenv("AIOPS_TEST_NETWORK", "aiops-run-abc")
	t.Setenv("AIOPS_TEST_NETWORK_S3", inside)
	for _, c := range []struct{ q, want stores }{
		{stores{}, stores{s3: inside, network: "aiops-run-abc"}},
		{stores{network: "aiops-run-abc"}, stores{s3: inside, network: "aiops-run-abc"}},
		{stores{dsn: "postgres://explicit/db"}, stores{"postgres://explicit/db", inside, "aiops-run-abc"}},
		{stores{s3: "http://explicit/b"}, stores{s3: "http://explicit/b", network: "aiops-run-abc"}},
		{stores{network: "other-net"}, stores{s3: loopback, network: "other-net"}},
	} {
		if in := containerTestInputs(c.q); in != c.want {
			t.Errorf("containerTestInputs(%+v) = %+v, want %+v", c.q, in, c.want)
		}
	}
}
