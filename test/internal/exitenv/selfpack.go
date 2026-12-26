// SPDX-License-Identifier: Apache-2.0

package exitenv

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mutex-solutions/aiops-platform/boot"
)

// SelfPack makes signed artifacts of toy plugins that the test release links, each by its
// directory in the repository, and returns the spec of each in the registry of the exit by
// the id of the plugin. So a site installs, enables, removes and purges a toy as it does any
// plugin, with no rebuild: the artifact names the module of the running binary, at its
// version and sum (ADR-064 decisions 33 and 42). SelfKey is the public key that a site
// trusts for them.
//
// plugin pack takes the version of the module from version of plugin.yaml, so that of each
// toy is version without its v. It packs from the zip that the module proxy serves, unzipped:
// a checkout has another go.mod, so another sum. The sums of the SDK modules at version,
// which the go.sum in that zip cannot hold, are in a copy that -modfile names beside the
// tree, since one byte written in the tree changes the sum. With -trimpath the build cache
// serves a tree and a module cache whose paths are new in each run.
func (x *Exit) SelfPack(t *testing.T, version string, dirs ...string) map[string]string {
	t.Helper()
	work, err := os.MkdirTemp(x.Root, "selfpack-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { Writable(work); _ = os.RemoveAll(filepath.Join(work, "mod")) }() // here and not with t, whose exit goes on to need the room
	proxy := []string{"GOPROXY=file://" + x.Proxy + ",file://" + filepath.Join(goEnv(t, "GOMODCACHE"), "cache", "download"), "GOSUMDB=off",
		"GOMODCACHE=" + filepath.Join(work, "mod"), "GOWORK=off", "GOTOOLCHAIN=local"}
	// The go command unzips the module as it does for a build, and names its sums.
	type module struct{ Path, Dir, Sum, GoModSum, Error string }
	download := func(path string) (m module) {
		t.Helper()
		cmd := exec.Command("go", "mod", "download", "-json", path+"@"+version)
		cmd.Dir, cmd.Env = work, append(append(os.Environ(), proxy...), "GOFLAGS=")
		out, err := cmd.Output()
		if err := errors.Join(json.Unmarshal(out, &m), err); err != nil || m.Sum == "" {
			t.Fatalf("the module proxy serves no %s at %s: %v %s", path, version, err, m.Error)
		}
		return m
	}
	released, tree := download(rootModule), filepath.Join(work, "root")
	CopyDir(t, released.Dir, tree)
	sums := Read(t, filepath.Join(tree, "go.sum"))
	for _, path := range ownRequires(t, tree) {
		m := download(path)
		sums += path + " " + version + " " + m.Sum + "\n" + path + " " + version + "/go.mod " + m.GoModSum + "\n"
	}
	Write(t, filepath.Join(work, "go.mod"), Read(t, filepath.Join(tree, "go.mod")))
	Write(t, filepath.Join(work, "go.sum"), sums)

	dsn, s3 := x.suiteStores() // plugin check and plugin pack run the suites of the toy
	env := append(append(os.Environ(), proxy...), "AIOPS_HOME="+x.selfHome(), "AIOPS_KEY_PASSWORD="+password, "AIOPS_TEST_DSN="+dsn, "AIOPS_TEST_S3="+s3,
		"GOFLAGS=-mod=readonly -trimpath -modfile="+filepath.Join(work, "go.mod"))
	ctl := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), x.AIOPSctl, args...)
		var errOut strings.Builder
		cmd.Dir, cmd.Env, cmd.Stderr = dir, env, &errOut
		out, err := cmd.Output()
		checkOutput(t, x.CheckOutput, out, []byte(errOut.String()))
		if err != nil {
			t.Fatalf("aiopsctl %s in %s: %v\n%s%s", strings.Join(args, " "), filepath.Base(dir), err, out, errOut.String())
		}
		return strings.TrimSpace(string(out))
	}
	key := filepath.Join(x.Root, "selfpack")
	if x.SelfKey == "" {
		ctl(x.Root, "key", "generate", filepath.Base(key))
		x.SelfKey = key + ".pub"
	}
	specs := map[string]string{}
	for i, dir := range dirs {
		dir = filepath.Join(tree, filepath.FromSlash(dir))
		plugin, err := boot.ReadManifest("plugin.yaml", []byte(Read(t, filepath.Join(dir, "plugin.yaml"))), boot.ManifestLenient)
		if err != nil {
			t.Fatal(err)
		}
		if "v"+plugin.Version != version {
			t.Fatalf("the plugin %s has the version %s: the artifact names the module at v%[2]s, and the release links it at %[3]s", plugin.ID, plugin.Version, version)
		}
		out := filepath.Join(work, "artifact-"+strconv.Itoa(i))
		ctl(dir, "plugin", "check")
		ctl(dir, "plugin", "pack", "--out", out)
		_, layers := ArtifactOf(t, out)
		var mod struct{ Path, Version, Sum string }
		if err := json.Unmarshal(layers[LayerModule], &mod); err != nil || mod.Path != rootModule || mod.Version != version || mod.Sum != released.Sum {
			t.Fatalf("the artifact of %s names the module %+v (%v); the release links %s@%s %s", plugin.ID, mod, err, rootModule, version, released.Sum)
		}
		ctl(dir, "plugin", "sign", "--key", key+".key", "--out", out)
		specs[plugin.ID] = ctl(dir, "plugin", "push", x.Reg+"/"+plugin.ID, "--out", out)
	}
	return specs
}

// selfHome is the home of the aiopsctl of SelfPack. The aiopsctl of a release trusts the
// release key that it carries, so the home is empty.
func (x *Exit) selfHome() string { return filepath.Join(x.Root, "selfpack-home") }
