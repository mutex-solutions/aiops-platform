// SPDX-License-Identifier: Apache-2.0

// Package commandlease is the row command-lease of aiopsctl: the command lease accounts, which prints the
// accounts that lease-kubernetes needs in a cluster for a site without the chart aiops (ADR-019 decisions
// 2 and 5). They are those of deploy/helm/aiops/templates/leases.yaml: one account for each action, with the
// least that it needs, and the lease issuer, which may ask for their tokens and make and delete Secrets in the
// namespace aiops-leases, which it cannot read, and nothing else. The operator
// reads the manifest and applies it. Nothing of ours makes a role.
package commandlease

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	commands "github.com/mutex-solutions/aiops-platform/sdk/def/commands/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/command-lease"

// Config is the row config, which has no field.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID:        ID,
	Inject:    []kernel.Dep{kernel.Need(commands.Key)},
	Registers: []kernel.AnyKey{commands.Key},
	Apply: func(c *kernel.Context, _ *Config) error {
		return commands.Key.Of(c).Register(c, spec(), command{})
	},
})

func spec() commands.Spec {
	return commands.Spec{Path: []string{"lease", "accounts"}, Summary: "Print the accounts that a cluster needs so that approved actions can be made there, for a site without the chart.",
		Flags: []commands.Flag{
			{Name: "namespace", Kind: commands.List, Value: "<namespace>", Usage: "a namespace whose workloads an approved action may change; repeat it for more"},
			{Name: "all-namespaces", Kind: commands.Bool, Usage: "let an approved action change the workloads of every namespace"},
			{Name: "no-nodes", Kind: commands.Bool, Usage: "leave out the account that cordons a node; name the four other actions in actions of the row remediation-executor-kubernetes then"},
			{Name: "kernel-namespace", Kind: commands.String, Value: "<namespace>", Default: namespace, Usage: "where the lease issuer is: the namespace of the kernel, where that runs in this cluster"},
		}}
}

// namespace is where lease-kubernetes looks for the accounts and makes the Secrets of its leases.
const namespace = "aiops-leases"

const labels = "{app.kubernetes.io/part-of: aiops, app.kubernetes.io/component: leases}"

// accounts are those of the actions, each with its one rule.
func accounts() [][2]string {
	return [][2]string{
		{"lease-restart", "{apiGroups: [apps], resources: [deployments, statefulsets, daemonsets], verbs: [get, patch]}"},
		{"lease-scale", "{apiGroups: [apps], resources: [deployments/scale, statefulsets/scale], verbs: [get, patch]}"},
		{"lease-rollback", "{apiGroups: [apps], resources: [deployments], verbs: [get, patch]}"},
		{"lease-delete-pod", `{apiGroups: [""], resources: [pods], verbs: [get, delete]}`},
		{cordons, `{apiGroups: [""], resources: [nodes], verbs: [get, patch]}`},
	}
}

// cordons is the account whose rights are on nodes.
const cordons = "lease-cordon"

// dnsLabel is the name of a namespace, so no name writes a line of the manifest.
//
//kernelcheck:allow-var a compiled pattern, which nothing writes
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type command struct{}

func (command) Run(ctx context.Context, inv commands.Invocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	spaces, all, home := inv.List("namespace"), inv.Bool("all-namespaces"), inv.Value("kernel-namespace")
	switch {
	case all && len(spaces) > 0:
		return fmt.Errorf("%w: name each --namespace, or give --all-namespaces, and not both", commands.ErrUsage)
	case !all && len(spaces) == 0:
		return fmt.Errorf("%w: name each --namespace whose workloads an approved action may change, or give --all-namespaces", commands.ErrUsage)
	}
	for _, n := range append([]string{home}, spaces...) {
		if !dnsLabel.MatchString(n) {
			return fmt.Errorf("%w: %q is no name of a namespace", commands.ErrUsage, n)
		}
	}
	_, err := fmt.Fprint(inv.Out, manifest(spaces, all, !inv.Bool("no-nodes"), home))
	return err
}

func manifest(spaces []string, all, nodes bool, home string) string {
	var b strings.Builder
	object := func(group, kind, name, in, more string) {
		at := ""
		if in != "" {
			at = "namespace: " + in + ", "
		}
		fmt.Fprintf(&b, "---\napiVersion: %s\nkind: %s\nmetadata: {name: %s, %slabels: %s}\n%s", group, kind, name, at, labels, more)
	}
	const rbac, issuer = "rbac.authorization.k8s.io/v1", "aiops-lease-issuer"
	binding := func(kind, name, in, role, subject, from string) {
		object(rbac, kind, name, in, fmt.Sprintf("roleRef: {apiGroup: rbac.authorization.k8s.io, kind: %s, name: %s}\nsubjects: [{kind: ServiceAccount, name: %s, namespace: %s}]\n", role, name, subject, from))
	}
	fmt.Fprintf(&b, `# The accounts of the write path to this cluster (ADR-019). Read them, and apply them with your own
# credentials. The row lease-kubernetes takes the token of the issuer: from the directory where the
# Secret %[1]s of %[2]s is mounted (account), or from a secret of the tenant (issuer),
# which kubectl -n %[2]s get secret %[1]s -o jsonpath={.data.token} | base64 -d prints.
`, issuer, home)
	object("v1", "Namespace", namespace, "", "")
	object("v1", "ServiceAccount", issuer, home, "automountServiceAccountToken: false\n")
	b.WriteString("# Deleting this Secret ends the lease issuer at once.\n")
	fmt.Fprintf(&b, "---\napiVersion: v1\nkind: Secret\ntype: kubernetes.io/service-account-token\nmetadata: {name: %s, namespace: %s, labels: %s, annotations: {kubernetes.io/service-account.name: %[1]s}}\n", issuer, home, labels)
	var names []string
	accounts := accounts()
	if !nodes {
		accounts = slices.DeleteFunc(accounts, func(a [2]string) bool { return a[0] == cordons })
	}
	for _, a := range accounts {
		names = append(names, a[0])
	}
	object(rbac, "Role", issuer, namespace, fmt.Sprintf(`rules:
  - {apiGroups: [""], resources: [serviceaccounts/token], resourceNames: [%s], verbs: [create]}
  - {apiGroups: [""], resources: [secrets], verbs: [create, delete]}
`, strings.Join(names, ", ")))
	binding("RoleBinding", issuer, namespace, "Role", issuer, home)
	for _, a := range accounts {
		object("v1", "ServiceAccount", a[0], namespace, "automountServiceAccountToken: false\n")
		object(rbac, "ClusterRole", "aiops-"+a[0], "", "rules: ["+a[1]+"]\n")
		if all || a[0] == cordons { // a node is in no namespace
			binding("ClusterRoleBinding", "aiops-"+a[0], "", "ClusterRole", a[0], namespace)
			continue
		}
		for _, in := range spaces {
			binding("RoleBinding", "aiops-"+a[0], in, "ClusterRole", a[0], namespace)
		}
	}
	return b.String()
}
