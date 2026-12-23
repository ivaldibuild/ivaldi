package credential

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type fileStore struct{ path string }

// NewFileStore returns a Store over the file at path.
func NewFileStore(path string) Store { return &fileStore{path: path} }

func (f *fileStore) Load() (State, error) {
	info, err := os.Stat(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("read the state file: %w", err)
	}
	// Group access is allowed: mounting a Kubernetes volume with an fsGroup
	// adds it to every file.
	if perm := info.Mode().Perm(); perm&0o007 != 0 {
		return State{}, fmt.Errorf("the state file %s has mode %04o, so any user can access the worker's credential; set it to 0600", f.path, perm)
	}
	raw, err := os.ReadFile(f.path)
	if err != nil {
		return State{}, fmt.Errorf("read the state file: %w", err)
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return State{}, fmt.Errorf("the state file %s is not valid: %w", f.path, err)
	}
	return s, nil
}

// Save replaces the file in one step, so a crash leaves the old state or the
// new one, never part of either.
func (f *fileStore) Save(s State) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("write the state file: %w", err)
		}
	}()
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file with mode 0600.
	tmp, err := os.CreateTemp(dir, filepath.Base(f.path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), f.path); err != nil {
		return err
	}
	// The rename itself must survive a crash too.
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
