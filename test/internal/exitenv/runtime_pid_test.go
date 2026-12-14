// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/sdk/testkit/expectfail"
)

// The pinned runtime reports pids in its own namespace. The operator's
// commands read the uid from that namespace's procfs, including on the
// offline path. Never join the host's pid namespace or the other machine's.
func TestRuntimeCommandsSeeThePIDsOfTheirOwnEngine(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	const script = `#!/bin/sh
set -eu
case "$1 $2" in
  'volume create')
    printf '%s\n' "${4#*=}" > "$TRACE.label"
    printf '%s\n' "$5" ;;
  'volume inspect'|'container inspect')
    read -r tag < "$TRACE.label"
    for id do :; done
    printf '%s\t%s\n' "$id" "$tag" ;;
  'run -d')
    case "$4" in *-clean-runtime) printf '%064d\n' 1 ;; *-author-runtime) printf '%064d\n' 2 ;; *) exit 2 ;; esac ;;
  'run --rm')
    case "$*" in *'docker version'*) printf '29.10.0 29.10.0\n' ;; *) printf '%s\n' "$*" >> "$TRACE" ;; esac ;;
  '--host unix://'*|'container rm'|'volume rm'|'container ls'|'network ls'|'volume ls'|'image ls') : ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	x := NewExit(t, dir, "")
	var missing []string
	for i, name := range []string{"clean", "author"} {
		m := x.NewMachine(name, "ctl", name+"-network", "/bin", nil)
		m.StartRuntime(Engine{Image: "fixture", Resolver: []string{"--fixture"}})
		m.Must("", "aiopsctl", "plugin", "start", "acme/echo")
		m.With().Offline("", "aiopsctl", "plugin", "enable", "echo:echo")
		lines := strings.Split(strings.TrimSpace(Read(t, filepath.Join(dir, "trace"))), "\n")
		if len(lines) != 2*(i+1) {
			t.Fatal("expected both operator commands")
		}
		for j, line := range lines[2*i:] {
			if strings.Contains(line, "--network none ") != (j == 1) {
				t.Fatal("the offline client must keep its own network isolation")
			}
			if !strings.Contains(line, "--pid container:"+m.daemon+" ") || strings.Count(line, "--pid") != 1 {
				missing = append(missing, name)
			}
		}
	}
	expectfail.Run(t, "exitenv: the operator cannot see the nested engine's pids", func(t testing.TB) {
		if len(missing) != 0 {
			t.Errorf("commands without their engine's pid namespace: %v", missing)
		}
	})
}
