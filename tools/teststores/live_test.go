// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

// The object store that test-stores started answers a signed list on the URL of the host
// and, from a container on the run network, on the URL of that network, and it answers
// no unsigned one. infra-suites requires the PASS line of this case.
func TestObjectStoreAnswersOnS3(t *testing.T) {
	host := os.Getenv("AIOPS_TEST_S3")
	if host == "" {
		t.Skip("AIOPS_TEST_S3 is unset; make test-stores sets it")
	}
	list := func(raw string, signed bool, prefix ...string) string {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal("AIOPS_TEST_S3 is no URL") // without its text, which holds a key
		}
		key, id := u.User.String(), u.User
		u.User = nil
		args := append(prefix, "-s", "-m", "30", "-o", "/dev/null", "-w", "%{http_code}")
		if signed && id != nil {
			args = append(args, "--aws-sigv4", "aws:amz:us-east-1:s3", "--user", key)
		}
		args = append(args, u.String()+"?list-type=2")
		var errOut strings.Builder
		cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
		cmd.Stderr = &errOut
		out, err := cmd.Output()
		if err != nil {
			t.Errorf("a list on %s: %v: %s", u, err, errOut.String())
		}
		return string(out)
	}
	if code := list(host, true, "curl"); code != "200" {
		t.Errorf("a signed list from the host answers %s", code)
	}
	if code := list(host, false, "curl"); code != "403" {
		t.Errorf("an unsigned list from the host answers %s", code)
	}
	network, inside := os.Getenv("AIOPS_TEST_NETWORK"), os.Getenv("AIOPS_TEST_NETWORK_S3")
	if os.Getenv("AIOPS_TEST_STORE_OWNER") == "" || network == "" { // a store of the operator, on no network of ours
		return
	}
	if inside == "" {
		t.Fatal("test-stores reports a run network without the object store")
	}
	if code := list(inside, true, "docker", "run", "--rm", "--pull=never", "--network", network, "--entrypoint", "curl", container.ObjectStoreImage); code != "200" {
		t.Errorf("a signed list from the run network answers %s", code)
	}
}
