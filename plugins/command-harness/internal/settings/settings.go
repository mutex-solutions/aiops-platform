// SPDX-License-Identifier: Apache-2.0

// Package settings renders what the process harness-sidecar starts with (ADR-003 decision 7), for the
// release 0.46.0 of HolmesGPT and from its source. The row harness-external checks what a process says of
// itself against the same names.
package settings

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Of is what the settings are made from. Gateway is the internal listener as the process reaches it.
type Of struct {
	Tenant, Key, Tier, Gateway string
	CA                         []byte // of the listener, nil for one that the image trusts
	Facade                     bool
	MaxSteps                   int
	ContextTokens              int64
	OutputTokens               int64
}

// Dir is where the process has the files.
const Dir = "/etc/aiops-harness"

// toolsets are those of the release, which every one is off by its name. One that the list lacks, and that
// the image enables, fails the check of the row.
const toolsets = `MongoDBAtlas aks/core aks/node-health argocd/core bash cilium/core confluence connectivity_check
	coralogix core_investigation crossplane/core database/sql datadog/general datadog/logs datadog/metrics datadog/traces docker/core
	elasticsearch/cluster elasticsearch/data grafana/dashboards grafana/loki grafana/tempo helm/core hubble/observability
	inspektor-gadget/node inspektor-gadget/tcpdump internet kafka/admin kubernetes/core kubernetes/kube-prometheus-stack
	kubernetes/live-metrics kubernetes/logs kubevela/core newrelic notion openshift/core openshift/live-metrics openshift/logs
	openshift/security opensearch/query_assist prometheus/metrics prometheus/multi-tenant-metrics rabbitmq/core robusta
	servicenow/tables skills slab victorialogs`

// Files returns the files of the settings by their names. Each holds the key, or belongs beside one that
// does, and is for the process alone.
func Files(o Of) (map[string][]byte, error) {
	gateway := strings.TrimRight(o.Gateway, "/")
	// The entry has the name by which harness-external asks for it: the process takes another entry for a
	// name that it does not know. JSON is YAML too.
	models, err := document("The one model of the process: the gateway of the platform, by the key of this instance. The key opens it while a run goes on.",
		map[string]any{"aiops-" + o.Tenant + "-" + o.Tier: map[string]any{"model": "openai/" + o.Tier, "api_base": gateway + "/v1/llm", "api_key": o.Key,
			"max_tokens": o.OutputTokens, "custom_args": map[string]any{"max_context_size": o.ContextTokens}}})
	if err != nil {
		return nil, err
	}
	off := map[string]any{}
	for _, name := range strings.Fields(toolsets) {
		off[name] = map[string]any{"enabled": false}
	}
	config := map[string]any{"max_steps": o.MaxSteps, "toolsets": off}
	if o.Facade {
		config["mcp_servers"] = map[string]any{"aiops-tools": map[string]any{"description": "The read tools of the run.", "enabled": true, "config": map[string]any{
			"mode": "streamable-http", "url": gateway + "/v1/tools", "headers": map[string]string{"Authorization": "Bearer " + o.Key},
			"extra_headers": map[string]string{"X-Aiops-Run": "{{ request_context.headers['X-Aiops-Run'] }}"}}}}
	}
	settings, err := document("Every toolset of the process is off: the tools of a run come from the platform.", config)
	if err != nil {
		return nil, err
	}
	env := []string{
		"HOLMES_CONFIGPATH_DIR=" + Dir, "MODEL_LIST_FILE_LOCATION=" + Dir + "/model_list.yaml", "HOME=/tmp",
		"ENABLED_PROMPTS=system_prompt_additions", // the persona, and no section of its own
		"ENABLED_BY_DEFAULT_TOOLSETS=",
		"ROBUSTA_AI=false", "LOAD_ALL_ROBUSTA_MODELS=false", "ENABLED_SCHEDULED_PROMPTS=false", "ENABLE_CONVERSATION_WORKER=false", "ENABLE_TELEMETRY=false",
		"LITELLM_LOCAL_MODEL_COST_MAP=True", // its price list is not fetched
		// What the gateway takes is a list, and these are not on it.
		"HOLMES_DISABLE_STRICT_TOOL_CALLS=true", "LLM_EXTRA_STRIP_MESSAGE_FIELDS=name,annotations,provider_specific_fields,reasoning_content",
	}
	if o.CA != nil {
		env = append(env, "CERTIFICATE="+base64.StdEncoding.EncodeToString(o.CA))
	}
	slices.Sort(env)
	return map[string][]byte{"model_list.yaml": models, "config.yaml": settings, "harness.env": []byte(strings.Join(env, "\n") + "\n")}, nil
}

func document(says string, v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("the settings: %w", err)
	}
	return []byte("# " + says + "\n" + string(b) + "\n"), nil
}
