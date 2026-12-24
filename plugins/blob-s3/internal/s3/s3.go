// SPDX-License-Identifier: Apache-2.0

// Package s3 is the client of blob-s3: the calls on objects and on the list of a bucket, with
// path-style addresses, Signature Version 4 over a signed payload, and the standard library
// alone.
//
// The choice was made by measurement (ADR-064 decision 16; the addition of 2026-12-22 to
// ADR-054). At aws-sdk-go-v2 v1.49.0 with its service/s3 v1.117.1, a program with these four
// calls gains 67 packages of 11 modules, 138,391 lines of Go and 3,077,532 bytes over one that
// imports net/http and encoding/xml alone. What the library has beyond this file, uploads in
// parts, retries, credential chains and addresses by bucket name, is nothing that blob needs:
// an object is held in memory whole, every call is idempotent, so its caller decides on a
// retry, and the row config holds the one key.
package s3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Errors of the client.
var (
	ErrNotFound = errors.New("no such object")
	ErrTooLarge = errors.New("the object is larger than the bound")
)

// The bounds of an answer that is no object: a page of a list holds at most a thousand keys,
// each of at most 1024 bytes, which its XML may escape.
const (
	maxPage  = 16 << 20
	maxError = 64 << 10
	maxCode  = 64 // of the code in an error
)

// Config is where a bucket is and the key that signs for it.
type Config struct {
	Endpoint                             *url.URL // http or https, a host and maybe a path
	Region, Bucket, AccessKey, SecretKey string
	MaxObject                            int64 // bytes of an object
}

// Client speaks to one bucket.
type Client struct {
	Config
	now       func() time.Time
	transport *http.Transport
	http      *http.Client
	closed    atomic.Bool
}

// New returns a client with connections of its own. It dials nothing. A server that takes a
// request and does not begin its answer in 30 seconds fails the call; the context of a call
// bounds the rest.
func New(cfg Config) *Client {
	t := &http.Transport{DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 90 * time.Second, MaxIdleConnsPerHost: 16, ForceAttemptHTTP2: true,
		DisableCompression: true} // an object comes back as the bytes that were put
	return &Client{Config: cfg, now: time.Now, transport: t, http: &http.Client{Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}} // a signature is for one address
}

// Close drops the idle connections. A later call still works, on a connection that ends with it.
func (c *Client) Close() {
	c.closed.Store(true)
	c.transport.CloseIdleConnections()
}

// Put writes the object key.
func (c *Client) Put(ctx context.Context, key string, value []byte) error {
	if int64(len(value)) > c.MaxObject {
		return ErrTooLarge
	}
	_, err := c.Do(ctx, http.MethodPut, key, nil, value)
	return err
}

// Get returns the object key, or ErrNotFound.
func (c *Client) Get(ctx context.Context, key string) ([]byte, error) {
	return c.Do(ctx, http.MethodGet, key, nil, nil)
}

// Delete removes the object key, also when there is none.
func (c *Client) Delete(ctx context.Context, key string) error {
	_, err := c.Do(ctx, http.MethodDelete, key, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// List returns the first objects under prefix, at most limit and at most a page of the server,
// and none only when there is none. A server may send a page with no object before one that
// holds some, so it follows the continuation token to the first object or the end.
func (c *Client) List(ctx context.Context, prefix string, limit int) ([]string, error) {
	q := map[string]string{"list-type": "2", "prefix": prefix, "max-keys": fmt.Sprint(limit)}
	for {
		b, err := c.Do(ctx, http.MethodGet, "", q, nil)
		if err != nil {
			return nil, err
		}
		// The name of the root is checked: a page of a proxy is no empty list.
		var page struct {
			XMLName               xml.Name `xml:"ListBucketResult"`
			Contents              []struct{ Key string }
			IsTruncated           bool
			NextContinuationToken string
		}
		if err := xml.Unmarshal(b, &page); err != nil {
			return nil, fmt.Errorf("blob-s3: the answer to a list: %w", err)
		}
		var keys []string
		for _, o := range page.Contents {
			if !strings.HasPrefix(o.Key, prefix) { // a purge would delete what it did not ask for
				return nil, errors.New("blob-s3: the server lists an object outside the prefix of the request")
			}
			keys = append(keys, o.Key)
		}
		if len(keys) > 0 || !page.IsTruncated {
			return keys, nil
		}
		if page.NextContinuationToken == "" || page.NextContinuationToken == q["continuation-token"] {
			return nil, errors.New("blob-s3: a page of a list is cut and says not where to go on")
		}
		q["continuation-token"] = page.NextContinuationToken
	}
}

// Do sends one signed request for the object key, or for the bucket when key is "", and returns
// the body of an answer of the class 2xx. No error of it holds the address, the key or the
// secret.
func (c *Client) Do(ctx context.Context, method, key string, query map[string]string, body []byte) ([]byte, error) {
	u := *c.Endpoint
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + c.Bucket
	if key != "" {
		u.Path += "/" + key
	}
	u.RawPath = escape(u.Path, true)
	var q []string
	for _, k := range slices.Sorted(maps.Keys(query)) {
		q = append(q, escape(k, false)+"="+escape(query[k], false))
	}
	u.RawQuery = strings.Join(q, "&")
	r, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("blob-s3: %s: the address is not valid", method)
	}
	r.Close = c.closed.Load()
	c.sign(r, body)
	resp, err := c.http.Do(r)
	if err != nil {
		return nil, fmt.Errorf("blob-s3: %s: %w", method, bare(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, refusal(method, key, resp)
	}
	most := int64(maxPage)
	if key != "" && method == http.MethodGet {
		most = c.MaxObject
	}
	if resp.ContentLength > most {
		return nil, ErrTooLarge
	}
	var out bytes.Buffer
	out.Grow(int(max(resp.ContentLength, 0)) + bytes.MinRead)
	switch n, err := out.ReadFrom(io.LimitReader(resp.Body, most+1)); {
	case err != nil:
		return nil, fmt.Errorf("blob-s3: %s: the answer ends early: %w", method, bare(err))
	case n > most:
		return nil, ErrTooLarge
	}
	return out.Bytes(), nil
}

// bare is the reason of an error of the transport without the address that it names. The
// certificate of another host is told by its kind alone.
func bare(err error) error {
	if e := (*url.Error)(nil); errors.As(err, &e) {
		err = e.Err
	}
	if e := (*net.OpError)(nil); errors.As(err, &e) {
		err = e.Err
	}
	if e := (*net.DNSError)(nil); errors.As(err, &e) {
		return errors.New("the name of the endpoint is not resolved: " + e.Err)
	}
	if errors.As(err, &x509.HostnameError{}) {
		return errors.New("the certificate of the server is for another name")
	}
	return err
}

// refusal is the error of an answer outside the class 2xx: ErrNotFound for an object that the
// server says is absent, or that it answers with a bare 404.
func refusal(method, key string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxError))
	var e struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
	}
	_ = xml.Unmarshal(b, &e)
	if key != "" && resp.StatusCode == http.StatusNotFound && (e.Code == "NoSuchKey" || len(b) == 0) {
		return ErrNotFound
	}
	// A code of S3 is one word. Anything else may be an echo of the request.
	if len(e.Code) > maxCode || strings.ContainsFunc(e.Code, func(r rune) bool { return (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
		return fmt.Errorf("blob-s3: %s: the server answers %d", method, resp.StatusCode)
	}
	return fmt.Errorf("blob-s3: %s: the server answers %d, code %s", method, resp.StatusCode, e.Code)
}

// sign adds the headers of Signature Version 4. Every header that r holds is signed.
func (c *Client) sign(r *http.Request, body []byte) {
	at := c.now().UTC().Format("20060102T150405Z")
	r.Header.Set("x-amz-date", at)
	r.Header.Set("x-amz-content-sha256", sum(body))
	heads := map[string]string{"host": r.URL.Host}
	for k, v := range r.Header {
		heads[strings.ToLower(k)] = strings.TrimSpace(v[0])
	}
	names := slices.Sorted(maps.Keys(heads))
	var canon strings.Builder
	for _, k := range names {
		canon.WriteString(k + ":" + heads[k] + "\n")
	}
	signed := strings.Join(names, ";")
	request := strings.Join([]string{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, canon.String(), signed, sum(body)}, "\n")
	scope := at[:8] + "/" + c.Region + "/s3/aws4_request"
	key := []byte("AWS4" + c.SecretKey)
	for _, part := range []string{at[:8], c.Region, "s3", "aws4_request"} {
		key = mac(key, part)
	}
	sig := hex.EncodeToString(mac(key, "AWS4-HMAC-SHA256\n"+at+"\n"+scope+"\n"+sum([]byte(request))))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+",SignedHeaders="+signed+",Signature="+sig)
}

// escape is the percent-encoding of the signature: it keeps the unreserved characters alone,
// and the slashes of a path. That of net/url keeps more.
func escape(s string, path bool) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0 || c == '/' && path {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

func mac(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
