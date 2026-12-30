// SPDX-License-Identifier: Apache-2.0

package review

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Claim returns a well-formed key hint of a signature naming this digest. It is
// only the publisher's claim, not proof the named key signed anything.
func Claim(bundles [][]byte, digest, predicate string) string {
	for _, raw := range bundles {
		b, err := signing.Load(raw)
		if err != nil {
			continue
		}
		env := b.GetDsseEnvelope()
		if env.GetPayloadType() != signing.StatementType || len(env.GetSignatures()) == 0 || len(env.GetSignatures()[0].GetSig()) == 0 {
			continue
		}
		var statement struct{ PredicateType string }
		payload := env.GetPayload()
		subject, err := signing.Subject(payload)
		if err != nil || hex.EncodeToString(subject) != digest || json.Unmarshal(payload, &statement) != nil || statement.PredicateType != predicate {
			continue
		}
		key := b.VerificationMaterial.GetPublicKey().GetHint()
		if raw, err := base64.StdEncoding.DecodeString(key); err == nil && len(raw) == 32 && base64.StdEncoding.EncodeToString(raw) == key {
			return key
		}
	}
	return ""
}

// Pattern prefers the exact id when the entry also names its owner.
func Pattern(ids []string, id string, release bool) string {
	if release {
		return def.Release
	}
	if slices.Contains(ids, id) {
		return id
	}
	owner, _, _ := strings.Cut(id, "/")
	return owner + "/*"
}

// ClaimIdentity accepts only a bounded ID and version, never diagnostics from the manifest.
func ClaimIdentity(id, version, digest, key string) def.Review {
	if _, _, ok := def.IndexSpec(id + "@" + version); !ok || len(id) > 256 || len(version) > 128 {
		id, version = "", ""
	}
	return def.Review{ID: id, Version: version, Digest: digest, Key: key}
}
