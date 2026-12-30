// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	operations "github.com/mutex-solutions/aiops-platform/sdk/def/operations/v0"
	def "github.com/mutex-solutions/aiops-platform/sdk/def/pluginmanager/v0"
)

// keptDir is where the library keeps the settings before an act, which retention lists and does not read. The
// profile is writable even where the home itself is read-only.
func (m *manager) keptDir() string {
	if !filepath.IsAbs(m.home) || operations.ProfileName(m.profile) != nil {
		return ""
	}
	return filepath.Dir(filepath.Join(m.home, operations.KeptSettings(m.profile, "id")))
}

func (m *manager) hasKept(id string) bool {
	if dir := m.keptDir(); dir != "" && actIDOK(id) {
		f, err := os.Lstat(filepath.Join(m.home, operations.KeptSettings(m.profile, id)))
		return err == nil && f.Mode().IsRegular()
	}
	return false
}

func timeExpired(at time.Time) bool { return time.Since(at) >= def.ActsKept }

func (m *manager) pruneActs(ctx context.Context) error {
	m.actWrites.Lock() // a new act of the same ID must not inherit or lose the old file
	defer m.actWrites.Unlock()
	ids, err := m.acts.prune(ctx, time.Now().Add(-def.ActsKept))
	if err != nil {
		return err
	}
	return m.forgetKept(ctx, ids)
}

func (m *manager) forgetKept(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if err := m.ops.Forget(ctx, operations.ForgetRequest{Caller: m.callerFor(ctx), Home: m.home, Profile: m.profile, Keep: id}); err != nil {
			return errors.New("could not remove a kept configuration")
		}
	}
	return nil
}

func (m *manager) sweepKept(ctx context.Context) error {
	dir := m.keptDir()
	if dir == "" {
		return nil
	}
	m.actWrites.Lock()
	defer m.actWrites.Unlock()
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, f := range files {
		if id := strings.TrimSuffix(f.Name(), ".yml"); f.Type().IsRegular() && actIDOK(id) {
			bound, cancel := context.WithTimeout(ctx, writeWait)
			_, err = m.acts.line(bound, id)
			if errors.Is(err, def.ErrNoAct) {
				err = m.forgetKept(bound, []string{id})
			}
			cancel()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *manager) formKey() ([]byte, error) {
	dir := m.keptDir()
	if dir == "" {
		return nil, operations.ErrUsage
	}
	p := filepath.Join(filepath.Dir(dir), ".act-form-key")
	read := func() ([]byte, error) {
		key, err := os.ReadFile(p)
		if err == nil && len(key) != 32 {
			return nil, errors.New("the form key has the wrong size")
		}
		return key, err
	}
	if key, err := read(); !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".act-form-key-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(key)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	// Publish a complete key without replacing one that another activation already uses.
	if err := os.Link(f.Name(), p); errors.Is(err, fs.ErrExist) {
		return read()
	} else if err != nil {
		return nil, err
	}
	return key, nil
}
