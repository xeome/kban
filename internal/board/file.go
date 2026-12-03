package board

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

// Unreadable is a file Parse rejects. It is never written: whoever broke it
// fixes it, and kban shows them the line.
type Unreadable struct{ error }

// Update applies change to the board as it is on disk now. A browser save
// and a command can land at any moment, so a file that changed between the
// read and the rename is read and changed again rather than overwritten.
// It returns the file as it now is.
func Update(path string, change func(*Board) error) (string, error) {
	for range 20 {
		src, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		b, err := Parse(string(src))
		if err != nil {
			return "", Unreadable{err}
		}
		was := Write(b)
		if err := change(&b); err != nil {
			return "", err
		}
		out := Write(b)
		if out == was {
			return string(src), nil
		}
		if ok, err := replace(path, src, out); ok || err != nil {
			return out, err
		}
	}
	return "", errors.New("the file kept changing while kban wrote it; nothing written")
}

func Create(path string, b Board) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(Write(b))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// BeforeRename lets a test land a write between the read and the rename.
var BeforeRename = func() {}

// replace writes out to path if path still holds was. Writes are atomic
// (temp file + rename): an agent reading the file never sees half a board.
// ponytail: a write landing between the compare and the rename is still lost; a cross-process lock (flock, LockFileEx on Windows) if that bites.
func replace(path string, was []byte, out string) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // Best-effort cleanup: after the rename the temp name is gone; on an early return a failed remove leaves only a stray dotfile.
	_, err = f.WriteString(out)
	if err == nil {
		err = f.Chmod(fi.Mode().Perm())
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	BeforeRename()
	now, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(now, was) {
		return false, err
	}
	return true, os.Rename(f.Name(), path)
}
