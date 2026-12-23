// SPDX-License-Identifier: Apache-2.0

package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// The published examples of Signature Version 4 with a single signed payload: Amazon S3 API
// Reference, "Signature Calculations for the Authorization Header: Transferring Payload in a
// Single Chunk". The secret is the one that the documentation prints; the id of the key is no part
// of a signature, so it is not theirs.
func TestSignature(t *testing.T) {
	u, _ := url.Parse("https://examplebucket.s3.amazonaws.com")
	c := New(Config{Endpoint: u, Region: "us-east-1", AccessKey: "any-id", SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"})
	c.now = func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }
	for name, v := range map[string]struct {
		method, target, body string
		headers              map[string]string
		signature            string
	}{
		"GET object": {"GET", "/test.txt", "", map[string]string{"Range": "bytes=0-9"},
			"f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		"PUT object": {"PUT", "/test%24file.text", "Welcome to Amazon S3.", map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "x-amz-storage-class": "REDUCED_REDUNDANCY"},
			"98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		"GET bucket (list objects)": {"GET", "/?max-keys=2&prefix=J", "", nil,
			"34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		r, err := http.NewRequest(v.method, u.String()+v.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, h := range v.headers {
			r.Header.Set(k, h)
		}
		c.sign(r, []byte(v.body))
		if got := r.Header.Get("Authorization"); !strings.HasSuffix(got, ",Signature="+v.signature) {
			t.Errorf("%s: %s; want the signature %s", name, got, v.signature)
		}
	}
	if got, want := escape("a b/ü+$~%", true), "a%20b/%C3%BC%2B%24~%25"; got != want {
		t.Errorf("escape = %s, want %s", got, want)
	}
	if got, want := escape("aiops/ü=&", false), "aiops%2F%C3%BC%3D%26"; got != want {
		t.Errorf("escape = %s, want %s", got, want)
	}
}

const (
	accessKey = "the-access-key"
	secretKey = "the-secret-key"
	object    = "aiops/acme/a/b/report"
)

func client(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := New(Config{Endpoint: u, Region: "eu-1", Bucket: "bucket", AccessKey: accessKey, SecretKey: secretKey, MaxObject: 8})
	t.Cleanup(c.Close)
	return c
}

// list is the answer to a list, cut when next is set.
func list(next string, keys ...string) string {
	b := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+"\n"+`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>%t</IsTruncated><NextContinuationToken>%s</NextContinuationToken>`, next != "", next)
	for _, k := range keys {
		b += "<Contents><Key>" + k + "</Key><Size>1</Size></Contents>"
	}
	return b + "</ListBucketResult>"
}

// answer always answers status and body.
func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); _, _ = io.WriteString(w, body) }
}

func TestClient(t *testing.T) {
	ctx := t.Context()
	noKey, noBucket := `<Error><Code>NoSuchKey</Code></Error>`, `<Error><Code>NoSuchBucket</Code></Error>`

	t.Run("the requests", func(t *testing.T) {
		var got []string
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got = append(got, r.Method+" "+r.RequestURI+" "+string(b))
			if r.URL.Query().Has("list-type") {
				_, _ = io.WriteString(w, list(""))
			}
		})
		_, gerr := c.Get(ctx, "aiops/a b+c/%2F")
		_, lerr := c.List(ctx, "aiops/a b/", 7)
		if err := errors.Join(c.Put(ctx, object, []byte("value")), gerr, c.Delete(ctx, object), lerr); err != nil {
			t.Fatal(err)
		}
		want := []string{"PUT /bucket/" + object + " value", "GET /bucket/aiops/a%20b%2Bc/%252F ", "DELETE /bucket/" + object + " ",
			"GET /bucket?list-type=2&max-keys=7&prefix=aiops%2Fa%20b%2F "}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("the server saw\n%q\nwant\n%q", got, want)
		}
	})

	t.Run("the endpoint has a path", func(t *testing.T) {
		var path string
		c := client(t, func(_ http.ResponseWriter, r *http.Request) { path = r.URL.Path })
		c.Endpoint = c.Endpoint.JoinPath("storage/v1/")
		if err := c.Put(ctx, "k", nil); err != nil || path != "/storage/v1/bucket/k" {
			t.Errorf("Put = %v, at %s", err, path)
		}
	})

	t.Run("a list over empty pages", func(t *testing.T) {
		pages := map[string]string{"": list("t+1/="), "t+1/=": list("t2"), "t2": list("t3", "p/a&amp;b", "p/ü"), "t3": list("", "p/z")}
		var asked []string
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			token := r.URL.Query().Get("continuation-token")
			asked = append(asked, token)
			_, _ = io.WriteString(w, pages[token])
		})
		keys, err := c.List(ctx, "p/", 1000)
		if err != nil || !slices.Equal(keys, []string{"p/a&b", "p/ü"}) || !slices.Equal(asked, []string{"", "t+1/=", "t2"}) {
			t.Errorf("List = %q, %v after the tokens %q; want the first page that holds an object", keys, err, asked)
		}
	})

	for name, body := range map[string]string{
		"a page that is no list":            "<html><body>welcome</body></html>",
		"a page that is no XML":             "ok",
		"an empty body":                     "",
		"a list that is cut in the middle":  list("", "p/a")[:120],
		"an object outside the prefix":      list("", "p/a", "other/b"),
		"a cut page with no token":          strings.Replace(list("x"), "<NextContinuationToken>x</NextContinuationToken>", "", 1),
		"a cut page that repeats its token": list("again"),
	} {
		t.Run(name, func(t *testing.T) {
			c := client(t, answer(http.StatusOK, body))
			if keys, err := c.List(ctx, "p/", 1); err == nil {
				t.Errorf("List = %q and no error; want it refused, since an empty list means drained", keys)
			}
		})
	}

	t.Run("an absent object", func(t *testing.T) {
		for name, c := range map[string]struct {
			body   string
			absent bool
		}{"the code of S3": {noKey, true}, "no body": {"", true}, "no bucket": {noBucket, false}, "the page of a proxy": {"<html>404</html>", false}} {
			t.Run(name, func(t *testing.T) {
				s := client(t, answer(http.StatusNotFound, c.body))
				if _, err := s.Get(ctx, object); err == nil || errors.Is(err, ErrNotFound) != c.absent {
					t.Errorf("Get = %v; ErrNotFound: %t", err, c.absent)
				}
				if err := s.Delete(ctx, object); (err == nil) != c.absent {
					t.Errorf("Delete = %v; want no error for an absent object alone", err)
				}
				if _, err := s.List(ctx, "", 1); err == nil || errors.Is(err, ErrNotFound) {
					t.Errorf("List = %v; want an error of the bucket", err)
				}
			})
		}
	})

	t.Run("an error of the server", func(t *testing.T) {
		calls := 0
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			answer(http.StatusServiceUnavailable, `<Error><Code>SlowDown</Code></Error>`)(w, r)
		})
		for _, err := range all(ctx, c) {
			if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "SlowDown") {
				t.Errorf("%v; want the status and the code", err)
			}
		}
		if calls != 4 {
			t.Errorf("%d requests for four calls: the caller decides on a retry", calls)
		}
	})

	t.Run("the bound of an object", func(t *testing.T) {
		for name, h := range map[string]http.HandlerFunc{
			"with a length": answer(http.StatusOK, "123456789"),
			"with no length": func(w http.ResponseWriter, _ *http.Request) {
				for range 9 {
					_, _ = io.WriteString(w, "1")
					w.(http.Flusher).Flush()
				}
			},
		} {
			if _, err := client(t, h).Get(ctx, object); !errors.Is(err, ErrTooLarge) {
				t.Errorf("Get of 9 bytes %s = %v; want ErrTooLarge", name, err)
			}
		}
		if b, err := client(t, answer(http.StatusOK, "12345678")).Get(ctx, object); err != nil || string(b) != "12345678" {
			t.Errorf("Get of 8 bytes = %q, %v", b, err)
		}
		c := client(t, func(http.ResponseWriter, *http.Request) { t.Error("an object past the bound is sent") })
		if err := c.Put(ctx, object, []byte("123456789")); !errors.Is(err, ErrTooLarge) {
			t.Errorf("Put of 9 bytes = %v; want ErrTooLarge", err)
		}
	})

	t.Run("an answer that ends early", func(t *testing.T) {
		c := client(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "6")
			_, _ = io.WriteString(w, "123")
		})
		if b, err := c.Get(ctx, object); err == nil {
			t.Errorf("Get = %q and no error; want none of a part", b)
		}
	})

	t.Run("no redirect", func(t *testing.T) {
		other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the redirect is followed") }))
		defer other.Close()
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
		})
		for _, err := range all(ctx, c) {
			if err == nil || !strings.Contains(err.Error(), "307") {
				t.Errorf("%v; want the status 307 as an error", err)
			}
		}
	})

	t.Run("no key in an error", func(t *testing.T) {
		down := client(t, nil)
		down.Endpoint = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
		echo := client(t, func(w http.ResponseWriter, r *http.Request) {
			answer(http.StatusForbidden, "<Error><Code>AccessDenied</Code><Message>"+r.Header.Get("Authorization")+"</Message></Error>")(w, r)
		})
		code := client(t, func(w http.ResponseWriter, r *http.Request) {
			answer(http.StatusForbidden, "<Error><Code>"+r.Header.Get("Authorization")+strings.Repeat("x", 60_000)+"</Code></Error>")(w, r)
		})
		// A code that has the one fault or the other is no code of S3.
		long := client(t, answer(http.StatusForbidden, "<Error><Code>"+strings.Repeat("x", maxCode+1)+"</Code></Error>"))
		form := client(t, answer(http.StatusForbidden, "<Error><Code>of/storage</Code></Error>"))
		ends := client(t, func(w http.ResponseWriter, _ *http.Request) {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				conn.Close()
			}
		})
		unknown := client(t, nil)
		unknown.Endpoint = &url.URL{Scheme: "http", Host: "storage.invalid"}
		srv := httptest.NewTLSServer(nil)
		defer srv.Close()
		srv.Config.ErrorLog = log.New(io.Discard, "", 0)
		other := client(t, nil)
		other.transport.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		other.Endpoint = &url.URL{Scheme: "https", Host: strings.Replace(srv.Listener.Addr().String(), "127.0.0.1", "localhost", 1)}
		for _, c := range []*Client{down, echo, code, long, form, ends, unknown, other} {
			for _, err := range all(ctx, c) {
				if err == nil {
					t.Fatal("a call passes")
				}
				for _, secret := range []string{accessKey, secretKey, "Signature", object, "127.0.0.", "storage", "localhost", "example.com", "xxx"} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("the error %q holds %q", err, secret)
					}
				}
			}
		}
	})

	t.Run("the end of the context", func(t *testing.T) {
		c := client(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
		ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		if _, err := c.Get(ctx, object); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Get = %v; want the end of its context", err)
		}
	})

	t.Run("after Close", func(t *testing.T) {
		ends := make(chan bool, 2)
		c := client(t, func(_ http.ResponseWriter, r *http.Request) { ends <- r.Close })
		first := c.Put(ctx, "k", nil)
		c.Close()
		if err := errors.Join(first, c.Put(ctx, "k", nil)); err != nil || <-ends || !<-ends {
			t.Errorf("Put before and after Close = %v; want the connection of the second to end with it", err)
		}
	})
}

// all makes each call once.
func all(ctx context.Context, c *Client) []error {
	_, gerr := c.Get(ctx, object)
	_, lerr := c.List(ctx, "", 1)
	return []error{c.Put(ctx, object, nil), gerr, c.Delete(ctx, object), lerr}
}
