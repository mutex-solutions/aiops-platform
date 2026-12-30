// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/signing"
	inventory "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/site"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	reload "github.com/mutex-solutions/aiops-platform/sdk/def/reload/v0"
)

// Library is the operations library behind the operations key: the methods of
// def.Operations over the write of the home, the signing library and the records
// under verified/ (ADR-061 decisions 16 and 17; ADR-020 decisions 10 and 12).
type Library struct {
	LockWait time.Duration  // how long a second writer waits for write.lock
	Box      launch.Toolbox // the launcher's toolbox, which renders and ships the profiles
	host     *host          // the site user and SELinux of the host; nil for this process and host
	attach   time.Duration  // the wait after an attach that leaves the no-network mode; attachWait where zero
	smoke    time.Duration  // the bound of step 6 of plugin smoke of remote code; smokeBound where zero
	pull     time.Duration  // the bound of reading one artifact; artifactWait where zero
	parse    parser         // the reader of the document of an index; index.Read where nil
}

// bundleFile is the name of the bundle of a distribution manifest: beside it in the
// local form of an image, and in its record (ADR-020 decision 10).
const bundleFile = "manifest.sigstore.json"

func usage(format string, a ...any) error {
	return fmt.Errorf("%w: %s", def.ErrUsage, fmt.Sprintf(format, a...))
}

func refused(format string, a ...any) error {
	return fmt.Errorf("%w: %s", def.ErrRefused, fmt.Sprintf(format, a...))
}

// home returns the home of a request: with none, $AIOPS_HOME was unset or empty, and a
// method that needs one is a usage error (ADR-061 decision 17).
func (l Library) home(dir, trustFile string) (Home, error) {
	if dir == "" {
		return Home{}, usage("no home: %s is unset or empty", def.HomeVar)
	}
	if !filepath.IsAbs(dir) {
		return Home{}, usage("the home %s is not an absolute path", dir)
	}
	return Home{Dir: dir, LockWait: l.LockWait, trustFile: trustFile}, nil
}

// readTrust uses the explicit file when named, with no fallback if it does not read.
func (h Home) readTrust() (trust.File, error) {
	return trust.ReadHome(h.Dir, h.trustFile)
}

// Site reads the active profile and the additions it names without a write or a submission.
func (l Library) Site(ctx context.Context, r def.SiteRequest) (def.Site, error) {
	h, err := l.home(r.Home, r.Trust)
	if err == nil {
		r.Profile, err = profileOf(h, r.Profile)
	}
	if err != nil {
		return def.Site{}, err
	}
	return inventory.Read(ctx, l.Box, r, os.DirFS(h.Dir), h.started)
}

func absolute(what, p string) error {
	if !filepath.IsAbs(p) {
		return usage("%s %q is not an absolute path", what, p)
	}
	return nil
}

// password reads the password of a private key from the caller's environment; it may
// be empty, as cosign allows, but not unset (ADR-061 decision 17; ADR-020 decision 4).
func password(c def.Caller) ([]byte, error) {
	if c.Env != nil {
		if v, ok := c.Env(def.KeyPasswordVar); ok {
			return []byte(v), nil
		}
	}
	return nil, usage("%s is unset: it holds the password of the private key, and may be empty", def.KeyPasswordVar)
}

// Home reads what the home holds, each file whole and without the lock (ADR-061
// decision 19), what it holds of remote code among it (remoteOf).
func (l Library) Home(_ context.Context, r def.HomeRequest) (def.Home, error) {
	h, err := l.home(r.Home, r.Trust)
	if err != nil {
		return def.Home{}, err
	}
	t, err := h.readTrust()
	if err != nil {
		return def.Home{}, err
	}
	if r.IndexesOnly {
		return def.Home{Indexes: t.Listed()}, nil
	}
	out := def.Home{Signers: t.Signers, Distributions: t.Dists, AllowUnsigned: t.Allow, Indexes: t.Listed()}
	profiles := h.glob("profiles/*/profile.yaml")
	for _, p := range profiles {
		out.Profiles = append(out.Profiles, filepath.Base(filepath.Dir(p)))
	}
	if out.Distributions == nil {
		out.Distributions = []string{def.Release}
	}
	files := h.glob("verified/sha256-*/record.yaml")
	for _, f := range files {
		var rec struct{ Kind, Digest, Signer, ID, Index string }
		if err := readYAML(f, &rec); err != nil {
			return def.Home{}, err
		}
		out.Records = append(out.Records, def.Record{Digest: rec.Digest, Kind: rec.Kind, Signer: rec.Signer, ID: rec.ID, Index: rec.Index})
	}
	b, err := os.ReadFile(h.path("verified/current"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return def.Home{}, err
	}
	out.Current = strings.TrimSpace(string(b))
	var img struct{ Image string }
	if err := readYAML(h.path("image.yaml"), &img); err != nil {
		return def.Home{}, err
	}
	out.Image = img.Image
	_, err = os.Stat(h.path(snapshotList))
	out.Snapshot = err == nil
	if out.Remote, err = remoteOf(h); err != nil {
		return def.Home{}, err
	}
	if r.Profile == "" {
		return out, nil
	}
	var f struct{ Bundles []string }
	var items []struct {
		ID      string
		Enabled *bool
	}
	out.Locked, err = readLock(h, r.Profile)
	err = errors.Join(err, readYAML(h.path("profiles/"+r.Profile+"/profile.yaml"), &f), readYAML(h.path("profiles/"+r.Profile+"/aiops.patch.yml"), &items))
	out.Bundles = f.Bundles
	for _, it := range items {
		if it.Enabled != nil && out.Enabled == nil {
			out.Enabled = map[string]bool{}
		}
		if it.Enabled != nil {
			out.Enabled[it.ID] = *it.Enabled
		}
	}
	return out, err
}

// Settle has the snapshot that the pending submission r.ID left end as the queue says that its
// operation did. The number is of a queue of this process, so its caller names one that it submitted
// there. Another write has dropped the snapshot of one that is not there.
func (l Library) Settle(ctx context.Context, r def.SettleRequest) (def.Change, error) {
	h, err := l.home(r.Home, r.Trust)
	if err != nil || r.Reload == nil {
		return def.Change{}, err
	}
	end, err := r.Reload.Await(ctx, r.ID)
	if err != nil {
		return def.Change{}, err
	}
	unlock, err := h.lock(ctx, "plugin manager")
	if err != nil {
		return def.Change{}, err
	}
	defer unlock()
	switch b, _ := os.ReadFile(h.path(snapshotSent)); {
	case string(b) != fmt.Sprint(r.ID):
		return def.Change{}, nil
	case end.Status == reload.Passed:
		notes, err := h.over(true)
		return def.Change{Notes: notes}, err
	}
	if err := h.unmark(); err != nil {
		return def.Change{}, fmt.Errorf("operation %d ended as %s; %w", r.ID, end.Status, err)
	}
	stays, err := h.restore(ctx)
	if err != nil {
		return def.Change{}, fmt.Errorf("operation %d ended as %s; the restore stopped, and the next writer restores %s: %w", r.ID, end.Status, h.path(snapshotDir), err)
	}
	if r.Stage != nil {
		r.Stage(def.StageRestored)
	}
	return def.Change{Notes: append([]string{fmt.Sprintf("restored the home from its snapshot, since operation %d ended as %s", r.ID, end.Status)}, stays...)}, nil
}

// readYAML decodes the file p into v; a missing file leaves v as it is.
func readYAML(p string, v any) error {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = yaml.Unmarshal(b, v)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	return nil
}

// AddTrust is trust add (ADR-020 decisions 5, 6 and 13; ADR-061 decision 17).
func (l Library) AddTrust(ctx context.Context, r def.TrustRequest) (def.Change, error) {
	if r.Trust != "" {
		return def.Change{}, refused("trust add does not write with an explicit trust file %s", r.Trust)
	}
	h, err := l.home(r.Home, "")
	if err != nil {
		return def.Change{}, err
	}
	if err := absolute("the key file", r.KeyFile); err != nil {
		return def.Change{}, err
	}
	e, err := trust.SignerEntry(r)
	if err != nil {
		return def.Change{}, err
	}
	return addTrust(ctx, h, "trust add "+r.KeyFile, e)
}

// addTrust appends e to trust.yaml of h, for command.
func addTrust(ctx context.Context, h Home, command string, e trust.Entry) (def.Change, error) {
	var ch def.Change
	done, err := h.Write(ctx, Write{
		Command: command,
		Plan: func() ([]Change, error) {
			data, err := trust.Append(h.path("trust.yaml"), e)
			return []Change{{Path: "trust.yaml", Data: data}}, err
		},
		Submit: func(context.Context) error { ch.Outcome, ch.Reason = submission(h, ""); return nil },
	})
	ch.Written, ch.Notes = done.Written, done.Notes
	return ch, err
}

// submission is the outcome of a write of the home that version 1 of the wire of
// ADR-062 does not carry, read from run/status.json alone (ADR-061 decision 17). With
// no running process of profile, of any profile when it is "", the change applies at
// its next start; with one, it is not submitted and the process reads it at its next
// start.
func submission(h Home, profile string) (def.Outcome, string) {
	var st struct{ Phase, Profile string }
	b, err := os.ReadFile(h.path("run/status.json"))
	if err != nil || json.Unmarshal(b, &st) != nil || st.Phase == "stopped" || profile != "" && st.Profile != profile {
		return def.NotRunning, ""
	}
	return def.RestartRequired, def.ReasonNotSubmitted
}

// GenerateKey is key generate: <prefix>.key with mode 0600 and <prefix>.pub with mode
// 0644, as cosign writes them, neither over a file that exists (ADR-020 decisions 4
// and 21).
func (l Library) GenerateKey(_ context.Context, r def.KeyRequest) (def.Written, error) {
	if err := absolute("the prefix", r.Prefix); err != nil {
		return def.Written{}, err
	}
	pw, err := password(r.Caller)
	if err != nil {
		return def.Written{}, err
	}
	priv, pub, err := signing.GenerateKeyPair(pw)
	if err != nil {
		return def.Written{}, err
	}
	paths := []string{r.Prefix + ".key", r.Prefix + ".pub"}
	for i, data := range [][]byte{priv, pub} {
		err := signing.WriteNew(paths[i], data, []os.FileMode{0o600, 0o644}[i])
		if errors.Is(err, fs.ErrExist) {
			err = refused("%s exists, and key generate writes over no file", paths[i])
		}
		if err != nil {
			if i == 1 {
				_ = os.Remove(paths[0])
			}
			return def.Written{}, err
		}
	}
	return def.Written{Paths: paths}, nil
}

// ShowKey is key show: the key id, as trust.yaml and the records have it, of a public key file or of a private one
// with its password (ADR-020 decision 4; ADR-073 decision 17). It writes nothing.
func (l Library) ShowKey(_ context.Context, r def.KeyShowRequest) (out def.KeyShown, err error) {
	if err = absolute("the key file", r.Key); err != nil {
		return out, err
	}
	b, _ := os.ReadFile(r.Key) // publicKey says why it cannot be read
	if !signing.IsPrivateKey(b) {
		_, out.Fingerprint, _, err = trust.PublicKey(r.Key)
		return out, err
	}
	k, err := privateKey(r.Caller, r.Key)
	if err == nil {
		out.Fingerprint = signing.PublicKeyID(&k.PublicKey)
	}
	return out, err
}

// recordYAML is record.yaml of a record of a distribution, in the form boot reads
// (boot.ReadRecord; ADR-020 decision 10).
func recordYAML(kind, digest, signer string) []byte {
	return fmt.Appendf(nil, "kind: %s\ndigest: %s\nsigner: %s\n", kind, digest, signer)
}
