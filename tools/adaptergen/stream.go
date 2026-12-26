// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"go/ast"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

// streamed writes both ends of each call of the contribution service of f that is a stream in both
// directions, for the adapter written by hand (ADR-041 decision 35, the addition of 2026-12-24 on a
// remote harness): the kernel sends what the call is about, and then answers each reply, in their order,
// so the plugin knows what became of one before it goes on. It returns the functions that the two ends
// call and that mapped has to write. The request has the fields <Type> and the answer, a message of the
// strings failed and text, and the reply the one field <Type>, each <Type> a message of a Go type.
func streamed(p func(string, ...any), f *descriptorpb.FileDescriptorProto) (calls []string, err error) {
	svc := f.Service[0]
	message := func(name string) *descriptorpb.DescriptorProto {
		name = name[strings.LastIndexByte(name, '.')+1:]
		if i := slices.IndexFunc(f.MessageType, func(m *descriptorpb.DescriptorProto) bool { return m.GetName() == name }); i >= 0 {
			return f.MessageType[i]
		}
		return new(descriptorpb.DescriptorProto)
	}
	for _, m := range svc.Method {
		n := m.GetName()
		if !m.GetClientStreaming() && !m.GetServerStreaming() {
			continue
		}
		in, out := message(m.GetInputType()), message(m.GetOutputType())
		if !m.GetClientStreaming() || !m.GetServerStreaming() || len(in.Field) != 2 || len(out.Field) != 1 {
			return nil, fmt.Errorf("the rpc %s.%s is no stream in both directions of a request with two fields and a reply with one", svc.GetName(), n)
		}
		about, answer, reply := message(in.Field[0].GetTypeName()).GetName(), message(in.Field[1].GetTypeName()), message(out.Field[0].GetTypeName()).GetName()
		if _, err := crossed(f, answer.GetName(), []string{"failed", "text"}, []crossing{crossings["string"], crossings["string"]}); err != nil {
			return nil, err
		}
		aboutField, answerField, replyField := camel(in.Field[0].GetName()), camel(in.Field[1].GetName()), camel(out.Field[0].GetName())
		lower := strings.ToLower(n[:1]) + n[1:]
		calls = append(calls, "wire"+about, "read"+about, "wire"+reply, "read"+reply)
		p("\n// %sReplies sends the replies of a call of %s in the plugin process. Send returns once the kernel has\n// answered the reply, with what the answer says.", lower, n)
		p("type %sReplies struct {\nmu sync.Mutex\nstream grpc.BidiStreamingServer[%sRequest, %sReply]\n}\n", lower, n, n)
		p("func (s *%sReplies) Send(v *def.%s) error {\ns.mu.Lock()\ndefer s.mu.Unlock()", lower, reply)
		p("if err := s.stream.Context().Err(); err != nil { // and once the call has ended nothing is sent\nreturn err\n}")
		p("if err := s.stream.Send(&%sReply{%s: wire%s(v)}); err != nil {\nreturn err\n}", n, replyField, reply)
		p("in, err := s.stream.Recv()\nif err != nil {\nreturn err\n}\na := in.Get%s()", answerField)
		p("for _, e := range errs() {\nif a.GetFailed() == e.name {\nreturn crossed{errors.New(a.GetText()), e.error}\n}\n}")
		p("if a == nil || a.GetFailed() != \"\" {\nreturn errors.New(\"the kernel did not take it: \" + a.GetText())\n}\nreturn nil\n}")
		p("\n// call%s makes the call %s about v through call, in the kernel process, and hands each reply to take, whose\n// error is the answer to it. The text of one that the definition does not name stays here.", n, n)
		p("func call%s(ctx context.Context, call remote.Invoker, effect uint64, v *def.%s, take func(*def.%s) error) error {", n, about, reply)
		p("streams, ok := call.(interface {\nStream(ctx context.Context, effect uint64, method string, do func(send, recv func(any) error) error) error\n})")
		p("if !ok {\nreturn errors.New(\"the call path carries no stream\")\n}")
		p("err := streams.Stream(ctx, effect, %s_%s_FullMethodName, func(send, recv func(any) error) error {", svc.GetName(), n)
		p("err := send(&%sRequest{%s: wire%s(v)})\nfor err == nil {\nout := new(%sReply)\nif err = recv(out); err != nil {\nbreak\n}", n, aboutField, about, n)
		p("x, bad := read%s(out.Get%s())\nif bad == nil {\nbad = take(x)\n}\na := new(%s)", reply, replyField, answer.GetName())
		p("if bad != nil {\na.Failed, a.Text = \"other\", \"it failed in the kernel process\"\n}")
		p("for _, e := range errs() {\nif errors.Is(bad, e.error) {\na.Failed, a.Text = e.name, bad.Error()\n}\n}")
		p("err = send(&%sRequest{%s: a})\n}\nif err == io.EOF { // the plugin has ended the call, with no error\nreturn nil\n}\nreturn err\n})\nreturn known(err)\n}", n, answerField)
	}
	return calls, nil
}

// carried says whether a field of a Go type may cross: one of an interface of the definition, such as a
// view of a run, and one of a type of the kernel stay in their process, and a message has no field for them.
func (s *scope) carried(e ast.Expr) bool {
	if a, ok := e.(*ast.ArrayType); ok {
		e = a.Elt
	}
	_, typ, _ := s.declared(e)
	_, view := typ.(*ast.InterfaceType)
	return !view && !strings.HasPrefix(typeName(e), "kernel.")
}
