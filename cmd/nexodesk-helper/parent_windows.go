//go:build windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func parentWatch(pid int) (func() bool, func(), error) {
	if pid <= 0 || uint64(pid) > uint64(^uint32(0)) || pid != os.Getppid() {
		return nil, nil, errors.New("invalid parent process")
	}
	const synchronize = 0x00100000
	handle, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		return nil, nil, err
	}
	alive := func() bool {
		result, err := syscall.WaitForSingleObject(handle, 0)
		return err == nil && result == syscall.WAIT_TIMEOUT
	}
	return alive, func() { _ = syscall.CloseHandle(handle) }, nil
}
