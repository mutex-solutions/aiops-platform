// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content/oci"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/unit"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// The rows of the home that a remote plugin adds (ADR-047 decisions 28 to 31, 35, 43
// and 46): its unit files under remote/units/<id>/, the directory of its instance under
// remote/instances/<id>/, its pin under remote/pins/<id>/, the kernel's pair under
// remote/kernel/, and its line of the endpoint table, sidecars.json.

// tableFile is the endpoint table of the home, the file name that the definition sidecars
// names (sidecars.TableFile; ADR-047 decision 29).
const tableFile = "sidecars.json"

// line is one line of the endpoint table: the plugin id, the unit name with the port of
// every instance, and the attempt value, 32 hexadecimal digits from the random source of
// the system (ADR-047 decisions 29 and 53).
type line struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Attempt string `json:"attempt"`
}

// table is the endpoint table, version 1, its lines sorted by name.
type table struct {
	TableVersion int    `json:"tableVersion"`
	Endpoints    []line `json:"endpoints"`
}

// readTable reads the endpoint table of h; an absent file is an empty table.
func readTable(h Home) (table, error) {
	t := table{TableVersion: 1, Endpoints: []line{}}
	b, err := os.ReadFile(h.path(tableFile))
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err == nil {
		err = dec.Decode(&t)
	}
	if err == nil {
		var extra json.RawMessage
		switch derr := dec.Decode(&extra); {
		case errors.Is(derr, io.EOF):
		case derr == nil:
			err = errors.New("a second JSON value follows the table object")
		default:
			err = derr
		}
	}
	if err == nil && t.TableVersion != 1 {
		err = fmt.Errorf("tableVersion %d", t.TableVersion)
	}
	if err != nil {
		return t, refused("%s is not the endpoint table of ADR-047 decision 29: %v", h.path(tableFile), err)
	}
	return t, nil
}

// withLine returns the endpoint table of h with the line of the plugin id, whose address
// is the unit name and the port 7443, set with a new attempt value, or removed where
// address is "".
func withLine(h Home, id, address string) ([]byte, error) {
	t, err := readTable(h)
	if err != nil {
		return nil, err
	}
	t.Endpoints = slices.DeleteFunc(t.Endpoints, func(l line) bool { return l.Name == id })
	if address != "" {
		a := make([]byte, 16)
		if _, err := rand.Read(a); err != nil {
			return nil, err
		}
		t.Endpoints = append(t.Endpoints, line{Name: id, Address: address, Attempt: hex.EncodeToString(a)})
		slices.SortFunc(t.Endpoints, func(a, b line) int { return strings.Compare(a.Name, b.Name) })
	}
	b, err := json.MarshalIndent(t, "", "  ")
	return append(b, '\n'), err
}

// closed checks the home and remote/, remote/instances/ and remote/instances/<owner>/ of
// the plugin id, those that exist: it refuses one that the site user uid does not own,
// and sets one of another mode to 0700 and says so (ADR-047 decision 30), before a key is
// written under them.
func closed(h Home, id string, uid int) ([]string, error) {
	owner, _, _ := strings.Cut(id, "/")
	var notes []string
	for _, rel := range []string{".", "remote", "remote/instances", "remote/instances/" + owner} {
		p := h.path(rel)
		st, err := os.Stat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return nil, err
		}
		if s, ok := st.Sys().(*syscall.Stat_t); ok && int(s.Uid) != uid {
			return nil, refused("the site user, uid %d, does not own %s, which uid %d owns, and it closes the credential of an instance (ADR-047 decision 30)", uid, p, s.Uid)
		}
		if st.Mode().Perm() != 0o700 {
			if err := os.Chmod(p, 0o700); err != nil {
				return nil, err
			}
			notes = append(notes, fmt.Sprintf("set %s to mode 0700, since it closes the credential of an instance (ADR-047 decision 30)", p))
		}
	}
	return notes, nil
}

// remoteChanges returns, in rename order, the files that install of the remote artifact
// a writes beside its kept files (ADR-047 decision 35): its unit files rendered through
// internal/unit from the image of the repository repo, which imageRepo holds to the
// reading of Docker, by the digest of image.json, the
// words of entrypoint and the directory of its instance, for the site user; the pairs
// of the one function, with remote/kernel/ on first need, the directory of the instance
// and the pin; and the endpoint table with its line. It refuses a site user of the uid
// 65532 and a unit name that another installed id of the site holds, and checks and
// closes the directories above the instance, saying so in the notes. A directory
// whose name is no plugin id, as the .<name>.new and .<name>.restore that a cut-off write
// leaves, holds no unit name.
func (l Library) remoteChanges(h Home, a trusted, repo string) ([]Change, []string, error) {
	if err := imageRepo(repo); err != nil {
		return nil, nil, err
	}
	uid, gid := l.system().ids()
	name := unit.Name(a.ID)
	files, err := unit.Render(unit.Input{ID: a.ID, Image: repo + "@" + a.image, Entrypoint: a.Entrypoint, Instance: h.path("remote/instances/" + a.ID), UID: uid, GID: gid})
	if err != nil {
		return nil, nil, refused("the unit of %s: %v", a.ID, err)
	}
	for _, other := range remoteIDs(h) {
		if _, err := os.Stat(h.path("remote/units/" + other + "/" + name + ".service")); other != a.ID && (unit.Name(other) == name || err == nil) {
			return nil, nil, refused("the unit name %s of %s is held by %s, a remote plugin of this site, and two ids never share a unit (ADR-047 decision 46)", name, a.ID, other)
		}
	}
	notes, err := closed(h, a.ID, uid)
	if err != nil {
		return nil, nil, err
	}
	pairs, err := h.pairs(a.ID)
	if err != nil {
		return nil, nil, err
	}
	t, err := withLine(h, a.ID, name+":7443")
	if err != nil {
		return nil, nil, err
	}
	changes := append([]Change{{Path: "remote/units/" + a.ID, Files: files}}, pairs...)
	return append(changes, Change{Path: tableFile, Data: t}), notes, nil
}

// RemoteRow writes into the home dir, for the profile, what install of remote code
// keeps, records and locks of the signed artifact of the OCI image layout `layout`,
// through the code of Install, and nothing of its unit: the writer of a remote row that
// no install made, for a test harness (ADR-020 decisions 32 and 38; G3-D20). Where
// release is false, trust.yaml first gains the public key file key for the id and the
// runtime remote, as trust add writes it; where it is true, key is the release key of
// the binary under test, which alone signs an id under a reserved owner, as install
// does not at S2b (ADR-020 decision 43, reading 5), and trust.yaml gains nothing.
func (l Library) RemoteRow(ctx context.Context, dir, profile, layout, key string, release bool) error {
	h, err := l.home(dir)
	var src *oci.ReadOnlyStore
	var d ocispec.Descriptor
	if err == nil {
		src, d, err = openLayout(ctx, layout)
	}
	var m ocispec.Manifest
	if err == nil {
		m, err = manifest(ctx, src, d)
	}
	var pm pluginYAML
	if err == nil {
		pm, err = pluginOf(ctx, src, m)
	}
	var rel []trustKey
	switch b, rerr := os.ReadFile(key); {
	case err != nil:
		return err
	case release && rerr == nil:
		pub, id, lerr := LoadPublicKey(b)
		rel, err = []trustKey{{id: id, pub: pub}}, lerr
	case release:
		err = rerr
	default:
		_, err = l.AddTrust(ctx, def.TrustRequest{Home: dir, KeyFile: key, IDs: []string{pm.ID}, Runtimes: []string{"remote"}})
	}
	if err != nil {
		return err
	}
	_, err = h.Write(ctx, Write{Command: "remote row " + pm.ID, Plan: func() ([]Change, error) {
		a, err := verified(ctx, h, src, d, rel...)
		if err == nil {
			a.image, err = imageOf(ctx, src, a)
		}
		var bundle []byte
		if err == nil {
			bundle, err = fetchLayer(ctx, src, a.m, layerBundle)
		}
		var changes []Change
		var entry def.Locked
		if err == nil {
			changes, entry, err = kept(ctx, src, d, a, bundle)
		}
		if err != nil {
			return nil, err
		}
		lock, err := withLock(h, profile, a.ID, &entry)
		return append(changes, Change{Path: "profiles/" + profile + "/plugins.lock", Data: lock}), err
	}})
	return err
}

// removedRemote is what remove deletes of the remote plugin id beside its kept files,
// under the lock again, while no profile names it (ADR-047 decision 35): its unit files,
// the directory of its instance with its key, its pin and its line of the endpoint
// table, and remote/kernel/ with the last remote plugin of the site.
func removedRemote(h Home, id string) ([]Change, error) {
	files, _ := filepath.Glob(h.path("profiles/*/profile.yaml"))
	for _, p := range files {
		var f struct{ Bundles []string }
		if readYAML(p, &f) != nil || slices.Contains(f.Bundles, id) {
			return nil, nil
		}
	}
	var changes []Change
	for _, rel := range []string{"remote/units/" + id, "remote/instances/" + id, "remote/pins/" + id} {
		if _, err := os.Stat(h.path(rel)); err == nil {
			changes = append(changes, Change{Path: rel, Remove: true})
		}
	}
	b, err := withLine(h, id, "")
	if err != nil {
		return nil, err
	}
	changes = append(changes, Change{Path: tableFile, Data: b})
	others := slices.DeleteFunc(remoteIDs(h), func(x string) bool { return x == id })
	if _, err := os.Stat(h.path("remote/kernel")); err == nil && len(others) == 0 {
		changes = append(changes, Change{Path: "remote/kernel", Remove: true})
	}
	return changes, nil
}

// certSum is how the library names a certificate: the SHA-256 of its DER encoding in
// hexadecimal, as the pin of ADR-041 decision 21; "" for a file that holds none.
func certSum(p string) string {
	b, _ := os.ReadFile(p)
	return derSum(b)
}

// derSum is certSum of the PEM bytes b.
func derSum(b []byte) string {
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "CERTIFICATE" {
		return ""
	}
	sum := sha256.Sum256(blk.Bytes)
	return hex.EncodeToString(sum[:])
}

// remoteOf reads what the home h holds of remote code: the fingerprint of the kernel's
// certificate, and by each plugin id that has unit files, a directory of an instance, a
// pin or a line of the endpoint table, whether its three unit files are there, its line,
// and the fingerprint of its pin.
func remoteOf(h Home) (def.Remote, error) {
	r := def.Remote{Kernel: certSum(h.path("remote/kernel/cert.pem"))}
	t, err := readTable(h)
	if err != nil {
		return r, err
	}
	lines := map[string]line{}
	for _, l := range t.Endpoints {
		lines[l.Name] = l
	}
	ids := map[string]bool{}
	for _, pattern := range []string{"remote/units/*/*", "remote/instances/*/*", "remote/pins/*/*"} {
		dirs, _ := filepath.Glob(h.path(pattern))
		for _, d := range dirs {
			id := filepath.Base(filepath.Dir(d)) + "/" + filepath.Base(d)
			ids[id] = okID(id) // not what a cut-off write left
		}
	}
	for name := range lines {
		ids[name] = okID(name)
	}
	for id, ok := range ids {
		if !ok {
			continue
		}
		x := def.RemoteID{Unit: true, Pin: certSum(h.path("remote/pins/" + id + "/cert.pem"))}
		for _, f := range []string{"compose.yaml", unit.Name(id) + ".service", "podman/" + unit.Name(id) + ".service"} {
			if _, err := os.Stat(h.path("remote/units/" + id + "/" + f)); err != nil {
				x.Unit = false
			}
		}
		if l, ok := lines[id]; ok {
			b, _ := json.Marshal(l)
			x.Endpoint = string(b)
		}
		if r.IDs == nil {
			r.IDs = map[string]def.RemoteID{}
		}
		r.IDs[id] = x
	}
	return r, nil
}
