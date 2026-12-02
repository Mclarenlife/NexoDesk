//go:build !windows && !darwin

package desktopsettings

import (
	"context"
	"os"
)

type platformAutostart struct{}

func (platformAutostart) Enabled(string) (bool, error)         { return false, nil }
func (platformAutostart) Set(string, bool) error               { return ErrUnsupported }
func validateApplication(string) error                         { return ErrUnsupported }
func replaceFile(source, target string) error                  { return os.Rename(source, target) }
func readTrustedToken(context.Context, string) (string, error) { return "", ErrUnsupported }
func writeTrustedToken(context.Context, string, string) error  { return ErrUnsupported }
func deleteTrustedToken(context.Context, string) error         { return ErrUnsupported }
