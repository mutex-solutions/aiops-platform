// SPDX-License-Identifier: Apache-2.0

// Package llmproviderreplay is the row llm-provider-replay of development and tests: a provider
// of models that answers from cassettes and calls no model (00-decisions.md section 2.1 row 13 and
// section 4.4, aiops-dev; 07-c4-plugin-sdk.md section 8.1). A call that no cassette holds fails,
// so a request that drifted from its recording is seen. The form of a cassette is that of the
// definition, llmproviders.Cassette.
package llmproviderreplay

import (
	"errors"
	"fmt"
	"os"
	"slices"

	llmproviders "github.com/mutex-solutions/aiops-platform/sdk/def/llmproviders/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/llm-provider-replay"

// Config is the row config.
type Config struct {
	// Name is what the row registers under.
	Name string `json:"name" default:"replay"`
	// Cassettes are the paths of the files, read once, when the row starts. A call takes from the
	// first that holds it.
	Cassettes []string `json:"cassettes"`
}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(llmproviders.Key)},
	Registers: []kernel.AnyKey{llmproviders.Key},
	Validate: func(cfg *Config) error {
		if cfg.Name == "" || len(cfg.Cassettes) == 0 || slices.Contains(cfg.Cassettes, "") {
			return errors.New("name must not be empty, and cassettes must name a file")
		}
		return nil
	},
	Apply: func(c *kernel.Context, cfg *Config) error {
		tapes := make([]*llmproviders.Cassette, len(cfg.Cassettes))
		for i, path := range cfg.Cassettes {
			var err error
			if tapes[i], err = read(path); err != nil {
				return fmt.Errorf("cassettes[%d], %s: %w", i, path, err)
			}
		}
		return llmproviders.Key.Of(c).Register(c, cfg.Name, llmproviders.Bind(c, llmproviders.NewReplay(tapes...)))
	},
})

func read(path string) (*llmproviders.Cassette, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return llmproviders.ReadCassette(f)
}
