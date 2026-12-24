// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// A password that was rotated under a running process is refused at the next new connection,
// and the error says that the process needs a restart; another refusal of the server does not.
func TestARefusedPasswordNamesTheRestart(t *testing.T) {
	for code, want := range map[string]bool{"28P01": true, "57P03": false} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 1024)) // the startup message
			fields := "SFATAL\x00C" + code + "\x00Mrefused\x00\x00"
			_, _ = conn.Write(append([]byte{'E', 0, 0, 0, byte(4 + len(fields))}, fields...))
		}()
		_, err = pgx.Connect(t.Context(), "postgres://site:old@"+ln.Addr().String()+"/db?sslmode=disable")
		if err = driver.KernelDB(err, nil); err == nil || !strings.HasPrefix(err.Error(), "kernel-db: ") || strings.Contains(err.Error(), "restart of the process") != want {
			t.Errorf("SQLSTATE %s: %v; want the restart named: %t", code, err, want)
		}
	}
}
