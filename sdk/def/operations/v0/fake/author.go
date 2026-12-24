// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// New is plugin new on the templates of the config, the Go and the Python template of
// echoers: it answers the paths it would write, with the runtime that the language
// defaults to when the request names none (inproc for go, remote for python; ADR-061
// decision 50; G4-D49), and refuses a directory it wrote before. It writes no file.
func (s served) New(_ context.Context, r operations.NewRequest) (operations.Written, error) {
	return do(s, "New", func() (operations.Written, error) {
		switch {
		case !filepath.IsAbs(r.Dir):
			return operations.Written{}, usage("the plugin directory %q is not an absolute path", r.Dir)
		case r.Lang != "go" && r.Lang != "python":
			return operations.Written{}, refused("no template in %q: plugin new writes go and python", r.Lang)
		case r.Runtime != "" && r.Runtime != "inproc" && r.Runtime != "remote":
			return operations.Written{}, refused("%q is not a runtime: inproc or remote", r.Runtime)
		case r.Lang == "python" && r.Runtime == "inproc":
			return operations.Written{}, refused("python in process is no form of plugin new: python runs as remote code, its one runtime")
		case r.Registry != "echoers" && r.Lang == "python":
			return operations.Written{}, refused("no Python template for the registry %q, which is not marked contrib: the Python forms are those of echoers", r.Registry)
		case r.Registry != "echoers":
			return operations.Written{}, refused("no template for the registry %q", r.Registry)
		}
		s.f.mu.Lock()
		defer s.f.mu.Unlock()
		if s.f.news[r.Dir] {
			return operations.Written{}, refused("%s holds files: plugin new writes into an empty or new directory", r.Dir)
		}
		files := s.f.cfg.Template
		if r.Lang == "python" {
			if files = s.f.cfg.PyTemplate; files == nil {
				return operations.Written{}, refused("no Python template of echoers, which this fake does not carry")
			}
		}
		s.f.news[r.Dir] = true
		var out operations.Written
		for _, p := range slices.Sorted(maps.Keys(files)) {
			out.Paths = append(out.Paths, filepath.Join(r.Dir, filepath.FromSlash(p)))
		}
		slices.Sort(out.Paths)
		return out, nil
	})
}

// Check is plugin check on the plugin of the config: steps 1 to 4 and 7 pass, 6 and 8
// do not apply to code, and step 5 fails each obligation of Failed; the attestation of
// a pass names each registry the plugin registers with at suite revision 1. It makes no
// callback, so it reads no seed and reports no call.
func (s served) Check(_ context.Context, r operations.CheckRequest) (operations.CheckReport, error) {
	return do(s, "Check", func() (operations.CheckReport, error) {
		if !filepath.IsAbs(r.Dir) {
			return operations.CheckReport{}, usage("the plugin directory %q is not an absolute path", r.Dir)
		}
		if r.Against != "" {
			if err := absolute("the release of --against", r.Against); err != nil {
				return operations.CheckReport{}, err
			}
		}
		if err := seedOf(r.Seed, s.f.remote()); err != nil {
			return operations.CheckReport{}, err
		}
		c := s.f.cfg
		outcome := []string{operations.StepPass, operations.StepPass, operations.StepPass, operations.StepPass,
			operations.StepPass, operations.StepNotApplicable, operations.StepPass, operations.StepNotApplicable}
		var rep operations.CheckReport
		// Step 7 of remote code gates the manifest with no runtime too (ADR-061 decision 53).
		denied := s.f.remote() && len(c.Summary.Provides) > 0
		for i, o := range outcome {
			st := operations.Step{N: i + 1, Name: operations.Steps[i], Outcome: o}
			switch {
			case i == 4 && len(c.Failed) > 0:
				st.Outcome = operations.StepFail
				for _, id := range c.Failed {
					st.Diagnostics = append(st.Diagnostics, launch.Diagnostic{Check: id, Text: id + ": the obligation failed"})
				}
			case i > 4 && len(c.Failed) > 0, i > 6 && denied:
				st.Outcome = operations.StepSkipped
			case i == 6 && denied:
				st.Outcome, st.Diagnostics = operations.StepFail, []launch.Diagnostic{{Check: "9", Text: "check 9 denies: remote code provides no key"}}
			case i == 6 && s.f.remote() && s.f.runtime().None:
				st.Outcome, rep.NotRun = operations.StepNotRun, []int{7}
				st.Diagnostics = []launch.Diagnostic{{Check: "7", Text: "no container runtime: the fake holds none: the gate read the manifest; pack, sign and verify did not run"}}
			}
			rep.Steps = append(rep.Steps, st)
		}
		// The manifest as the toolbox's ReadManifest read it at step 1, in the form of
		// G4-D43, which the config of the fake answers (ADR-048 decision 41; ADR-061
		// decision 30).
		rep.Manifest = c.Summary.Manifest
		if !rep.Passed() || len(rep.NotRun) > 0 {
			return rep, nil
		}
		defs := map[string]operations.Attested{}
		for name, vs := range c.Summary.Definitions {
			defs[name] = operations.Attested{Version: vs[len(vs)-1]}
		}
		for _, k := range c.Summary.Registers {
			if d, ok := defs[k]; ok {
				one := 1
				d.Suite, d.Halves = &one, []string{"obligations"}
				defs[k] = d
			}
		}
		sum := sha256.Sum256([]byte(c.Summary.ID + "@" + c.Summary.Version))
		rep.Attestation = operations.Statement(c.Summary.ID, c.Summary.Version, hex.EncodeToString(sum[:]), defs, nil, c.Skipped, c.Summary.Runtimes...)
		return rep, nil
	})
}

// Build answers what the config says the builder built, and writes no home.
func (s served) Build(_ context.Context, r operations.BuildRequest) (launch.Built, error) {
	return do(s, "Build", func() (launch.Built, error) {
		if err := absolute("dist.yaml", r.DistYAML); err != nil {
			return launch.Built{}, err
		}
		if r.ModCache != "" {
			if err := absolute("the module cache", r.ModCache); err != nil {
				return launch.Built{}, err
			}
		}
		return s.f.cfg.Built, nil
	})
}

// Smoke answers the rows of what the config says the builder built, and fails as
// plugin smoke fails on them. It writes no home.
func (s served) Smoke(_ context.Context, r operations.BuildRequest) (launch.Built, error) {
	return do(s, "Smoke", func() (launch.Built, error) {
		// Remote code runs from a registry only, which --repository names (ADR-061
		// decision 71).
		switch repo := r.Repository; {
		case !s.f.remote():
		case repo == "":
			return launch.Built{}, usage("plugin smoke of remote code takes --repository <repository>: remote code runs from a registry only")
		case strings.Contains(repo, "@") || strings.LastIndex(repo, ":") > strings.LastIndex(repo, "/"):
			return launch.Built{}, usage("--repository %s holds a tag or a digest: it takes <registry>/<repository>", repo)
		}
		form := r
		if s.f.remote() {
			form.ModCache = "/" // remote code runs from a registry and reads no module cache (ADR-061 decision 55)
		}
		if err := operations.SmokeForm(form); err != nil {
			return launch.Built{}, err
		}
		if err := seedOf(r.Seed, s.f.remote()); err != nil {
			return launch.Built{}, err
		}
		return s.f.cfg.Built, operations.Smoked(s.f.cfg.Built.Rows)
	})
}

// seedOf refuses the path of a seed that is not absolute, and one for code that is not remote.
func seedOf(p string, remote bool) error {
	if p != "" && !remote {
		return usage("--seed is for a plugin of the runtime remote alone")
	}
	if p != "" {
		return absolute("the seed", p)
	}
	return nil
}
