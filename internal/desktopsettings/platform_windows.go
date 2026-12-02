//go:build windows

package desktopsettings

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const runPath = `Software\Microsoft\Windows\CurrentVersion\Run`
const runName = "NexoDesk"

type platformAutostart struct{}

func startupCommand(app string) string { return `"` + app + `"` }
func readRunValue(path, name string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	value, _, err := key.GetStringValue(name)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return "", nil
	}
	return value, err
}
func setRunValue(path, name, app string, enabled bool) error {
	existing, err := readRunValue(path, name)
	if err != nil {
		return err
	}
	if existing != "" && existing != startupCommand(app) {
		return errors.New("startup entry points to another location; remove the old NexoDesk startup entry first")
	}
	if !enabled && existing == "" {
		return nil
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if enabled {
		return key.SetStringValue(name, startupCommand(app))
	}
	return key.DeleteValue(name)
}
func (platformAutostart) Enabled(app string) (bool, error) {
	value, err := readRunValue(runPath, runName)
	if err != nil {
		return false, err
	}
	if value != "" && value != startupCommand(app) {
		return false, errors.New("NexoDesk startup entry points to another location")
	}
	return value == startupCommand(app), nil
}
func (platformAutostart) Set(app string, enabled bool) error {
	return setRunValue(runPath, runName, app, enabled)
}
func validateApplication(path string) error {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Base(path), "NexoDesk.exe") || strings.ContainsAny(path, "\x00\r\n\"") {
		return errors.New("invalid NexoDesk executable path")
	}
	return regularApplication(path)
}
func replaceFile(source, target string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func blob(data []byte) *windows.DataBlob {
	if len(data) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
}
func protect(data []byte, decrypt bool) ([]byte, error) {
	entropy := []byte(trustService)
	var out windows.DataBlob
	var err error
	if decrypt {
		err = windows.CryptUnprotectData(blob(data), nil, blob(entropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptProtectData(blob(data), nil, blob(entropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, errors.New("Windows protected credential storage failed")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	memory := unsafe.Slice(out.Data, int(out.Size))
	result := append([]byte{}, memory...)
	for i := range memory {
		memory[i] = 0
	}
	return result, nil
}
func readTrustedToken(_ context.Context, dir string) (string, error) {
	data, err := readFile(filepath.Join(dir, "trusted-token.dpapi"), MaxSettingsSize)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	clear, err := protect(data, true)
	if err != nil {
		return "", err
	}
	defer func() {
		for i := range clear {
			clear[i] = 0
		}
	}()
	token := string(clear)
	if !validToken(token) {
		return "", errors.New("invalid protected credential")
	}
	return token, nil
}
func writeTrustedToken(_ context.Context, dir, token string) error {
	data, err := protect([]byte(token), false)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dir, "trusted-token.dpapi"), data)
}
func deleteTrustedToken(_ context.Context, dir string) error {
	path := filepath.Join(dir, "trusted-token.dpapi")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("refusing non-regular credential")
	}
	return os.Remove(path)
}
