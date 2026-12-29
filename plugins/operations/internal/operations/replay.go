// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content/memory"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

func reservedOwner(id string) bool {
	return strings.HasPrefix(id, "aiops/") || strings.HasPrefix(id, "contrib/")
}

// KeepReplayDraft keeps the layers boot reads. Its statement and signature stay in the replay home.
func KeepReplayDraft(ctx context.Context, home, profile, dir, id, version string, statement func(string) []byte, key *ecdsa.PrivateKey) error {
	p, err := (Library{}).layers(ctx, dir, launch.ManifestSummary{ID: id, Version: version})
	if err != nil {
		return err
	}
	src := memory.New()
	d, err := pushArtifact(ctx, src, artifactType, nil, nil, p.layers...)
	if err != nil {
		return err
	}
	var release []trust.Key
	if key != nil {
		der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
		if err != nil {
			return err
		}
		release = []trust.Key{{ID: signing.KeyID(der), Pub: &key.PublicKey}}
	}
	if err := writeStatement(ctx, src, d, key, id+"@"+version, statement(d.Digest.Encoded())); err != nil {
		return err
	}
	return (Home{Dir: home}).keepLocked(ctx, profile, src, d, true, release...)
}

type replayKey struct{}

func KeepReplay(ctx context.Context, home, profile string) (bool, error) {
	keep, _ := ctx.Value(replayKey{}).(func(context.Context, string, string) error)
	if keep == nil {
		return false, nil
	}
	return true, keep(ctx, home, profile)
}

func (l Library) replayArtifact(ctx context.Context, src source, d ocispec.Descriptor) context.Context {
	return context.WithValue(ctx, replayKey{}, func(ctx context.Context, home, profile string) error {
		return (Home{Dir: home}).keepLocked(ctx, profile, src, d, true, l.releaseSigner(ctx)...)
	})
}
