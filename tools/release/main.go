// SPDX-License-Identifier: Apache-2.0

// Command release is what the scripts of scripts/release/ run (ADR-020 decision 13; ADR-060 decision 22). For
// prepare.sh: the two phases of a release build, each for the image aiops and for aiops-contrib, between which
// the script signs the two manifests with cosign, the layouts of the charts, and the statement of where the files of
// the release come from. For publish.sh alone, behind the confirmation of the owner: push and push-packs, which copy
// the prepared layouts to a registry, and check-charts. None of them signs anything.
//
//	go run ./tools/release manifest <version> <modules> <work>    work/manifests/<image>.yaml
//	go run ./tools/release link <version> <modules> <work>        work/images/<image>/, with work/manifests/<image>.yaml.sigstore.json and work/release.pub
//	go run ./tools/release pack-sources <contrib>                 names of the data packs, before any suite runs
//	go run ./tools/release packs <layouts> <repository>           packs.json, to the standard output
//	go run ./tools/release chart <file.tgz> <layout> <repository>  a Helm OCI layout, tagged with the chart version, and what is to be signed, to the standard output
//	go run ./tools/release sign-chart <layout>:<tag> <bundle>      the signature that cosign made of that, in the layout
//	go run ./tools/release push-packs <layouts> <repository> <packs.json>
//	go run ./tools/release provenance <version> <commit> <files>  a statement on files/SHA256SUMS, to the standard output
//	go run ./tools/release push <version> <layout> <repository>   what the layout holds, with the server image under the version
//	go run ./tools/release push <version> <layout>:<tag> <repository>   the tagged artifact and its signature referrers
//	go run ./tools/release check-charts <version> <layouts> <repository>   a read of both charts and signatures without a login
//
// modules is a directory in the download layout of the module proxy protocol. manifest adds the modules of the
// repository at the version to it. The suites of every plugin run in each phase, on the stores that
// AIOPS_TEST_DSN and AIOPS_TEST_S3 name. link alone reads the key of the update check (updateKeyVar).
package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"

	"github.com/mutex-solutions/aiops-platform/internal/builder"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

// Version is what a release may be called: the first one is v0.1.0, and a candidate for it v0.1.0-rc.1. The SDK of
// either language takes no other form (ADR-041 decision 34).
var version = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-rc\.[1-9]\d*)?$`) //kernelcheck:allow-var a compiled pattern, which nothing writes

func run(ctx context.Context, args []string, out, log io.Writer) error {
	switch {
	case len(args) == 2 && args[0] == "pack-sources":
		return packSources(args[1], out)
	case len(args) == 3 && args[0] == "packs":
		return packs(ctx, args[1], args[2], "", out)
	case len(args) == 3 && args[0] == "sign-chart":
		return addSignature(ctx, args[1], args[2])
	case len(args) == 4 && args[0] == "chart":
		return chart(ctx, args[1], args[2], args[3], out)
	case len(args) == 4 && args[0] == "push-packs":
		if args[3] == "" {
			return errors.New("push-packs needs the prepared packs.json")
		}
		return packs(ctx, args[1], args[2], args[3], out)
	}
	if len(args) != 4 {
		return errors.New("usage: release manifest|link <version> <modules> <work>, release provenance <version> <commit> <files>, release push <version> <layout>[:<tag>] <repository>, release pack-sources <contrib>, release packs <layouts> <repository>, release push-packs <layouts> <repository> <packs.json>, release chart <file.tgz> <layout> <repository>, release sign-chart <layout>:<tag> <bundle>, or release check-charts <version> <layouts> <repository>")
	}
	if !version.MatchString(args[1]) {
		return fmt.Errorf("%q is no version of a release, such as v0.1.0 or v0.1.0-rc.1", args[1])
	}
	switch args[0] {
	case "provenance":
		return provenance(args[1], args[2], args[3], out)
	case "push":
		return push(ctx, args[1], args[2], args[3], out)
	case "check-charts":
		return checkCharts(ctx, strings.TrimPrefix(args[1], "v"), args[2], args[3])
	}
	modules, err := filepath.Abs(args[2])
	work, werr := filepath.Abs(args[3])
	if err := errors.Join(err, werr); err != nil {
		return err
	}
	switch args[0] {
	case "manifest":
		if err := builder.Serve(".", args[1], modules); err != nil {
			return err
		}
		return each(func(q builder.Request, name string) error {
			q.Root, q.ModCache, q.Cache, q.Out, q.Progress = args[1], modules, filepath.Join(work, "cache"), filepath.Join(work, "first", name), log
			r, err := builder.Build(ctx, q)
			if err != nil {
				return err
			}
			if len(r.Unchecked) > 0 {
				return fmt.Errorf("no go.sum of the repository has the hash of %q", r.Unchecked)
			}
			at := filepath.Join(work, "manifests")
			return errors.Join(os.MkdirAll(at, 0o755), os.WriteFile(filepath.Join(at, name+".yaml"), r.Manifest, 0o644))
		})
	case "link":
		key, err := os.ReadFile(filepath.Join(work, "release.pub"))
		def, derr := os.ReadFile(filepath.Join("dist", "builder", "image.yaml"))
		update, uerr := updateKey()
		if err := errors.Join(err, derr, uerr); err != nil {
			return err
		}
		return each(func(q builder.Request, name string) error {
			at := filepath.Join(work, "manifests", name+".yaml")
			manifest, err := os.ReadFile(at)
			bundle, berr := os.ReadFile(at + ".sigstore.json")
			if err := errors.Join(err, berr); err != nil {
				return err
			}
			q.Root, q.ModCache, q.Cache, q.Out, q.Progress = args[1], modules, filepath.Join(work, "cache"), filepath.Join(work, "images", name), log
			q.Signed, q.UpdateKey = &builder.Signed{Manifest: manifest, Bundle: bundle, Key: key, Definition: def}, update
			_, err = builder.Build(ctx, q)
			return err
		})
	}
	return fmt.Errorf("%q is no command", args[0])
}

// updateKeyVar names the file with the key of the update check of the one version, 64 hexadecimal characters, as
// scripts/release/update_check_key.py derives it. With none the two servers have no key (ADR-069 decision 13).
const updateKeyVar = "AIOPS_RELEASE_UPDATE_KEY"

func updateKey() ([]byte, error) {
	file := os.Getenv(updateKeyVar)
	if file == "" {
		return nil, nil
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("the file that %s names does not hold 64 hexadecimal characters", updateKeyVar) // never its text: the log is public
	}
	return key, nil
}

// each builds the two images of a release, one after the other: both on the same modules and stores.
func each(build func(q builder.Request, name string) error) error {
	input, err := os.ReadFile(filepath.Join("dist", "dist.yaml"))
	contrib, cerr := os.ReadFile(filepath.Join("dist", "contrib.yaml"))
	if err := errors.Join(err, cerr); err != nil {
		return err
	}
	for _, x := range []struct {
		name    string
		contrib []byte
	}{{"aiops", nil}, {"aiops-contrib", contrib}} {
		if err := build(builder.Request{Input: input, Contrib: x.contrib, DSN: os.Getenv("AIOPS_TEST_DSN"), S3: os.Getenv(builder.S3Var)}, x.name); err != nil {
			return fmt.Errorf("%s: %w", x.name, err)
		}
	}
	return nil
}

// push copies what the image layout at from holds into the repository to: the server image under the tag of the
// version, and every other manifest by its digest alone, since the release artifact names them so. With a tag
// behind a colon it copies the artifact under it and its bundle referrers. A tag with another digest is refused.
// REGISTRY_USER and REGISTRY_PASSWORD are the login, and REGISTRY_PLAIN_HTTP is for a registry of a test.
func push(ctx context.Context, version, from, to string, out io.Writer) error {
	dir, image, one := strings.Cut(from, ":")
	if !one {
		image = "latest"
	}
	src, all, err := openLayout(ctx, dir)
	if err != nil {
		return err
	}
	tag := strings.TrimPrefix(version, "v")
	i := slices.IndexFunc(all, func(d ocispec.Descriptor) bool { return d.Annotations[ocispec.AnnotationRefName] == image })
	if i < 0 {
		return fmt.Errorf("%s holds no image tagged %s", dir, image)
	}
	tagged := all[i]
	if one {
		refs, err := registry.Referrers(ctx, src, tagged, bundleType)
		if err != nil {
			return err
		}
		all = append([]ocispec.Descriptor{tagged}, refs...)
	}
	return copyLayout(ctx, src, to, tag, tagged, all, out)
}

func openLayout(ctx context.Context, dir string) (*oci.ReadOnlyStore, []ocispec.Descriptor, error) {
	src, err := oci.NewFromFS(ctx, os.DirFS(dir))
	if err != nil {
		return nil, nil, err
	}
	var index ocispec.Index
	b, err := os.ReadFile(filepath.Join(dir, ocispec.ImageIndexFile))
	if err := errors.Join(err, json.Unmarshal(b, &index)); err != nil {
		return nil, nil, err
	}
	return src, index.Manifests, nil
}

func copyLayout(ctx context.Context, src *oci.ReadOnlyStore, to, tag string, tagged ocispec.Descriptor, all []ocispec.Descriptor, out io.Writer) error {
	dst, err := remote.NewRepository(to)
	if err != nil {
		return err
	}
	dst.PlainHTTP = os.Getenv("REGISTRY_PLAIN_HTTP") != ""
	dst.SkipReferrersGC = true // ghcr.io and other registries refuse DELETE of the old index with 405
	dst.Client = &auth.Client{Client: retry.DefaultClient, Cache: auth.NewCache(), Credential: auth.StaticCredential(dst.Reference.Registry, auth.Credential{Username: os.Getenv("REGISTRY_USER"), Password: os.Getenv("REGISTRY_PASSWORD")})}
	if there, err := dst.Resolve(ctx, tag); err == nil && there.Digest != tagged.Digest {
		return fmt.Errorf("%s:%s is there with the digest %s, and a published version does not change", to, tag, there.Digest)
	} else if err != nil && !errors.Is(err, errdef.ErrNotFound) {
		return err
	}
	// oras copies what a manifest names, its subject among it, so the order matters to nobody but a reader.
	for _, d := range all {
		if err := oras.CopyGraph(ctx, src, dst, d, oras.DefaultCopyGraphOptions); err != nil {
			return fmt.Errorf("copy %s to %s: %w", d.Digest, to, err)
		}
		fmt.Fprintf(out, "%s@%s\n", to, d.Digest)
	}
	return dst.Tag(ctx, tagged, tag)
}

const repository = "https://github.com/mutex-solutions/aiops-platform"

// provenance writes an in-toto statement of the SLSA provenance type on each file that SHA256SUMS of the
// directory lists: the commit, the toolchain and the workflow that made them, and whether the servers have the one
// input that is not public, the key of the update check (ADR-069 decision 16). The script signs it with the
// release key, as a blob, so no public log hears of it (ADR-020 decision 2).
func provenance(version, commit, files string, out io.Writer) error {
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(commit) {
		return fmt.Errorf("%q is no commit", commit)
	}
	f, err := os.Open(filepath.Join(files, "SHA256SUMS"))
	if err != nil {
		return err
	}
	defer f.Close()
	var subjects []map[string]any
	for s := bufio.NewScanner(f); s.Scan(); {
		sum, name, ok := strings.Cut(s.Text(), "  ")
		if !ok || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(sum) || name == "" {
			return fmt.Errorf("SHA256SUMS holds the line %q", s.Text())
		}
		subjects = append(subjects, map[string]any{"name": name, "digest": map[string]string{"sha256": sum}})
	}
	if len(subjects) == 0 {
		return errors.New("SHA256SUMS lists no file")
	}
	by, run := "a person, with scripts/release/prepare.sh", ""
	if id := os.Getenv("GITHUB_RUN_ID"); id != "" {
		by, run = repository+"/.github/workflows/release.yml", repository+"/actions/runs/"+id+"/attempts/"+os.Getenv("GITHUB_RUN_ATTEMPT")
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", " ")
	return enc.Encode(map[string]any{"_type": "https://in-toto.io/Statement/v1", "subject": subjects, "predicateType": "https://slsa.dev/provenance/v1",
		"predicate": map[string]any{
			"buildDefinition": map[string]any{"buildType": repository + "/scripts/release/prepare.sh", "externalParameters": map[string]string{"version": version},
				"internalParameters": map[string]bool{"updateCheckKey": os.Getenv(updateKeyVar) != ""},
				"resolvedDependencies": []any{map[string]any{"uri": "git+" + repository, "digest": map[string]string{"gitCommit": commit}},
					map[string]any{"uri": "pkg:golang/" + builder.Toolchain + "@" + builder.ToolchainVersion}}},
			"runDetails": map[string]any{"builder": map[string]string{"id": by}, "metadata": map[string]string{"invocationId": run}}}})
}
