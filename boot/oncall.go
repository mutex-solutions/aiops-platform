// SPDX-License-Identifier: Apache-2.0

package boot

import "slices"

// onCall is the name of the key of sdk/def/oncallproviders, which boot does not import: it links the
// definitions of the launcher alone (07-c4-plugin-sdk.md section 1.1).
const onCall = "oncallProviders"

// nobodyPaged says that a site which has the dispatcher of the on-call providers has none of them, so
// that nobody is paged. It is no error, and nothing waits for it (ADR-055 part 2, decision 3). Boot and
// profile render print it, one line, as they print every warning.
func nobodyPaged(c Composition, mods ModuleTable, g Graph) []StaticWarning {
	pages, has := false, false
	for _, r := range c.Rows {
		if !slices.Contains(g.Active, r.ID) && !slices.Contains(g.Scoped, r.ID) {
			continue
		}
		e := mods[r.Plugin]
		pages = pages || slices.Contains(e.Provides, onCall)
		has = has || slices.Contains(e.Registers, onCall)
	}
	if !pages || has {
		return nil
	}
	return []StaticWarning{{Stage: "on-call", Rule: RuleNoProvider, Keys: []string{onCall},
		Msg: "nobody is paged by this site: no row registers an on-call provider. Install a plugin that does with aiopsctl plugin install, and bind it with PUT /v1/oncall/bindings"}}
}
