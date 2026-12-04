//go:build unix && !solaris && !aix

package hub

import (
	"os"
	"path/filepath"
	"syscall"
)

// It locks a sidecar, because a removal renames a new file over the
// registry, and a lock on the old one would guard nothing.
func lockRegistry(registry string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(registry), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(registry+".lock", os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close() //nolint:errcheck // The lock error is the one to report.
		return nil, err
	}
	return func() { f.Close() }, nil //nolint:errcheck // Closing releases the lock; the file holds nothing.
}
