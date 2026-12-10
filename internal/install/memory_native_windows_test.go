//go:build windows

package install

import "testing"

// On a real Windows machine GlobalMemoryStatusEx reports free memory no larger than the total.
func TestNativeWindowsMemoryIsRead(t *testing.T) {
	free, total, err := nativeMemory()
	expect(t, err == nil && free > 0 && total >= free, "free %d total %d err %v", free, total, err)
}

func TestBytesToMiB(t *testing.T) {
	expect(t, bytesToMiB(0) == 0 && bytesToMiB(1<<20) == 1 && bytesToMiB(3<<30) == 3072, "conversion")
}
