package main

import (
	"errors"
	"go/ast"

	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/mutex-solutions/aiops-platform/internal/plugingen"
)

// errNoAdapter is what the stubs of the adapter writer answer.
var errNoAdapter = errors.New("the adapter writer is not written")

// definitionOf reads, for the proto f of a definition, sdk/def/<name>/v<N>/<name>.proto,
// the definition.yaml beside it and the Go files of its package under root. It is a stub.
func definitionOf(root string, f *descriptorpb.FileDescriptorProto) (plugingen.Definition, []*ast.File, error) {
	return plugingen.Definition{}, nil, errNoAdapter
}

// adapter writes zz_adapter.go of the definition d, marked contrib, whose proto is f and
// whose package is files (ADR-063 decisions 13 and 44). It is a stub.
func adapter(f *descriptorpb.FileDescriptorProto, d plugingen.Definition, files []*ast.File) ([]byte, error) {
	return nil, nil
}
