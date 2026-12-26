// SPDX-License-Identifier: Apache-2.0

// Package callbacks is the remote Go test consumer of the callbacks of S3 and S5: kv, blob,
// secrets, audit, metrics and tracer, and the log of its row (ADR-064 decision 39). It is one
// plugin under the id that its main gives, so that two of them show that neither reaches
// the data of the other. python/tests/plugins/callbacks_user does the same in Python.
//
// It is an echoer. Each call makes one operation, the one of the row config, in which a
// message that is a JSON object replaces the fields that it has. A message whose "to" names
// another echoer does nothing. The reply to any other message ends with it, as echoers asks,
// so the plugin passes the suite that plugin pack runs.
package callbacks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	audit "github.com/mutex-solutions/aiops-platform/sdk/def/audit/v0"
	blob "github.com/mutex-solutions/aiops-platform/sdk/def/blob/v0"
	sd "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	echoers "github.com/mutex-solutions/aiops-platform/sdk/def/echoers/v0"
	kv "github.com/mutex-solutions/aiops-platform/sdk/def/kv/v0"
	metrics "github.com/mutex-solutions/aiops-platform/sdk/def/metrics/v0"
	secrets "github.com/mutex-solutions/aiops-platform/sdk/def/secrets/v0"
	tracer "github.com/mutex-solutions/aiops-platform/sdk/def/tracer/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

const version = "0.1.0"

// Manifest is the plugin.yaml of the plugin of id, with the three durable kinds that remote
// code may declare (ADR-064 decision 26).
func Manifest(id string) []byte {
	return []byte(`manifestVersion: "1.0"
id: ` + id + `
version: ` + version + `
title: The user of every callback
license: Apache-2.0
publisher: {id: aiops-test}
stability: experimental
scope: [process]
runtimes: [remote]
entrypoint: ./` + path.Base(id) + `
uses:
  - {key: audit, major: 0, as: need}
  - {key: blob, major: 0, as: need}
  - {key: kv, major: 0, as: need}
  - {key: metrics, major: 0, as: want}
  - {key: secrets, major: 0, as: need}
  - {key: tracer, major: 0, as: want}
provides: []
registers:
  - {key: echoers, major: 0}
hooks: []
configSchema:
  $schema: https://json-schema.org/draft/2020-12/schema
  type: object
  additionalProperties: false
  properties:
    op: {type: string}
    key: {type: string}
    value: {type: string}
    fail: {type: boolean}
durable:
  - {kind: kv}
  - {kind: blob}
  - {kind: secretScope}
requires:
  remoteProtocol: [0]
  definitions: {audit: ["0.1"], blob: ["0.2"], echoers: ["0.2"], kv: ["0.2"], metrics: ["0.1"], secrets: ["0.2"], tracer: ["0.1"]}
`)
}

// Config is the row config: the operation of a call, by default none.
type Config struct {
	Op    string `json:"op"`
	Key   string `json:"key"`
	Value string `json:"value"`
	Fail  bool   `json:"fail"` // the call ends with an error once the operation is made
}

type request struct {
	To string `json:"to"`
	Config
}

// notFound is the answer to a get of what is not there.
const notFound = "not found"

// Plugin is the plugin of id.
func Plugin(id string) kernel.Plugin {
	return plugin.Define(plugin.Spec[Config]{
		ID: id,
		Inject: []kernel.Dep{kernel.Need(echoers.Key), kernel.Need(kv.Key), kernel.Need(blob.Key), kernel.Need(secrets.Key), kernel.Need(audit.Key),
			kernel.Want(metrics.Key), kernel.Want(tracer.Key), kernel.Need(kernel.LoggerKey)},
		Registers: []kernel.AnyKey{echoers.Key},
		Durable:   sd.Spec{KV: true, Blob: true, Secrets: true},
		Apply: func(c *kernel.Context, cfg *Config) error {
			u := &user{c: c, cfg: *cfg, name: path.Base(id), metrics: metrics.For(c), tracer: tracer.For(c)}
			u.calls = u.metrics.Counter("aiops_callbacks_calls_total", "The telemetry that a call asked for.", "key")
			return echoers.Key.Of(c).Register(c, u.name, u)
		},
	})
}

type user struct {
	c       *kernel.Context
	cfg     Config
	name    string
	metrics *metrics.Handle
	tracer  *tracer.Handle
	calls   metrics.Instrument
}

func (u *user) Echo(ctx context.Context, msg string) (string, error) {
	leave, ok := u.c.Enter()
	if !ok {
		return "", kernel.ErrInactive
	}
	defer leave()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	r, text := request{Config: u.cfg}, msg
	if strings.HasPrefix(msg, "{") {
		text = ""
		if err := json.Unmarshal([]byte(msg), &r); err != nil {
			return "", err
		}
	}
	if r.To != "" && r.To != u.name {
		return "", nil
	}
	out, err := u.do(ctx, r.Config)
	if err == nil && r.Fail {
		err = errors.New("the call fails after its operation")
	}
	return out + text, err
}

func (u *user) do(ctx context.Context, r Config) (string, error) {
	switch r.Op {
	case "":
		return "", nil
	case "kv.set":
		return "", kv.Key.Of(u.c).Set(ctx, r.Key, []byte(r.Value), 0)
	case "kv.get":
		return found(kv.Key.Of(u.c).Get(ctx, r.Key))
	case "kv.delete":
		return "", kv.Key.Of(u.c).Delete(ctx, r.Key)
	case "blob.put":
		return "", blob.Key.Of(u.c).Put(ctx, r.Key, []byte(r.Value))
	case "blob.get":
		return found(blob.Key.Of(u.c).Get(ctx, r.Key))
	case "blob.delete":
		return "", blob.Key.Of(u.c).Delete(ctx, r.Key)
	case "secrets.get":
		v, err := secrets.Key.Of(u.c).Get(ctx, r.Key)
		if errors.Is(err, secrets.ErrNotFound) {
			return notFound, nil
		}
		return string(v), err
	case "audit.append":
		return "", audit.Key.Of(u.c).Append(ctx, audit.Record{Actor: "somebody", Action: r.Key, Object: r.Value, Detail: map[string]string{"by": u.name}})
	case "secrets.put":
		return u.putSecret(ctx, r)
	case "tenants.info": // the manifest does not use it
		_, err := secretsOf.Load().Callback(ctx, "tenants@0.2", "Info", nil, nil)
		if err == nil {
			return "", errors.New("the kernel answered a callback that uses does not list")
		}
		return err.Error(), nil
	case "telemetry":
		ctx, span := u.tracer.Start(ctx, "aiops_callbacks_call", tracer.Attr{Key: "key", Value: r.Key})
		u.calls.Record(ctx, 1, r.Key)
		kernel.LoggerKey.Of(u.c).For(u.c).Info("callbacks telemetry " + r.Key)
		span.End(nil)
		return "", nil
	case "past":
		return "", u.past(ctx, r)
	}
	return "", fmt.Errorf("no operation %q", r.Op)
}

func found(v []byte, ok bool, err error) (string, error) {
	if err == nil && !ok {
		return notFound, nil
	}
	return string(v), err
}

// putSecret tries to write a secret both ways, with the client, which sends nothing, and
// with a callback Put that the wire form does not have. The answer is the two refusals.
func (u *user) putSecret(ctx context.Context, r Config) (string, error) {
	client := secrets.Key.Of(u.c).Put(ctx, r.Key, []byte(r.Value))
	s := secretsOf.Load()
	_, wire := s.Callback(ctx, s.definition, "Put", []byte(r.Value), nil)
	if client == nil || wire == nil {
		return "", fmt.Errorf("a Put of a secret was taken: by the client %v, by the kernel %v", client, wire)
	}
	return fmt.Sprintf("client: %v; kernel: %v", client, wire), nil
}

// past records metrics that pass the bound of the proxy that r.Key names, value times.
func (u *user) past(ctx context.Context, r Config) error {
	n, err := strconv.Atoi(r.Value)
	if err != nil {
		return err
	}
	const long = 129 // bytes, one more than remoteValueBytes
	var observe func(i int)
	switch r.Key {
	case "series":
		m := u.metrics.Counter("aiops_callbacks_series_total", "A series for each point.", "n")
		observe = func(i int) { m.Record(ctx, 1, strconv.Itoa(i)) }
	case "keys":
		keys := strings.Split("a b c d e f g h i", " ")
		m := u.metrics.Counter("aiops_callbacks_keys_total", "One label more than remoteAttributeKeys.", keys...)
		observe = func(int) { m.Record(ctx, 1, keys...) }
	case "value":
		m := u.metrics.Counter("aiops_callbacks_value_total", "A label over remoteValueBytes.", "text")
		observe = func(int) { m.Record(ctx, 1, strings.Repeat("x", long)) }
	case "name":
		m := u.metrics.Counter("aiops_remote_dropped_total", "The series of the proxy.", "reason")
		observe = func(int) { m.Record(ctx, 1, "none") }
	case "records":
		m := u.metrics.Counter("aiops_callbacks_records_total", "One series of many points.")
		observe = func(int) { m.Record(ctx, 1) }
	default:
		return fmt.Errorf("no bound %q", r.Key)
	}
	for i := range n {
		observe(i)
	}
	return nil
}

// secretsOf is the session of the newest activation with the definition of secrets, for the
// callbacks that no client has.
var secretsOf atomic.Pointer[session]

type session struct {
	remote.Session
	definition string
}

type keepsSession struct{ remote.Adapter }

func (a keepsSession) Provide(c *kernel.Context, s remote.Session) error {
	secretsOf.Store(&session{s, a.Definition()})
	return a.Adapter.Provide(c, s)
}

// Serve is remotehost.Serve, which a main package alone may import, as it may the adapters
// (ADR-054 decisions 56 and 57).
type Serve func(ctx context.Context, p kernel.Plugin, version string, manifest []byte, adapters ...remote.Adapter) error

// Main is the main of the plugin of id, which prints its plugin.yaml when it is given the
// argument manifest (harness.Remote) and serves until an interrupt or a SIGTERM otherwise,
// with the adapter of secrets and those of the other definitions of the manifest.
func Main(id string, serve Serve, secrets remote.Adapter, others ...remote.Adapter) {
	if len(os.Args) == 2 && os.Args[1] == "manifest" {
		_, _ = os.Stdout.Write(Manifest(id))
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := serve(ctx, Plugin(id), version, Manifest(id), append(others, keepsSession{secrets})...)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, path.Base(id)+":", err)
		os.Exit(1)
	}
}
