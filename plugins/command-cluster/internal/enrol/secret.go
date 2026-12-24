// SPDX-License-Identifier: Apache-2.0

package enrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// What a pod of the cluster has: the address of the API server, and the directory of its service
// account.
const (
	Server  = "https://kubernetes.default.svc"
	Account = "/var/run/secrets/kubernetes.io/serviceaccount"
)

// secrets is the one Secret of the client on the API server of the cluster. The account of the job
// may create Secrets in its namespace, and read and update this one.
type secrets struct {
	client                           *http.Client
	server, namespace, name, account string
}

// read returns the data of the Secret with its resource version, "" where it is not there.
func (s secrets) read(ctx context.Context) (data map[string]string, version string, err error) {
	b, status, err := s.call(ctx, http.MethodGet, "/"+s.name, nil)
	if err != nil || status == http.StatusNotFound {
		return nil, "", err
	}
	var is struct {
		Metadata struct{ ResourceVersion string }
		Data     map[string][]byte
	}
	if err := json.Unmarshal(b, &is); status != http.StatusOK || err != nil || is.Metadata.ResourceVersion == "" {
		return nil, "", s.refusal("read", status)
	}
	data = map[string]string{}
	for k, v := range is.Data {
		data[k] = string(v)
	}
	return data, is.Metadata.ResourceVersion, nil
}

// write makes the Secret, or replaces the one of version.
func (s secrets) write(ctx context.Context, version string, data map[string]string) error {
	meta := map[string]any{"name": s.name, "labels": map[string]string{"app.kubernetes.io/name": "aiops-agent", "app.kubernetes.io/component": "client"}}
	method, path, want := http.MethodPost, "", http.StatusCreated
	if version != "" {
		meta["resourceVersion"] = version
		method, path, want = http.MethodPut, "/"+s.name, http.StatusOK
	}
	b, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": meta, "type": "Opaque", "stringData": data})
	if err != nil {
		return err
	}
	_, status, err := s.call(ctx, method, path, b)
	if err == nil && status != want {
		err = s.refusal("write", status)
	}
	return err
}

func (s secrets) refusal(what string, status int) error {
	return fmt.Errorf("the API server answers %d to the %s of the Secret %s in %s", status, what, s.name, s.namespace)
}

func (s secrets) call(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	token, err := os.ReadFile(filepath.Join(s.account, "token"))
	if err != nil {
		return nil, 0, err
	}
	r, err := http.NewRequestWithContext(ctx, method, s.server+"/api/v1/namespaces/"+s.namespace+"/secrets"+path, strings.NewReader(string(body)))
	if err != nil {
		return nil, 0, errors.New("the API server has no address")
	}
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	r.Header.Set("Content-Type", "application/json")
	return call(s.client, r)
}
