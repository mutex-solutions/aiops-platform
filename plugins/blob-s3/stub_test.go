// SPDX-License-Identifier: Apache-2.0

package blobs3_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0/conformance"
)

const stubID, stubSecret = "stub-id", "stub/secret+key"

// stub is a server of the four calls and of buckets in memory. It takes a request only with the
// signature that it computes from what arrived, its own way. It is no S3 server: it is here so
// that the whole row runs where there is none.
type stub struct {
	*httptest.Server
	page int // the most objects in a page of a list

	mu      sync.Mutex
	buckets map[string]map[string][]byte
	before  func(http.ResponseWriter, *http.Request) bool // answers in place of the stub when true
}

func newStub(t *testing.T) *stub {
	s := &stub{page: 2, buckets: map[string]map[string][]byte{"given": {}}}
	s.Server = httptest.NewServer(s)
	t.Cleanup(s.Close)
	return s
}

// store is the URL of the stub in the form of AIOPS_TEST_S3.
func (s *stub) store() string {
	u, _ := url.Parse(s.URL)
	u.User, u.Path = url.UserPassword(stubID, stubSecret), "/given"
	return u.String()
}

func (s *stub) config() map[string]any {
	return map[string]any{"endpoint": s.URL, "bucket": "given", "accessKey": stubID, "secretKey": stubSecret}
}

func (s *stub) names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.buckets["given"]))
}

func (s *stub) intercept(f func(http.ResponseWriter, *http.Request) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.before = f
}

func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// signed computes the signature of what arrived: the path and the query are decoded and
// encoded again, as the servers do, so a client that signs another text than it sends is found.
func signed(r *http.Request, body []byte) string {
	encode := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	var query, heads []string
	for k, v := range r.URL.Query() {
		query = append(query, encode(k)+"="+encode(v[0]))
	}
	slices.Sort(query)
	_, list, _ := strings.Cut(r.Header.Get("Authorization"), "SignedHeaders=")
	list, _, _ = strings.Cut(list, ",")
	for _, h := range strings.Split(list, ";") {
		v := r.Header.Get(h)
		if h == "host" {
			v = r.Host
		}
		heads = append(heads, h+":"+v+"\n")
	}
	at := r.Header.Get("X-Amz-Date")
	canon := r.Method + "\n" + strings.ReplaceAll(encode(r.URL.Path), "%2F", "/") + "\n" + strings.Join(query, "&") + "\n" + strings.Join(heads, "") + "\n" + list + "\n" + hash(body)
	scope := at[:min(8, len(at))] + "/us-east-1/s3/aws4_request"
	key := "AWS4" + stubSecret
	for _, part := range append(strings.Split(scope, "/"), "AWS4-HMAC-SHA256\n"+at+"\n"+scope+"\n"+hash([]byte(canon))) {
		h := hmac.New(sha256.New, []byte(key))
		h.Write([]byte(part))
		key = string(h.Sum(nil))
	}
	return "AWS4-HMAC-SHA256 Credential=" + stubID + "/" + scope + ",SignedHeaders=" + list + ",Signature=" + hex.EncodeToString([]byte(key))
}

func (s *stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	before := s.before
	s.mu.Unlock()
	if before != nil && before(w, r) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	refuse := func(status int, code string) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "<Error><Code>"+code+"</Code></Error>")
	}
	if r.Header.Get("Authorization") != signed(r, body) || r.Header.Get("X-Amz-Content-Sha256") != hash(body) {
		refuse(http.StatusForbidden, "SignatureDoesNotMatch")
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	objects, ok := s.buckets[bucket]
	switch {
	case key == "" && r.Method == http.MethodPut && !ok:
		s.buckets[bucket] = map[string][]byte{}
	case !ok:
		refuse(http.StatusNotFound, "NoSuchBucket")
	case key == "" && r.Method == http.MethodDelete && len(objects) > 0:
		refuse(http.StatusConflict, "BucketNotEmpty")
	case key == "" && r.Method == http.MethodDelete:
		delete(s.buckets, bucket)
		w.WriteHeader(http.StatusNoContent)
	case key == "" && r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		s.list(w, r.URL.Query(), objects)
	case r.Method == http.MethodPut:
		objects[key] = body
	case r.Method == http.MethodDelete:
		delete(objects, key)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && objects[key] == nil:
		refuse(http.StatusNotFound, "NoSuchKey")
	case r.Method == http.MethodGet:
		_, _ = w.Write(objects[key])
	default:
		refuse(http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// hidden is what the list of SeaweedFS leaves out.
func hidden(key string) bool {
	folders := strings.Split(key, "/")
	return slices.ContainsFunc(folders[:len(folders)-1], func(f string) bool { return f == ".uploads" || strings.HasSuffix(f, ".versions") })
}

func (s *stub) list(w io.Writer, q url.Values, objects map[string][]byte) {
	type content struct{ Key string }
	var page struct {
		XMLName               xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListBucketResult"`
		IsTruncated           bool
		NextContinuationToken string `xml:",omitempty"`
		Contents              []content
	}
	most, _ := strconv.Atoi(q.Get("max-keys"))
	for _, k := range slices.Sorted(maps.Keys(objects)) {
		if !strings.HasPrefix(k, q.Get("prefix")) || k <= q.Get("continuation-token") || hidden(k) {
			continue
		}
		if page.IsTruncated = len(page.Contents) == min(most, s.page); page.IsTruncated {
			page.NextContinuationToken = page.Contents[len(page.Contents)-1].Key
			break
		}
		page.Contents = append(page.Contents, content{k})
	}
	_ = xml.NewEncoder(w).Encode(page)
}

// The suite on the row where no object store is: over HTTP and a server of the test. It says
// nothing of a real store, which TestConformance does, so it leaves no record of the suite and
// attests nothing.
func TestSuiteOnTheStub(t *testing.T) {
	t.Setenv("AIOPS_SUITE_RECORD", "") // deftest.RecordVar, which only sdk/def may import
	conformance.Run(t, func(t *testing.T) *conformance.Env { return mountOn(t, newStub(t).store()) })
}
