// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

func TestDrawNamesAreUniqueAndValid(t *testing.T) {
	a, pa, err := drawNames(bytes.NewReader(bytes.Repeat([]byte{0}, 14)))
	if err != nil {
		t.Fatal(err)
	}
	b, pb, err := drawNames(bytes.NewReader(bytes.Repeat([]byte{0xff}, 14)))
	if err != nil {
		t.Fatal(err)
	}
	if a == b || pa == pb {
		t.Fatalf("names repeat: %q/%q and %q/%q", a, pa, b, pb)
	}
	databasePrefixRE, rolePrefixRE := regexp.MustCompile(`^aiops_sqlfake_[0-9a-f]{16}$`), regexp.MustCompile(`^[a-z][a-z0-9]{13}_$`)
	if !databasePrefixRE.MatchString(a) || !databasePrefixRE.MatchString(b) || len(pa) != 15 || !rolePrefixRE.MatchString(pa) {
		t.Fatalf("invalid names: %q/%q %q/%q", a, pa, b, pb)
	}
	if _, _, err := drawNames(bytes.NewReader(make([]byte, 3))); err == nil {
		t.Fatal("short random source accepted")
	}
}

func TestDatabaseDSNReplacesDatabase(t *testing.T) {
	got, err := databaseDSN("postgres://u:p@127.0.0.1:5432/postgres?sslmode=disable", "aiops_sqlfake_1")
	if err != nil || got != "postgres://u:p@127.0.0.1:5432/aiops_sqlfake_1?sslmode=disable" {
		t.Fatalf("databaseDSN URL = %q, %v", got, err)
	}
	got, err = databaseDSN("host=127.0.0.1 user=postgres dbname=old", "aiops_sqlfake_2")
	if err != nil || !strings.Contains(got, "dbname=aiops_sqlfake_2") || strings.Contains(got, "old") {
		t.Fatalf("databaseDSN keyword = %q, %v", got, err)
	}
	if _, err := databaseDSN("not a dsn", "x"); err == nil {
		t.Fatal("nonsense DSN accepted")
	}
}
