// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/internal/container"
	"github.com/mutex-solutions/aiops-platform/test/dist/plugins/teststate"
)

// siteDocker is a docker client whose job runtime holds both store images, and whose private
// runtime, at the socket after --host, holds the stores of a site and its kernel. A command
// of the machine is docker run --rm of an image whose program is the last part. The nth
// kernel has n as its id and its pid, and writes its state as it starts.
const siteDocker = `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$TRACE"
for last do :; done
if [ "$1" = --host ]; then shift 2; fi
if [ "$1 $2" = 'run --rm' ]; then
  while [ "$1" != ctl ]; do shift; done; shift
  case "$*" in
    'aiopsctl dist use '*) printf 'image: %s\n' "$last" > "$SITE/image.yaml"; mkdir -p "$SITE/verified" "$SITE/run"; echo "$CURRENT" > "$SITE/verified/current"
      echo 'restart-required: image' >&2 ;;
    'docker pull '*) [ -e "$TRACE.limited" ] || { : > "$TRACE.limited"; echo '429 Too Many Requests' >&2; exit 1; } ;;
    'docker logs '*) echo "$last says" ;;
    'docker run -d '*)
      [ ! -e "$TRACE.running" ] || { echo 'the name is taken' >&2; exit 125; }
      [ ! -e "$SITE/run/$STATE_FILE" ] || { echo 'the state of another kernel' >&2; exit 2; }
      echo x >> "$TRACE.kernels"; : > "$TRACE.running"
      while [ "$1" != -e ]; do shift; done; echo "$3" > "$TRACE.image"
      printf '%s\n' "$STATE" > "$SITE/run/$STATE_FILE"
      printf '%064d\n' "$(wc -l < "$TRACE.kernels")" ;;
    'docker container inspect '*)
      n=$(wc -l < "$TRACE.kernels"); read -r image < "$TRACE.image"
      printf '%064d %s started-%d %d true 0 %s\n' "$n" "$image" "$n" "$n" "${image#*@}" ;;
    'docker inspect '*) wc -l < "$TRACE.kernels" ;; # the nth kernel has n as its address too
    'docker network create '*) echo network ;;
    'docker stop '*|'docker rm '*) rm -f "$TRACE.running" ;;
    *) exit 2 ;;
  esac
  exit
fi
case "$last" in "$POSTGRES") id=$POSTGRES_ID ;; "$OBJECTS") id=$OBJECTS_ID ;; *) id=$last ;; esac
case "$*" in
  'run -d --name aiops-exit-run-clean-published '*) echo "published-$last"; exit ;;
  'exec clean-network /exitnet dial '*) echo "$last connected"; exit ;;
  'container inspect '*published-*) printf '%s\trun\n' "$last"; exit ;;
  'logs published-'*|'rm -f published-'*) exit ;;
esac
case "$1 $2" in
  version*) echo '{"Os":"linux","Arch":"amd64"}' ;;
  'image save') echo "$last" ;;
  'image load') read -r loaded ;;
  'image inspect') case "$*" in *.Os*) echo "$id linux/amd64" ;; *) echo "$id" ;; esac ;;
  'network inspect')
    printf '{"Name":"%s","Driver":"bridge","Internal":true,"Labels":{"org.aiops.store.owner":"%s"},"Containers":{' "$last" "$(cat "$TRACE.owner")"
    sed 's/.*/"&-id":{"Name":"&"},/' "$TRACE.stores"
    printf '"%064d":{"Name":"exit-kernel"}}}\n' "$(wc -l < "$TRACE.kernels")" ;;
  'run -d') echo "$4" >> "$TRACE.stores"
    for a do case "$a" in org.aiops.store.owner=*) echo "${a#*=}" > "$TRACE.owner" ;; esac; done; echo started ;;
  'network create'|'network ls'|exec*|ps*) : ;;
  *) exit 2 ;;
esac
`

// A site runs the profile that it is given, with its patch, on both stores, and takes the
// distribution of a later dist build with a new kernel on the same home and stores.
func TestASiteRunsItsProfileAndTakesAnotherImage(t *testing.T) {
	dir := t.TempDir()
	Write(t, filepath.Join(dir, "docker"), siteDocker)
	if err := os.Chmod(filepath.Join(dir, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	home, trace := filepath.Join(dir, "site", "home"), filepath.Join(dir, "trace")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	state, err := json.Marshal(teststate.State{Ready: true, Rows: []teststate.Row{{ID: "http-server", State: "ACTIVE"}, {ID: "identity-site-operator", State: "ACTIVE"}, {ID: "admin-api", State: "ACTIVE"}, {ID: "plugin-manager", State: "ACTIVE"}}})
	if err != nil {
		t.Fatal(err)
	}
	pinned := func(image string) string {
		name, _, _ := strings.Cut(image, ":")
		_, digest, _ := strings.Cut(image, "@")
		return name + "@" + digest
	}
	x := &Exit{t: t, owned: &objects{t: t, token: "run", refs: map[string][]string{}, pulls: map[string]string{}},
		Manifest: []byte("the signed manifest"), AIOPSctl: filepath.Join(dir, "release", "aiopsctl"), ServerImage: "registry/release@sha256:" + strings.Repeat("a", 64)}
	Write(t, filepath.Join(dir, "release", BootstrapFile), "bootstrap")
	for k, v := range map[string]string{"PATH": dir + ":" + os.Getenv("PATH"), "TRACE": trace, "SITE": home, "STATE": string(state), "STATE_FILE": teststate.File,
		"CURRENT":  fmt.Sprintf("sha256:%x", sha256.Sum256(x.Manifest)),
		"POSTGRES": pinned(container.PostgresImage), "POSTGRES_ID": container.PostgresConfigID, "OBJECTS": pinned(container.ObjectStoreImage), "OBJECTS_ID": container.ObjectStoreConfigID} {
		t.Setenv(k, v)
	}
	m := &Machine{T: t, owned: x.owned, Name: "clean", Root: dir, Work: dir, image: "ctl", netns: "clean-network", netd: "exitnet", Runtime: true}

	const patch = "- insert: []\n"
	published := func(n int) string {
		return fmt.Sprintf("run -d --name aiops-exit-run-clean-published --label aiops.exit.run=run --network container:clean-network exitnet /exitnet forward 127.0.0.1:8081 %d:8081", n)
	}
	s := x.StartSite(t, m, home, "self-host-full-shape", patch)
	if got := Read(t, filepath.Join(home, "profiles", "self-host-full-shape", "aiops.patch.yml")); got != AdminLayer+patch {
		t.Errorf("the layer of the profile is %q", got)
	}
	first := s.Process
	if first.PID != 1 || first.Image != x.ServerImage {
		t.Fatalf("the site runs %+v", first)
	}
	s.Unchanged(t)

	built := "registry/site@sha256:" + strings.Repeat("b", 64)
	s.Start(t, built)
	if s.PID != 2 || s.Image != built || s.ID == first.ID {
		t.Errorf("the site runs %+v after %+v; want another kernel of %s", s.Process, first, built)
	}
	s.Unchanged(t)

	lines := strings.Split(Read(t, trace), "\n")
	var kernels []string
	for _, l := range lines {
		if strings.Contains(l, "docker run -d ") {
			kernels = append(kernels, l)
		}
	}
	index := func(part string) int {
		return slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, part) })
	}
	if len(kernels) != 2 {
		t.Fatalf("%d kernels started", len(kernels))
	}
	for _, k := range kernels {
		if !strings.Contains(k, " --network "+s.Stores.Store.Network+" --network name=exit-routed,alias=kernel-admin ") || !strings.HasSuffix(k, " --profile self-host-full-shape --role all --refs-dir "+RefsDirForHome(home)) {
			t.Errorf("a kernel starts as %s", k)
		}
	}
	// The loopback of the machine leads to the kernel that runs, and to no other.
	if one, gone, two := slices.Index(lines, published(1)), index("rm -f published-1:8081"), slices.Index(lines, published(2)); one < 0 || gone < one || two < gone {
		t.Errorf("the port of the first kernel is published at %d and taken back at %d, and that of the second published at %d", one, gone, two)
	}
	if stop := index("docker stop -t 60 " + first.ID); stop < 0 || stop > slices.Index(lines, kernels[1]) {
		t.Error("the first kernel is not stopped before the second starts")
	}
	if logs, gone := index("docker logs "+first.ID), index("docker rm "+first.ID); logs < 0 || logs > gone {
		t.Errorf("the log of the first kernel is read at %d and the kernel removed at %d", logs, gone)
	}
	s.logs(m)
	for _, name := range []string{SiteContainer, s.Stores.Store.Container, s.Stores.ObjectStore.Container} {
		if name == "" || !strings.Contains(Read(t, trace), "docker logs "+name+"\n") {
			t.Errorf("a site that failed keeps no log of the container %q", name)
		}
	}
	if n := strings.Count(Read(t, trace+".stores"), "\n"); n != 2 {
		t.Errorf("%d stores started; want one database and one object store for both kernels", n)
	}
	if index("docker pull "+built) < 0 {
		t.Error("the runtime of the site did not pull the image of its dist build")
	}
}
