package share

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/afero"
)

// shareFS adapts a directory root to the filesystem interface used by servesmb.
// SMB paths are resolved inside the root even when they contain symlinks.
type shareFS struct {
	*os.Root
	foldCase bool
}

func (f shareFS) Create(name string) (afero.File, error) { return f.Root.Create(name) }

func (f shareFS) Open(name string) (afero.File, error) {
	return f.OpenFile(name, os.O_RDONLY, 0)
}

func (f shareFS) OpenFile(name string, flag int, mode os.FileMode) (afero.File, error) {
	file, err := f.Root.OpenFile(name, flag, mode)
	if f.foldCase && flag == os.O_RDONLY && errors.Is(err, fs.ErrNotExist) {
		if alt := f.foldPath(name); alt != name {
			file, err = f.Root.OpenFile(alt, flag, mode)
		}
	}
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (f shareFS) Stat(name string) (os.FileInfo, error) {
	info, err := f.Root.Stat(name)
	if f.foldCase && errors.Is(err, fs.ErrNotExist) {
		if alt := f.foldPath(name); alt != name {
			return f.Root.Stat(alt)
		}
	}
	return info, err
}

// foldPath prefers exact names when a directory contains two case variants.
func (f shareFS) foldPath(name string) string {
	slashPath := filepath.ToSlash(name)
	if !fs.ValidPath(slashPath) {
		return name
	}
	parent := "."
	for part := range strings.SplitSeq(slashPath, "/") {
		entries, err := fs.ReadDir(f.Root.FS(), filepath.ToSlash(parent))
		if err != nil {
			return name
		}
		match := ""
		for _, entry := range entries {
			if entry.Name() == part {
				match = part
				break
			}
			if match == "" && strings.EqualFold(entry.Name(), part) {
				match = entry.Name()
			}
		}
		if match == "" {
			return name
		}
		parent = filepath.Join(parent, match)
	}
	return parent
}

var _ afero.Fs = shareFS{}
