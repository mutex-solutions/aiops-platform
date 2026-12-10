// SPDX-License-Identifier: Apache-2.0

// Package templates holds the templates of aiopsctl plugin new, embedded in aiopsctl
// (ADR-060 decision 24; 07-c4-plugin-sdk.md:1549-1559): a Go template for each registry
// that exists, echoers, stampers and commands (ADR-061 decision 6), and the template of
// a connector pack with no code (ADR-047 decision 12). Every template file carries the
// suffix .tmpl, so the Go tool builds none of them; each is a text/template rendered
// with Data, and its path, without the suffix, is the path it is written to.
//
// A Go template writes the files of 07-c4-plugin-sdk.md:1551-1559 but the two generated
// tests and the generated half of plugin.yaml, which plugin check --write writes from
// the plugin's value. The connector template writes the files of a pack but its bundle,
// whose rows plugin new takes from the release it runs against. The remote Go form of a
// registry of RemoteRegistries is its Go template with the files of remote/, its main
// at cmd/<name>/ and its build file (ADR-061 decisions 50 and 51).
package templates

import (
	"bytes"
	"embed"
	"fmt"
	"go/token"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"text/template"
)

// FS holds the template files: shared/ for every template, go/ for every Go template,
// one directory per registry, remote/ for every remote Go form, in which the directory
// _name_ is written as the plugin's name, and connector/.
//
//go:embed all:shared all:go all:echoers all:stampers all:commands all:connector all:remote
var FS embed.FS

// Registries are the registries that have a Go template, sorted.
var Registries = []string{"commands", "echoers", "stampers"}

// RemoteRegistries are those that have a remote Go form, the registries whose definition
// is marked contrib (ADR-061 decision 50; ADR-063 decisions 14 and 48), sorted.
var RemoteRegistries = []string{"echoers", "stampers"}

// Connector names the template of a connector pack.
const Connector = "connector"

// Data is what a template is rendered with.
type Data struct {
	ID, Owner, Name string // the plugin id and its two segments
	Package         string // the Go package name
	Module          string // the module path
	SDK             string // the version of the SDK modules that go.mod requires
	Registry        string // the registry, or Connector
	Contrib         bool   // whether the plugin lives under contrib/ of this repository
	Remote          bool   // the remote Go form (ADR-061 decisions 50 and 51)
}

const repo = "github.com/mutex-solutions/aiops-platform"

var idForm = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*/[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// NewData returns the data of the plugin id at the SDK version sdk. With contrib the
// owner is contrib and the module is contrib/<name> of this repository (08-profiles-
// roadmap-adrs.md:407; ADR-048 decision 23); otherwise the module is
// example.com/<owner>/<name>, which the author replaces. The owners aiops and contrib
// are reserved to the release pipeline, so an id names neither (ADR-048 decision 14).
func NewData(id, sdk string, contrib bool) (Data, error) {
	if !idForm.MatchString(id) {
		return Data{}, fmt.Errorf("%q is not a plugin id <owner>/<name>, each segment kebab-case", id)
	}
	owner, name, _ := strings.Cut(id, "/")
	if owner == "aiops" || owner == "contrib" {
		return Data{}, fmt.Errorf("the owner %s is reserved to the release pipeline; --contrib writes a plugin under contrib/", owner)
	}
	d := Data{ID: id, Owner: owner, Name: name, Package: strings.ReplaceAll(name, "-", ""), SDK: sdk,
		Module: "example.com/" + id, Contrib: contrib}
	if contrib {
		d.ID, d.Owner, d.Module = "contrib/"+name, "contrib", repo+"/contrib/"+name
	}
	return d, nil
}

// Render returns the files of the template of registry, a registry of Registries or
// Connector, rendered with d, by slash path. A Go template refuses a plugin whose package
// name is a keyword of Go, in which no Go form compiles (ADR-061 decision 51).
func Render(registry string, d Data) (map[string][]byte, error) {
	dirs := []string{"shared", Connector}
	if registry != Connector {
		if !slices.Contains(Registries, registry) {
			return nil, fmt.Errorf("no template for the registry %q: the templates are %s and %s", registry, strings.Join(Registries, ", "), Connector)
		}
		if token.IsKeyword(d.Package) {
			return nil, fmt.Errorf("the Go package of %s is %s, a keyword of Go, so its Go form does not compile: name the plugin otherwise", d.ID, d.Package)
		}
		if d.Package == "main" {
			return nil, fmt.Errorf("the Go package of %s is main, which no import may name, so its Go form does not compile: name the plugin otherwise", d.ID)
		}
		dirs = []string{"shared", "go", registry}
	}
	if d.Remote {
		if !slices.Contains(RemoteRegistries, registry) {
			return nil, fmt.Errorf("no remote form of the registry %q, which has no remote contribution: the remote forms are those of %s", registry, strings.Join(RemoteRegistries, " and "))
		}
		dirs = append(dirs, "remote")
	}
	d.Registry = registry
	out := map[string][]byte{}
	for _, dir := range dirs {
		err := fs.WalkDir(FS, dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			src, err := fs.ReadFile(FS, p)
			if err != nil {
				return err
			}
			t, err := template.New(p).Option("missingkey=error").Parse(string(src))
			if err != nil {
				return err
			}
			var b bytes.Buffer
			if err := t.Execute(&b, d); err != nil {
				return err
			}
			out[strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(p, dir+"/"), ".tmpl"), "_name_", d.Name)] = b.Bytes()
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Title returns the title of a plugin of the template: its name with the words
// capitalised.
func (d Data) Title() string {
	words := strings.Split(d.Name, "-")
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}
