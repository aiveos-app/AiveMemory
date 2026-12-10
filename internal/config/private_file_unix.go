//go:build !windows

package config

import (
	"os"
	"syscall"
)

func createPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}

func privateFileMode(mode os.FileMode) bool { return mode.Perm()&0077 == 0 }

func preserveConfigMode(path string, original os.FileInfo) error {
	current, err := os.Stat(path)
	if err != nil {
		return err
	}
	previousOwner := original.Sys().(*syscall.Stat_t)
	currentOwner := current.Sys().(*syscall.Stat_t)
	if previousOwner.Uid != currentOwner.Uid || previousOwner.Gid != currentOwner.Gid {
		if err := os.Chown(path, int(previousOwner.Uid), int(previousOwner.Gid)); err != nil {
			return err
		}
	}
	return os.Chmod(path, original.Mode().Perm())
}
