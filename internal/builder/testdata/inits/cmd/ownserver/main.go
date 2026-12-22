// SPDX-License-Identifier: Apache-2.0

// Command ownserver serves a mux of its own from its init, through the code of net/http
// that falls back to the default mux for a server with no handler.
package main

import (
	"net"
	"net/http"
)

func init() {
	if ln, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		_ = ln.Close()
		_ = (&http.Server{Handler: http.NewServeMux()}).Serve(ln)
	}
}

func main() {}
