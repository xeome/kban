//go:build !unix || solaris || aix

package hub

import (
	"os"
	"path/filepath"
)

// shortcut: no cross-process lock on Windows, plan9, solaris or aix, so a registration racing a removal can be lost there; add LockFileEx when Windows is a tested target.
func lockRegistry(registry string) (unlock func(), err error) {
	return func() {}, os.MkdirAll(filepath.Dir(registry), 0o755)
}
