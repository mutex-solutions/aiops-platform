// SPDX-License-Identifier: Apache-2.0

// Package cluster writes the values of the chart aiops-agent from the features of a cluster
// (ADR-005 decisions 1, 5, 6 and 8). It is a pure function of its Input, so one document and one
// site always give one file. The keys below k8s-monitoring are those of the upstream chart that
// aiops-agent packages, at its pin; what an operator sets for the size, the place and the registry
// of a pod is in a second file, and is never written here.
package cluster

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The feature keys that have a form on a cluster (ADR-005 decision 8).
const (
	hostMetrics  = "hostMetrics"
	hostLogs     = "hostLogs"
	otlpReceiver = "otlpReceiver"
	ebpfTraces   = "ebpfTraces"
	ebpfProfiles = "ebpfProfiles"
)

// Keys are the feature keys, which are asked of agent render.
func Keys() []string {
	return []string{hostMetrics, hostLogs, otlpReceiver, ebpfTraces, ebpfProfiles}
}

// Input is what the values depend on.
type Input struct {
	Features map[string]operations.AgentFeature // of the tier, by key
	Host     string                             // the configuration of a Linux host of the tier, for the stages of its journal
	Tier     string
	Edge     string // where agents reach the gateway, https
	Cluster  string // the label cluster of everything that the cluster sends
	CA       string // the authorities of the certificate of the gateway, in PEM, "" for those of the system
}

// The paths of the mounts of aiops-agent, which its chart fills.
const (
	clientDir = "/etc/aiops-agent/client"
	caFile    = "/etc/aiops-agent/ca/ca.pem"
	agentPort = 12346 // of the agent itself: 12345 is that of one that runs on the host
)

// ErrInput refuses an Input.
var ErrInput = errors.New("no cluster has these values")

//kernelcheck:allow-var a compiled pattern, which nothing writes
var name = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,61}[a-z0-9])?$`)

type (
	object = map[string]any
	list   = []any
)

// file is the values file, in the order in which it is written.
type file struct {
	Features object `yaml:"features"`
	Digest   string `yaml:"featuresDigest"`
	Edge     string `yaml:"edgeUrl"`
	CA       string `yaml:"ca,omitempty"`
	Upstream object `yaml:"k8s-monitoring"`
}

// Values returns the values file, and what the documents ask for that the cluster does not get.
func Values(in Input) (text string, left []string, err error) {
	if u, err := url.Parse(in.Edge); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(in.Edge, "/") {
		return "", nil, fmt.Errorf("%w: the edge %q is no https address, or ends in a slash", ErrInput, in.Edge)
	}
	if !name.MatchString(in.Cluster) {
		return "", nil, fmt.Errorf("%w: %q is no name of a cluster: lower-case letters, digits, \".\" and \"-\", at most 63", ErrInput, in.Cluster)
	}
	out := file{Features: object{}, Edge: in.Edge, CA: in.CA}
	for _, key := range Keys() {
		f, ok := in.Features[key]
		if !ok {
			continue // no template has it
		}
		out.Features[key] = f.Block
		if f.Block["enabled"] == true && !f.On {
			left = append(left, fmt.Sprintf("%s: the tier %s of the cluster has no such component; name the tier with --tier where every node has a higher one", key, in.Tier))
		}
	}
	if files, _ := in.Features[hostLogs].Block["files"].([]any); in.Features[hostLogs].On && len(files) > 0 {
		left = append(left, "hostLogs.files: the agent of a cluster reads the journal of each node and the output of the containers, and no other file")
	}
	if out.Digest, err = Digest(out.Features); err != nil {
		return "", nil, err
	}
	out.Upstream = in.upstream()
	var b bytes.Buffer
	b.WriteString("# The values of the chart aiops-agent, written by aiopsctl agent render --profile agent-k8s.\n" +
		"# An edit of features needs another render: the chart computes their digest again and refuses\n" +
		"# other ones. Sizes, tolerations, node selectors, registries and pull secrets go into a second\n" +
		"# values file, which no render writes.\n")
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	err = errors.Join(e.Encode(out), e.Close())
	return b.String(), left, err
}

// Digest is that of the features, as the chart computes it from its values: the hex SHA-256 of
// their JSON, whose members are in order.
func Digest(features map[string]any) (string, error) {
	b, err := json.Marshal(features)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), err
}

func (in Input) on(keys ...string) bool {
	return slices.ContainsFunc(keys, func(k string) bool { return in.Features[k].On })
}

// upstream is the block of the packaged chart.
func (in Input) upstream() object {
	traces := in.on(ebpfTraces)
	collectors := object{"metrics": in.collector("metrics", object{"presets": list{"clustered", "statefulset"}})}
	if in.on(hostMetrics, hostLogs) {
		collectors["node"] = in.node()
	}
	if in.on(otlpReceiver) {
		c := in.collector("receiver", object{"presets": list{"daemonset"}})
		c["alloy"].(object)["extraPorts"] = list{port("otlp-grpc", 4317), port("otlp-http", 4318)}
		collectors["receiver"] = c
	}
	if in.on(ebpfTraces, ebpfProfiles) {
		collectors["privileged"] = in.privileged(traces)
	}
	return object{
		"cluster":      object{"name": in.Cluster},
		"destinations": in.destinations(),
		"collectors":   collectors,

		"clusterMetrics":    object{"enabled": true, "collector": "metrics"},
		"telemetryServices": object{"kube-state-metrics": object{"deploy": true, "image": object{"sha": stateImage}, "collectors": states()}},
		"collectorCommon":   object{"alloy": object{"image": object{"digest": agentImage}, "configReloader": object{"image": object{"digest": reloaderImage}}}},
		"alloy-operator":    object{"image": object{"digest": operatorImage}, "waitForAlloyRemoval": object{"image": object{"digest": hookImage}}},
		"hostMetrics": object{"enabled": in.on(hostMetrics), "collector": "node", "linuxHosts": object{"enabled": in.on(hostMetrics), "source": "alloy",
			"metricsTuning": object{"useDefaultAllowList": false, "useIntegrationAllowList": true}}},
		"nodeLogs":       in.nodeLogs(),
		"podLogsViaLoki": object{"enabled": in.on(hostLogs), "collector": "node"},
		"applicationObservability": object{"enabled": in.on(otlpReceiver), "collector": "receiver",
			"receivers": object{"otlp": object{"grpc": object{"enabled": true}, "http": object{"enabled": true}}}},
		"profiling": object{"enabled": in.on(ebpfProfiles), "collector": "privileged", "ebpf": object{"enabled": true, "targetingScheme": "all"}},
	}
}

// states are the kinds whose state the cluster ships: those of the packaged chart but for the Secrets,
// since a list of them, with what is in each, is no price for a series that nothing reads (ADR-005
// decision 12).
func states() (out list) {
	for _, kind := range strings.Fields(`certificatesigningrequests configmaps cronjobs daemonsets deployments endpointslices horizontalpodautoscalers ingresses jobs leases limitranges
		mutatingwebhookconfigurations namespaces networkpolicies nodes persistentvolumeclaims persistentvolumes poddisruptionbudgets pods replicasets replicationcontrollers resourcequotas
		services statefulsets storageclasses validatingwebhookconfigurations volumeattachments`) {
		out = append(out, kind)
	}
	return out
}

// The images that the values start, each by its digest in the upstream register, which the mirror
// script reads too (ADR-005 decision 9). The registry and the repository of each are the
// defaults of the upstream chart, and a site with a registry of its own names it in a second file.
const (
	agentImage    = "sha256:8ab871206bd2d8f89277f53abffee5f452a293980788d52f85fa183a87a505a4"
	reloaderImage = "sha256:a1897c67478bc23434534e91ad3855280771196b1daf17144db9dbcb655bef71"
	operatorImage = "sha256:3b983ede81ddddaf1f3d1451e344a476cc54ac9907fb3753841e547ebbc490ef"
	stateImage    = "sha256:42cfe3723a5f058171c627537fb57a3ea0f26e4380fa18555a95cb1a1b4cfc5b"
	hookImage     = "sha256:c7adcc4db378d73fbc1d6a83b3ca2d7a6dcab40c4a54a8246da01d3235569083"
)

// destinations are the four writes of the gateway, each with a token of its own scope. The address
// and the client come from the Secret of the enrolment. The upstream chart takes the address of the
// token endpoint as text alone.
func (in Input) destinations() object {
	one := func(kind, path, scope string, more object) object {
		oauth := object{"clientIdFrom": `sys.env("AIOPS_AGENT_ID")`, "clientSecretFile": clientDir + "/client_secret", "tokenURL": in.Edge + "/oauth2/token", "scopes": list{scope}}
		out := object{"type": kind, "urlFrom": `sys.env("AIOPS_EDGE_URL")`, "auth": object{"type": "oauth2", "oauth2": oauth}}
		if path != "" {
			out["urlFrom"] = `sys.env("AIOPS_EDGE_URL") + "` + path + `"`
		}
		if in.CA != "" {
			out["tls"], oauth["tls"] = object{"caFile": caFile}, object{"caFile": caFile}
		}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	off := object{"enabled": false}
	return object{
		"metrics":  one("prometheus", "/api/v1/push", "metrics:write", nil),
		"logs":     one("loki", "/loki/api/v1/push", "logs:write", nil),
		"traces":   one("otlp", "", "traces:write", object{"protocol": "http", "metrics": off, "logs": off}),
		"profiles": one("pyroscope", "", "profiles:write", nil),
	}
}

func port(name string, n int) object {
	return object{"name": name, "port": n, "targetPort": n, "protocol": "TCP"}
}

func env(name, field string) object {
	return object{"name": name, "valueFrom": object{"fieldRef": object{"fieldPath": field}}}
}

func client(name, key string) object {
	return object{"name": name, "valueFrom": object{"secretKeyRef": object{"name": "aiops-agent-client", "key": key}}}
}

// collector adds to c what every collector has: the client, mounted as a directory, since the
// kubelet renews no other form, and the series of the agent itself, by which the inventory counts
// the pods of the cluster (ADR-068 decision 37). They are of the collectors, and no telemetry of a
// node or of a workload has the id (04-c3-agent-fleet-gateway.md A12).
func (in Input) collector(role string, c object) object {
	mounts := list{object{"name": "client", "mountPath": clientDir, "readOnly": true}}
	volumes := list{object{"name": "client", "secret": object{"secretName": "aiops-agent-client", "items": list{object{"key": "client_secret", "path": "client_secret"}}}}}
	if in.CA != "" {
		mounts = append(mounts, object{"name": "ca", "mountPath": "/etc/aiops-agent/ca", "readOnly": true})
		volumes = append(volumes, object{"name": "ca", "configMap": object{"name": "aiops-agent-ca"}})
	}
	c["alloy"] = object{
		"enableReporting": false,
		"extraEnv":        list{client("AIOPS_AGENT_ID", "client_id"), client("AIOPS_EDGE_URL", "edge_url"), env("AIOPS_POD", "metadata.name"), env("AIOPS_NAMESPACE", "metadata.namespace")},
		"mounts":          object{"extra": mounts},
	}
	// A pod reads the address of the gateway once, so another one rolls the pods.
	c["controller"] = object{"volumes": object{"extra": volumes}, "podAnnotations": object{"aiops/edge-url": in.Edge}}
	c["includeDestinations"] = list{"metrics"}
	c["extraConfig"] = strings.ReplaceAll(selfMonitoring, "ROLE", role)
	return c
}

const selfMonitoring = `prometheus.exporter.self "aiops_agent" { }

prometheus.scrape "aiops_agent" {
  targets    = prometheus.exporter.self.aiops_agent.targets
  forward_to = [prometheus.relabel.aiops_agent.receiver]
}

prometheus.relabel "aiops_agent" {
  forward_to = [prometheus.remote_write.metrics.receiver]

  rule {
    target_label = "fleet_collector_id"
    replacement  = sys.env("AIOPS_AGENT_ID")
  }

  rule {
    target_label = "namespace"
    replacement  = sys.env("AIOPS_NAMESPACE")
  }

  rule {
    target_label = "pod"
    replacement  = sys.env("AIOPS_POD")
  }

  rule {
    target_label = "collector"
    replacement  = "ROLE"
  }
}
`

// node is the DaemonSet that reads the node: its metrics, its journal and the output of its
// containers. It is on the network of the node, or the counters of the network would be those of
// its pod, and it reads the node with the rights of root and no capability.
func (in Input) node() object {
	c := in.collector("node", object{"presets": list{"daemonset"}})
	a, ctl := c["alloy"].(object), c["controller"].(object)
	a["listenPort"] = agentPort
	a["securityContext"] = object{"runAsUser": 0, "runAsGroup": 0, "allowPrivilegeEscalation": false, "capabilities": object{"drop": list{"ALL"}, "add": list{}}, "seccompProfile": object{"type": "RuntimeDefault"}}
	a["extraEnv"] = append(a["extraEnv"].(list), env("NODE_NAME", "spec.nodeName"))
	mounts, volumes := a["mounts"].(object), ctl["volumes"].(object)
	mounts["varlog"] = in.on(hostLogs)
	if in.on(hostMetrics) {
		ctl["hostNetwork"], ctl["dnsPolicy"] = true, "ClusterFirstWithHostNet"
		for _, m := range [][3]string{{"host-root", "/host/root", "/"}, {"host-proc", "/host/proc", "/proc"}, {"host-sys", "/host/sys", "/sys"}} {
			mounts["extra"] = append(mounts["extra"].(list), object{"name": m[0], "mountPath": m[1], "readOnly": true, "mountPropagation": "HostToContainer"})
			volumes["extra"] = append(volumes["extra"].(list), object{"name": m[0], "hostPath": object{"path": m[2], "type": "Directory"}})
		}
	}
	return c
}

// privileged is the one DaemonSet with the eBPF components, with the capabilities that the two
// name and not as a privileged container (02-c2-containers.md section 4.4).
func (in Input) privileged(traces bool) object {
	c := in.collector("privileged", object{"presets": list{"daemonset"}})
	a, ctl := c["alloy"].(object), c["controller"].(object)
	a["securityContext"] = object{"runAsUser": 0, "runAsGroup": 0, "privileged": false, "allowPrivilegeEscalation": true, "appArmorProfile": object{"type": "Unconfined"}, "seccompProfile": object{"type": "Unconfined"},
		"capabilities": object{"drop": list{"ALL"}, "add": list{"BPF", "PERFMON", "NET_ADMIN", "NET_RAW", "SYS_PTRACE", "DAC_READ_SEARCH", "DAC_OVERRIDE", "CHECKPOINT_RESTORE", "SYSLOG", "SYS_RESOURCE"}}}
	mounts, volumes := a["mounts"].(object), ctl["volumes"].(object)
	mounts["extra"] = append(mounts["extra"].(list), object{"name": "tracefs", "mountPath": "/sys/kernel/tracing", "readOnly": true})
	volumes["extra"] = append(volumes["extra"].(list), object{"name": "tracefs", "hostPath": object{"path": "/sys/kernel/tracing", "type": "Directory"}})
	ctl["hostPID"] = true
	if traces {
		c["includeDestinations"] = list{"metrics", "traces"}
		c["extraConfig"] = c["extraConfig"].(string) + strings.ReplaceAll(applications, "CLUSTER", in.Cluster)
	}
	return c
}

// applications is the block of ebpfTraces, the component that the host template runs, with the
// names of the cluster in the place of those of the host. The upstream feature for it starts a
// second DaemonSet (04-c3-agent-fleet-gateway.md section 2.4).
const applications = `
beyla.ebpf "applications" {
  attributes {
    kubernetes {
      enable       = "true"
      cluster_name = "CLUSTER"
    }
  }

  discovery {
    instrument {
      open_ports = "1-65535"
    }
  }

  metrics {
    features = ["application", "application_service_graph"]
  }

  output {
    traces = [otelcol.processor.attributes.traces.input]
  }
}

prometheus.scrape "applications" {
  targets      = beyla.ebpf.applications.targets
  honor_labels = true
  forward_to   = [prometheus.remote_write.metrics.receiver]
}
`

// nodeLogs reads the journal of the nodes as the template host-logs reads that of a host: its
// rules and its stages, the change evidence among them, follow those of the upstream chart
// (04-c3-agent-fleet-gateway.md section 2.9). With journal: false the template leaves the change
// evidence alone, and so do they (its A11). A line names its node as the alerts do.
func (in Input) nodeLogs() object {
	on := in.on(hostLogs)
	out := object{"enabled": on, "collector": "node"}
	if !on {
		return out
	}
	rules := inner(in.Host, `loki.relabel "journal" {`)
	stages := inner(in.Host, `loki.process "journal" {`)
	// The upstream chart gives every line the label source, after the rules and before these stages.
	if strings.Contains(rules, `"source"`) {
		rules = strings.ReplaceAll(rules, `"source"`, `"evidence_source"`)
		stages = "stage.match {\n\tselector = \"{evidence_source=~\\\".+\\\"}\"\n\n\tstage.labels {\n\t\tvalues = { source = \"evidence_source\" }\n\t}\n\n\tstage.label_drop {\n\t\tvalues = [\"evidence_source\"]\n\t}\n}\n\n" + stages
	}
	stages = "stage.static_labels {\n\tvalues = { node = sys.env(\"HOSTNAME\") }\n}\n\n" + stages
	out["extraDiscoveryRules"] = indented(rules)
	out["extraLogProcessingStages"] = indented(strings.ReplaceAll(stages, "{{", "{{`{{`}}")) // Helm expands it once more
	return out
}

// inner returns what stands in the block that head opens at the start of a line, but for its
// forward_to, with one tab less.
func inner(config, head string) string {
	_, rest, ok := strings.Cut(config, "\n"+head+"\n")
	if !ok {
		return ""
	}
	body, _, _ := strings.Cut(rest, "\n}\n")
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if l = strings.TrimPrefix(l, "\t"); !strings.HasPrefix(l, "forward_to") {
			out = append(out, l)
		}
	}
	return strings.Trim(strings.Join(out, "\n"), "\n") + "\n"
}

// indented has two spaces for each tab at the start of a line, since YAML writes no block of text
// with tabs.
func indented(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		rest := strings.TrimLeft(l, "\t")
		lines[i] = strings.Repeat("  ", len(l)-len(rest)) + rest
	}
	return strings.Join(lines, "\n")
}
