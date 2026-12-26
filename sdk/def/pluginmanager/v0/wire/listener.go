// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
)

// ReadAdmin reads what the process on a home of this host says of its internal listener (ADR-067
// decision 10), in run, the directory of that name in the home: the address, and the certificate in
// DER, which Only holds a client to and SiteAudience names.
func ReadAdmin(run string) (address string, der []byte, err error) {
	file := filepath.Join(run, httpdef.AdminFile)
	b, err := os.ReadFile(file)
	var at httpdef.Admin
	if err == nil {
		err = json.Unmarshal(b, &at)
	}
	if err != nil {
		return "", nil, err
	}
	block, _ := pem.Decode([]byte(at.Certificate))
	if block == nil || at.Port <= 0 {
		return "", nil, fmt.Errorf("%s names no port or no certificate", file)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(at.Port)), block.Bytes, nil
}

// Only is the TLS of a client that takes the certificate der and no other: whoever else listens on
// the port has not its key.
func Only(der []byte) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, // the comparison below is the whole check
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 || !bytes.Equal(raw[0], der) {
				return errors.New("another process listens on the port of the internal listener")
			}
			return nil
		}}
}
