// SPDX-License-Identifier: Apache-2.0

package boot

import (
	"testing"
	"time"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

func TestParseLimits(t *testing.T) {
	l, err := ParseLimits("limits.yaml", []byte("loadDeadline: 250ms\ndrainDeadline: 1s\ndisposeDeadline: 2s\nsettleBound: 3s\nshutdownBound: 4s\nleakGrace: 5s\narchiveLimit: 7\neventWindow: 8\nobserverQueue: 9\nownerInbox: 10\nterminalLimit: 11\n"+
		"remoteSeries: 12\nremoteAttributeKeys: 13\nremoteValueBytes: 14\nremoteExportsPerSecond: 15\nremoteRecordsPerExport: 16\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Limits{LoadDeadline: 250 * time.Millisecond, DrainDeadline: time.Second, DisposeDeadline: 2 * time.Second,
		SettleBound: 3 * time.Second, ShutdownBound: 4 * time.Second, LeakGrace: 5 * time.Second,
		ArchiveLimit: 7, EventWindow: 8, ObserverQueue: 9, OwnerInbox: 10, TerminalLimit: 11,
		RemoteSeries: 12, RemoteAttributeKeys: 13, RemoteValueBytes: 14, RemoteExportsPerSecond: 15, RemoteRecordsPerExport: 16}
	if l != want {
		t.Fatalf("got %+v", l)
	}
	if got := l.Remote(); got != (launch.RemoteLimits{Load: 250 * time.Millisecond, Series: 12, AttributeKeys: 13, ValueBytes: 14, ExportsPerSecond: 15, RecordsPerExport: 16}) {
		t.Fatalf("what a remote plugin gets is %+v", got)
	}
	if l.settleBound() != 3*time.Second || l.leakGrace() != 5*time.Second {
		t.Fatal("bounds")
	}
	// A subset keeps the defaults; the derived bounds follow the deadlines. The observer
	// queue defaults to ADR-034's sizing of 65,536 events.
	l, err = ParseLimits("limits.yaml", []byte("loadDeadline: 1s\n"))
	d := DefaultLimits()
	if d.ObserverQueue != 65536 || l.ObserverQueue != d.ObserverQueue {
		t.Fatalf("observer queue %d, default %d", l.ObserverQueue, d.ObserverQueue)
	}
	if err != nil || l.LoadDeadline != time.Second || l.DrainDeadline != d.DrainDeadline || l.ShutdownBound != d.ShutdownBound {
		t.Fatalf("subset: %v %+v", err, l)
	}
	if l.settleBound() != time.Second+d.DrainDeadline+d.DisposeDeadline || l.leakGrace() != d.DrainDeadline {
		t.Fatalf("derived bounds %v %v", l.settleBound(), l.leakGrace())
	}
	if err := l.check(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []func(*Limits){
		func(l *Limits) { l.LoadDeadline = 0 }, func(l *Limits) { l.DrainDeadline = 0 }, func(l *Limits) { l.DisposeDeadline = 0 },
		func(l *Limits) { l.ArchiveLimit = 0 }, func(l *Limits) { l.EventWindow = 0 }, func(l *Limits) { l.ObserverQueue = 0 },
		func(l *Limits) { l.OwnerInbox = 0 }, func(l *Limits) { l.TerminalLimit = 0 }, func(l *Limits) { l.ShutdownBound = 0 },
		func(l *Limits) { l.RemoteSeries = 0 }, func(l *Limits) { l.RemoteAttributeKeys = 0 }, func(l *Limits) { l.RemoteValueBytes = 0 },
		func(l *Limits) { l.RemoteExportsPerSecond = 0 }, func(l *Limits) { l.RemoteRecordsPerExport = -1 },
	} {
		bad := DefaultLimits()
		f(&bad)
		if bad.check() == nil {
			t.Fatalf("%+v passed", bad)
		}
	}
}

func TestParseLimitsErrors(t *testing.T) {
	for name, in := range map[string]string{
		"empty":         "",
		"not a map":     "[1]",
		"unknown":       "speed: 1s",
		"duration type": "loadDeadline: 5",
		"duration text": "loadDeadline: soon",
		"duration sign": "loadDeadline: -1s",
		"count type":    "archiveLimit: lots",
		"count zero":    "archiveLimit: 0",
		"bound zero":    "remoteSeries: 0",
		"bound sign":    "remoteExportsPerSecond: -1",
		"count float":   "archiveLimit: 1.5",
		"count alias":   "archiveLimit: &a 5",
	} {
		if _, err := ParseLimits("limits.yaml", []byte(in)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
