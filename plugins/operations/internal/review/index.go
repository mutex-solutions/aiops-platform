// SPDX-License-Identifier: Apache-2.0

package review

import (
	"context"
	"strings"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// ByDigest checks each index allowed to list the id, without treating an index as
// proof of who signed the artifact. Even an expired kept document can say it was taken down.
func ByDigest(ctx context.Context, indexes []trust.Index, id, digest, from string, types []string, signer string,
	read func(trust.Index, bool) *index.Document) (listed string, stops []*def.Stop) {
	for _, x := range indexes {
		if scope := (def.Index{IDs: x.IDs}); !scope.MayList(id) {
			continue
		}
		kept := read(x, false)
		d := kept
		if x.Name != from {
			if fresh := read(x, true); fresh != nil {
				d = fresh
			}
		}
		match := func(doc *index.Document, visit func(index.Release)) {
			if doc == nil {
				return
			}
			for _, p := range doc.Plugins {
				if p.ID != id {
					continue
				}
				for _, v := range p.Versions {
					if _, dg, _ := strings.Cut(v.Artifact, "@"); dg == digest {
						visit(v)
					}
				}
			}
		}
		match(kept, func(index.Release) {
			if listed == "" || x.Name == from {
				listed = x.Name
			}
		})
		var taken, lists bool
		check := func(v index.Release) {
			lists = true
			if v.Yanked != "" && !taken {
				taken = true
				stops = append(stops, Stop(def.StopTaken, "the index %s took %s@%s down: %s", x.Name, id, v.Version, v.Yanked))
			}
		}
		match(d, check)
		if kept != d {
			// A kept takedown still applies when a fresh document omits it.
			match(kept, func(v index.Release) {
				if v.Yanked != "" {
					check(v)
				}
			})
		}
		if lists && !taken && x.Name != from {
			why := x.Lacks(types)
			if why == "" && signer == "unsigned" && len(x.Types) > 0 {
				why = "is signed by nobody, and " + x.Who + " requires attestations in trust.yaml (ADR-067 decision 18)"
			}
			if why != "" {
				stops = append(stops, Stop(def.StopGate, "check 5: %s %s", id, why))
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return listed, stops
}
