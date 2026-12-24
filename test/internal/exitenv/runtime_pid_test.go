// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
    case "$*" in *'--workdir / '*'fixture /exitnet pinned-daemon dockerd '*) : ;; *) exit 2 ;; esac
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
	for i, name := range []string{"clean", "author"} {
		m := x.NewMachine(name, "ctl", name+"-network", "/bin", nil)
		m.StartRuntime(Engine{Image: "fixture", Resolver: []string{"--fixture"}})
		m.Must("", "aiopsctl", "plugin", "start", "acme/echo")
		m.With().Run("", "aiopsctl", "plugin", "enable", "echo:echo")
		lines := strings.Split(strings.TrimSpace(Read(t, filepath.Join(dir, "trace"))), "\n")
		if len(lines) != 2*(i+1) {
			t.Fatal("expected both operator commands")
		}
		for j, line := range lines[2*i:] {
			if !strings.Contains(line, "--network container:"+name+"-network ") { // whose loopback has the kernel
				t.Fatal("an operator command must run in the network namespace of its machine")
			}
			if !strings.Contains(line, "--pid container:"+m.daemon+" ") || strings.Count(line, "--pid") != 1 {
				t.Errorf("%s command %d cannot read the pid reported by its own engine", name, j+1)
			}
		}
	}
}
