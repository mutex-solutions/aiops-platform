// SPDX-License-Identifier: Apache-2.0

package push

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What a pod of the cluster has: the address of the API server, and the directory of its service
// account, with token and ca.crt.
const (
	Server  = "https://kubernetes.default.svc"
	Account = "/var/run/secrets/kubernetes.io/serviceaccount"
)

const (
	pageSize = 250
	maxPage  = 128 << 20 // of an answer of the API server
	tries    = 3
)

// kinds are the reports of a format: the group with its version, the kind of a namespace and the one
// of the cluster.
func kinds(format string) (group, namespaced, cluster string, ok bool) {
	switch format {
	case "wgpolicy":
		return "wgpolicyk8s.io/v1alpha2", "policyreports", "clusterpolicyreports", true
	case "openreports":
		return "openreports.io/v1alpha1", "reports", "clusterreports", true
	}
	return "", "", "", false
}

// cluster reads the API server with plain requests, as a listing needs no more (ADR-018, the
// consequences). The account may list the reports and the namespaces, and nothing else.
type cluster struct {
	client          *http.Client
	server, account string
}

// answered is an answer of the API server that is no list.
type answered struct {
	code int
	path string
}

func (a answered) Error() string {
	return fmt.Sprintf("the API server answers %d to the listing of %s", a.code, a.path)
}

// list returns the objects at path, each in JSON. whole says that every page came and that all are of
// one version of the store. What came before a page that failed is returned with the error.
func (c cluster) list(ctx context.Context, path string) (items []json.RawMessage, whole bool, err error) {
	for range tries {
		items, err = c.pages(ctx, path)
		var a answered
		if !errors.As(err, &a) || a.code != http.StatusGone {
			break
		}
		// The version of the first page is no longer kept: the listing starts again.
	}
	return items, err == nil, err
}

func (c cluster) pages(ctx context.Context, path string) (items []json.RawMessage, err error) {
	query, version := url.Values{"limit": {strconv.Itoa(pageSize)}}, ""
	for {
		var page struct {
			Metadata struct{ ResourceVersion, Continue string }
			Items    []json.RawMessage
		}
		if err := c.page(ctx, path, query, &page); err != nil {
			return items, err
		}
		if version != "" && page.Metadata.ResourceVersion != version {
			return items, answered{http.StatusGone, path}
		}
		version = page.Metadata.ResourceVersion
		items = append(items, page.Items...)
		if page.Metadata.Continue == "" {
			return items, nil
		}
		query.Set("continue", page.Metadata.Continue)
	}
}

// page reads one page, again where the API server was busy or away.
func (c cluster) page(ctx context.Context, path string, query url.Values, to any) (err error) {
	for n := range tries {
		if n > 0 && !sleep(ctx, time.Duration(n)*time.Second) {
			return err
		}
		if err = c.get(ctx, path, query, to); err == nil {
			return nil
		}
		var a answered
		if errors.As(err, &a) && a.code != http.StatusTooManyRequests && a.code < 500 {
			return err
		}
	}
	return err
}

func (c cluster) get(ctx context.Context, path string, query url.Values, to any) error {
	token, err := os.ReadFile(filepath.Join(c.account, "token")) // it is renewed while the job runs
	if err != nil {
		return fmt.Errorf("the push runs in no pod with a service account: %w", err)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.server+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	r.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPage+1))
	switch {
	case err != nil:
		return err
	case resp.StatusCode != http.StatusOK:
		return answered{resp.StatusCode, path}
	case len(b) > maxPage:
		return fmt.Errorf("a page of %s is larger than %d bytes", path, maxPage)
	}
	if err := json.Unmarshal(b, to); err != nil {
		return fmt.Errorf("the API server answers no list of %s: %w", path, err)
	}
	return nil
}

// scopes returns the namespaces of the cluster, sorted.
func (c cluster) scopes(ctx context.Context) (names []string, err error) {
	items, whole, err := c.list(ctx, "/api/v1/namespaces")
	if !whole {
		return nil, err
	}
	for _, i := range items {
		var n struct{ Metadata struct{ Name string } }
		if json.Unmarshal(i, &n) != nil || n.Metadata.Name == "" {
			return nil, errors.New("the API server lists a namespace with no name")
		}
		names = append(names, n.Metadata.Name)
	}
	slices.Sort(names)
	return names, nil
}

// sleep waits for d and says whether ctx lasted that long. It does not begin to wait for a time that
// ctx does not have.
func sleep(ctx context.Context, d time.Duration) bool {
	if end, ok := ctx.Deadline(); ok && time.Until(end) <= d {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
