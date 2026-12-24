// SPDX-License-Identifier: Apache-2.0

// Package configrefs is the definition of the dry run of config references: given a
// config tree, it says whether every closed reference ${env|file|secret|flag:value}
// in it resolves, runs the row's Decode on the resolved tree, and never returns a
// resolved value (ADR-059 decision 16). The config-refs row provides it, so
// references are still resolved by that row (08-profiles-roadmap-adrs.md §1.3); the
// launcher resolves the key to reject, at admission, a live generation that creates,
// enables or changes a row whose reference does not resolve or whose resolved config
// fails Decode (08-profiles-roadmap-adrs.md §1.6, "Rejected; the row keeps its
// instance"). A second key is the registry through which the secrets provider resolves
// the references of the scheme secret, in the scope of the row that the launcher names in
// each (ADR-064 decision 38). The fake is in the fake package.
//
// The package imports the standard library, sdk/kernel and the launch definition only.
package configrefs
