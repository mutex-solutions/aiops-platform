// SPDX-License-Identifier: Apache-2.0

// Package fleetagentapi is the row fleet-agentapi of aiops-stack: collector.v1.CollectorService,
// the three calls with which an agent registers, asks for its configuration and stops, on the
// edge listener behind the gateway (04-c3-agent-fleet-gateway.md section 3.1; ADR-068 decision
// 34). It is a mint point: it checks the token that the gateway forwards again, wants the id of
// the request to be the subject of the token, and then alone makes the handle of the tenant that
// the token names, under which it calls fleet. It holds no state and reads no table.
package fleetagentapi

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"connectrpc.com/connect"
	collectorv1 "github.com/grafana/alloy-remote-config/api/gen/proto/go/collector/v1"
	"github.com/grafana/alloy-remote-config/api/gen/proto/go/collector/v1/collectorv1connect"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/plugin"
)

// ID is the plugin id.
const ID = "aiops/fleet-agentapi"

const (
	prefix     = "/fleet"           // of the url in the configuration of every agent (04 assumption A5)
	scope      = "fleet"            // of the token that an agent asks for these calls (04 section 4.1)
	maxMessage = fleet.MaxEffective // of a request, decompressed; the answer of a larger one is resource_exhausted
)

// Config is the row config, which has none: the path, the scope and the bound are the contract
// with the agents and the gateway.
type Config struct{}

// Plugin is the row.
var Plugin = plugin.Define(plugin.Spec[Config]{
	ID: ID,
	Inject: []kernel.Dep{kernel.Need(fleet.Key), kernel.Need(tokens.Key), kernel.Need(tenants.MintKey), kernel.Need(httpdef.Key),
		kernel.Need(kernel.LoggerKey)},
	Apply: func(c *kernel.Context, _ *Config) error {
		a := api{fleet: fleet.Key.Of(c), tokens: tokens.Key.Of(c), mint: tenants.MintKey.Of(c), log: kernel.LoggerKey.Of(c).For(c)}
		_, handler := collectorv1connect.NewCollectorServiceHandler(a, connect.WithRequestGate(a.identify), connect.WithReadMaxBytes(maxMessage))
		for _, call := range []string{collectorv1connect.CollectorServiceGetConfigProcedure, collectorv1connect.CollectorServiceRegisterCollectorProcedure,
			collectorv1connect.CollectorServiceUnregisterCollectorProcedure} {
			if err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Edge, Pattern: "POST " + prefix + call, Mint: a.mint,
				Handler: http.StripPrefix(prefix, handler)}); err != nil {
				return err
			}
		}
		return nil
	},
})

type api struct {
	fleet  fleet.Fleet
	tokens tokens.Tokens
	mint   tenants.Mint
	log    *slog.Logger
}

type caller struct{}

// identify checks the token before a byte of the body is read. No tenant is named yet.
func (a api) identify(ctx context.Context, _ connect.Spec, _ connect.Peer, h http.Header) (context.Context, error) {
	scheme, raw, _ := strings.Cut(h.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || raw == "" {
		return nil, unidentified()
	}
	claims, err := a.tokens.Verify(ctx, strings.TrimSpace(raw), tokens.Audience)
	switch {
	case errors.Is(err, tokens.ErrRefused):
		a.log.DebugContext(ctx, "the token of an agent is refused", "error", err)
		return nil, unidentified()
	case err != nil:
		return nil, a.unavailable(ctx, err)
	case claims.Type != tokens.AgentType || !slices.Contains(claims.Scopes, scope):
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("the token is of no agent, or lacks the scope "+scope))
	}
	return context.WithValue(ctx, caller{}, claims), nil
}

func unidentified() error {
	err := connect.NewError(connect.CodeUnauthenticated, errors.New("the request has no token that is taken here"))
	err.Meta().Set("WWW-Authenticate", "Bearer")
	return err
}

func (a api) unavailable(ctx context.Context, err error) error {
	if ctx.Err() == nil { // or the agent left before its answer
		a.log.WarnContext(ctx, "a call of an agent cannot be answered now", "error", err)
	}
	return connect.NewError(connect.CodeUnavailable, errors.New("the fleet cannot answer now"))
}

// as returns ctx with the handle of the tenant of the agent id, which has to be that of the token.
func (a api) as(ctx context.Context, id string) (context.Context, error) {
	claims, _ := ctx.Value(caller{}).(tokens.Claims)
	if id == "" || id != claims.Subject {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("the token is of another agent"))
	}
	h, err := a.mint.Mint(claims.Tenant)
	if err != nil {
		return nil, a.unavailable(ctx, err)
	}
	return tenants.With(ctx, h), nil
}

// GetConfig is the heartbeat of the agent and its question for a configuration. On an error an
// agent goes on as it runs, so there is one only where the fleet does not know it or cannot tell;
// that it has nothing to serve is an answer with no content.
func (a api) GetConfig(ctx context.Context, r *connect.Request[collectorv1.GetConfigRequest]) (*connect.Response[collectorv1.GetConfigResponse], error) {
	ctx, err := a.as(ctx, r.Msg.GetId())
	if err != nil {
		return nil, err
	}
	served, err := a.fleet.Serve(ctx, fleet.ServeRequest{AgentID: r.Msg.GetId(), Hash: r.Msg.GetHash(), LocalAttributes: r.Msg.GetLocalAttributes(),
		Status: status(r.Msg.GetRemoteConfigStatus()), EffectiveConfig: loaded(r.Msg.GetEffectiveConfig())})
	if err != nil {
		return nil, a.failed(ctx, err)
	}
	return connect.NewResponse(&collectorv1.GetConfigResponse{NotModified: served.NotModified, Hash: served.Hash, Content: served.Content}), nil
}

// status is the state that the agent reports, nil for none and for one that no version of the
// protocol has yet.
func status(s *collectorv1.RemoteConfigStatus) *fleet.ConfigStatus {
	state, known := map[collectorv1.RemoteConfigStatuses]fleet.ConfigState{
		collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_UNSET:    fleet.ConfigUnset,
		collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_APPLIED:  fleet.ConfigApplied,
		collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_APPLYING: fleet.ConfigApplying,
		collectorv1.RemoteConfigStatuses_RemoteConfigStatuses_FAILED:   fleet.ConfigFailed,
	}[s.GetStatus()]
	if s == nil || !known {
		return nil
	}
	return &fleet.ConfigStatus{State: state, Error: s.GetErrorMessage()}
}

// loaded is what the agent runs, nil where it did not say. An agent of one file sends one entry
// under the empty name; the files of another one follow each other in the order of their names.
func loaded(c *collectorv1.EffectiveConfig) []byte {
	files := c.GetConfigMap().GetConfigMap()
	if len(files) == 0 {
		return nil
	}
	out := []byte{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		out = append(out, files[name].GetBody()...)
	}
	return out
}

// RegisterCollector succeeds for every agent with a token while fleet lives, an outage of the
// database included: an agent whose registration fails polls no more until it is restarted.
func (a api) RegisterCollector(ctx context.Context, r *connect.Request[collectorv1.RegisterCollectorRequest]) (*connect.Response[collectorv1.RegisterCollectorResponse], error) {
	ctx, err := a.as(ctx, r.Msg.GetId())
	if err != nil {
		return nil, err
	}
	if err := a.fleet.Started(ctx, r.Msg.GetId(), r.Msg.GetName(), r.Msg.GetLocalAttributes()); err != nil {
		return nil, a.failed(ctx, err)
	}
	return connect.NewResponse(&collectorv1.RegisterCollectorResponse{}), nil
}

// UnregisterCollector says that the agent stops. It stays in the inventory.
func (a api) UnregisterCollector(ctx context.Context, r *connect.Request[collectorv1.UnregisterCollectorRequest]) (*connect.Response[collectorv1.UnregisterCollectorResponse], error) {
	ctx, err := a.as(ctx, r.Msg.GetId())
	if err != nil {
		return nil, err
	}
	if err := a.fleet.Stopped(ctx, r.Msg.GetId()); err != nil {
		return nil, a.failed(ctx, err)
	}
	return connect.NewResponse(&collectorv1.UnregisterCollectorResponse{}), nil
}

// failed is the answer for an error of fleet. The agent writes it into its log and reports it
// back as the state of its configuration, so it says no more than the agent may know.
func (a api) failed(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, fleet.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("the fleet has no such agent"))
	case errors.Is(err, fleet.ErrRevoked):
		return connect.NewError(connect.CodePermissionDenied, errors.New("the agent is revoked"))
	case errors.Is(err, fleet.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the request is not one that an agent makes"))
	}
	return a.unavailable(ctx, err)
}
