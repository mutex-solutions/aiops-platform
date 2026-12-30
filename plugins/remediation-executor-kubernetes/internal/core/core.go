// SPDX-License-Identifier: Apache-2.0

// Package core is the executor behind plugins/remediation-executor-kubernetes. This file holds the row
// and the catalogue, plan.go what is found before a write, apply.go the writes and what is read back of
// them, and api.go the requests.
package core

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	changes "github.com/mutex-solutions/aiops-platform/sdk/def/changes/v0"
	credentials "github.com/mutex-solutions/aiops-platform/sdk/def/credentials/v0"
	dialer "github.com/mutex-solutions/aiops-platform/sdk/def/dialer/v0"
	executors "github.com/mutex-solutions/aiops-platform/sdk/def/executors/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/entity"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// Name is what the executor is registered as.
const Name = "kubernetes"

// Config is the row config.
type Config struct {
	// Clusters are the clusters that the row acts on, by the name that the reference of a target has.
	Clusters map[string]Cluster `json:"clusters" title:"Clusters" description:"Clusters available to the executor, keyed by the cluster name used in target references."`
	// Actions are the actions of the catalogue that the row offers, all five where it names none.
	Actions []string `json:"actions" title:"Available actions" description:"Actions to offer from the executor's catalog. Leave empty to offer all of them."`
	// MaxReplicas is the most that an action scales a workload to.
	MaxReplicas int `json:"maxReplicas" default:"100" title:"Maximum replicas" description:"Largest replica count a scaling action may request."`
	// Window is how long the checks after a write of any action go on. It has room for a rollout, and for
	// the sender of an alert, which says in its own time that it is over.
	Window time.Duration `json:"window" default:"15m" title:"Post-action check window" description:"Time allowed for checks after a write, including rollout and health signals."`
	// RefuseManaged refuses a scale and a rollback of a workload that a GitOps controller owns, which would undo
	// them. Without it the plan carries a warning, and whoever approves decides.
	RefuseManaged bool `json:"refuseManaged" title:"Refuse GitOps-managed changes" description:"Block scale and rollback for GitOps-managed workloads. Otherwise the plan warns the approver."`
}

// Cluster is one cluster, with the read credential of a plan and of a read-back (ADR-019 decision 6): get
// and list on deployments, statefulsets, daemonsets, replicasets, pods, nodes and the autoscalers.
type Cluster struct {
	// Address is the https URL of the API server. With an account it may be left out: then it is the
	// cluster that the kernel runs in.
	Address string `json:"address" title:"API address" description:"HTTPS address of the API server. With a mounted service account, leave blank to use the local cluster."`
	// Authority is the certificate of the authority of the server, in PEM. With none it is the ca.crt
	// of the account, or else an authority of the system.
	Authority string `json:"authority" title:"Trusted certificates" description:"PEM certificate of the API server's certificate authority. Leave blank to use the service account CA or the system trust store."`
	// Credential is the name of the secret that holds the token of a read-only account: that of the
	// tenant of the call in the scope of this row, read for each call.
	Credential string `json:"credential" title:"Read credential secret name" description:"Name of the tenant secret with the read-only account token for planning and verification, not its value or a reference expression."`
	// Account is, in place of credential, the directory of a mounted service account, with token and
	// ca.crt, such as that of the pod. It serves the tenant of a site with one and no other.
	Account string `json:"account" title:"Service account directory" description:"Absolute directory containing the read-only account's token and certificate; leave blank when using a named secret." aiops:"secret"`
}

// inCluster is the address of the API server for a pod, whose certificate every cluster has.
const inCluster = "https://kubernetes.default.svc"

func (c Cluster) at() string { return strings.TrimRight(cmp.Or(c.Address, inCluster), "/") }

// Validate refuses a cluster that cannot be read. No error repeats a value.
func Validate(cfg *Config) error {
	if cfg.MaxReplicas < 1 || cfg.MaxReplicas > 10_000 {
		return errors.New("maxReplicas must be from 1 to 10000")
	}
	if cfg.Window < time.Second || cfg.Window > 24*time.Hour {
		return errors.New("window must be from 1s to 24h")
	}
	for i, name := range cfg.Actions {
		if _, err := catalogue(cfg).Action(name); err != nil || slices.Contains(cfg.Actions[:i], name) {
			return errors.New("actions may name each action of the catalogue once: rollout-restart, scale, rollback-replicaset, delete-pod and cordon-node")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Clusters)) {
		bad := func(what string) error { return fmt.Errorf("clusters.%s: %s", name, what) }
		c := cfg.Clusters[name]
		u, err := url.Parse(c.at())
		switch {
		case name == "":
			return errors.New("clusters holds a cluster with no name")
		case (c.Credential == "") == (c.Account == ""):
			return bad("it needs the name of a secret in credential, or a directory in account, and not both")
		case c.Credential != "" && secrets.CheckName(c.Credential) != nil:
			return bad("credential must be the name of a secret, and not a token")
		case c.Account != "" && !filepath.IsAbs(c.Account):
			return bad("account must be the absolute path of a directory")
		case c.Credential != "" && c.Address == "":
			return bad("it needs an address")
		case err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "":
			return bad("address must be an https URL with a host and nothing behind it")
		case c.Authority != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(c.Authority)):
			return bad("authority must be a certificate in PEM")
		}
	}
	return nil
}

// The actions of the catalogue.
const (
	restart   = "rollout-restart"
	scale     = "scale"
	rollback  = "rollback-replicaset"
	deletePod = "delete-pod"
	cordon    = "cordon-node"
)

// spec is what the row offers of the catalogue.
func (cfg *Config) spec() *executors.Spec {
	s := catalogue(cfg)
	if len(cfg.Actions) > 0 {
		s.Actions = slices.DeleteFunc(s.Actions, func(a executors.ActionSpec) bool { return !slices.Contains(cfg.Actions, a.Name) })
	}
	return s
}

// catalogue is the five actions with the tiers and the rollbacks of 05-c3-pillars.md section 6.2.
func catalogue(cfg *Config) *executors.Spec {
	const nothing = `{"type":"object","additionalProperties":false}`
	action := func(name, title string, tier int, undo string, target changes.TargetKind, params string) executors.ActionSpec {
		return executors.ActionSpec{Name: name, Title: title, Tier: tier, Rollback: undo, Targets: []changes.TargetKind{target}, Params: json.RawMessage(params),
			Effects: executors.Write, Deadline: time.Minute, Window: cfg.Window}
	}
	workload := changes.TargetKind(entity.Workload)
	return &executors.Spec{Actions: []executors.ActionSpec{
		action(restart, "Restart the rollout", 1, changes.Noop, workload, nothing),
		action(scale, "Scale the workload", 1, "scale back to the number of replicas that was there before", workload, fmt.Sprintf(
			`{"type":"object","properties":{"replicas":{"type":"integer","minimum":1,"maximum":%d}},"required":["replicas"],"additionalProperties":false}`, cfg.MaxReplicas)),
		action(rollback, "Roll back to the previous ReplicaSet", 2, "roll forward to the ReplicaSet that was there before", workload, nothing),
		action(deletePod, "Delete the pod", 1, changes.Noop, workload,
			`{"type":"object","properties":{"pod":{"type":"string","minLength":1,"maxLength":253,"description":"A pod of the workload."}},"required":["pod"],"additionalProperties":false}`),
		action(cordon, "Cordon the node", 2, "put the mark of the node back to what it was", "host:k8s", nothing),
	}}
}

type executor struct {
	act     *kernel.Context
	cfg     *Config
	catalog *executors.Spec
	secrets secrets.Secrets
	dialer  dialer.Dialer
	mechs   credentials.Registry
	running sync.Map // the cancel functions of the calls under way
}

// Apply registers the executor.
func Apply(c *kernel.Context, cfg *Config) error {
	x := &executor{act: c, cfg: cfg, catalog: cfg.spec(), secrets: secrets.Key.Of(c), dialer: dialer.Key.Of(c), mechs: credentials.MechanismKey.Of(c)}
	c.Go("calls that end with the row", func(std context.Context) error {
		<-std.Done()
		x.running.Range(func(_, cancel any) bool { cancel.(context.CancelFunc)(); return true })
		return nil
	})
	return executors.Key.Of(c).Register(c, Name, x)
}

// enter is the start of a call, which ends with the row too.
func (x *executor) enter(ctx context.Context) (within context.Context, leave func(), err error) {
	done, ok := x.act.Enter()
	if !ok {
		return ctx, func() {}, fmt.Errorf("remediation-executor-kubernetes after release: %w", kernel.ErrInactive)
	}
	within, cancel := context.WithCancel(ctx)
	x.running.Store(&cancel, cancel)
	leave = func() { x.running.Delete(&cancel); cancel(); done() }
	if x.act.Std().Err() != nil { // the row unloads, and may have ended the calls before this one was there
		return within, leave, kernel.ErrInactive
	}
	return within, leave, ctx.Err()
}

// ends returns the error of ctx or that of the row in place of one that either made.
func (x *executor) ends(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case x.act.Std().Err() != nil:
		return kernel.ErrInactive
	}
	return err
}

func (x *executor) Describe(ctx context.Context) (*executors.Spec, error) {
	_, leave, err := x.enter(ctx)
	defer leave()
	if err != nil {
		return nil, err
	}
	return x.catalog, nil
}
