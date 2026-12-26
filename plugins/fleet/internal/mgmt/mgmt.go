// SPDX-License-Identifier: Apache-2.0

// Package mgmt is the management API of the row fleet: the service aiops.fleet.v1 on the public
// listener of the api role (04-c3-agent-fleet-gateway.md section 3.2 mgmt; ADR-068 decision 35).
// Each method is a route with a permission of its own, which http-server checked before the
// handler runs, and is for the tenant of its caller. A token that a method makes is in its answer
// and in nothing else that the kernel writes.
package mgmt

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"time"

	"connectrpc.com/connect"

	fleet "github.com/mutex-solutions/aiops-platform/sdk/def/fleet/v0"
	fleettemplates "github.com/mutex-solutions/aiops-platform/sdk/def/fleettemplates/v0"
	httpdef "github.com/mutex-solutions/aiops-platform/sdk/def/http/v0"
	tenants "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0"
	tokens "github.com/mutex-solutions/aiops-platform/sdk/def/tokens/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	fleetv1 "github.com/mutex-solutions/aiops-platform/sdk/remote/api/fleet/v1"
)

// maxRequest is the size of the largest request: a features document in JSON inside JSON, where
// each byte may take two, and more than the rest of any request.
const maxRequest = 2*fleettemplates.MaxDocument + 64<<10

type api struct {
	fleet  fleet.Fleet
	tokens tokens.Tokens
	log    *slog.Logger
}

var _ fleetv1.FleetServiceServer = api{}

// Serve registers the routes of the API over f as effects of c. A role whose http-server has no
// public listener serves none of them.
func Serve(c *kernel.Context, f fleet.Fleet) error {
	a := api{f, tokens.Key.Of(c), kernel.LoggerKey.Of(c).For(c)}
	const view, write = tenants.FleetView, tenants.FleetWrite
	return errors.Join(
		serve(c, a.log, fleetv1.FleetService_ListAgents_FullMethodName, view, a.ListAgents),
		serve(c, a.log, fleetv1.FleetService_GetAgent_FullMethodName, view, a.GetAgent),
		serve(c, a.log, fleetv1.FleetService_RevokeAgent_FullMethodName, write, a.RevokeAgent),
		serve(c, a.log, fleetv1.FleetService_PutPipeline_FullMethodName, write, a.PutPipeline),
		serve(c, a.log, fleetv1.FleetService_ListPipelines_FullMethodName, view, a.ListPipelines),
		serve(c, a.log, fleetv1.FleetService_ListRevisions_FullMethodName, view, a.ListRevisions),
		serve(c, a.log, fleetv1.FleetService_RestoreRevision_FullMethodName, write, a.RestoreRevision),
		serve(c, a.log, fleetv1.FleetService_CreateBootstrapToken_FullMethodName, write, a.CreateBootstrapToken),
		serve(c, a.log, fleetv1.FleetService_RevokeBootstrapToken_FullMethodName, write, a.RevokeBootstrapToken),
		serve(c, a.log, fleetv1.FleetService_CreateServiceToken_FullMethodName, write, a.CreateServiceToken),
		serve(c, a.log, fleetv1.FleetService_RevokeServiceToken_FullMethodName, write, a.RevokeServiceToken),
	)
}

func serve[In, Out any](c *kernel.Context, log *slog.Logger, method string, p tenants.Permission, fn func(context.Context, *In) (*Out, error)) error {
	h := connect.NewUnaryHandler(method, func(ctx context.Context, r *connect.Request[In]) (*connect.Response[Out], error) {
		out, err := fn(ctx, r.Msg)
		if err != nil {
			return nil, refusal(ctx, log, method, err)
		}
		answer := connect.NewResponse(out)
		answer.Header().Set("Cache-Control", "no-store")
		return answer, nil
	}, connect.WithReadMaxBytes(maxRequest))
	err := httpdef.Key.Of(c).Handle(c, httpdef.Route{Listener: httpdef.Public, Pattern: "POST " + method, Permission: p, Handler: h})
	if errors.Is(err, httpdef.ErrListener) {
		return nil
	}
	return err
}

// code is that of an error that a caller can do something about, and connect.CodeInternal for any
// other.
func code(err error) connect.Code {
	is := func(of ...error) bool {
		return slices.ContainsFunc(of, func(e error) bool { return errors.Is(err, e) })
	}
	switch {
	case is(fleet.ErrRefused, tokens.ErrSuspended, tokens.ErrDenylistFull):
		return connect.CodeFailedPrecondition
	case is(fleet.ErrInvalid, fleettemplates.ErrDocument, tokens.ErrInvalid, tokens.ErrScope):
		return connect.CodeInvalidArgument
	case is(fleet.ErrNotFound, fleet.ErrNoRevision, tokens.ErrNotFound):
		return connect.CodeNotFound
	case is(tokens.ErrNoKey, kernel.ErrInactive):
		return connect.CodeUnavailable
	case is(context.Canceled):
		return connect.CodeCanceled
	case is(context.DeadlineExceeded):
		return connect.CodeDeadlineExceeded
	}
	return connect.CodeInternal
}

// refusal is err for the caller. One that the caller can do nothing about is for the log.
func refusal(ctx context.Context, log *slog.Logger, method string, err error) error {
	if c := code(err); c != connect.CodeInternal {
		return connect.NewError(c, err)
	}
	log.ErrorContext(ctx, "a call of the management API failed", "method", method, "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("the call failed, and the log of the kernel says why"))
}

func (a api) ListAgents(ctx context.Context, r *fleetv1.ListAgentsRequest) (*fleetv1.ListAgentsReply, error) {
	q := fleet.AgentQuery{After: r.GetPageToken(), Limit: cmp.Or(int(r.GetPageSize()), 100)}
	page, err := a.fleet.Agents(ctx, q)
	if err != nil {
		return nil, err
	}
	out := &fleetv1.ListAgentsReply{}
	for _, x := range page {
		out.Agents = append(out.Agents, agent(x))
	}
	if len(page) == q.Limit {
		out.NextPageToken = page[len(page)-1].ID
	}
	return out, nil
}

func (a api) GetAgent(ctx context.Context, r *fleetv1.GetAgentRequest) (*fleetv1.GetAgentReply, error) {
	var got []fleet.Agent
	var err error
	if r.GetId() != "" { // which asks for a page
		got, err = a.fleet.Agents(ctx, fleet.AgentQuery{ID: r.GetId()})
	}
	if err != nil {
		return nil, err
	}
	if len(got) == 0 {
		return nil, fmt.Errorf("%w: %q", fleet.ErrNotFound, r.GetId())
	}
	c, err := a.tokens.Client(ctx, r.GetId())
	if err != nil && !errors.Is(err, tokens.ErrNotFound) { // an enrolment that was cut off has none
		return nil, err
	}
	out := &fleetv1.GetAgentReply{Agent: agent(got[0]), Pods: int32(c.Pods)}
	for _, l := range c.Lines {
		out.Lines = append(out.Lines, &fleetv1.SecretLine{Number: int32(l.N), IssuedAt: text(l.Secret.Issued), LastUsedAt: text(l.Secret.Used),
			Rotating: !l.Newer.Issued.IsZero(), NewerIssuedAt: text(l.Newer.Issued), NewerLastUsedAt: text(l.Newer.Used)})
	}
	return out, nil
}

// RevokeAgent ends the agent in fleet first, so that no enrolment matches it, and then its
// secrets, a pending one included (tokens.Revoke). Both do nothing the second time, so a caller
// that got an error between the two calls again.
func (a api) RevokeAgent(ctx context.Context, r *fleetv1.RevokeAgentRequest) (*fleetv1.RevokeAgentReply, error) {
	if r.GetLine() != 0 {
		return &fleetv1.RevokeAgentReply{}, a.tokens.Retire(ctx, r.GetId(), int(r.GetLine()), r.GetOlder())
	}
	if r.GetOlder() {
		return nil, fmt.Errorf("%w: the older secret is that of a line", fleet.ErrInvalid)
	}
	if err := a.fleet.Revoke(ctx, r.GetId()); err != nil {
		return nil, err
	}
	return &fleetv1.RevokeAgentReply{}, a.tokens.Revoke(ctx, r.GetId())
}

func (a api) PutPipeline(ctx context.Context, r *fleetv1.PutPipelineRequest) (*fleetv1.PutPipelineReply, error) {
	made, err := a.fleet.PutPipeline(ctx, fleet.Pipeline{Document: []byte(r.GetDocument()), Disabled: r.GetDisabled()}, r.GetValidateOnly())
	if err != nil {
		return nil, err
	}
	p, err := pipeline(made)
	return &fleetv1.PutPipelineReply{Pipeline: p}, err
}

func (a api) ListPipelines(ctx context.Context, _ *fleetv1.ListPipelinesRequest) (*fleetv1.ListPipelinesReply, error) {
	all, err := a.fleet.Pipelines(ctx)
	if err != nil {
		return nil, err
	}
	out, err := pipelines(all)
	return &fleetv1.ListPipelinesReply{Pipelines: out}, err
}

func (a api) ListRevisions(ctx context.Context, r *fleetv1.ListRevisionsRequest) (*fleetv1.ListRevisionsReply, error) {
	all, err := a.fleet.Revisions(ctx, r.GetName(), int(r.GetBefore()), cmp.Or(int(r.GetPageSize()), 20))
	if err != nil {
		return nil, err
	}
	out, err := pipelines(all)
	return &fleetv1.ListRevisionsReply{Revisions: out}, err
}

func (a api) RestoreRevision(ctx context.Context, r *fleetv1.RestoreRevisionRequest) (*fleetv1.RestoreRevisionReply, error) {
	made, err := a.fleet.Restore(ctx, r.GetName(), int(r.GetRevision()), r.GetValidateOnly())
	if err != nil {
		return nil, err
	}
	p, err := pipeline(made)
	return &fleetv1.RestoreRevisionReply{Pipeline: p}, err
}

func (a api) CreateBootstrapToken(ctx context.Context, r *fleetv1.CreateBootstrapTokenRequest) (*fleetv1.CreateBootstrapTokenReply, error) {
	s := tokens.BootstrapSpec{MaxUses: int(r.GetMaxUses()), Attributes: r.GetAttributes()}
	var err error
	if s.TTL, err = span(r.GetTtlSeconds()); err != nil {
		return nil, err
	}
	if r.GetCidr() != "" {
		if s.CIDR, err = netip.ParsePrefix(r.GetCidr()); err != nil {
			return nil, fmt.Errorf("%w: %w", tokens.ErrInvalid, err)
		}
	}
	// As the enrolment will: a token whose attributes it refuses would be of no use.
	if err := (fleet.EnrolFacts{Kind: fleet.Host, Attributes: s.Attributes}).Check(); err != nil {
		return nil, err
	}
	made, secret, err := a.tokens.CreateBootstrap(ctx, s)
	if err != nil {
		return nil, err
	}
	return &fleetv1.CreateBootstrapTokenReply{Id: made.ID, Token: secret, ExpiresAt: text(made.Expires)}, nil
}

func (a api) RevokeBootstrapToken(ctx context.Context, r *fleetv1.RevokeBootstrapTokenRequest) (*fleetv1.RevokeBootstrapTokenReply, error) {
	return &fleetv1.RevokeBootstrapTokenReply{}, a.tokens.RevokeBootstrap(ctx, r.GetId())
}

func (a api) CreateServiceToken(ctx context.Context, r *fleetv1.CreateServiceTokenRequest) (*fleetv1.CreateServiceTokenReply, error) {
	life, err := span(r.GetLifeSeconds())
	if err != nil {
		return nil, err
	}
	made, secret, err := a.tokens.MintService(ctx, tokens.ServiceSpec{Name: r.GetName(), Scopes: r.GetScopes(), Life: life})
	if err != nil {
		return nil, err
	}
	return &fleetv1.CreateServiceTokenReply{Id: made.ID, Token: secret, ExpiresAt: text(made.Expires)}, nil
}

func (a api) RevokeServiceToken(ctx context.Context, r *fleetv1.RevokeServiceTokenRequest) (*fleetv1.RevokeServiceTokenReply, error) {
	return &fleetv1.RevokeServiceTokenReply{}, a.tokens.RevokeService(ctx, r.GetId())
}

func agent(a fleet.Agent) *fleetv1.Agent {
	f := a.Facts
	return &fleetv1.Agent{Id: a.ID, Entity: a.Entity.String(), Kind: string(f.Kind), Name: a.Name, Revoked: a.Revoked, Inactive: a.Inactive, EnrolledAt: text(a.EnrolledAt),
		LastSeen: text(a.LastSeen), Version: a.Version, ConfigState: string(a.Config.State), ConfigError: a.Config.Error, Withheld: a.Withheld, ServedHash: a.ServedHash,
		RemoteAttributes: a.RemoteAttributes, LocalAttributes: a.LocalAttributes, Facts: &fleetv1.Facts{Hostname: f.Hostname, MachineId: f.MachineID, Os: f.OS, Arch: f.Arch,
			Distro: f.Distro, Kernel: f.Kernel, ClusterName: f.ClusterName, PodCount: int32(f.PodCount)}}
}

func pipeline(r fleet.Revision) (*fleetv1.Pipeline, error) {
	doc, err := json.Marshal(r.Document)
	return &fleetv1.Pipeline{Name: r.Pipeline, Revision: int32(r.Number), Disabled: r.Disabled, Author: r.Author, PublishedAt: text(r.At), Parsed: int32(r.Parsed), Document: string(doc), Operation: r.Operation}, err
}

func pipelines(all []fleet.Revision) (out []*fleetv1.Pipeline, err error) {
	for _, r := range all {
		p, bad := pipeline(r)
		out, err = append(out, p), errors.Join(err, bad)
	}
	return out, err
}

// text is t in the form of the API, "" for none.
func text(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// span is a number of seconds as a time that fits in one.
func span(seconds int64) (time.Duration, error) {
	if seconds < 0 || seconds > int64(100*365*24*time.Hour/time.Second) {
		return 0, fmt.Errorf("%w: a life of %d seconds", tokens.ErrInvalid, seconds)
	}
	return time.Duration(seconds) * time.Second, nil
}
