// SPDX-License-Identifier: Apache-2.0

package tokens

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// payload is the JSON of a token (04-c3-agent-fleet-gateway.md section 3.1 token). The gateway
// writes orgid into the tenant header of the stores; tenant is for the kernel, and is the same.
type payload struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Tenant   string `json:"tenant,omitempty"`
	OrgID    string `json:"orgid,omitempty"`
	Scope    string `json:"scope"`
	Audience string `json:"aud"`
	Issued   int64  `json:"iat"`
	Expires  int64  `json:"exp"`
	ID       string `json:"jti"`
}

// Encode returns the payload of a token of c that is made at now.
func (c Claims) Encode(now time.Time) ([]byte, error) {
	return json.Marshal(payload{Issuer: c.Issuer, Subject: c.Subject, Tenant: c.Tenant, OrgID: c.Tenant, Scope: strings.Join(c.Scopes, " "),
		Audience: Audience, Issued: now.Unix(), Expires: c.Expires.Unix(), ID: c.ID})
}

// DecodeClaims returns the claims of a payload that a key of purpose p signed under a header with
// the type typ. issuer is the one of that purpose. Every refusal is ErrRefused.
func DecodeClaims(b []byte, typ string, p Purpose, issuer, audience string, now time.Time) (Claims, error) {
	refused := func(why string) (Claims, error) { return Claims{}, fmt.Errorf("%w: %s", ErrRefused, why) }
	var in payload
	if err := json.Unmarshal(b, &in); err != nil {
		return refused("its payload is no claims")
	}
	c := Claims{Type: typ, Issuer: in.Issuer, Tenant: in.Tenant, Subject: in.Subject, Scopes: strings.Fields(in.Scope), ID: in.ID, Expires: time.Unix(in.Expires, 0).UTC()}
	switch {
	case in.Issuer != issuer:
		return refused("its key is of another issuer")
	case (typ == AdminType) != (p == Admins) || typ != AdminType && typ != AgentType && typ != ServiceType:
		return refused("its type is not one that its key signs")
	case in.Audience != audience:
		return refused("it is for another audience")
	case in.Expires == 0 || now.After(c.Expires.Add(Skew)):
		return refused("it has ended")
	case in.Tenant != in.OrgID, in.Tenant == "" && typ != AdminType, in.Tenant != "" && !isTenant(in.Tenant):
		return refused("it names no tenant")
	case in.Subject == "" || in.ID == "":
		return refused("it has no subject or no id")
	}
	if of, ok := ParseClientID(in.Subject); typ == AgentType && (!ok || of != in.Tenant) {
		return refused("its agent is not of its tenant")
	}
	return c, nil
}
