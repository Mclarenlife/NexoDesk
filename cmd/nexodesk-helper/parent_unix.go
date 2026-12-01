//go:build linux || darwin

package main

import (
	"errors"
	"os"
	"syscall"
)

func parentWatch(pid int) (func() bool, func(), error) {
	if pid <= 0 || pid != os.Getppid() {
		return nil, nil, errors.New("expected desktop parent process")
	}
	alive := func() bool {
		// Parent changes on reparenting, even if its old PID has been reused.
		if os.Getppid() != pid {
			return false
		}
		err := syscall.Kill(pid, 0)
		return err == nil || err == syscall.EPERM
	}
	return alive, func() {}, nil
}
