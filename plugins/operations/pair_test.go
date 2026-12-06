// SPDX-License-Identifier: Apache-2.0

package operations_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/mutex-solutions/aiops-platform/plugins/operations"
	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// remoteTree returns each path under remote/ of home, by slash path, with its mode, and
// the content of each file.
func remoteTree(t testing.TB, home string) (map[string]fs.FileMode, map[string][]byte) {
	t.Helper()
	modes, files := map[string]fs.FileMode{}, map[string][]byte{}
	err := filepath.WalkDir(filepath.Join(home, "remote"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := d.Info()
		rel, _ := filepath.Rel(home, p)
		rel = filepath.ToSlash(rel)
		if err == nil {
			modes[rel] = st.Mode() & (fs.ModeDir | fs.ModePerm)
		}
		if err == nil && !d.IsDir() {
			files[rel], err = os.ReadFile(p)
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return modes, files
}

// cert returns the one certificate of the PEM data b.
func cert(t testing.TB, what string, b []byte) *x509.Certificate {
	t.Helper()
	p, rest := pem.Decode(b)
	if p == nil || p.Type != "CERTIFICATE" || len(rest) != 0 {
		t.Fatalf("%s holds no one PEM certificate: %q", what, b)
	}
	c, err := x509.ParseCertificate(p.Bytes)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	return c
}

// form holds the certificate c and its key to the form of ADR-041 decision 20, with
// the common name cn, the one URI name uri and the extended usage use, made at a time
// between from and to.
func form(t testing.TB, what string, c *x509.Certificate, key []byte, cn, uri string, use x509.ExtKeyUsage, from, to time.Time) {
	t.Helper()
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		t.Errorf("%s: the key is %T, not ECDSA on P-256", what, c.PublicKey)
	}
	if c.Version != 3 || c.Subject.CommonName != cn || len(c.URIs) != 1 || c.URIs[0].String() != uri ||
		len(c.DNSNames)+len(c.IPAddresses)+len(c.EmailAddresses) != 0 {
		t.Errorf("%s: version %d, common name %q, URI names %v, other names %v %v %v; want 3, %q and %s alone",
			what, c.Version, c.Subject.CommonName, c.URIs, c.DNSNames, c.IPAddresses, c.EmailAddresses, cn, uri)
	}
	critical := slices.ContainsFunc(c.Extensions, func(e pkix.Extension) bool { return e.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 19}) && e.Critical })
	if !c.BasicConstraintsValid || c.IsCA || !critical {
		t.Errorf("%s: basic constraints valid %v, a certificate authority %v, critical %v; want not a certificate authority, critical", what, c.BasicConstraintsValid, c.IsCA, critical)
	}
	if c.KeyUsage != x509.KeyUsageDigitalSignature || !slices.Equal(c.ExtKeyUsage, []x509.ExtKeyUsage{use}) || len(c.UnknownExtKeyUsage) != 0 {
		t.Errorf("%s: key usage %v, extended %v; want digital signature and %v", what, c.KeyUsage, c.ExtKeyUsage, use)
	}
	end := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	if c.NotBefore.Before(from.Add(-time.Hour-time.Second)) || c.NotBefore.After(to.Add(-time.Hour)) || !c.NotAfter.Equal(end) {
		t.Errorf("%s: valid from %v to %v; want an hour before it was made, %v to %v, to %v", what, c.NotBefore, c.NotAfter, from, to, end)
	}
	if c.SerialNumber.Sign() <= 0 || c.SerialNumber.BitLen() > 128 {
		t.Errorf("%s: serial %v, not of 128 random bits", what, c.SerialNumber)
	}
	if !bytes.Equal(c.RawIssuer, c.RawSubject) || c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) != nil {
		t.Errorf("%s: not self-signed", what)
	}
	if p, _ := pem.Decode(key); p == nil || p.Type != "PRIVATE KEY" {
		t.Errorf("%s: the key is not PEM in PKCS #8", what)
	} else if k, err := x509.ParsePKCS8PrivateKey(p.Bytes); err != nil {
		t.Errorf("%s: %v", what, err)
	} else if _, ok := k.(*ecdsa.PrivateKey); !ok {
		t.Errorf("%s: the key is %T", what, k)
	}
	if _, err := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}), key); err != nil {
		t.Errorf("%s: the key is not the certificate's: %v", what, err)
	}
}

// The one function that makes a pair, in a throwaway home (ADR-041 decisions 20, 23 and
// 27; ADR-047 decisions 14, 28 and 43): on first need the kernel's pair in
// remote/kernel/, kept on a later call; the key, the certificate and kernel.pem, a copy
// of the kernel's certificate, of the instance in remote/instances/<id>/, of mode 0755
// with files of mode 0644, under the home, remote/, remote/instances/ and
// remote/instances/<owner>/ set to 0700; and the pin, the instance's certificate, at
// remote/pins/<id>/cert.pem. Each certificate has the form of decision 20, and a later
// call makes a new pair of the instance. Nothing is written outside the home given, and
// an id outside the grammar is refused with no path of remote/ written.
func TestPairMakesTheKeyPairsOfAnInstance(t *testing.T) {
	parent := t.TempDir()
	home := filepath.Join(parent, "home")
	for _, d := range []string{"", "remote", "remote/instances", "remote/instances/acme"} {
		if err := os.Mkdir(filepath.Join(home, filepath.FromSlash(d)), 0o700); err != nil || os.Chmod(filepath.Join(home, filepath.FromSlash(d)), 0o755) != nil {
			t.Fatal(err)
		}
	}
	from := time.Now()
	if err := operations.Pair(t.Context(), home, "acme/echo"); err != nil {
		t.Fatal(err)
	}
	to := time.Now()
	modes, files := remoteTree(t, home)
	want := map[string]fs.FileMode{
		"remote": fs.ModeDir | 0o700, "remote/kernel": fs.ModeDir | 0o700, "remote/kernel/key.pem": 0o600, "remote/kernel/cert.pem": 0o600,
		"remote/instances": fs.ModeDir | 0o700, "remote/instances/acme": fs.ModeDir | 0o700, "remote/instances/acme/echo": fs.ModeDir | 0o755,
		"remote/instances/acme/echo/key.pem": 0o644, "remote/instances/acme/echo/cert.pem": 0o644, "remote/instances/acme/echo/kernel.pem": 0o644,
		"remote/pins": fs.ModeDir | 0o700, "remote/pins/acme": fs.ModeDir | 0o700, "remote/pins/acme/echo": fs.ModeDir | 0o700, "remote/pins/acme/echo/cert.pem": 0o600,
	}
	for p, m := range want {
		if modes[p] != m {
			t.Errorf("%s: mode %v, want %v", p, modes[p], m)
		}
	}
	for p := range modes {
		if _, ok := want[p]; !ok {
			t.Errorf("%s is written, and no path of the layout", p)
		}
	}
	if st, err := os.Stat(home); err != nil {
		t.Error(err)
	} else if st.Mode().Perm() != 0o700 {
		t.Errorf("the home: mode %v, want 0700", st.Mode())
	}
	if names, err := os.ReadDir(parent); err != nil || len(names) != 1 || names[0].Name() != "home" {
		t.Errorf("beside the home: %v, %v; want the home alone", names, err)
	}
	kernel := cert(t, "the kernel's certificate", files["remote/kernel/cert.pem"])
	form(t, "the kernel's pair", kernel, files["remote/kernel/key.pem"], "aiops-kernel", "aiops://kernel", x509.ExtKeyUsageClientAuth, from, to)
	inst := cert(t, "the instance's certificate", files["remote/instances/acme/echo/cert.pem"])
	form(t, "the instance's pair", inst, files["remote/instances/acme/echo/key.pem"], "acme/echo", "aiops://plugin/acme/echo", x509.ExtKeyUsageServerAuth, from, to)
	if !bytes.Equal(files["remote/instances/acme/echo/kernel.pem"], files["remote/kernel/cert.pem"]) || !bytes.Equal(files["remote/pins/acme/echo/cert.pem"], files["remote/instances/acme/echo/cert.pem"]) {
		t.Errorf("kernel.pem is not the kernel's certificate, or the pin is not the instance's")
	}
	if kernel.SerialNumber.Cmp(inst.SerialNumber) == 0 {
		t.Errorf("the two certificates have one serial, %v", inst.SerialNumber)
	}

	// A later call keeps the kernel's pair and makes a new pair of the instance.
	for _, id := range []string{"acme/echo", "acme/other-one"} {
		if err := operations.Pair(t.Context(), home, id); err != nil {
			t.Fatal(err)
		}
	}
	_, again := remoteTree(t, home)
	kept := files["remote/kernel/cert.pem"]
	for p, b := range map[string][]byte{"remote/kernel/key.pem": files["remote/kernel/key.pem"], "remote/kernel/cert.pem": kept,
		"remote/instances/acme/echo/kernel.pem": kept, "remote/instances/acme/other-one/kernel.pem": kept} {
		if !bytes.Equal(again[p], b) {
			t.Errorf("%s on a later call is %q, want %q: the kernel's pair is kept", p, again[p], b)
		}
	}
	if bytes.Equal(again["remote/instances/acme/echo/cert.pem"], files["remote/instances/acme/echo/cert.pem"]) ||
		bytes.Equal(again["remote/instances/acme/echo/key.pem"], files["remote/instances/acme/echo/key.pem"]) ||
		!bytes.Equal(again["remote/pins/acme/echo/cert.pem"], again["remote/instances/acme/echo/cert.pem"]) {
		t.Errorf("a later call keeps the instance's pair, or pins another certificate")
	}

	// remote/instances/../../../escape/x is escape/x beside the home.
	for _, id := range []string{"", "acme", "acme/echo/x", "../../../escape/x", "acme/../echo", "/acme/echo", "acme//echo", "Acme/echo", "acme/echo-", "acme/-echo", "1acme/echo", "acme/e_cho"} {
		parent := t.TempDir()
		bad := filepath.Join(parent, "home")
		if err := operations.Pair(t.Context(), bad, id); err == nil {
			t.Errorf("the id %q is refused, and Pair returned no error", id)
		}
		if modes, _ := remoteTree(t, bad); len(modes) != 0 {
			t.Errorf("the id %q wrote %v", id, modes)
		}
		if names, err := os.ReadDir(parent); err != nil || len(names) > 1 || len(names) == 1 && names[0].Name() != "home" {
			t.Errorf("the id %q: beside the home %v, %v; want nothing", id, names, err)
		}
	}
}

// The write of Pair is a write of the home, which a second writer makes once the write
// lock is free, waiting up to the wait of ADR-061 decision 19, two minutes, the default of
// the row, and not failing at once: Pair succeeds once another writer releases the lock
// (ADR-041 decision 23).
func TestPairWaitsForTheWriteLock(t *testing.T) {
	expectfail.Run(t, "Pair takes the write lock with no wait", func(t testing.TB) {
		home := filepath.Join(t.TempDir(), "home")
		if err := os.Mkdir(home, 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(filepath.Join(home, "write.lock"), os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		fd := int(f.Fd())
		if err := syscall.Flock(fd, syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("4242 install acme/other\n"); err != nil {
			t.Fatal(err)
		}
		defer time.AfterFunc(300*time.Millisecond, func() { _ = syscall.Flock(fd, syscall.LOCK_UN) }).Stop()
		start := time.Now()
		if err := operations.Pair(t.Context(), home, "acme/echo"); err != nil || time.Since(start) < 300*time.Millisecond {
			t.Fatalf("Pair returned %v after %v, want the pairs made once the other writer releases the lock, 300 ms on", err, time.Since(start))
		}
		if _, files := remoteTree(t, home); files["remote/pins/acme/echo/cert.pem"] == nil {
			t.Error("no pin of acme/echo after Pair")
		}
	})
}
