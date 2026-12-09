//go:build !windows

package config

import "os"

func createPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}

func privateFileMode(mode os.FileMode) bool { return mode.Perm()&0077 == 0 }
