// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"testing"

	logs "go.opentelemetry.io/proto/otlp/logs/v1"
	metrics "go.opentelemetry.io/proto/otlp/metrics/v1"
	trace "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// The bytes that a plugin process sends are those of an OTLP export request, though no
// package of the services is linked (ADR-063, addition of 2026-12-23 on the require lists):
// each data message holds the resources as field 1, as its export request does, and nothing
// else. A bump of the module that adds a field to one of them fails here.
func TestTheDataMessagesAreExportRequests(t *testing.T) {
	for want, m := range map[string]proto.Message{
		"opentelemetry.proto.metrics.v1.ResourceMetrics": &metrics.MetricsData{},
		"opentelemetry.proto.trace.v1.ResourceSpans":     &trace.TracesData{},
		"opentelemetry.proto.logs.v1.ResourceLogs":       &logs.LogsData{},
	} {
		d := m.ProtoReflect().Descriptor()
		f := d.Fields().ByNumber(1)
		if d.Fields().Len() != 1 || f == nil || !f.IsList() || f.Message() == nil || string(f.Message().FullName()) != want {
			t.Errorf("%s has %d fields, want the list of %s alone, at 1", d.FullName(), d.Fields().Len(), want)
		}
	}
}
