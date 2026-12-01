//go:build linux || darwin

package agent

import "os"

func replaceState(source, target string) error {
	return os.Rename(source, target)
}
