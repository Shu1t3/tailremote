//go:build !windows

package native

import (
	"os"
	"path/filepath"
	"syscall"
)

// Used to exercise the Windows protocol in isolated tests only.
func AcquireServer(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, "server.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
func checkServerFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errStorage
	}
	return nil
}
func putServerFile(path string, data []byte) error { return os.WriteFile(path, data, 0600) }
