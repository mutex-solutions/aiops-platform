// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An imported fixture belongs to one exit. A second exit in the same
// process must not remove it. The command fixture is the only executable
// on PATH, so this check runs without a container runtime.
func TestExitRemovesOnlyItsOwnImages(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	const script = `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$TRACE"
case "$1 $2" in
  'import '*)
    n=1; if [ -f "$TRACE.1" ]; then n=2; fi
    label=missing
    if [ "$2" = --change ]; then label=${3#LABEL aiops.exit.run=}; fi
    printf '%s\n' "$label" > "$TRACE.$n"
    printf 'sha256:%064d\n' "$n" ;;
  'image ls')
    for n in 1 2; do
      if [ -f "$TRACE.$n" ]; then
        read -r tag < "$TRACE.$n"
        case "$*" in *"label=aiops.exit.run=$tag"*)
          [ -f "$TRACE.gone$n" ] || printf 'sha256:%064d\n' "$n" ;;
        esac
      fi
    done ;;
  'image inspect')
    for id do :; done
    n=${id#"${id%?}"}
    read -r tag < "$TRACE.$n"
    printf '%s\t%s\n' "$id" "$tag" ;;
  'image rm')
    n=${3#"${3%?}"}
    : > "$TRACE.gone$n" ;;
  'network ls'|'volume ls'|'container ls') : ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var first, second string
	t.Run("first", func(t *testing.T) {
		first = NewExit(t, dir, "").Image(nil)
		t.Run("second", func(t *testing.T) { second = NewExit(t, dir, "").Image(nil) })
		trace := Read(t, filepath.Join(dir, "trace"))
		if strings.Contains(trace, "image rm "+first) || !strings.Contains(trace, "image rm "+second) {
			t.Errorf("the second exit must remove only its own image:\n%s", trace)
		}
	})
	trace := Read(t, filepath.Join(dir, "trace"))
	a, b := Read(t, filepath.Join(dir, "trace.1")), Read(t, filepath.Join(dir, "trace.2"))
	if a == b || strings.Contains(a+b, "missing") || strings.Count(trace, "image rm ") != 2 ||
		!strings.Contains(trace, "image rm "+first) || strings.Count(trace, "image inspect ") < 2 ||
		!strings.Contains(trace, "label=aiops.exit.run="+strings.TrimSpace(a)) || !strings.Contains(trace, "label=aiops.exit.run="+strings.TrimSpace(b)) {
		t.Errorf("each exit must label, check and remove its own image and verify the result:\n%s", trace)
	}
}

// The limit of a public registry does not end an exit before its first test: the pull of
// a pinned image is tried again.
func TestThePullOfAnExitOutlivesALimit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	const script = `#!/bin/sh
set -eu
case "$1 $2" in
  'image inspect')
    if [ -f "$TRACE.held" ]; then printf 'sha256:%064d\n' 1; else echo "Error: No such image: $5" >&2; exit 1; fi ;;
  'pull '*)
    if [ -f "$TRACE.limited" ]; then : > "$TRACE.held"; else : > "$TRACE.limited"; echo '429 Too Many Requests' >&2; exit 1; fi ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	o := &objects{t: t, pulls: map[string]string{}}
	ref := "registry.example/tool@sha256:" + strings.Repeat("a", 64)
	if got := o.pull(ref); got != ref || o.pulls[ref] == "" {
		t.Errorf("pulled %q, holds %q", got, o.pulls)
	}
}
