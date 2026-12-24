package main

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
)

// definitionOf reads, for the proto f of a definition, sdk/def/<name>/v<N>/<name>.proto,
// the definition.yaml beside it and the Go files of its package under root that the go
// tool builds, as go/build lists them with the tags of every build of the repository,
// those of plugingen.BuildFlags (ADR-020 decision 27): no test file, no file whose name
// starts with _ or ., and none that a constraint leaves out under those tags.
func definitionOf(root string, f *descriptorpb.FileDescriptorProto) (plugingen.Definition, []*ast.File, error) {
	dir := filepath.Join(root, filepath.FromSlash(path.Dir(f.GetName())))
	src, err := os.ReadFile(filepath.Join(dir, "definition.yaml"))
	if err != nil {
		return plugingen.Definition{}, nil, err
	}
	d, err := plugingen.ParseDefinition(mp+"/"+path.Dir(f.GetName()), src)
	if err != nil {
		return d, nil, err
	}
	ctx := build.Default
	for _, flag := range plugingen.BuildFlags {
		if tags, ok := strings.CutPrefix(flag, "-tags="); ok {
			ctx.BuildTags = append(slices.Clip(ctx.BuildTags), strings.Split(tags, ",")...)
		}
	}
	p, err := ctx.ImportDir(dir, 0)
	if err != nil {
		return d, nil, err
	}
	var files []*ast.File
	for _, n := range append(p.GoFiles, p.CgoFiles...) {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if err != nil {
			return d, nil, err
		}
		files = append(files, file)
	}
	return d, files, nil
}

// rpc is a method of the contribution interface with the call of the service that
// stands for it: the Go names of the parameters after the context and the proto names
// of its fields, and as many results before the error as the reply has fields, each
// field with the Go name that protoc-gen-go gives it (goNamesOf).
type rpc struct {
	name           string
	params, fields []string
	results        []string // the fields of the reply
	in, out        []string // the Go names of fields and of results, in their order
}

// reserved are the names that the adapter writes beside the parameters of a method, the
// builtins that it calls or returns among them. The kernel half also writes the request,
// the reply and the full name of the method, which method refuses as a parameter too.
var reserved = []string{"ctx", "x", "t", "s", "in", "reply", "err", "def", "remote", "kernel", "grpc", "context", "new", "nil"}

// declared are the names of the package of the adapter that the service and its messages
// do not give it: the types that the adapter declares, the packages that it and the glue
// import, and those that the file of protoc-gen-go imports, at the pin of the root
// module. The file of protoc-gen-go also declares names of the proto's own, each
// file_<path>_proto_ followed by rawDesc, rawDescOnce, rawDescData, rawDescGZIP,
// msgTypes, goTypes, depIdxs or init, <path> the path of the proto with each '/' and '.'
// as '_' (fileVarName). The kernel half is a type named as the service with a lower-case
// first letter, so that name may be none of them, nor start as the names of the file, nor
// be call or effect, the parameters of its constructor, whose body names the type.
var declared = []string{"adapter", "registry", "server", "context", "grpc", "def", "kernel", "remote", "protoreflect", "protoimpl", "reflect", "sync", "unsafe"}

// adapter writes zz_adapter.go of the definition d, marked contrib, whose proto is f and
// whose package is files (ADR-063 decisions 13 and 44; ADR-041 decision 35, addition of
// 2026-11-30, answers 1 and 11). It supports what the toy registries use and nothing more
// (08-profiles-roadmap-adrs.md:680): a proto3 file in the package aiops.def.<name>.v<N> of
// its path (answer 1); one service named as the contribution interface, and not, with a
// lower-case first letter, as a name that the package of the adapter declares or imports
// (declared), nor as one that starts as the file-level names of protoc-gen-go,
// file_<path>_proto_, a predeclared name of Go or init, nor call or effect, the parameters
// of New<Service>, the constructor of the kernel half, nor such that New<Service> is the
// name of one of its messages; a unary call per method, each message <Method>Request or
// <Method>Reply of an rpc, with no nested message, enum or oneof and no enum beside them,
// and with a plain string field per parameter after the context or result before the
// error, named in snake case, the one unnamed result `result`, and numbered from 1 in the
// order of the Go signature (ADR-041 decision 35, addition of 2026-12-01, Q29 (a)), by
// their numbers and not in the order of their declaration (addition of 2026-12-04), none
// named _ or as a name that the adapter writes, none of a result a keyword of Go, which
// the handler declares, and none with the Go name ProtoReflect; a registry Registry whose
// Register takes a name and the contribution, an Inventory and dispatch methods, every
// method exported, each dispatch method with strings and an error as its results; the key
// Key, a var of kernel.NewKey[Registry]; and the ledger label, func
// Label(string) string. It names each field and its getter as protoc-gen-go does, in
// the order in which its message declares the fields (goNamesOf), and names
// <Method>Request and <Method>Reply as the glue does, which
// refuses, before the adapter is written, a message that protoc-gen-go names otherwise,
// as Echo2xRequest or Get_echoRequest, and a service with a lower-case first letter.
// Each half checks the strings of the message that it sends with remote.ValidUTF8, since
// the encoder of the transport refuses one that is not valid UTF-8 with INTERNAL: the
// kernel half returns the error with no call, and the handler answers it as the
// contribution's own error (ADR-041 decision 10, its note of 2026-12-02).
func adapter(f *descriptorpb.FileDescriptorProto, d plugingen.Definition, files []*ast.File) ([]byte, error) {
	where := f.GetName() + ": "
	dir := path.Dir(f.GetName())
	pkg := "aiops.def." + path.Base(path.Dir(dir)) + "." + path.Base(dir)
	switch {
	case d.Remote != "contrib":
		return nil, fmt.Errorf("%sthe definition is marked remote %q; the generator writes the adapter of a definition marked contrib (ADR-063 decision 13)", where, d.Remote)
	case f.GetSyntax() != "proto3":
		return nil, fmt.Errorf("%sis written in %s; the proto of a definition is proto3, the toys' set", where, cmp.Or(f.GetSyntax(), "proto2"))
	case f.GetPackage() != pkg:
		return nil, fmt.Errorf("%sdeclares the package %s, where its path gives %s, a namespace of the definition's own (ADR-041 decision 35, addition of 2026-11-30, answer 1)", where, f.GetPackage(), pkg)
	case len(f.Dependency) > 0:
		return nil, fmt.Errorf("%simports %s; the proto of a definition imports nothing (ADR-063 decision 44)", where, strings.Join(f.Dependency, ", "))
	case len(f.Service) != 1:
		return nil, fmt.Errorf("%sdeclares %d services; the proto of a definition declares one, named as its contribution interface", where, len(f.Service))
	case len(f.EnumType) > 0:
		return nil, fmt.Errorf("%sdeclares the enum %s, outside the toys' set", where, f.EnumType[0].GetName())
	}
	s := f.Service[0]
	iface, registry := interfaceOf(files, s.GetName()), interfaceOf(files, "Registry")
	key, label := topLevel(files, "Key"), topLevel(files, "Label")
	file := "file_" + strings.NewReplacer("/", "_", ".", "_").Replace(f.GetName()) + "_"
	switch lower := strings.ToLower(s.GetName()[:1]) + s.GetName()[1:]; {
	case slices.Contains(declared, lower):
		return nil, fmt.Errorf("%sthe service %s names the kernel half %s, a name that the package of the adapter declares or imports", where, s.GetName(), lower)
	case strings.HasPrefix(lower, file):
		return nil, fmt.Errorf("%sthe service %s names the kernel half %s, which starts as the file-level names %s that protoc-gen-go declares for its proto", where, s.GetName(), lower, file)
	case types.Universe.Lookup(lower) != nil || lower == "init":
		return nil, fmt.Errorf("%sthe service %s names the kernel half %s, which is predeclared in Go or is init", where, s.GetName(), lower)
	case lower == "call" || lower == "effect":
		return nil, fmt.Errorf("%sthe service %s names the kernel half %s, which is a parameter of New%s, its constructor, whose body names the type", where, s.GetName(), lower, s.GetName())
	case iface == nil:
		return nil, fmt.Errorf("%sthe definition package declares no interface %s, the name of the service", where, s.GetName())
	case registry == nil || key == nil || label == nil:
		return nil, fmt.Errorf("%sthe definition package declares no interface Registry, no key Key or no func Label", where)
	case !isKey(key):
		return nil, fmt.Errorf("%sthe key Key is not a var of kernel.NewKey[Registry], which the adapter provides with the registry", where)
	case !isLabel(label):
		return nil, fmt.Errorf("%sthe func Label is not func Label(string) string, which the adapter calls with the name of a registration", where)
	}
	msgs := map[string]*descriptorpb.DescriptorProto{}
	for _, m := range f.MessageType {
		msgs["."+f.GetPackage()+"."+m.GetName()] = m
	}
	methods := map[string]*ast.FuncType{}
	for _, m := range iface.Methods.List {
		ft, ok := m.Type.(*ast.FuncType)
		if !ok {
			return nil, fmt.Errorf("%sthe interface %s embeds another; the toys' set has methods only", where, s.GetName())
		}
		methods[m.Names[0].Name] = ft
	}
	var rpcs []rpc
	for _, m := range s.Method {
		n := m.GetName()
		gm := methods[n]
		delete(methods, n)
		var r rpc
		var err error
		switch {
		case gm == nil:
			err = fmt.Errorf("the rpc %s.%s has no method %s in the interface %s", s.GetName(), n, n, s.GetName())
		case m.GetClientStreaming() || m.GetServerStreaming():
			err = fmt.Errorf("the rpc %s.%s is a stream; a contribution method is a unary call", s.GetName(), n)
		case m.GetInputType() != "."+f.GetPackage()+"."+n+"Request" || m.GetOutputType() != "."+f.GetPackage()+"."+n+"Reply":
			err = fmt.Errorf("the rpc %s.%s takes %s and returns %s, not %sRequest and %sReply", s.GetName(), n, m.GetInputType(), m.GetOutputType(), n, n)
		default:
			r, err = method(s.GetName(), n, gm, msgs[m.GetInputType()], msgs[m.GetOutputType()])
		}
		if err != nil {
			return nil, fmt.Errorf("%s%w", where, err)
		}
		rpcs = append(rpcs, r)
	}
	if len(methods) > 0 {
		return nil, fmt.Errorf("%sthe method %s of the interface %s has no rpc in the service", where, slices.Sorted(maps.Keys(methods))[0], s.GetName())
	}
	for _, m := range f.MessageType {
		n := m.GetName()
		switch {
		case !slices.ContainsFunc(rpcs, func(r rpc) bool { return n == r.name+"Request" || n == r.name+"Reply" }):
			return nil, fmt.Errorf("%sdeclares the message %s, which is no <Method>Request or <Method>Reply of an rpc, outside the toys' set", where, n)
		case len(m.NestedType) > 0 || len(m.EnumType) > 0:
			return nil, fmt.Errorf("%sthe message %s declares a nested message or enum, outside the toys' set", where, n)
		case n == "New"+s.GetName():
			return nil, fmt.Errorf("%sthe service %s names the constructor of the kernel half %s, which is the name of a message of its proto", where, s.GetName(), n)
		}
	}
	stubs, err := dispatch(registry, s.GetName())
	if err != nil {
		return nil, fmt.Errorf("%s%w", where, err)
	}
	src := write(f, d, s.GetName(), rpcs, stubs)
	out, err := format.Source(src)
	if err != nil {
		return nil, fmt.Errorf("%sthe adapter does not parse: %w\n%s", where, err, src)
	}
	return out, nil
}

// interfaceOf finds the interface type name among files.
func interfaceOf(files []*ast.File, name string) *ast.InterfaceType {
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, sp := range g.Specs {
				if t, ok := sp.(*ast.TypeSpec); ok && t.Name.Name == name {
					it, _ := t.Type.(*ast.InterfaceType)
					return it
				}
			}
		}
	}
	return nil
}

// topLevel is the declaration of name at the top level of files, a *ast.FuncDecl or the
// *ast.ValueSpec of a var or a const, or nil.
func topLevel(files []*ast.File, name string) ast.Node {
	for _, f := range files {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.Name == name {
					return d
				}
			case *ast.GenDecl:
				for _, sp := range d.Specs {
					if v, ok := sp.(*ast.ValueSpec); ok && slices.ContainsFunc(v.Names, func(i *ast.Ident) bool { return i.Name == name }) {
						return v
					}
				}
			}
		}
	}
	return nil
}

// isKey reports whether n is var Key = kernel.NewKey[Registry](...), with no type of its
// own, whose Provide takes the registry.
func isKey(n ast.Node) bool {
	v, ok := n.(*ast.ValueSpec)
	if !ok || len(v.Names) != 1 || v.Type != nil || len(v.Values) != 1 {
		return false
	}
	call, ok := v.Values[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	ix, ok := call.Fun.(*ast.IndexExpr)
	return ok && isType(ix.X, "kernel", "NewKey") && isType(ix.Index, "", "Registry")
}

// isLabel reports whether n is func Label(string) string, of one parameter and one
// result, with no type parameter.
func isLabel(n ast.Node) bool {
	d, ok := n.(*ast.FuncDecl)
	if !ok || d.Type.TypeParams != nil {
		return false
	}
	one := func(l *ast.FieldList) bool {
		return l != nil && len(l.List) == 1 && len(l.List[0].Names) <= 1 && isType(l.List[0].Type, "", "string")
	}
	return one(d.Type.Params) && one(d.Type.Results)
}

// method reads the Go method name of the contribution interface svc, of type ft, against
// the messages of its call. It reads the parameters and the results by name, a group of
// several names as that many, so that one context comes first and each parameter after
// it is a named string.
func method(svc, name string, ft *ast.FuncType, in, out *descriptorpb.DescriptorProto) (rpc, error) {
	r := rpc{name: name}
	type named struct {
		name string // "" when the signature leaves it unnamed
		typ  ast.Expr
	}
	byName := func(l *ast.FieldList) []named {
		var ns []named
		for _, f := range l.List {
			if len(f.Names) == 0 {
				ns = append(ns, named{"", f.Type})
			}
			for _, n := range f.Names {
				ns = append(ns, named{n.Name, f.Type})
			}
		}
		return ns
	}
	params := byName(ft.Params)
	if len(params) == 0 || !isType(params[0].typ, "context", "Context") {
		return r, fmt.Errorf("the method %s does not take the caller's context first", name)
	}
	for _, p := range params[1:] {
		switch {
		case !isType(p.typ, "", "string") || p.name == "":
			return r, fmt.Errorf("the method %s takes a parameter outside the toys' set, a named string", name)
		case p.name == "_":
			return r, fmt.Errorf("the method %s names a parameter _, which the kernel half passes on as a value", name)
		case slices.Contains(append(reserved, name+"Request", name+"Reply", svc+"_"+name+"_FullMethodName"), p.name):
			return r, fmt.Errorf("the method %s names a parameter %s, a name that the adapter writes", name, p.name)
		}
		r.params, r.fields = append(r.params, p.name), append(r.fields, snake(p.name))
	}
	var results []named
	if ft.Results != nil {
		results = byName(ft.Results)
	}
	if len(results) == 0 || !isType(results[len(results)-1].typ, "", "error") {
		return r, fmt.Errorf("the method %s does not return an error last", name)
	}
	for i, res := range results[:len(results)-1] {
		field := snake(res.name)
		switch {
		case !isType(res.typ, "", "string"):
			return r, fmt.Errorf("the method %s returns a type outside the toys' set, a string", name)
		case res.name == "_":
			return r, fmt.Errorf("the method %s names a result _, which the handler declares and sets in the reply", name)
		case token.IsKeyword(field):
			return r, fmt.Errorf("the method %s names a result %s, whose field %s is a keyword of Go, which the handler cannot declare", name, res.name, field)
		case slices.Contains(reserved, field):
			return r, fmt.Errorf("the method %s names a result %s, whose field %s is a name that the adapter writes", name, res.name, field)
		case res.name == "" && len(results) == 2:
			field = "result"
		case res.name == "":
			field = fmt.Sprintf("result_%d", i+1)
		}
		r.results = append(r.results, field)
	}
	for _, f := range append(slices.Clone(r.fields), r.results...) {
		if camel(f) == "ProtoReflect" {
			return r, fmt.Errorf("the method %s gives a message the field %s, whose Go name ProtoReflect protoc-gen-go also gives a method of the message", name, f)
		}
	}
	if err := fields(in, r.fields); err != nil {
		return r, fmt.Errorf("%sRequest: %w", name, err)
	}
	if err := fields(out, r.results); err != nil {
		return r, fmt.Errorf("%sReply: %w", name, err)
	}
	r.in, r.out = goNamesOf(in, r.fields), goNamesOf(out, r.results)
	return r, nil
}

// fields checks that m holds the string fields names, in that order and numbered from 1
// in that order, and no other (ADR-041 decision 35, addition of 2026-12-01, Q29 (a)). It
// reads them sorted by number, and not in the order in which the proto declares them (the
// owner answers of 2026-12-04 on group 1, under decision 35).
func fields(m *descriptorpb.DescriptorProto, names []string) error {
	if m == nil {
		return fmt.Errorf("no such message in the proto")
	}
	byNumber := slices.SortedFunc(slices.Values(m.Field), func(a, b *descriptorpb.FieldDescriptorProto) int {
		return cmp.Compare(a.GetNumber(), b.GetNumber())
	})
	var got []string
	for _, fd := range byNumber {
		if fd.OneofIndex != nil { // a proto3 optional field is in a oneof of its own
			return fmt.Errorf("the field %s is in a oneof or optional, outside the toys' set", fd.GetName())
		}
		if fd.GetType() != descriptorpb.FieldDescriptorProto_TYPE_STRING || fd.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
			return fmt.Errorf("the field %s is not a string, the one field type of the toys' set", fd.GetName())
		}
		got = append(got, fd.GetName())
	}
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(names))) {
		return fmt.Errorf("the fields are %q, and the Go method gives %q", got, names)
	}
	for i, name := range names {
		if fd := byNumber[slices.Index(got, name)]; fd.GetNumber() != int32(i+1) {
			return fmt.Errorf("the field %s is number %d, and the order of the Go signature gives it %d", name, fd.GetNumber(), i+1)
		}
	}
	return nil
}

// isType reports whether e is the type pkg.name, or name for a predeclared one.
func isType(e ast.Expr, pkg, name string) bool {
	if pkg == "" {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == name
	}
	s, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := s.X.(*ast.Ident)
	return ok && x.Name == pkg && s.Sel.Name == name
}

// dispatch checks the registry and returns the methods that the plugin half answers with
// remote.ErrNotOffered (answer 11): every method but Register, which takes the caller's
// kernel context, a name and the contribution, and Inventory. Every method is exported,
// since the registry of the adapter, which implements the interface, is a type of another
// package. A dispatch method returns strings and an error, whose zero values the plugin
// half writes.
func dispatch(registry *ast.InterfaceType, contribution string) ([]string, error) {
	var stubs, seen []string
	for _, m := range registry.Methods.List {
		ft, ok := m.Type.(*ast.FuncType)
		if !ok {
			return nil, fmt.Errorf("the interface Registry embeds another")
		}
		var params []ast.Expr
		for _, p := range ft.Params.List {
			for range max(1, len(p.Names)) {
				params = append(params, p.Type)
			}
		}
		var results []ast.Expr
		if ft.Results != nil {
			for _, r := range ft.Results.List {
				for range max(1, len(r.Names)) {
					results = append(results, r.Type)
				}
			}
		}
		name := m.Names[0].Name
		seen = append(seen, name)
		if !ast.IsExported(name) {
			return nil, fmt.Errorf("the method %s of the interface Registry is not exported, so the registry of the adapter, in another package, cannot implement it", name)
		}
		switch name {
		case "Register":
			var star *ast.StarExpr
			if len(params) == 3 {
				star, _ = params[0].(*ast.StarExpr)
			}
			if star == nil || !isType(star.X, "kernel", "Context") || !isType(params[1], "", "string") ||
				!isType(params[2], "", contribution) || len(results) != 1 || !isType(results[0], "", "error") {
				return nil, fmt.Errorf("Registry.Register is not Register(*kernel.Context, string, %s) error: a Register takes a name and the contribution and nothing more (08-profiles-roadmap-adrs.md:680)", contribution)
			}
		case "Inventory":
			var a *ast.ArrayType
			if len(results) == 1 {
				a, _ = results[0].(*ast.ArrayType)
			}
			if len(params) != 0 || a == nil || a.Len != nil || !isType(a.Elt, "", "string") {
				return nil, fmt.Errorf("Registry.Inventory is not Inventory() []string")
			}
		default:
			var ps, rs, zs []string
			for _, p := range params {
				t, err := toy(p)
				if err != nil {
					return nil, fmt.Errorf("Registry.%s: %w", name, err)
				}
				ps = append(ps, t)
			}
			for _, r := range results {
				t, err := toy(r)
				if err != nil {
					return nil, fmt.Errorf("Registry.%s: %w", name, err)
				}
				z, ok := map[string]string{"string": `""`, "error": "remote.ErrNotOffered"}[t]
				if !ok {
					return nil, fmt.Errorf("Registry.%s returns a type outside the toys' set for a result of a dispatch method, string and error", name)
				}
				rs, zs = append(rs, t), append(zs, z)
			}
			if len(rs) == 0 || rs[len(rs)-1] != "error" {
				return nil, fmt.Errorf("Registry.%s does not return an error last", name)
			}
			stubs = append(stubs, fmt.Sprintf("func (registry) %s(%s) (%s) { return %s }",
				name, strings.Join(ps, ", "), strings.Join(rs, ", "), strings.Join(zs, ", ")))
		}
	}
	if !slices.Contains(seen, "Register") || !slices.Contains(seen, "Inventory") {
		return nil, fmt.Errorf("the interface Registry has no Register or no Inventory")
	}
	return stubs, nil
}

// toy writes a type of the toys' set: context.Context, string or error.
func toy(e ast.Expr) (string, error) {
	switch {
	case isType(e, "context", "Context"):
		return "context.Context", nil
	case isType(e, "", "string"), isType(e, "", "error"):
		return e.(*ast.Ident).Name, nil
	}
	return "", fmt.Errorf("a type outside the toys' set, context.Context, string and error")
}

// snake is the proto name of a Go name, its snake case (the owner answers of 2026-12-05,
// answer 2, under ADR-041 decision 35): each upper-case letter is its lower-case letter,
// with _ before it when it is not the first character and follows a lower-case letter or
// a digit, or follows an upper-case letter and is followed by a lower-case one, the last
// letter of a run of upper-case letters. Letters and digits are those of ASCII, and every
// other byte is kept. So runID is run_id, base64Data base64_data, userIDList user_id_list
// and HTTPServer http_server.
func snake(s string) string {
	in := func(i int, lo, hi byte) bool { return 0 <= i && i < len(s) && lo <= s[i] && s[i] <= hi }
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if in(i, 'A', 'Z') {
			if in(i-1, 'a', 'z') || in(i-1, '0', '9') || in(i-1, 'A', 'Z') && in(i+1, 'a', 'z') {
				b.WriteByte('_')
			}
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// camel is the Go name that protoc-gen-go gives the field of a snake-case name, before
// goNames tells it apart from the methods of the message and the fields before it, or a
// message of a name relative to its package, nested names joined by a dot, by its rule
// (GoCamelCase): an underscore or a dot before a lower-case letter is dropped, another
// dot is an underscore, an underscore that starts the name or follows a dot is an X, and
// a lower-case letter after a dropped character, a first letter and a letter after a
// digit start a word in upper case. So run_id is RunId, result_1 is Result_1, ipv4addr is
// Ipv4Addr, Res.part is ResPart and Res._Part is Res_XPart.
func camel(s string) string {
	lower := func(i int) bool { return i < len(s) && 'a' <= s[i] && s[i] <= 'z' }
	var b []byte
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '.' && lower(i+1):
		case c == '.':
			b = append(b, '_')
		case c == '_' && (i == 0 || s[i-1] == '.'):
			b = append(b, 'X')
		case c == '_' && lower(i+1):
		case '0' <= c && c <= '9':
			b = append(b, c)
		default:
			if lower(i) {
				c -= 'a' - 'A'
			}
			b = append(b, c)
			for ; lower(i + 1); i++ {
				b = append(b, s[i+1])
			}
		}
	}
	return string(b)
}

// goNames are the Go names that protoc-gen-go gives the fields of one message, in the
// order in which it declares them: camel of each, with a _ added while the name or its
// getter is a method that protoc-gen-go writes on the message, or the name or the getter
// of a field declared before it (protogen.newMessage, makeNameUnique, at the pin of the
// root module).
func goNames(fields []string) []string {
	used := map[string]bool{"Reset": true, "String": true, "ProtoMessage": true, "Marshal": true, "Unmarshal": true,
		"ExtensionRangeArray": true, "ExtensionMap": true, "Descriptor": true}
	names := make([]string, len(fields))
	for i, f := range fields {
		n := camel(f)
		for used[n] || used["Get"+n] {
			n += "_"
		}
		used[n], used["Get"+n] = true, true
		names[i] = n
	}
	return names
}

// goNamesOf are the Go names of the fields names of m, which goNames gives in the order
// in which m declares its fields, as protoc-gen-go reads them, and not in the order of
// their numbers, by which fields reads them (the owner answers of 2026-12-04 on group 1).
func goNamesOf(m *descriptorpb.DescriptorProto, names []string) []string {
	var order []string
	for _, f := range m.Field {
		order = append(order, f.GetName())
	}
	all, out := goNames(order), make([]string, len(names))
	for i, n := range names {
		out[i] = all[slices.Index(order, n)]
	}
	return out
}

// printer returns the Fprintf of the lines of b.
func printer(b *bytes.Buffer) func(string, ...any) {
	return func(format string, a ...any) { fmt.Fprintf(b, format+"\n", a...) }
}

// head writes what every adapter has: the name of the definition, the Adapter that the main of a
// remote Go plugin passes on, and the type of the registry in the plugin process.
func head(p func(string, ...any), f *descriptorpb.FileDescriptorProto, d plugingen.Definition, svc string) {
	def := d.Name + "@" + d.Version
	p("// Code generated by adaptergen from %s. DO NOT EDIT.\n", f.GetName())
	p("package %s\n", d.Name)
	p("import (\n\"context\"\n\n\"google.golang.org/grpc\"\n")
	p("def %q\n%q\n%q\n)\n", d.Path, mp+"/sdk/kernel", mp+"/sdk/remote")
	p("// Definition is the definition of the adapter, as Identify names it.")
	p("const Definition = %q\n", def)
	p("// Adapter is the adapter of %s that the main of a remote Go plugin passes to", def)
	p("// sdk/remotehost. In the plugin process it provides def.Key: Register crosses as a")
	p("// Register of the session, a dispatch method makes no call and returns")
	p("// remote.ErrNotOffered, and Inventory lists the names that the activation holds. It")
	p("// serves the service %s, each call on the registration that it names.", svc)
	p("var Adapter remote.Adapter = adapter{}\n")
	p("type adapter struct{}\n")
	p("func (adapter) Definition() string { return Definition }\n")
	p("func (adapter) Key() kernel.AnyKey { return def.Key }\n")
	p("func (adapter) Provide(c *kernel.Context, s remote.Session) error { return def.Key.Provide(c, registry{s}) }\n")
	p("func (adapter) Serve(r grpc.ServiceRegistrar, target func(context.Context, string) (any, error)) {")
	p("Register%sServer(r, server{target})\n}\n", svc)
	p("// registry is def.Registry in a plugin process.")
	p("type registry struct{ s remote.Session }\n")
}

// serverType writes the type of the server of the plugin process.
func serverType(p func(string, ...any)) {
	p("// server serves the calls of the kernel, each on the registration that it names. A")
	p("// refusal of target crosses as it is, and an error of the contribution, or a result")
	p("// that remote.ValidUTF8 refuses, as remote.ContributionStatus has it (ADR-041")
	p("// decision 10).")
	p("type server struct {\ntarget func(context.Context, string) (any, error)\n}")
}

// write is the source of the adapter, before gofmt.
func write(f *descriptorpb.FileDescriptorProto, d plugingen.Definition, svc string, rpcs []rpc, stubs []string) []byte {
	var b bytes.Buffer
	p := printer(&b)
	lower := strings.ToLower(svc[:1]) + svc[1:]
	head(p, f, d, svc)
	p("func (r registry) Register(c *kernel.Context, name string, x def.%s) error {", svc)
	p("return r.s.Register(c, remote.Registration{Definition: Definition, Label: def.Label(name), Name: name}, x)\n}\n")
	for _, s := range stubs {
		p("%s\n", s)
	}
	p("func (r registry) Inventory() []string { return r.s.Names(Definition) }\n")
	serverType(p)
	for _, r := range rpcs {
		var getters, sets []string
		for _, n := range r.in {
			getters = append(getters, "in.Get"+n+"()")
		}
		for i, n := range r.out {
			sets = append(sets, n+": "+r.results[i])
		}
		p("\nfunc (s server) %s(ctx context.Context, in *%sRequest) (*%sReply, error) {", r.name, r.name, r.name)
		p("t, err := s.target(ctx, Definition)\nif err != nil {\nreturn nil, err\n}")
		// The results are declared under the names of their fields, which method holds apart
		// from the names of the handler; a method that returns an error alone assigns err.
		assign := ":="
		if len(r.results) == 0 {
			assign = "="
		}
		p("%s %s t.(def.%s).%s(%s)", strings.Join(append(slices.Clone(r.results), "err"), ", "), assign, svc, r.name, strings.Join(append([]string{"ctx"}, getters...), ", "))
		p("reply := &%sReply{%s}", r.name, strings.Join(sets, ", "))
		p("if err == nil {\nerr = remote.ValidUTF8(reply)\n}")
		p("if err != nil {\nreturn nil, remote.ContributionStatus(ctx, err).Err()\n}")
		p("return reply, nil\n}")
	}
	p("\n// New%s returns the def.%s of the registration effect, the kernel half of the", svc, svc)
	p("// adapter: each method is a call of the service %s through call, the call path of", svc)
	p("// the kernel side, and returns the error of remote.ValidUTF8 with no call for a")
	p("// parameter that is not valid UTF-8.")
	p("func New%s(call remote.Invoker, effect uint64) def.%s { return %s{call, effect} }\n", svc, svc, lower)
	p("type %s struct {\ncall remote.Invoker\neffect uint64\n}", lower)
	for _, r := range rpcs {
		var params, sets, gets, zeros []string
		for i, n := range r.params {
			params = append(params, n+" string")
			sets = append(sets, r.in[i]+": "+n)
		}
		for _, n := range r.out {
			gets = append(gets, "reply.Get"+n+"()")
			zeros = append(zeros, `""`)
		}
		results, fail := strings.Repeat("string, ", len(r.results))+"error", strings.Join(append(zeros, "err"), ", ")
		p("\nfunc (x %s) %s(%s) (%s) {", lower, r.name, strings.Join(append([]string{"ctx context.Context"}, params...), ", "), results)
		p("in, reply := &%sRequest{%s}, new(%sReply)", r.name, strings.Join(sets, ", "), r.name)
		p("if err := remote.ValidUTF8(in); err != nil {\nreturn %s\n}", fail)
		p("if err := x.call.Invoke(ctx, x.effect, %s_%s_FullMethodName, in, reply); err != nil {", svc, r.name)
		p("return %s\n}", fail)
		p("return %s\n}", strings.Join(append(gets, "nil"), ", "))
	}
	return b.Bytes()
}
