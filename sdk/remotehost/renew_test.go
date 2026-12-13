// SPDX-License-Identifier: Apache-2.0

package remotehost

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The kernel's certificate is read once at start, and a restart reads the files again:
// after plugin renew-kernel writes a new kernel.pem into the instance's directory and the
// unit is restarted, a dialler that holds the older kernel pair is refused, and one that
// holds the renewed pair is accepted (the addition of 2026-12-11 under ADR-041 decision
// 35, its G4-D20; ADR-061 decisions 70 and 72). The case passes on its base and is a
// guard: the mutant that keeps the parsed certificate of the first start fails it.
func TestTheKernelCertificateIsReadAtStart(t *testing.T) {
	ids := newIdentities(t)
	dir := ids.directory(t, "")
	s := start(t, &host{}, env("127.0.0.1:0", dir))
	if _, err := hello(t, s.dial(t, kernelTLS(&ids.kernel)), kernelHello(0)); status.Code(err) == codes.Unavailable {
		t.Fatalf("the kernel's certificate is refused at the first start: %v", err)
	}
	s.stop()
	renewed := newPair(t, "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, nil)
	if err := os.WriteFile(filepath.Join(dir, "kernel.pem"), renewed.certPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := start(t, &host{}, env("127.0.0.1:0", dir))
	if _, err := hello(t, restarted.dial(t, kernelTLS(&ids.kernel)), kernelHello(0)); status.Code(err) != codes.Unavailable {
		t.Errorf("a dialler that holds the older kernel pair is not refused after the renewal: %v", err)
	}
	if _, err := hello(t, restarted.dial(t, kernelTLS(&renewed)), kernelHello(0)); status.Code(err) == codes.Unavailable {
		t.Errorf("the renewed kernel pair is refused: %v", err)
	}
}
