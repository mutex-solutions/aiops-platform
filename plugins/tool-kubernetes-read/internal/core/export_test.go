// SPDX-License-Identifier: Apache-2.0

package core

import (
	"k8s.io/client-go/rest"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// ApplyIn is Apply for a kernel in the cluster that find gives.
func ApplyIn(c *kernel.Context, cfg *Config, find func() (*rest.Config, error)) error {
	return apply(c, cfg, find)
}

// Kinds returns the closed list, each kind with its path in the API.
func Kinds() map[string]string {
	out := map[string]string{}
	for name, k := range kinds() {
		out[name] = k.group + "/" + k.version + "/" + k.resource
	}
	return out
}
