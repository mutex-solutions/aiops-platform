// SPDX-License-Identifier: Apache-2.0

package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
)

// Module reads the path, version and sum that install gives the gate.
func Module(id string, b []byte, err error) (*launch.Module, error) {
	var mod launch.Module
	if err == nil {
		err = json.Unmarshal(b, &mod)
	}
	if err != nil {
		if errors.Is(err, def.ErrUnreachable) {
			return nil, err
		}
		return nil, Stop(def.StopGate, "the module layer of %s: %v", id, err)
	}
	return &mod, nil
}

// Image reads image.json (ADR-047 decision 23). The layer names exactly the media
// type, digest and size of the image manifest, and its annotation repeats the digest.
func Image(id, annotation, annotated string, b []byte, err error) (string, error) {
	var ref struct {
		MediaType, Digest *string
		Size              *int64
	}
	if errors.Is(err, def.ErrUnreachable) {
		return "", err
	}
	if err == nil {
		err = Members(b, map[string]any{"mediaType": &ref.MediaType, "digest": &ref.Digest, "size": &ref.Size})
	}
	switch {
	case err != nil || ref.MediaType == nil || ref.Digest == nil || ref.Size == nil || *ref.MediaType != ocispec.MediaTypeImageManifest ||
		!regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(*ref.Digest) || *ref.Size <= 0:
		return "", Stop(def.StopGate, "the layer image.json of %s is not one object of exactly mediaType %s, digest and size (ADR-047 decision 23): %s %v", id, ocispec.MediaTypeImageManifest, b, err)
	case annotated != *ref.Digest:
		return "", Stop(def.StopGate, "the annotation %s of the layer image.json of %s is %q, and the layer names %s (ADR-047 decision 23)", annotation, id, annotated, *ref.Digest)
	}
	return *ref.Digest, nil
}

// Members decodes b, one JSON object, into to by the names of its members, which match by
// their case, each once, and none other; encoding/json alone matches a name in any case
// and keeps the last of two members of one name.
func Members(b []byte, to map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("no object: %v", err)
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := t.(string)
		if v, ok := to[name]; !ok || seen[name] {
			return fmt.Errorf("the member %q is unknown or repeated", name)
		} else if err := dec.Decode(v); err != nil {
			return err
		}
		seen[name] = true
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return err
	}
	// Nothing but white space follows the object: at the top level a stray } or ] is no
	// error to More, and a second value is no error to Token.
	if t, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("more than one value: %v %v", t, err)
	}
	return nil
}
