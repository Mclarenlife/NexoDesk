//go:build windows

package agent

import (
	"fmt"
	"os"
	"syscall"
)

func acquireLock(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Share mode zero is an OS-held exclusive lock. Process exit releases it;
	// the marker file may remain and is harmless on the next start.
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, fmt.Errorf("agent data directory is already in use or inaccessible: %w", err)
	}
	return os.NewFile(uintptr(handle), path), nil
}
