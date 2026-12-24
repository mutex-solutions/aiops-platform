// SPDX-License-Identifier: Apache-2.0

// Package telemetry holds the clients of metrics and of tracer in a remote Go plugin
// (ADR-041, addition of 2026-12-23; ADR-064 decision 39). The main of the plugin passes
// Metrics and Tracer to remotehost.Serve beside the adapters of its registries, and its
// plugin declares its metrics with metrics.For and starts its spans with tracer.For, as it
// does in the process of the kernel. The series and the spans live in the kernel.
//
// Each activation has one buffer of 1,000 observations and one of 1,000 spans, which drop
// the oldest when they are full, and sends each once a second as a callback Export, whose
// data is OTLP. Nothing here fails or delays the work that it is about. The kernel takes no
// callback from its Deactivate on, so what the last second left is lost with the activation.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"

	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
	"github.com/mutex-solutions/aiops-platform/sdk/remote"
)

// The numbers of the addition of 2026-12-23 under ADR-041 decision 35, and the bytes of the
// data of one export, which leave room for the rest of its frame in the bound of decision 19.
const (
	kept        = 1000
	exportEvery = time.Second
	exportBound = 2 * time.Second
	exportBytes = remote.MessageBytes - 1024
	lossEvery   = time.Minute // at most one line of log about what was dropped
)

// client is the buffer of one definition in one activation, and what sends it.
type client[T any] struct {
	act    *kernel.Context // of the fiber that provides the key
	log    *slog.Logger
	what   string // the records, for a line of log
	encode func([]T) proto.Message
	export func(ctx context.Context, data []byte) error

	mu   sync.Mutex
	wait []T       // the oldest first
	lost int       // the records that were dropped here and that no line of log has counted
	said time.Time // when a line of log last counted some
}

// start sends the buffer each second until the fiber of c ends.
func (b *client[T]) start(c *kernel.Context) {
	b.act, b.log = c, kernel.LoggerKey.Of(c).For(c)
	c.Go("export of "+b.what, func(ctx context.Context) error {
		t := time.NewTicker(exportEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				b.flush(ctx)
			case <-ctx.Done():
				return nil
			}
		}
	})
}

// enter refuses a call once the activation has ended.
func (b *client[T]) enter() (leave func(), err error) {
	leave, ok := b.act.Enter()
	if !ok {
		return nil, fmt.Errorf("telemetry after release: %w", kernel.ErrInactive)
	}
	return leave, nil
}

func (b *client[T]) add(v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.put(append(b.wait, v))
}

// put has the buffer hold the newest of vs. The caller holds b.mu.
func (b *client[T]) put(vs []T) {
	if n := len(vs) - kept; n > 0 {
		vs, b.lost = slices.Delete(vs, 0, n), b.lost+n
	}
	b.wait = vs
}

// flush sends the oldest records that fit one frame, and the rest waits for the next. An
// export that the kernel refused before it read it waits too. After any other failure the
// kernel may have it, and a counter must not count twice, so it is lost.
func (b *client[T]) flush(ctx context.Context) {
	b.mu.Lock()
	vs := b.wait
	b.wait = nil
	b.mu.Unlock()
	data, n := []byte(nil), len(vs)
	for ; n > 0; n /= 2 {
		var err error
		if data, err = proto.Marshal(b.encode(vs[:n])); err == nil && len(data) <= exportBytes {
			break
		}
	}
	var err error
	lost := 0
	switch {
	case len(vs) == 0:
	case n == 0: // the oldest alone passes the bound
		vs, lost, err = vs[1:], 1, errors.New("one record is over the bound of a frame")
	default:
		sending, cancel := context.WithTimeout(ctx, exportBound)
		err = b.export(sending, data)
		cancel()
		var e *remote.Error
		if errors.Is(err, kernel.ErrInactive) || errors.Is(err, context.Canceled) || errors.As(err, &e) && e.Reason == remote.ReasonBound {
			break
		}
		if vs = vs[n:]; err != nil {
			lost = n
		}
	}
	b.mu.Lock()
	b.put(append(slices.Clone(vs), b.wait...))
	b.lost += lost
	if lost = b.lost; lost == 0 || time.Since(b.said) < lossEvery {
		b.mu.Unlock()
		return
	}
	b.lost, b.said = 0, time.Now()
	b.mu.Unlock()
	b.log.Warn("telemetry of the plugin was dropped", "of", b.what, "records", lost, "error", err)
}

// text is s with each run of bytes that is no UTF-8 replaced, as a provider in the process of
// the kernel does, since the encoder refuses them.
func text(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func attribute(k, v string) *commonv1.KeyValue {
	return &commonv1.KeyValue{Key: text(k), Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: text(v)}}}
}
