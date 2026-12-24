package management

import (
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
)

// replaceFile makes content the content of the file at path. It is written to a
// temporary file in the same directory, synced and renamed over the old file, so
// that a write that fails, on a full disk for one, leaves the old file as it
// was. The mode of the file is kept, a symbolic link is followed rather than
// replaced, and a file that may not be written is refused.
func replaceFile(path string, content []byte) (result error) {
	target, err := linkTarget(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	exists := false
	switch info, err := os.Stat(target); {
	case err == nil:
		mode, exists = info.Mode().Perm(), true
		// A rename would replace a file that is protected against writing.
		probe, err := os.OpenFile(target, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		if err := probe.Close(); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	temporary, err := createBeside(target, mode)
	if err != nil {
		return err
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = temporary.Close()
			if err := os.Remove(temporary.Name()); err != nil {
				result = errors.Join(result, err)
			}
		}
	}()
	// The mode of an existing file is kept whatever the umask is.
	if exists {
		if err := temporary.Chmod(mode); err != nil {
			return err
		}
	}
	if _, err := temporary.Write(content); err != nil {
		return err
	}
	if err := temporary.Sync(); err != nil {
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), target); err != nil {
		return err
	}
	renamed = true
	return nil
}

// linkTarget is the file that path leads to, through any symbolic link, and path
// itself when nothing is there yet. A link that leads nowhere is an error: it is
// not to be replaced by a file.
func linkTarget(path string) (string, error) {
	target, err := filepath.EvalSymlinks(path)
	if err == nil {
		return target, nil
	}
	if _, missing := os.Lstat(path); errors.Is(missing, os.ErrNotExist) {
		return path, nil
	}
	return "", err
}

// createBeside creates a new file next to path, under a name the go command
// does not build.
func createBeside(path string, mode os.FileMode) (*os.File, error) {
	for {
		name := filepath.Join(filepath.Dir(path),
			"."+filepath.Base(path)+"."+strconv.FormatUint(rand.Uint64(), 36)+".tmp")
		file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if !errors.Is(err, os.ErrExist) {
			return file, err
		}
	}
}
