//go:build windows

package install

import (
	"fmt"
	"syscall"
	"unsafe"
)

// memoryStatusEx is the MEMORYSTATUSEX structure GlobalMemoryStatusEx fills.
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// nativeMemory reads the free physical memory of this Windows machine with GlobalMemoryStatusEx: ullAvailPhys is the
// memory free, ullTotalPhys the total.
func nativeMemory() (freeMiB, totalMiB int64, err error) {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	st := memoryStatusEx{Length: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	ok, _, callErr := proc.Call(uintptr(unsafe.Pointer(&st)))
	if ok == 0 {
		return 0, 0, fmt.Errorf("GlobalMemoryStatusEx: %w", callErr)
	}
	return bytesToMiB(st.AvailPhys), bytesToMiB(st.TotalPhys), nil
}

// bytesToMiB is a byte count in MiB.
func bytesToMiB(b uint64) int64 { return int64(b / (1024 * 1024)) }
