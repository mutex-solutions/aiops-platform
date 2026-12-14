// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// copies serves a fixed set of files of the G2 echo fixture. It has no
// upstream and accepts no writes. A changed copy retains the descriptor
// of the original, so the reader must check the bytes (ADR-061 decision 54).
func copies(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	fixed := regexp.MustCompile(`^/v2/acme/echo/(manifests|blobs|referrers)/(sha256:[0-9a-f]{64})$`)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v2/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
		if r.URL.Path == "/v2/" {
			return
		}
		match := fixed.FindStringSubmatch(r.URL.Path)
		if match == nil {
			http.NotFound(w, r)
			return
		}
		file := strings.TrimPrefix(r.URL.Path, "/")
		f, err := root.Open(file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		typ, digest := "application/octet-stream", match[2]
		switch match[1] {
		case "manifests":
			typ = "application/vnd.oci.image.manifest.v1+json"
		case "referrers":
			typ = "application/vnd.oci.image.index.v1+json"
			b, err := root.ReadFile(file)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			digest = fmt.Sprintf("sha256:%x", sha256.Sum256(b))
		}
		w.Header().Set("Content-Type", typ)
		w.Header().Set("Docker-Content-Digest", digest)
		fmt.Println(r.Method, r.URL.Path)
		http.ServeContent(w, r, file, time.Time{}, f)
	})
	fmt.Println(l.Addr())
	return (&http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}).Serve(l)
}
