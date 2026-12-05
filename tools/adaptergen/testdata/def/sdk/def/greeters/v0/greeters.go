// Package greeters is a definition of the tests of the adapter generator, a registry
// of the form of the toy registries.
package greeters

import (
	"context"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Key is the greeters registry.
var Key = kernel.NewKey[Registry]("greeters", 0)

// Greeter is the contribution.
type Greeter interface {
	Greet(ctx context.Context, who string) (string, error)
}

// Registry is what Key serves.
type Registry interface {
	Register(c *kernel.Context, name string, g Greeter) error
	Greet(ctx context.Context, name, who string) (string, error)
	Inventory() []string
}

// Label is the ledger label of the registration of name.
func Label(name string) string { return "greeters:" + name }
