// SPDX-License-Identifier: Apache-2.0

// Package signals maps the parse half of signals@0.1 by hand. The routes cross once, in the spec.
package signals

import (
	"cmp"
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	def "github.com/mutex-solutions/aiops-platform/sdk/def/signals/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

func (r registry) Register(c *kernel.Context, name string, i def.Ingest) error {
	if i == nil {
		return fmt.Errorf("%w: %q has no contribution", def.ErrRoute, name)
	}
	l, err := i.Routes(c.Std())
	if err = cmp.Or(err, l.Check()); err != nil {
		return err
	}
	spec := new(RegisterSpec)
	for n := range l.Routes {
		spec.Routes = append(spec.Routes, wireRoute(&l.Routes[n]))
	}
	b, err := proto.Marshal(spec)
	if err != nil { // a text that is not UTF-8
		return err
	}
	return r.s.Register(c, remote.Registration{Definition: Definition, Label: def.Label(name), Name: name, Spec: b}, i)
}

func (s server) Parse(ctx context.Context, in *ParseRequest) (*ParseReply, error) {
	t, err := s.target(ctx, Definition)
	if err != nil {
		return nil, err
	}
	raw, err := readRawGroup(in.GetRaw())
	if err != nil {
		return nil, failed(ctx, err)
	}
	p, err := t.(def.Ingest).Parse(ctx, raw)
	reply := &ParseReply{Parsed: wireParsed(p)}
	if _, bad := proto.Marshal(reply); cmp.Or(err, bad) != nil { // a text that is not UTF-8 is the contribution's error
		return nil, failed(ctx, cmp.Or(err, bad))
	}
	return reply, nil
}

func wireAuth(a *def.Auth) *Auth {
	if s, ok := a.Signature(); ok {
		return &Auth{Kind: "hmac", Signature: wireSignature(&s)}
	}
	return &Auth{Kind: "bearer"}
}

func readAuth(w *Auth) (*def.Auth, error) {
	if s, _ := readSignature(w.GetSignature()); w.GetKind() == "hmac" && s != nil {
		return new(def.HMAC(*s)), nil
	} else if w.GetKind() == "bearer" && s == nil {
		return new(def.Bearer()), nil
	}
	return new(def.Auth), nil // which RouteList.Check refuses
}

// NewIngest returns the kernel half of the registration effect, with the routes of its spec.
func NewIngest(call remote.Invoker, effect uint64, spec []byte) (def.Ingest, error) {
	s, l := new(RegisterSpec), new(def.RouteList)
	if len(spec) > 64<<10 || proto.Unmarshal(spec, s) != nil {
		return nil, fmt.Errorf("%w: the spec of the registration does not decode, or is over 64 KiB", def.ErrRoute)
	}
	for _, w := range s.Routes {
		r, _ := readRoute(w)
		l.Routes = append(l.Routes, *r)
	}
	return ingest{call, effect, l}, l.Check()
}

type ingest struct {
	call   remote.Invoker
	effect uint64
	routes *def.RouteList
}

func (x ingest) Routes(context.Context) (*def.RouteList, error) { return x.routes, nil }
func (x ingest) Parse(ctx context.Context, raw *def.RawGroup) (*def.Parsed, error) {
	in, reply := &ParseRequest{Raw: wireRawGroup(raw)}, new(ParseReply)
	if err := x.call.Invoke(ctx, x.effect, Ingest_Parse_FullMethodName, in, reply); err != nil {
		return nil, known(err)
	}
	p, err := readParsed(reply.GetParsed())
	if err = cmp.Or(err, p.Check()); err != nil { // an answer that is no list of signals is a fault of the row, and refuses no payload
		return nil, fmt.Errorf("the instance gives no list of signals: %v", err) // which matches no def.ErrPayload
	}
	return p, nil
}
