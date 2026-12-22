// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

// The private daemon has no route to Docker Hub. This fixture has no docker
// executable other than the script below. An imported image has no RepoDigests.
func TestPrivateStoreUsesTheJobImageWithoutPulling(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	socket := filepath.Join(dir, "private.sock")
	t.Setenv("SOCKET", "unix://"+socket)
	_, digest, _ := strings.Cut(container.PostgresImage, "@")
	t.Setenv("SOURCE", "postgres@"+digest)
	const config = "sha256:ba07bdb15f0f2ac1ba7a88891da731cae65ac36d663fdb7de8f698ea47e0e381"
	t.Setenv("CONFIG", config)
	const docker = `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$TRACE"
for last do :; done
if [ "$1" != --host ]; then
  case "$1 $2" in
    'image inspect') [ "$last" = "$SOURCE" ]; echo "$CONFIG" ;;
    'image save') [ "$last" = "$CONFIG" ]; echo image-bytes ;;
    *) exit 2 ;;
  esac
  exit 0
fi
[ "$2" = "$SOCKET" ]; shift 2
case "$1" in
  version) echo '{"Os":"linux","Arch":"amd64"}' ;;
  image)
    case "$2" in
      load) read -r bytes; [ "$bytes" = image-bytes ]; : > "$TRACE.loaded" ;;
      inspect) [ -f "$TRACE.loaded" ] && [ "$last" = "$CONFIG" ] || { echo 'No such image' >&2; exit 1; }; echo "$CONFIG linux/amd64" ;;
      *) exit 2 ;;
    esac ;;
  network) [ "$2" = create ] || [ "$2" = ls ] ;;
  run) [ "$last" = "$CONFIG" ]; echo started ;;
  exec|ps) : ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	StartStores(t, repo, filepath.Join(dir, "refs"), StoreRuntimeAt(socket))
	trace := Read(t, filepath.Join(dir, "trace"))
	for _, want := range []string{"image save " + config, "--host unix://" + socket + " image load", "--pull=never", "psql -U postgres"} {
		if !strings.Contains(trace, want) {
			t.Errorf("missing %s in %s", want, trace)
		}
	}
	if strings.Contains(trace, " pull ") || strings.Contains(trace, " push ") || strings.Contains(trace, " tag ") {
		t.Fatal("private store contacted a registry or used a tag")
	}
}

func TestPrivateStoreRejectsFailedImageTransfers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("CONFIG", container.PostgresConfigID)
	const docker = `#!/bin/sh
set -eu
case "$1 $2" in
  'image inspect')
    if [ "$FAIL" = inspect ]; then printf 'sha256:%064d\n' 0; else echo "$CONFIG"; fi ;;
  'image save') echo bytes; [ "$FAIL" != save ] ;;
  '--host unix://'* ) read -r bytes; [ "$FAIL" != load ] ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ stage, reason string }{
		{"inspect", "does not hold the pinned"}, {"save", "save pinned"}, {"load", "load PostgreSQL"},
	} {
		t.Setenv("FAIL", tc.stage)
		id, err := loadPostgres(t.Context(), filepath.Join(dir, "private.sock"))
		if id != "" || err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("%s: got %q, %v", tc.stage, id, err)
		}
	}
}
