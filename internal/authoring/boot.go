// SPDX-License-Identifier: Apache-2.0

package authoring

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mutex-solutions/aiops-platform/cmd/aiopsctl/smokeboot"
	"github.com/mutex-solutions/aiops-platform/internal/container"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/def/sql/v0/driver"
)

// Boot is one action on the kernel container that boots a profile of a home on the
// image of a release, through internal/container (ADR-061 decisions 47 and 55). The
// signed manifest of a release requires the keys of aiops-base, so a start that names
// neither a network nor a references directory makes a site of its own for them, both test
// stores and the files that the rows name, and stop removes it (ADR-064 decisions 35 and
// 36). It is never on the stores that the environment names, where the kernel would leave
// its schemas and roles.
func (t Tools) Boot(ctx context.Context, q launch.BootRequest) (launch.BootState, error) {
	if q.Network != "" || q.RefsDir != "" || q.Action == "state" {
		return t.Runtime.Boot(ctx, q)
	}
	// The site is found again by the home, which names it.
	sum := sha256.Sum256([]byte(q.Home))
	owner := hex.EncodeToString(sum[:16])
	refs := filepath.Join(os.TempDir(), "aiops-refs-"+owner)
	if q.Action == "start" {
		if _, err := os.Stat(refs); err == nil { // the kernel container starts again on what it has
			return t.Runtime.Boot(ctx, q)
		}
		var st launch.BootState
		network, err := t.site(ctx, owner, refs)
		if err == nil {
			q.Network, q.RefsDir = network, refs
			st, err = t.Runtime.Boot(ctx, q)
		}
		if err != nil { // a start that fails leaves nothing that it made
			err = errors.Join(err, t.removeSite(ctx, owner, refs))
		}
		return st, err
	}
	st, err := t.Runtime.Boot(ctx, q)
	return st, errors.Join(err, t.removeSite(ctx, owner, refs))
}

// site starts both test stores of owner on one internal network, runs the bootstrap of the
// site's roles on the database, writes the files that the rows of aiops-base name into refs,
// a new directory, and returns the network.
func (t Tools) site(ctx context.Context, owner, refs string) (string, error) {
	t.say("test stores: starting the database and the object store of this boot, labelled %s.owner=%s", container.StoreLabel, owner)
	db, err := t.Runtime.StartStore(ctx, container.StoreRequest{Engine: launch.StoreDatabase, Owner: owner, NetworkOnly: true})
	if err != nil {
		return "", err
	}
	objects, err := t.Runtime.StartStore(ctx, container.StoreRequest{Engine: launch.StoreObject, Owner: owner, Network: db.Network, NetworkOnly: true})
	if err != nil {
		return "", err
	}
	const prefix = "aiops_" // that of the rows as the release ships them
	if err := t.Runtime.Psql(ctx, db, "-c aiops.bootstrap_role_prefix="+prefix, driver.BootstrapSQL); err != nil {
		return "", fmt.Errorf("the bootstrap of the site's roles: %w", err)
	}
	files, err := smokeboot.Refs(db.NetworkDSN, prefix, objects.NetworkDSN)
	if err == nil {
		err = os.Mkdir(refs, 0o700)
	}
	for name, data := range files {
		if err == nil {
			err = os.WriteFile(filepath.Join(refs, name), data, 0o600)
		}
	}
	return db.Network, err
}

func (t Tools) removeSite(ctx context.Context, owner, refs string) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	return errors.Join(t.Runtime.CleanStores(cctx, owner), os.RemoveAll(refs))
}
