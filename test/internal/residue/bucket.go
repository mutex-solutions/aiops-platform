// SPDX-License-Identifier: Apache-2.0

package residue

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Bucket is one bucket of the object test store, asked by requests of its own (Signature
// Version 4): no code of blob-s3 may say what blob-s3 wrote.
type Bucket struct {
	store      url.URL // with the bucket as its path
	id, secret string
}

// OpenBucket returns the bucket of store, http://<key id>:<secret>@<host>:<port>/<bucket>,
// as AIOPS_TEST_S3 names one.
func OpenBucket(store string) (*Bucket, error) {
	u, err := url.Parse(store)
	if err != nil || u.Host == "" || u.User == nil || len(u.Path) < 2 { // without its text, which holds a key
		return nil, errors.New("the object test store is no URL of the form http://<key id>:<secret>@<host>:<port>/<bucket>")
	}
	secret, _ := u.User.Password()
	return &Bucket{store: *u, id: u.User.Username(), secret: secret}, nil
}

// Make makes a new empty bucket on the server of b, whose objects no other test writes.
func (b *Bucket) Make(ctx context.Context) (*Bucket, error) {
	n := *b
	n.store.Path = "/aiops-residue-" + strings.ToLower(rand.Text())
	_, _, err := n.do(ctx, http.MethodPut, "", nil)
	return &n, err
}

// Remove deletes every object that the bucket lists, and the bucket.
func (b *Bucket) Remove(ctx context.Context) error {
	keys, err := b.list(ctx)
	for _, k := range keys {
		if err == nil {
			err = b.Delete(ctx, k)
		}
	}
	if err == nil {
		_, _, err = b.do(ctx, http.MethodDelete, "", nil)
	}
	return err
}

// URL names the bucket in the form of OpenBucket.
func (b *Bucket) URL() string { return b.store.String() }

// Put writes an object, whatever its key.
func (b *Bucket) Put(ctx context.Context, key string, value []byte) error {
	_, _, err := b.do(ctx, http.MethodPut, key, nil, value...)
	return err
}

// Delete deletes an object, whatever its key.
func (b *Bucket) Delete(ctx context.Context, key string) error {
	_, _, err := b.do(ctx, http.MethodDelete, key, nil)
	return err
}

// Get returns an object by its key, false when there is none. It finds one that the store
// keeps and does not list.
func (b *Bucket) Get(ctx context.Context, key string) ([]byte, bool, error) {
	v, status, err := b.do(ctx, http.MethodGet, key, nil)
	if status == http.StatusNotFound {
		return nil, false, nil
	}
	return v, err == nil, err
}

// Objects returns the SHA-256 of every object that the bucket lists, by key: what Probe
// takes. One that the store does not give has left when the bucket lists it no more, and is an
// error while it does.
func (b *Bucket) Objects(ctx context.Context) (map[string]string, error) {
	keys, err := b.list(ctx)
	if err != nil {
		return nil, err
	}
	out, unread := map[string]string{}, map[string]bool{}
	for _, k := range keys {
		v, ok, err := b.Get(ctx, k)
		if err != nil {
			return nil, err
		}
		if unread[k] = !ok; ok {
			out[k] = fmt.Sprintf("%x", sha256.Sum256(v))
		}
	}
	if len(out) == len(keys) {
		return out, nil
	}
	if keys, err = b.list(ctx); err != nil {
		return nil, err
	}
	for _, k := range keys {
		if unread[k] {
			return nil, fmt.Errorf("the bucket lists %s and does not give it", k)
		}
	}
	return out, nil
}

func (b *Bucket) list(ctx context.Context) (keys []string, err error) {
	for next := ""; ; {
		q := url.Values{"list-type": {"2"}}
		if next != "" {
			q.Set("continuation-token", next)
		}
		body, _, err := b.do(ctx, http.MethodGet, "", q)
		if err != nil {
			return nil, err
		}
		var l struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []struct{ Key string }
			Next     string `xml:"NextContinuationToken"`
			Cut      bool   `xml:"IsTruncated"`
		}
		if err := xml.Unmarshal(body, &l); err != nil {
			return nil, fmt.Errorf("the list of the bucket: %w", err)
		}
		for _, c := range l.Contents {
			keys = append(keys, c.Key)
		}
		if !l.Cut {
			return keys, nil
		}
		if next = l.Next; next == "" {
			return nil, errors.New("the list of the bucket is cut and names no token")
		}
	}
}

// do sends one signed request for the object key, or for the bucket itself where key is
// empty, and returns the body and the status. A status of no success is an error too.
func (b *Bucket) do(ctx context.Context, method, key string, query url.Values, body ...byte) ([]byte, int, error) {
	u := url.URL{Scheme: b.store.Scheme, Host: b.store.Host, Path: b.store.Path}
	if key != "" {
		u.Path += "/" + key
	}
	// The form of the signature: every byte but the unreserved ones and the slash is escaped.
	u.RawPath = strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(u.Path), "+", "%20"), "%2F", "/")
	u.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	r, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	at, sum := time.Now().UTC().Format("20060102T150405Z"), fmt.Sprintf("%x", sha256.Sum256(body))
	const names = "host;x-amz-content-sha256;x-amz-date"
	canon := strings.Join([]string{method, u.RawPath, u.RawQuery, "host:" + u.Host, "x-amz-content-sha256:" + sum, "x-amz-date:" + at, "", names, sum}, "\n")
	scope, sign := at[:8]+"/us-east-1/s3/aws4_request", []byte("AWS4"+b.secret)
	for _, part := range append(strings.Split(scope, "/"), fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", at, scope, sha256.Sum256([]byte(canon)))) {
		h := hmac.New(sha256.New, sign)
		h.Write([]byte(part))
		sign = h.Sum(nil)
	}
	r.Header.Set("x-amz-date", at)
	r.Header.Set("x-amz-content-sha256", sum)
	r.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s,SignedHeaders=%s,Signature=%x", b.id, scope, names, sign))
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode/100 != 2 {
		err = fmt.Errorf("%s %s: %s", method, u.Path, resp.Status)
	}
	return out, resp.StatusCode, err
}
