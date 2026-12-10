//go:build !windows

package install

import "errors"

// nativeMemory is read only on Windows; elsewhere the platform's own source is used.
func nativeMemory() (freeMiB, totalMiB int64, err error) {
	return 0, 0, errors.New("not Windows")
}
