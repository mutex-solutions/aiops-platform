// Package gzip stands for gRPC's gzip compressor, which registers itself from init.
package gzip

import "google.golang.org/grpc/encoding"

type compressor struct{}

func (compressor) Name() string { return "gzip" }

func init() { encoding.RegisterCompressor(compressor{}) }
