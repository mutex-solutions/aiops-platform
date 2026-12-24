// SPDX-License-Identifier: Apache-2.0

package plugin

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"
	"time"

	durable "github.com/mutex-solutions/aiops-platform/sdk/def/durable/v0"
	launch "github.com/mutex-solutions/aiops-platform/sdk/def/launch/v0"
	"github.com/mutex-solutions/aiops-platform/sdk/kernel"
)

// DurableOf returns the Spec.Durable value kept by Define for p. It is the zero
// durable.Spec for a plugin that Define did not make and for one whose Spec declares
// nothing durable.
func DurableOf(p kernel.Plugin) durable.Spec {
	if d := declaredOf(p); d != nil {
		return d.durable
	}
	return durable.Spec{}
}

// DurableModule returns the launch.Durable value of p for the module table and
// moduleSchemas service: the declarations as manifest data, the migrations as an
// fs.FS, and the catalog and migrator as opaque values. It returns the zero
// launch.Durable for a plugin that Define did not make or whose Spec declares no
// durable namespace. An invalid Spec.Durable is returned as an error.
func DurableModule(p kernel.Plugin) (launch.Durable, error) {
	d := declaredOf(p)
	if d == nil {
		return launch.Durable{}, nil
	}
	entries, err := d.durable.Entries()
	if err != nil {
		return launch.Durable{}, err
	}
	out := launch.Durable{Entries: entries}
	if sc := d.durable.Schema; sc != nil {
		out.Catalog = sc.Catalog
		out.Migrations = migrationsFS(sc.Migrations)
		if sc.Migrator != nil {
			out.Migrator = sc.Migrator
		}
	}
	return out, nil
}

// migrationsFS is the read-only fs.FS of a schema's embedded migrations, one file
// <version>_<kind>.sql per migration as sdk/def/sql/v0/driver.ParseMigrations reads.
type migrationsFS []durable.Migration

func (m migrationsFS) fileName(i int) string {
	return fmt.Sprintf("%04d_%s.sql", m[i].Version, m[i].Kind)
}

// Open opens a migration file or the root directory.
func (m migrationsFS) Open(name string) (fs.File, error) {
	name = strings.TrimPrefix(name, "./")
	if name == "." || name == "" {
		infos := make([]fs.FileInfo, 0, len(m))
		now := time.Unix(0, 0)
		for i := range m {
			infos = append(infos, migrationInfo{name: m.fileName(i), size: int64(len(m[i].SQL)), mod: now, dir: false})
		}
		sort.Slice(infos, func(i, j int) bool { return infos[i].Name() < infos[j].Name() })
		return &migrationDir{infos: infos}, nil
	}
	for i := range m {
		if m.fileName(i) != name {
			continue
		}
		data := []byte(m[i].SQL)
		return &migrationFile{name: name, data: data}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// ReadFile reads one migration file.
func (m migrationsFS) ReadFile(name string) ([]byte, error) {
	name = strings.TrimPrefix(name, "./")
	for i := range m {
		if m.fileName(i) == name {
			return []byte(m[i].SQL), nil
		}
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// ReadDir lists the migration files of the root directory, sorted.
func (m migrationsFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "." && name != "" {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	names := make([]string, len(m))
	for i := range m {
		names[i] = m.fileName(i)
	}
	sort.Strings(names)
	out := make([]fs.DirEntry, len(names))
	for i, n := range names {
		out[i] = migrationDirEntry{n}
	}
	return out, nil
}

type migrationInfo struct {
	name string
	size int64
	mod  time.Time
	dir  bool
}

func (i migrationInfo) Name() string       { return i.name }
func (i migrationInfo) Size() int64        { return i.size }
func (i migrationInfo) Mode() fs.FileMode  { return 0o444 }
func (i migrationInfo) ModTime() time.Time { return i.mod }
func (i migrationInfo) IsDir() bool        { return i.dir }
func (i migrationInfo) Sys() any           { return nil }

type migrationDirEntry struct{ name string }

func (e migrationDirEntry) Name() string      { return e.name }
func (e migrationDirEntry) IsDir() bool       { return false }
func (e migrationDirEntry) Type() fs.FileMode { return 0 }
func (e migrationDirEntry) Info() (fs.FileInfo, error) {
	return migrationInfo{name: e.name}, nil
}

type migrationFile struct {
	name string
	data []byte
	off  int
}

func (f *migrationFile) Stat() (fs.FileInfo, error) {
	return migrationInfo{name: f.name, size: int64(len(f.data))}, nil
}
func (f *migrationFile) Read(p []byte) (int, error) {
	if f.off >= len(f.data) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.off:])
	f.off += n
	return n, nil
}
func (f *migrationFile) Close() error { return nil }

type migrationDir struct {
	infos []fs.FileInfo
	off   int
}

func (d *migrationDir) Stat() (fs.FileInfo, error) {
	return migrationInfo{name: ".", dir: true, mod: time.Unix(0, 0)}, nil
}
func (d *migrationDir) Read([]byte) (int, error) { return 0, errors.New("is a directory") }
func (d *migrationDir) Close() error             { return nil }
func (d *migrationDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.off >= len(d.infos) {
		if n <= 0 {
			return nil, nil
		}
		return nil, io.EOF
	}
	remain := d.infos[d.off:]
	if n > 0 && n < len(remain) {
		remain = remain[:n]
	}
	out := make([]fs.DirEntry, 0, len(remain))
	for _, info := range remain {
		out = append(out, migrationDirEntry{info.Name()})
	}
	d.off += len(remain)
	return out, nil
}
