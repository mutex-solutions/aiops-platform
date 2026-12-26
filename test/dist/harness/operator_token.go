// SPDX-License-Identifier: Apache-2.0

package harness

// Token is a token of the operator name in the realm of tenant, for a client of its own.
func (o *Operators) Token(tenant, name string) string { return o.token(tenant, name) }
