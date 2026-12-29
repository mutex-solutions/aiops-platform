// SPDX-License-Identifier: Apache-2.0

package check

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The code of the update service is not in this repository. Its tests hold the first example too, which
// keeps the two sides together.
func TestTheWorkedSignatures(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/request.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Master  string
		Vectors []struct {
			Version, Method, Key, Message, Request string
			Headers                                map[string]string
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Vectors) != 2 {
		t.Fatalf("%d vectors, %v", len(file.Vectors), err)
	}
	for _, v := range file.Vectors {
		m := hmac.New(sha256.New, []byte(file.Master))
		m.Write([]byte(v.Version))
		key := m.Sum(nil)
		if hex.EncodeToString(key) != v.Key {
			t.Errorf("%s: key %x", v.Version, key)
		}
		part := strings.Split(v.Message, ":") // the id, the time, the random number
		at, err := strconv.ParseInt(part[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		b := Build{Version: v.Version, Method: v.Method, Key: func() []byte { return key }}
		if got := "GET " + b.url(); got != v.Request {
			t.Errorf("%s: %s", v.Version, got)
		}
		if got := b.headers(part[0], time.Unix(at, 0), part[2]); !maps.Equal(got, v.Headers) {
			t.Errorf("%s: headers %v, want %v", v.Version, got, v.Headers)
		}
	}
}

func TestTheAnswerIsTextFromAStranger(t *testing.T) {
	const good = `{"version":"0.1.2","url":"https://github.com/mutex-solutions/aiops-platform/releases/tag/v0.1.2"}`
	all := func(version string) string { return strings.ReplaceAll(good, "0.1.2", version) }
	for name, a := range map[string]struct{ body, want string }{
		"a release":                      {good, "0.1.2"},
		"4096 bytes":                     {good + strings.Repeat(" ", maxAnswer-len(good)), "0.1.2"},
		"4097 bytes":                     {good + strings.Repeat(" ", maxAnswer+1-len(good)), ""},
		"no JSON":                        {"<html>", ""},
		"nothing":                        {"", ""},
		"more behind it":                 {good + good, ""},
		"a candidate":                    {all("0.1.2-rc.1"), ""},
		"markup":                         {all("0.1.2<b>"), ""},
		"a line break":                   {all(`0.1.2\n`), ""},
		"a leading zero":                 {all("0.01.2"), ""},
		"a v":                            {all("v0.1.2"), ""},
		"two numbers":                    {all("0.1"), ""},
		"another host":                   {strings.Replace(good, "github.com", "github.example", 1), ""},
		"the address of another version": {strings.Replace(good, `"0.1.2"`, `"0.1.3"`, 1), ""},
		"the address of another project": {strings.Replace(good, "aiops-platform", "other", 1), ""},
	} {
		if got := parse([]byte(a.body)); got != a.want {
			t.Errorf("%s: %q, want %q", name, got, a.want)
		}
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{
		{"0.1.2", "0.1.1", true},
		{"0.10.0", "0.9.9", true},
		{"0.1.2", "0.1.2-rc.2", true},
		{"0.1.2", "0.1.2-0.20261229000000-abcdef123456+dirty", true},
		{"0.1.2", "0.1.2", false},
		{"0.1.2", "0.1.2+dirty", false},
		{"0.1.1", "0.1.2-rc.1", false},
		{"0.1.9", "0.2.0", false},
		{"", "0.1.1", false},
		{"0.1.2", "(devel)", false},
		{"0.1.2", "unknown", false},
	} {
		if got := newer(c.latest, c.current); got != c.want {
			t.Errorf("newer(%q, %q) = %v", c.latest, c.current, got)
		}
	}
}

func TestTheRandomParts(t *testing.T) {
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if a, b := newID(), newID(); a == b || !uuid.MatchString(a) || !uuid.MatchString(b) {
		t.Errorf("ids %s %s", a, b)
	}
	if a, b := nonce(), nonce(); a == b || len(a) != 64 {
		t.Errorf("random numbers %s %s", a, b)
	}
	// Without a key there is no signature to show.
	if got := (Build{}).headers("x", time.Now(), nonce())["X-Request-Token"]; !strings.HasPrefix(got, "none: ") {
		t.Errorf("a build without a key shows the signature %q", got)
	}
}
