// SPDX-License-Identifier: Apache-2.0

package operations

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/index"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/review"
	inventory "github.com/mutex-solutions/aiops-platform/plugins/operations/internal/site"
	"github.com/mutex-solutions/aiops-platform/plugins/operations/internal/trust"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Review runs the read-only part of Install without accepting fresh index files into the home.
func (l Library) Review(ctx context.Context, r def.ReviewRequest) (out def.Review, err error) {
	h, err := l.home(r.Home, r.Trust)
	if err == nil {
		r.Profile, err = profileOf(h, r.Profile)
	}
	if err != nil {
		return out, err
	}
	if _, _, ok := def.IndexSpec(r.Spec); !ok && !strings.HasPrefix(r.Spec, "oci://") {
		return out, usage("review takes an OCI reference with oci:// or an id of an index")
	}
	via, err := l.named(ctx, def.SpecRequest{Caller: r.Caller, Home: r.Home, Spec: r.Spec, Index: r.Index}, nameMode{readOnly: true, stops: true})
	var taken *def.Stop
	if err != nil && (!errors.As(err, &taken) || taken.Cause != def.StopTaken) {
		err = review.AddStop(&out, err)
		return out, err
	}
	within, end := l.bounded(ctx)
	defer func() { err = end(err) }()
	src, d, err := open(within, r.Caller, via.Spec)
	if err != nil {
		if taken != nil {
			_, digest, _ := strings.Cut(via.Spec, "@")
			return def.Review{ID: via.ID, Version: via.Version, Digest: digest, Stops: []def.Stop{*taken}}, err
		}
		return out, err
	}
	a, err := readVerified(within, h, src, d, true, l.releaseSigner(ctx)...)
	digest := d.Digest.String()
	out = review.Identity(a.ID, a.Version, digest, a.signer, a.pattern, a.claim)
	if a.pattern == "" {
		out = review.ClaimIdentity(a.ID, a.Version, digest, a.claim)
	}
	if err != nil {
		var stop *def.Stop
		if errors.As(err, &stop) && a.pattern != "" {
			b, ferr := fetchLayer(within, src, a.m, layerBundle)
			if ferr != nil {
				return out, ferr
			}
			out.Added = inventory.Artifact(out.ID, digest, a.signer, via.Index, a.file, b)
			err = review.HideConfig(err, b)
			if check := l.installStops(within, h, r.Caller, via, digest, &a, &out); check != nil {
				return out, check
			}
		} else if errors.As(err, &stop) && a.signer != "unsigned" {
			err = review.Stop(def.StopUntrusted, "No trusted key signed this artifact for its id.")
		}
		err = review.AddStop(&out, err)
		return out, err
	}
	if taken != nil {
		out.Stops = append(out.Stops, *taken)
	}
	q := def.InstallRequest{Caller: r.Caller, Profile: r.Profile, Spec: via.Spec}
	p, err := l.installPlan(within, h, q, via, src, d, &a, new(def.Change), &out)
	if a.pattern != "" {
		out.Added = inventory.Artifact(out.ID, digest, a.signer, via.Index, a.file, p.bundle)
	}
	if a.pattern == "" { // allowUnsigned permits the install but vouches for no publisher text
		out.Index, out.Installed, out.Others, out.DistLines = "", "", nil, nil
	}
	err = review.AddStop(&out, err)
	return out, err
}

type installPlan struct {
	kept, copied string
	held         map[string]string
	list, bundle []byte
}

func (l Library) installPlan(ctx context.Context, h Home, r def.InstallRequest, via def.Found, src source, d ocispec.Descriptor, a *trusted, ch *def.Change, out *def.Review) (p installPlan, err error) {
	digest := d.Digest.String()
	err = l.installStops(ctx, h, r.Caller, via, digest, a, out)
	if out != nil && a.pattern != "" { // show the bundle even when the site refuses the install
		var fetchErr error
		p.bundle, fetchErr = fetchLayer(ctx, src, a.m, layerBundle)
		err = cmp.Or(err, fetchErr)
	}
	if err == nil {
		a.image, err = imageOf(ctx, src, *a)
	}
	if err == nil {
		a.mod, err = moduleOf(ctx, src, *a)
	}
	if err == nil {
		ch.Artifact.ID = a.ID
		err = review.ArtifactFits(r.Profile, a.Runtimes, layer(a.m, layerContent) != nil, fromRegistry(*a, r.Spec))
	}
	if err != nil && out == nil {
		return p, err
	}
	var unread []string
	p.kept, p.held, unread = holders(h, r.Profile, a.ID)
	ch.Notes = append(ch.Notes, unread...)
	file, note, fileErr := l.profile(ctx, h, r.Profile)
	if fileErr != nil {
		return p, cmp.Or(err, review.GateError(fileErr))
	}
	p.copied = note
	locked, lockErr := readLock(h, r.Profile)
	if out != nil && a.pattern != "" {
		out.Installed, out.Others = review.Installed(os.DirFS(h.Dir), file, locked, a.ID)
	}
	if err != nil {
		return p, review.HideConfig(err, p.bundle)
	}
	if lockErr != nil && !slices.Contains(a.Runtimes, "inproc") {
		return p, review.Stop(def.StopGate, "cannot read the lock of %s", r.Profile)
	}
	p.list, err = review.Append(file, r.Profile, a.ID, digest, p.kept, p.held, locked)
	if err == nil && p.bundle == nil {
		p.bundle, err = fetchLayer(ctx, src, a.m, layerBundle)
	}
	if err == nil {
		err = l.admit(ctx, h, r.Profile, r.Patches, d, *a, p.bundle, ch)
	}
	if out != nil {
		out.DistLines = ch.DistLines
		if c := layer(a.m, layerContent); err == nil && c != nil {
			_, err = contentOf(ctx, src, *c, a.pluginYAML)
		}
	}
	return p, review.HideConfig(review.GateError(err), p.bundle)
}

func (l Library) installStops(ctx context.Context, h Home, c def.Caller, via def.Found, digest string, a *trusted, out *def.Review) error {
	err := a.through(h, via)
	if errors.Is(err, def.ErrRefused) {
		err = review.Reclassify(def.StopGate, err)
	}
	t, terr := h.readTrust()
	if terr != nil {
		return cmp.Or(err, terr)
	}
	listed, stops := review.ByDigest(ctx, t.Indexes, a.ID, digest, via.Index, a.types, a.signer, func(x trust.Index, fresh bool) *index.Document {
		if fresh {
			d, _ := l.document(ctx, c, h, x, nameMode{readOnly: true})
			return d
		}
		d, _ := l.keptAt(h, x.Name, time.Time{})
		return d
	})
	if !c.Person { // what an index demands binds the operator of the host by its name alone (ADR-067 decision 18)
		stops = slices.DeleteFunc(stops, func(s *def.Stop) bool { return s.Cause != def.StopTaken })
	}
	var key error
	if c.Person { // the operator of the host is the way out until there is the act Change of key (ADR-073 decision 18)
		key = review.HoldKey(os.DirFS(h.Dir), a.ID, a.signer)
	}
	if out != nil {
		out.Index = listed
		for _, stop := range stops {
			if !slices.ContainsFunc(out.Stops, func(s def.Stop) bool { return s.Cause == def.StopTaken && stop.Cause == def.StopTaken }) {
				out.Stops = append(out.Stops, *stop)
			}
		}
		return errors.Join(review.AddStop(out, err), review.AddStop(out, key), ctx.Err())
	}
	if len(stops) > 0 {
		if i := slices.IndexFunc(stops, func(s *def.Stop) bool { return s.Cause == def.StopTaken }); i >= 0 {
			return stops[i]
		}
		return cmp.Or(err, key, error(stops[0]), ctx.Err())
	}
	return cmp.Or(err, key, ctx.Err())
}
