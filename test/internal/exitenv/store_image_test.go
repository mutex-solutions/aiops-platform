// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
)

// privateDocker is a docker client of a job runtime that holds both store images and of a
// private one, at $SOCKET, that has no route to Docker Hub and nothing before a load. An
// imported image has no RepoDigests, so each is known by its config ID.
const privateDocker = `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$TRACE"
for last do :; done
case "$last" in
  "$POSTGRES") id=$POSTGRES_ID ;; "$OBJECTS") id=$OBJECTS_ID ;; *) id=$last ;;
esac
private=
if [ "$1" = --host ]; then [ "$2" = "$SOCKET" ]; private=1; shift 2; fi
case "$1 $2" in
  version*) echo '{"Os":"linux","Arch":"amd64"}' ;;
  'image save') [ -z "$private" ]; echo "$last" ;;
  'image load') read -r loaded; echo "$loaded" >> "$TRACE.loaded" ;;
  'image inspect')
    [ -z "$private" ] || grep -qx "$id" "$TRACE.loaded" || { echo 'No such image' >&2; exit 1; }
    case "$*" in *.Os*) echo "$id linux/amd64" ;; *) echo "$id" ;; esac ;;
  'network create'|'network ls'|exec*|ps*) : ;;
  run*) case " $* " in *" $POSTGRES_ID "*|*" $OBJECTS_ID "*) echo started ;; *) exit 2 ;; esac ;;
  *) exit 2 ;;
esac
`

// usePrivateDocker puts privateDocker on PATH, alone but for grep, and returns the socket of
// the private runtime and the file of what was asked.
func usePrivateDocker(t *testing.T) (socket, trace string) {
	t.Helper()
	dir := t.TempDir()
	grep, err := exec.LookPath("grep")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Symlink(grep, filepath.Join(dir, "grep")), os.WriteFile(filepath.Join(dir, "docker"), []byte(privateDocker), 0o755)); err != nil {
		t.Fatal(err)
	}
	socket, trace = filepath.Join(dir, "private.sock"), filepath.Join(dir, "trace")
	pinned := func(image string) string {
		name, _, _ := strings.Cut(image, ":")
		_, digest, _ := strings.Cut(image, "@")
		return name + "@" + digest
	}
	for k, v := range map[string]string{"PATH": dir, "TRACE": trace, "SOCKET": "unix://" + socket, "POSTGRES": pinned(container.PostgresImage), "POSTGRES_ID": container.PostgresConfigID,
		"OBJECTS": pinned(container.ObjectStoreImage), "OBJECTS_ID": container.ObjectStoreConfigID} {
		t.Setenv(k, v)
	}
	return socket, trace
}

func offline(t *testing.T, trace, socket string) {
	t.Helper()
	for _, id := range []string{container.PostgresConfigID, container.ObjectStoreConfigID} {
		if !strings.Contains(trace, "image save "+id) {
			t.Errorf("%s was not saved: %s", id, trace)
		}
	}
	if strings.Count(trace, "--host unix://"+socket+" image load") != 2 {
		t.Errorf("want two loads into the private runtime: %s", trace)
	}
	if strings.Contains(trace, " pull ") || strings.Contains(trace, " push ") || strings.Contains(trace, " tag ") {
		t.Fatal("private store contacted a registry or used a tag")
	}
}

func TestPrivateStoresUseTheJobImagesWithoutPulling(t *testing.T) {
	socket, trace := usePrivateDocker(t)
	StartStores(t, "bootstrap", filepath.Join(filepath.Dir(trace), "refs"), StoreRuntimeAt(socket), StoreSet{Objects: true})
	got := Read(t, trace)
	offline(t, got, socket)
	for _, want := range []string{"--pull=never", "psql -U postgres"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}

// plugin smoke of remote code starts its own stores on the runtime of the author's machine,
// from the images that the exit loads there; that of in-process code is given stores of the
// job on the network of the machine, on either build path.
func TestStoresOfTheAuthorsSmoke(t *testing.T) {
	socket, trace := usePrivateDocker(t)
	x := &Exit{t: t, owned: &objects{t: t, token: "run", refs: map[string][]string{}, pulls: map[string]string{}}}
	m := &Machine{T: t, Name: "author", Root: filepath.Dir(filepath.Dir(socket)), Runtime: true}
	t.Setenv("SOCKET", "unix://"+m.RuntimeSocket())
	x.LoadStores(t, m)
	offline(t, Read(t, trace), m.RuntimeSocket())
	for builder, network := range map[string]string{"local": "", "image": " --network host"} {
		if err := os.Remove(trace); err != nil {
			t.Fatal(err)
		}
		x.Builder = builder
		flags := x.SmokeStores(t, m)
		if !regexp.MustCompile(`^--dsn postgres://postgres@aiops-store-postgres-\w+:5432/\S+ --s3 http://\w+:\w+@aiops-store-object-store-\w+:8333/\S+` + network + `$`).MatchString(strings.Join(flags, " ")) {
			t.Errorf("the %s path gets %d flags; want --dsn and --s3 at the names of the stores%s", builder, len(flags), network) // without their text, which holds a key
		}
		if got := Read(t, trace); strings.Count(got, " --network aiops-exit-run-author ") != 2 || strings.Contains(got, "network create") || strings.Contains(got, "--host") {
			t.Errorf("the stores of the %s path are not on the network of the machine alone: %s", builder, got)
		}
	}
}

func TestPrivateStoreRejectsFailedImageTransfers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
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
	for _, e := range storeEngines {
		_, config := container.StoreIDs(e[0], "")
		t.Setenv("CONFIG", config)
		for _, tc := range []struct{ stage, reason string }{
			{"inspect", "does not hold the pinned"}, {"save", "save the pinned"}, {"load", "load the " + e[0]},
		} {
			t.Setenv("FAIL", tc.stage)
			id, err := loadStore(t.Context(), filepath.Join(dir, "private.sock"), e[0], e[1])
			if id != "" || err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("%s of the %s: got %q, %v", tc.stage, e[0], id, err)
			}
		}
	}
}
