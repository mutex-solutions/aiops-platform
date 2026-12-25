// SPDX-License-Identifier: Apache-2.0

// Package files is where the files of the gateway are: a directory that the row and the proxy
// share, or a ConfigMap of the cluster that both run in, which the kubelet brings to the proxy
// (04-c3-agent-fleet-gateway.md section 3.2 vol).
package files

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
)

// Store keeps the files, each under its name.
type Store interface {
	// Has reports whether the file name is there.
	Has(ctx context.Context, name string) (bool, error)
	// Put writes the files that differ, in the order of names.
	Put(ctx context.Context, names []string, text map[string][]byte) error
}

// Dir is a directory.
type Dir string

// Has implements Store.
func (d Dir) Has(_ context.Context, name string) (bool, error) {
	_, err := os.Stat(filepath.Join(string(d), name))
	return err == nil, nil
}

// Put implements Store. A file that differs is written under another name and moved into place, on
// which the proxy reads it. Every user of the host of the proxy may read it: it holds no secret.
func (d Dir) Put(ctx context.Context, names []string, text map[string][]byte) error {
	for _, name := range names {
		if err := errors.Join(ctx.Err(), replace(filepath.Join(string(d), name), text[name])); err != nil {
			return err
		}
	}
	return nil
}

func replace(name string, text []byte) error {
	if old, err := os.ReadFile(name); err == nil && bytes.Equal(old, text) {
		return nil
	}
	f, err := os.OpenFile(name+".new", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(name+".new", name)
}

// ConfigMap is one ConfigMap, which is there before the row: the account of the row may read and
// update this one alone.
type ConfigMap struct {
	Dialer dialer.Dialer
	// URL is that of the object on the API server.
	URL string
	// Account is the directory of the service account: token, which is renewed there and so read for
	// each call, and ca.crt.
	Account string
}

// What a pod of the cluster has: the address of the API server, and the directory of its service
// account.
const (
	Server  = "https://kubernetes.default.svc"
	Account = "/var/run/secrets/kubernetes.io/serviceaccount"
)

const (
	oneCall = 15 * time.Second
	largest = 4 << 20 // above what the API server keeps of one, 1 MiB, in JSON
)

// Has implements Store.
func (m ConfigMap) Has(ctx context.Context, name string) (bool, error) {
	_, data, err := m.read(ctx)
	_, ok := data[name]
	return ok, err
}

// Put implements Store. The files change together, and only where the object is still the one that
// was read: a write that comes between fails with the status 409, and the render runs again.
func (m ConfigMap) Put(ctx context.Context, names []string, text map[string][]byte) error {
	object, data, err := m.read(ctx)
	if err != nil {
		return err
	}
	want := maps.Clone(data)
	if want == nil {
		want = map[string]string{}
	}
	for _, name := range names {
		want[name] = string(text[name])
	}
	if maps.Equal(want, data) {
		return nil
	}
	object["data"] = want // the metadata goes back as it was read, the resource version with it
	b, err := json.Marshal(object)
	if err != nil {
		return err
	}
	_, err = m.call(ctx, http.MethodPut, b)
	return err
}

func (m ConfigMap) read(ctx context.Context) (object map[string]any, data map[string]string, err error) {
	b, err := m.call(ctx, http.MethodGet, nil)
	if err != nil {
		return nil, nil, err
	}
	var typed struct{ Data map[string]string }
	if err := errors.Join(json.Unmarshal(b, &object), json.Unmarshal(b, &typed)); err != nil || object == nil {
		return nil, nil, fmt.Errorf("the ConfigMap of the gateway: no object: %v", err)
	}
	return object, typed.Data, nil
}

func (m ConfigMap) call(ctx context.Context, method string, body []byte) ([]byte, error) {
	token, err := os.ReadFile(filepath.Join(m.Account, "token"))
	if err != nil {
		return nil, err
	}
	ca, err := os.ReadFile(filepath.Join(m.Account, "ca.crt"))
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("ca.crt of the service account holds no certificate")
	}
	c := dialer.Client(m.Dialer, oneCall)
	dialer.Trust(c, roots)
	defer c.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, method, m.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, largest))
	if err == nil && !slices.Contains([]int{http.StatusOK, http.StatusCreated}, resp.StatusCode) {
		err = fmt.Errorf("the ConfigMap of the gateway: %s answers %d", method, resp.StatusCode)
	}
	return b, err
}
