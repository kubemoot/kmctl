package install

import (
	"errors"
	"testing"
)

func TestWindowsFreeMemoryComesFromTheSystemCall(t *testing.T) {
	d := &Deps{GOOS: "windows", NativeMemory: func() (int64, int64, error) { return 9000, 16000, nil }}
	got, err := d.HostMemory(t.Context())
	expect(t, err == nil && got.FreeMiB == 9000 && got.Source == "windows", "reading %+v, %v", got, err)
}

func TestWindowsMemoryErrorIsMemoryUnknown(t *testing.T) {
	d := &Deps{GOOS: "windows", NativeMemory: func() (int64, int64, error) { return 0, 0, errors.New("denied") }}
	_, err := d.HostMemory(t.Context())
	expect(t, errors.Is(err, ErrMemoryUnknown), "error %v", err)
}

func TestUnknownPlatformStillSaysMemoryCannotBeRead(t *testing.T) {
	_, err := (&Deps{GOOS: "plan9"}).HostMemory(t.Context())
	expect(t, errors.Is(err, ErrMemoryUnknown), "error %v", err)
}
