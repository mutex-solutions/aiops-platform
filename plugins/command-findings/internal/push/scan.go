// SPDX-License-Identifier: Apache-2.0

package push

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
)

// maxScan bounds the file of a scan.
//
// ponytail: the file is read into memory, with the resources that a scan writes beside its results.
// Read it as a stream when a cluster has a larger one.
const maxScan = 1 << 30

// scan is what a push reads of the JSON file of Kubescape (kubescape scan --format json; v4.0.20 in
// core/pkg/resultshandling/printer/v2/jsonprinter.go).
type scan struct {
	GenerationTime time.Time `json:"generationTime"`
	Metadata       struct {
		Target struct {
			Cluster namespaced `json:"clusterContextMetadata"`
		} `json:"targetMetadata"`
		Cluster namespaced `json:"clusterMetadata"`
		Scan    struct {
			Excluded []string `json:"excludedNamespaces"`
			Included []string `json:"includeNamespaces"`
			Target   int      `json:"scanningTarget"` // 0 is a cluster, and the others are files
		} `json:"scanMetadata"`
	} `json:"metadata"`
	// Coverage is there where something was not looked at.
	Coverage struct {
		Failed []struct {
			GVR string `json:"gvr"`
		} `json:"failedGVRPulls"`
		Partial []struct {
			GVR      string `json:"gvr"`
			Selector string `json:"selector"`
		} `json:"partialGVRPulls"`
		Controls []struct {
			ID string `json:"controlID"`
		} `json:"notEvaluatedControls"`
	} `json:"scanCoverage"`
	Results []struct {
		Resource string    `json:"resourceID"`
		Controls []control `json:"controls"`
	} `json:"results"`
}

// control is what a finding needs of a control on a resource. The rules of it, which a scan writes
// too, quote the resource.
type control struct {
	ID       string `json:"controlID"`
	Name     string `json:"name,omitempty"`
	Severity string `json:"severity,omitempty"`
	Status   struct {
		Status string `json:"status"`
		Sub    string `json:"subStatus,omitempty"` // tells an exception from a pass (ADR-018 decision 15)
		Info   string `json:"info,omitempty"`
	} `json:"status"`
}

type namespaced struct {
	Resources map[string]int `json:"namespaceToNumberOfResources"`
}

// resource reads the namespace and the kind out of "<group>/<version>/<namespace>/<kind>/<name>".
func resource(id string) (namespace, kind string) {
	s := strings.Split(id, "/")
	if len(s) < 3 {
		return "", ""
	}
	return s[len(s)-3], s[len(s)-2]
}

// scanned is a scan by scope: what each has, the scopes of the index, and whether the index names all
// that there are.
type scanned struct {
	at     time.Time
	scopes []listing
	index  []string
	whole  bool
	gaps   []string // what the scanner says that it did not look at
	left   left
}

// readScan reads a scan. A control that was not evaluated has no result anywhere, so with one no scope
// is whole, and neither is one with a list that failed; a list that failed for one namespace says so of
// that one alone (ADR-018 decision 4).
func readScan(in io.Reader, now time.Time) (out scanned, err error) {
	var s scan
	limited := &io.LimitedReader{R: in, N: maxScan}
	if err := json.NewDecoder(limited).Decode(&s); err != nil {
		if limited.N <= 0 {
			return out, fmt.Errorf("the scan is larger than %d bytes", maxScan)
		}
		return out, fmt.Errorf("the file is no scan of kubescape in JSON: %w", err)
	}
	switch {
	case s.Metadata.Scan.Target != 0:
		return out, errors.New("the scan is of files and of no cluster")
	case s.Results == nil && s.GenerationTime.IsZero():
		return out, errors.New("the file is no scan of kubescape in JSON: it has no results and no time")
	}
	if out.at = s.GenerationTime.UTC(); s.GenerationTime.IsZero() {
		out.at = now
	}
	part := map[string]bool{} // the namespaces with a list that failed
	whole := true
	for _, p := range s.Coverage.Partial {
		out.gaps = append(out.gaps, strings.TrimSpace(p.GVR+" "+p.Selector))
		if _, name, ok := strings.Cut(p.Selector, "metadata.namespace="); ok {
			name, _, _ = strings.Cut(strings.TrimPrefix(name, "="), ",")
			part[name] = true
		} else {
			whole = false
		}
	}
	for _, f := range s.Coverage.Failed {
		out.gaps, whole = append(out.gaps, f.GVR), false
	}
	out.whole = whole && len(part) == 0 && len(s.Metadata.Scan.Included) == 0
	for _, c := range s.Coverage.Controls {
		out.gaps, whole = append(out.gaps, "the control "+c.ID), false
	}
	items := map[string][]json.RawMessage{clusterScope: nil}
	for _, of := range []namespaced{s.Metadata.Target.Cluster, s.Metadata.Cluster} {
		for name := range of.Resources {
			items[cmp.Or(name, clusterScope)] = nil
		}
	}
	for _, r := range s.Results {
		namespace, kind := resource(r.Resource)
		if kind == "" {
			out.left.nameless += len(r.Controls)
			continue
		}
		scope := cmp.Or(namespace, clusterScope)
		all := len(r.Controls)
		r.Controls = slices.DeleteFunc(r.Controls, func(c control) bool {
			return c.ID == "" || !slices.Contains([]string{"passed", "failed", "skipped", "irrelevant"}, c.Status.Status)
		})
		if len(r.Controls) < all { // the scanner does not know
			part[scope] = true
			out.gaps = append(out.gaps, fmt.Sprintf("%d controls on %s", all-len(r.Controls), r.Resource))
		}
		if _, there := items[scope]; !there {
			items[scope] = nil
		}
		if len(r.Controls) > 0 {
			items[scope] = append(items[scope], raw(r))
		}
	}
	for _, scope := range slices.Sorted(maps.Keys(items)) {
		out.scopes = append(out.scopes, listing{scope: scope, at: out.at, whole: whole && !part[scope], items: items[scope]})
	}
	for _, list := range s.Metadata.Scan.Excluded { // they are there, and nobody looked
		for name := range strings.SplitSeq(list, ",") {
			if name = strings.TrimSpace(name); name != "" && !slices.Contains(out.index, name) {
				out.index = append(out.index, name)
			}
		}
	}
	return out, nil
}
