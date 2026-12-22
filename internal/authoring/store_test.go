// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
)

// Tools.Store runs start, stop and clean through internal/container (ADR-064 decision 36):
// start answers the loopback DSN and the network DSN, stop removes the container and the
// network it created, clean removes what a run left, and an unknown action runs nothing.
func TestToolsStoreActions(t *testing.T) {
	var calls []string
	seam := func(_ context.Context, c container.Cmd) ([]byte, error) {
		calls = append(calls, c.Name+" "+strings.Join(c.Args, " "))
		switch {
		case c.Args[0] == "version":
			return []byte(`{"Os":"linux","Arch":"amd64","Components":[{"Name":"Docker Engine"}]}`), nil
		case c.Args[0] == "info":
			return []byte(`["name=rootless"]`), nil
		case c.Args[0] == "image":
			return []byte(`["` + container.PostgresImage + `"] linux/amd64`), nil
		case c.Args[0] == "run":
			return []byte("cid\n"), nil
		case c.Args[0] == "exec":
			return []byte("accepting connections\n"), nil
		case c.Args[0] == "container":
			return []byte(`{"5432/tcp":[{"HostIp":"127.0.0.1","HostPort":"49153"}]}`), nil
		case c.Args[0] == "ps":
			return []byte(strings.Repeat("a", 64)), nil
		case c.Args[0] == "network" && len(c.Args) > 1 && c.Args[1] == "ls":
			return nil, nil
		case c.Args[0] == "rm" || (c.Args[0] == "network" && len(c.Args) > 1 && c.Args[1] == "rm"):
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected command %s %v", c.Name, c.Args)
	}
	tl := Tools{Runtime: container.Runtime{Exec: seam}}
	ctx := t.Context()
	st, err := tl.Store(ctx, launch.StoreRequest{Action: "start", Name: "pg", Network: "net"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Container != "pg" || st.Network != "net" || st.NetworkCreated || st.Host != "127.0.0.1" || st.Port != "49153" ||
		st.DSN != "postgres://postgres@127.0.0.1:49153/postgres?sslmode=disable" ||
		st.NetworkDSN != "postgres://postgres@pg:5432/postgres?sslmode=disable" {
		t.Errorf("start store = %+v", st)
	}
	if _, err := tl.Store(ctx, launch.StoreRequest{Action: "stop", Owner: st.Owner, Container: st.Container, Network: st.Network, NetworkCreated: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := tl.Store(ctx, launch.StoreRequest{Action: "clean", Owner: st.Owner}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(calls, "\n"), "docker network rm net") {
		t.Error("removed a supplied network")
	}
	for _, want := range []string{"docker run -d --name pg", "docker rm -f -v " + strings.Repeat("a", 64),
		"docker ps -aq --no-trunc --filter label=org.aiops.store.owner=" + st.Owner} {
		if !slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, want) }) {
			t.Errorf("missing call %q in %q", want, calls)
		}
	}
	before := len(calls)
	if _, err := tl.Store(ctx, launch.StoreRequest{Action: "nope"}); err == nil || len(calls) != before {
		t.Errorf("unknown action = %v, calls grew from %d to %d", err, before, len(calls))
	}
}
