// SPDX-License-Identifier: Apache-2.0

package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
)

// A few bytes can stand for very many, so what an archive unpacks to is bounded, whatever is in it.
func TestAnArchiveThatUnpacksToTooMuch(t *testing.T) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w, image := tar.NewWriter(z), make([]byte, 1<<20)
	err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "docs/image.bin", Mode: 0o644, Size: int64(len(image))})
	_, wrote := w.Write(image)
	if err := errors.Join(err, wrote, w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "docs/disk.md", Mode: 0o644}), w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	if got, err := unpack(bytes.NewReader(b.Bytes()), "", 2<<20); err != nil || got.files["disk.md"] == nil {
		t.Errorf("below the bound = %+v, %v", got, err)
	}
	if got, err := unpack(bytes.NewReader(b.Bytes()), "", 1<<20); err == nil || !strings.Contains(err.Error(), "unpacks to too much") {
		t.Errorf("%d bytes that unpack to more than the bound = %+v, %v", b.Len(), got, err)
	}
}
