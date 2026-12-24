// SPDX-License-Identifier: Apache-2.0

// Package forge does not compile: each line is a way to a caller that nothing verified
// (TestACallerCannotBeBuiltOutside).
package forge

import identities "github.com/mutex-solutions/aiops-platform/sdk/def/identities/v0"

type like struct {
	tenant, subject string
	verified        bool
}

var (
	_ = identities.Caller{tenant: "acme", subject: "mallory", verified: true}                   // want tenant
	_ = identities.Caller{"acme", "mallory", true}                                              // want implicit
	_ = identities.Caller(like{"acme", "mallory", true})                                        // want convert
	_ = identities.Caller(identities.Claim{Tenant: "acme", Subject: "mallory", Verified: true}) // want convert
	_ = identities.New("acme", "mallory", true)                                                 // want undefined
)

func promote(c identities.Caller) { c.verified = true } // want verified
