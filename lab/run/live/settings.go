// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/lab/eval"
)

// settings is the file that says where the site and its estate are, and which models the arms have. It
// is of one lab and in no commit: example.yaml has each key. A path in it is relative to its directory,
// and a secret stands in a file of its own.
type settings struct {
	Version int `yaml:"version"`
	Product struct {
		Commit  string `yaml:"commit"`
		Digest  string `yaml:"digest"`
		Harness struct {
			ID      string `yaml:"id"`
			Version string `yaml:"version"`
		} `yaml:"harness"`
	} `yaml:"product"`
	// API is the public listener of the kernel, and Stores are the read routes of the gateway, each with a
	// service token: what the read tools use (ADR-027 decision 4).
	API    remote `yaml:"api"`
	Stores struct {
		remote  `yaml:",inline"`
		Metrics string `yaml:"metrics"` // the prefix of the metrics route
	} `yaml:"stores"`
	// Database is a file with the address of the database of the site, where the transcripts are.
	Database string   `yaml:"database"`
	Cluster  *cluster `yaml:"cluster"` // none for an estate without one
	Host     *host    `yaml:"host"`
	// Egress is the program that closes the way out of the site and tries it: deny, allow and probe.
	Egress []string `yaml:"egress"`
	Arms   []arm    `yaml:"arms"`
	Waits  waits    `yaml:"waits"`
	// Part is the share of the cases that this estate runs, 1 of 1 where the file has none.
	Part struct {
		N  int `yaml:"n"`
		Of int `yaml:"of"`
	} `yaml:"part"`
	// Keep is the records.jsonl of a reading that broke off, of the same checkout and product. What it
	// has is not run again.
	Keep string `yaml:"keep"`
}

// remote is a server with a token.
type remote struct {
	URL   string `yaml:"url"`
	Token string `yaml:"token"` // a file
	CA    string `yaml:"ca"`    // a file, for a server that no public authority signed
}

type cluster struct {
	remote `yaml:",inline"` // the API server, with the token of the account of tool-kubernetes-read
	Tree   string           `yaml:"tree"` // the repository that the controller follows
	Path   string           `yaml:"path"` // the directory of the program kubectl
}

type host struct {
	Name string `yaml:"name"` // in the truth files
	// Agent is the id that its enrolment gave it, as agent list shows it.
	Agent string `yaml:"agent"`
	// Session runs a command on the host by the login service of the lab: the command is one more argument.
	Session []string `yaml:"session"`
}

type arm struct {
	Name string `yaml:"name"`
	// Bind has the site use the model of the arm. It returns once the site does.
	Bind  []string `yaml:"bind"`
	Model struct {
		Repository    string `yaml:"repository"`
		Revision      string `yaml:"revision"`
		Licence       string `yaml:"licence"`
		Quantisation  string `yaml:"quantisation"`
		Server        string `yaml:"server"`
		ServerVersion string `yaml:"serverVersion"`
		Unpinned      bool   `yaml:"unpinned"` // it has a name alone, for try (ADR-070 decision 7)
		Thinking      string `yaml:"thinking"`
		ContextTokens int    `yaml:"contextTokens"` // the last four say what bind gives the site
		AnswerTokens  int    `yaml:"answerTokens"`
		AnswerFormat  string `yaml:"answerFormat"`
		ExtraFields   bool   `yaml:"extraFields"`
	} `yaml:"model"`
	Server   string `yaml:"server"`   // the base of its API, such as http://127.0.0.1:8000/v1; an unpinned arm may have none
	NoEgress bool   `yaml:"noEgress"` // the site reaches no public address while the arm runs
}

func (s *settings) product() eval.Product {
	return eval.Product{Commit: s.Product.Commit, Digest: s.Product.Digest}
}

func (a arm) weights() eval.Model { return eval.Model(a.Model) }

// waits bound a case-run. Each is a time that a person would wait too, and none is a time of the product.
type waits struct {
	Alert  time.Duration `yaml:"alert"`  // for the first incident after the fault took hold
	Run    time.Duration `yaml:"run"`    // for the end of its investigation
	Settle time.Duration `yaml:"settle"` // for another incident of the same fault, once none is investigated
	Quiet  time.Duration `yaml:"quiet"`  // for the end of every incident before the next case
	Probe  time.Duration `yaml:"probe"`  // for the lines of the check before a reading
	Poll   time.Duration `yaml:"poll"`
}

// read reads the file and refuses a key that it does not have.
func read(name string) (*settings, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	s := &settings{}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(s); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	dir := filepath.Dir(name)
	paths := []*string{&s.API.Token, &s.API.CA, &s.Stores.Token, &s.Stores.CA, &s.Database, &s.Keep}
	if c := s.Cluster; c != nil {
		paths = append(paths, &c.Token, &c.CA, &c.Tree, &c.Path)
	}
	programs := [][]string{s.Egress}
	if s.Host != nil {
		programs = append(programs, s.Host.Session)
	}
	for _, a := range s.Arms {
		programs = append(programs, a.Bind)
	}
	for _, p := range programs {
		if len(p) > 0 && strings.Contains(p[0], "/") {
			paths = append(paths, &p[0])
		}
	}
	for _, p := range paths {
		if *p != "" && !filepath.IsAbs(*p) {
			if *p, err = filepath.Abs(filepath.Join(dir, *p)); err != nil {
				return nil, err
			}
		}
	}
	w := &s.Waits
	for _, x := range []struct {
		is *time.Duration
		d  time.Duration
	}{{&w.Alert, 70 * time.Minute}, {&w.Run, 40 * time.Minute}, {&w.Settle, 3 * time.Minute}, {&w.Quiet, 45 * time.Minute}, {&w.Probe, 5 * time.Minute}, {&w.Poll, 10 * time.Second}} {
		*x.is = cmp.Or(*x.is, x.d)
	}
	s.Part.N, s.Part.Of = cmp.Or(s.Part.N, 1), cmp.Or(s.Part.Of, 1)
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return s, nil
}

func (s *settings) check() error {
	var bad []error
	need := func(ok bool, what string) {
		if !ok {
			bad = append(bad, errors.New(what))
		}
	}
	need(s.Version == 1, "version is not 1")
	need(s.API.URL != "" && s.API.Token != "", "api names the kernel by url and token")
	need(s.Stores.URL != "" && s.Stores.Token != "", "stores names the gateway by url and token")
	need(s.Database != "", "database names the file with the address of the database")
	need(s.Cluster != nil || s.Host != nil, "the estate has neither a cluster nor a host")
	if c := s.Cluster; c != nil {
		need(c.URL != "" && c.Token != "" && c.Tree != "" && c.Path != "", "cluster has a url, a token, a tree and a path")
	}
	if h := s.Host; h != nil {
		need(h.Name != "" && h.Agent != "" && len(h.Session) > 0, "host has a name, the id of its agent and a session")
	}
	need(len(s.Arms) > 0, "there is no arm")
	need(s.Part.N >= 1 && s.Part.N <= s.Part.Of, "part is n of of, from 1")
	w := s.Waits
	need(slices.Min([]time.Duration{w.Alert, w.Run, w.Settle, w.Quiet, w.Probe, w.Poll}) > 0, "a wait is above zero")
	seen := map[string]bool{}
	for _, a := range s.Arms {
		// What the grader would refuse after two days is refused now.
		of := eval.Run{Reading: "r", Case: "a-case", Run: 1, Arm: a.Name, Product: s.product(), Harness: eval.Harness(s.Product.Harness), Model: a.weights()}
		if err := of.Check(); err != nil {
			bad = append(bad, fmt.Errorf("the arm %s: %w", a.Name, err))
		}
		need(a.Name != "" && !seen[a.Name], fmt.Sprintf("the arm %q has no name of its own", a.Name))
		need(len(a.Bind) > 0 && (a.Server != "" || a.Model.Unpinned), fmt.Sprintf("the arm %s has a program to bind it and a server", a.Name))
		need(a.Model.Server == "vLLM" || a.Model.Unpinned, fmt.Sprintf("the arm %s is not on vLLM, as every reading is", a.Name))
		need(!a.NoEgress || len(s.Egress) > 0, fmt.Sprintf("the arm %s has no way out, and egress names no program that closes it", a.Name))
		seen[a.Name] = true
	}
	return errors.Join(bad...)
}
