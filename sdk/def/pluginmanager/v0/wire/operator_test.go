// SPDX-License-Identifier: Apache-2.0

package wire_test

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	wire "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0/wire"
)

func TestTheTokenOfTheSiteOperator(t *testing.T) {
	key, pub, err := wire.NewSiteKey()
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := wire.NewSiteKey()
	if err != nil {
		t.Fatal(err)
	}
	now, here := time.Unix(1_800_000_000, 0), wire.SiteAudience([]byte("certificate"))
	token, err := wire.SiteToken(key, here, now)
	if err != nil {
		t.Fatal(err)
	}
	if iss, err := wire.VerifySiteToken(token, pub, here, now.Add(59*time.Second)); err != nil || !strings.HasPrefix(iss, wire.SiteIssuer) || len(iss) != len(wire.SiteIssuer)+32 {
		t.Errorf("a good token = %q, %v", iss, err)
	}
	if !wire.IsSiteToken(token) {
		t.Error("a token of the site is not told by its type")
	}
	b64 := base64.RawURLEncoding.EncodeToString
	parts := strings.Split(token, ".")
	none := b64([]byte(`{"alg":"none","typ":"aiops-site+jwt"}`)) + "." + parts[1] + "."
	for name, c := range map[string]struct {
		token    string
		pub      []byte
		audience string
		at       time.Time
	}{
		"of another key":                 {token, other, here, now},
		"for another listener":           {token, pub, wire.SiteAudience([]byte("another")), now},
		"on a listener with none":        {token, pub, "", now},
		"past its time":                  {token, pub, here, now.Add(time.Minute)},
		"before its time":                {token, pub, here, now.Add(-time.Minute)},
		"with alg none":                  {none, pub, here, now},
		"with alg none and a signature":  {none + parts[2], pub, here, now},
		"of another type":                {b64([]byte(`{"alg":"ES256","typ":"JWT"}`)) + "." + parts[1] + "." + parts[2], pub, here, now},
		"with claims of its own":         {parts[0] + "." + b64([]byte(`{"iss":"aiops-site:x","sub":"site-operator","aud":"`+here+`","iat":1800000000,"exp":1800000060}`)) + "." + parts[2], pub, here, now},
		"in two parts":                   {parts[0] + "." + parts[1], pub, here, now},
		"with no public key at the site": {token, nil, here, now},
	} {
		iss, err := wire.VerifySiteToken(c.token, c.pub, c.audience, c.at)
		if !errors.Is(err, wire.ErrSiteToken) || iss != "" {
			t.Errorf("a token %s = %q, %v; want ErrSiteToken", name, iss, err)
		} else if strings.Contains(err.Error(), parts[1]) || strings.Contains(err.Error(), parts[2]) {
			t.Errorf("the refusal of a token %s shows it: %v", name, err)
		}
	}
	for _, bad := range [][]byte{nil, pub, []byte("no key")} {
		if token, err := wire.SiteToken(bad, here, now); err == nil {
			t.Errorf("%q signs %q", bad, token)
		}
	}
}
