//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func defaultDir() (string, error) {
	base, err := os.UserConfigDir()
	return filepath.Join(base, "tailremote", "address-book-host"), err
}

func prepare(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return errors.New("нужен закрытый каталог текущего пользователя с правами 0700")
	}
	return nil
}

// Changes acquire the same exclusive server.lock as the Linux host.
func requireStopped() error { return nil }
