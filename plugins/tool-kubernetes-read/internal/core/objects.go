// SPDX-License-Identifier: Apache-2.0

package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

// kind is where the API has the objects of a kind.
type kind struct {
	group, version, resource string
	wide                     bool // of the cluster, in no namespace
}

// kinds is the closed list of ADR-053 decision 12, which is the role of the chart too. An addition is
// a line there first. Secret is in it in no form.
func kinds() map[string]kind {
	return map[string]kind{
		"Pod":                     {"", "v1", "pods", false},
		"Node":                    {"", "v1", "nodes", true},
		"Namespace":               {"", "v1", "namespaces", true},
		"Service":                 {"", "v1", "services", false},
		"EndpointSlice":           {"discovery.k8s.io", "v1", "endpointslices", false},
		"Event":                   {"", "v1", "events", false},
		"ConfigMap":               {"", "v1", "configmaps", false},
		"PersistentVolumeClaim":   {"", "v1", "persistentvolumeclaims", false},
		"PersistentVolume":        {"", "v1", "persistentvolumes", true},
		"StorageClass":            {"storage.k8s.io", "v1", "storageclasses", true},
		"ResourceQuota":           {"", "v1", "resourcequotas", false},
		"LimitRange":              {"", "v1", "limitranges", false},
		"Deployment":              {"apps", "v1", "deployments", false},
		"ReplicaSet":              {"apps", "v1", "replicasets", false},
		"StatefulSet":             {"apps", "v1", "statefulsets", false},
		"DaemonSet":               {"apps", "v1", "daemonsets", false},
		"Job":                     {"batch", "v1", "jobs", false},
		"CronJob":                 {"batch", "v1", "cronjobs", false},
		"HorizontalPodAutoscaler": {"autoscaling", "v2", "horizontalpodautoscalers", false},
		"PodDisruptionBudget":     {"policy", "v1", "poddisruptionbudgets", false},
		"Ingress":                 {"networking.k8s.io", "v1", "ingresses", false},
		"NetworkPolicy":           {"networking.k8s.io", "v1", "networkpolicies", false},
	}
}

// controllerRevision is what rollout alone reads: get and list do not offer it, since an object of it
// is a copy of a pod template.
func controllerRevision() kind { return kind{"apps", "v1", "controllerrevisions", false} }

const (
	// maxObject is how much of the text of an object a call shows.
	maxObject = 64 << 10
	// maxAnnotation is the longest annotation that is shown.
	maxAnnotation = 128
	// lastApplied is the copy that kubectl apply writes.
	lastApplied = "kubectl.kubernetes.io/last-applied-configuration"
)

// digest is what is shown in place of a value: enough to say whether two are the same.
func digest(b []byte) string { return fmt.Sprintf("%d bytes, sha256 %.6x", len(b), sha256.Sum256(b)) }

// packed is what no word of a person holds: a run of base64, such as that of a zipped object.
const packed = `[A-Za-z0-9+/_-]{40}`

// shown is an annotation as an answer has it. Tools keep copies of an object in annotations, whole or
// in part, packed or as text, and a person the command by which it was changed, with the values of an
// env. No list of names or spellings has them all, so only a short text on one line stands as it is,
// with nothing in it that gives a name a value.
func shown(text string) string {
	if len(text) > maxAnnotation || strings.ContainsFunc(text, unicode.IsControl) || strings.ContainsAny(text, "{}[]<>\"'`=\\") || strings.Contains(text, ": ") || regexp.MustCompile(packed).MatchString(text) {
		return digest([]byte(text))
	}
	return text
}

// withhold takes out of an object, and of every pod template in it, what ADR-053 decision 13 keeps
// back: the values of a ConfigMap, the literal values of env and of the headers of a probe, the
// managedFields and the copies of the object that annotations hold.
func withhold(obj map[string]any) {
	if obj["kind"] == "ConfigMap" {
		for _, part := range []string{"data", "binaryData"} {
			values, _ := obj[part].(map[string]any)
			for k, v := range values {
				b := []byte(fmt.Sprint(v))
				if part == "binaryData" {
					b, _ = base64.StdEncoding.DecodeString(string(b))
				}
				values[k] = digest(b)
			}
		}
	}
	strip(obj)
}

const withheld = "[withheld]"

//kernelcheck:allow-var three compiled patterns, which nothing writes
var (
	program = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
	option  = regexp.MustCompile(`^(--?[A-Za-z0-9][A-Za-z0-9_.-]*)=`)
	flag    = regexp.MustCompile(`^(-[A-Za-z0-9]|--[A-Za-z0-9][A-Za-z0-9_.-]*)$`)
)

// argument is a word of a command line without its value, which is a password as often as the value of an
// env is: the program and the name of an option stay. A word that may be both, such as -psecret, is a value.
func argument(w string, first bool) string {
	if first && !strings.HasPrefix(w, "-") && program.MatchString(w) || flag.MatchString(w) {
		return w
	}
	if m := option.FindStringSubmatch(w); m != nil {
		return m[1] + "=" + withheld
	}
	return withheld
}

func strip(v any) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			strip(e)
		}
	case map[string]any:
		delete(x, "managedFields")
		if notes, ok := x["annotations"].(map[string]any); ok {
			delete(notes, lastApplied)
			for k, v := range notes {
				notes[k] = shown(fmt.Sprint(v))
			}
		}
		for _, list := range []string{"env", "httpHeaders"} {
			vars, _ := x[list].([]any)
			for _, e := range vars {
				if m, ok := e.(map[string]any); ok && m["value"] != nil {
					m["value"] = withheld
				}
			}
		}
		for _, list := range []string{"command", "args"} { // of a container, of an exec probe and of a hook
			words, _ := x[list].([]any)
			for i, w := range words {
				words[i] = argument(fmt.Sprint(w), list == "command" && i == 0)
			}
		}
		for _, e := range x {
			strip(e)
		}
	}
}

// text writes an object as YAML, its metadata and its status first, and says what is missing where it
// is longer than a call shows.
func text(obj map[string]any) (body string, notes []string) {
	keys := []string{"apiVersion", "kind", "metadata", "status"}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	top := &yaml.Node{Kind: yaml.MappingNode}
	for _, k := range keys {
		if v, ok := obj[k]; ok {
			key, val := &yaml.Node{}, &yaml.Node{}
			key.SetString(k)
			if err := val.Encode(v); err != nil {
				val.SetString("[not shown: " + err.Error() + "]")
			}
			top.Content = append(top.Content, key, val)
		}
	}
	if err := e.Encode(top); err != nil {
		return "", []string{"The object is not shown: " + err.Error()}
	}
	if b.Len() <= maxObject {
		return b.String(), nil
	}
	cut := b.Bytes()[:maxObject]
	cut = cut[:bytes.LastIndexByte(cut, '\n')+1]
	return string(cut), []string{fmt.Sprintf("The object has %d bytes as text, and the first %d are shown.", b.Len(), len(cut))}
}
