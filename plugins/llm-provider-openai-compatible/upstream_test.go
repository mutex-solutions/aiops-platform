// SPDX-License-Identifier: Apache-2.0

package llmprovideropenaicompatible_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

// exchange is one line of an HTTP cassette: what a client asks and what the upstream answers. A
// body is JSON, or, where it is a JSON text, that text as it stands. An answer that stalls sends
// its body and nothing more until the client goes; one that breaks drops the connection there.
type exchange struct {
	Request struct {
		Method string `json:"method"`
		Path   string `json:"path"`
		Body   any    `json:"body"`
	} `json:"request"`
	Response struct {
		Status int               `json:"status"`
		Header map[string]string `json:"header"`
		Body   json.RawMessage   `json:"body"`
		Stalls bool              `json:"stalls"`
		Breaks bool              `json:"breaks"`
	} `json:"response"`
}

// recorded returns the exchanges of an HTTP cassette.
func recorded(t *testing.T, file string) (out []exchange) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	head, rest, _ := bytes.Cut(b, []byte("\n"))
	if !bytes.HasPrefix(head, []byte(`{"cassette":1,"kind":"http",`)) {
		t.Fatalf("%s is no HTTP cassette: %s", file, head)
	}
	for dec := json.NewDecoder(bytes.NewReader(rest)); dec.More(); {
		var x exchange
		if err := dec.Decode(&x); err != nil {
			t.Fatal(err)
		}
		out = append(out, x)
	}
	return out
}

// upstream serves the exchanges with no network but the loopback of the machine. It fails the test
// for a request that is in none of them, and for one that does not carry the key.
func upstream(t *testing.T, xs []exchange, key string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body any
		if len(b) > 0 && json.Unmarshal(b, &body) != nil {
			t.Errorf("the body of %s %s is no JSON: %s", r.Method, r.URL.Path, b)
		}
		want := ""
		if key != "" {
			want = "Bearer " + key
		}
		if got := r.Header.Get("Authorization"); got != want {
			t.Errorf("%s %s has the authorization %q, want %q", r.Method, r.URL.Path, got, want)
		}
		for _, x := range xs {
			if x.Request.Method != r.Method || x.Request.Path != r.URL.RequestURI() || !reflect.DeepEqual(x.Request.Body, body) {
				continue
			}
			for k, v := range x.Response.Header {
				w.Header().Set(k, v)
			}
			w.WriteHeader(x.Response.Status)
			out := string(x.Response.Body)
			if strings.HasPrefix(out, `"`) {
				_ = json.Unmarshal(x.Response.Body, &out)
			}
			_, _ = io.WriteString(w, out)
			w.(http.Flusher).Flush()
			if x.Response.Stalls {
				<-r.Context().Done()
			}
			if x.Response.Breaks {
				panic(http.ErrAbortHandler)
			}
			return
		}
		t.Errorf("the cassette holds no %s %s with the body %s", r.Method, r.URL.RequestURI(), b)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(s.Close)
	return s
}
