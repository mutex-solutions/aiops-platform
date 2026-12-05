// SPDX-License-Identifier: Apache-2.0

package kernelside

import (
	"context"
	"errors"
)

// Files are the plugin id of the row that dials and the paths of the three files of
// ADR-041 decision 23 that the TLS dial reads (the owner answers of 2026-12-05 on group
// 2, answer G2-Q4, under decision 35).
type Files struct {
	Plugin string // the plugin id, which the URI name of the instance's certificate names
	Key    string // the kernel's key, remote/kernel/key.pem
	Cert   string // the kernel's certificate, remote/kernel/cert.pem
	Pin    string // the pin of the plugin, remote/pins/<plugin id>/cert.pem
}

// Dial is the TLS dial of ADR-041 decision 28. It is not built yet.
func Dial(ctx context.Context, endpoint string, files Files, t Timings) (*Conn, error) {
	return nil, errors.New("kernelside: the TLS dial is not built")
}
