// Package desktopsettings owns opt-in, current-user desktop preferences.
package desktopsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const MaxSettingsSize = 8192
const trustService = "site.mclary.nexodesk.management:https://desk.mclary.site"

var ErrUnsupported = errors.New("this setting is unavailable on this platform")

type Preferences struct {
	Version               int      `json:"version"`
	Autostart             bool     `json:"autostart"`
	PowerEnabled          bool     `json:"power_enabled"`
	WOLEnabled            bool     `json:"wol_enabled"`
	WOLBroadcasts         []string `json:"wol_broadcasts"`
	AppPath               string   `json:"app_path"`
	AutostartSupported    bool     `json:"autostart_supported"`
	TrustStorageSupported bool     `json:"trust_storage_supported"`
}
type storedPreferences struct {
	Version       int      `json:"version"`
	PowerEnabled  bool     `json:"power_enabled"`
	WOLEnabled    bool     `json:"wol_enabled"`
	WOLBroadcasts []string `json:"wol_broadcasts"`
}
type Request struct {
	Action        string    `json:"action"`
	Autostart     *bool     `json:"autostart,omitempty"`
	PowerEnabled  *bool     `json:"power_enabled,omitempty"`
	WOLEnabled    *bool     `json:"wol_enabled,omitempty"`
	WOLBroadcasts *[]string `json:"wol_broadcasts,omitempty"`
	AppPath       string    `json:"app_path,omitempty"`
}
type AutostartBackend interface {
	Enabled(string) (bool, error)
	Set(string, bool) error
}
type Manager struct {
	Dir, AppPath string
	Autostart    AutostartBackend
}

func New(dir string) (*Manager, error) {
	helper, err := os.Executable()
	if err != nil {
		return nil, err
	}
	name := "NexoDesk"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return &Manager{Dir: dir, AppPath: filepath.Join(filepath.Dir(helper), name), Autostart: platformAutostart{}}, nil
}
func ValidateBroadcasts(values []string) error {
	if len(values) > 8 {
		return errors.New("at most eight local broadcast addresses")
	}
	seen := map[string]bool{}
	for _, value := range values {
		ip := net.ParseIP(value)
		if ip == nil || ip.To4() == nil || !ip.IsPrivate() || ip.String() != value || seen[value] {
			return errors.New("expected distinct private IPv4 broadcast addresses")
		}
		seen[value] = true
	}
	return nil
}
func (m *Manager) path() string { return filepath.Join(m.Dir, "desktop-preferences.json") }
func readFile(path string, max int) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > int64(max) {
		return nil, errors.New("invalid private settings file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil || len(b) > max {
		return nil, errors.New("settings size exceeded")
	}
	return b, nil
}
func (m *Manager) load() (storedPreferences, error) {
	p := storedPreferences{Version: 1, WOLBroadcasts: []string{}}
	data, err := readFile(m.path(), MaxSettingsSize)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || p.Version != 1 || ValidateBroadcasts(p.WOLBroadcasts) != nil || (p.WOLEnabled && len(p.WOLBroadcasts) == 0) {
		return storedPreferences{}, errors.New("invalid desktop preferences; refusing to enable capabilities")
	}
	return p, nil
}

// Capabilities is read at each helper start. Corrupt settings never enable power/WoL.
func Capabilities(dir string) (bool, bool, []string, error) {
	p, err := (&Manager{Dir: dir}).load()
	return p.PowerEnabled, p.WOLEnabled, p.WOLBroadcasts, err
}
func (m *Manager) Get() (Preferences, error) {
	p, err := m.load()
	if err != nil {
		return Preferences{}, err
	}
	supported := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	enabled := false
	if m.Autostart != nil && supported {
		enabled, err = m.Autostart.Enabled(m.AppPath)
		if err != nil {
			return Preferences{}, err
		}
	}
	return Preferences{p.Version, enabled, p.PowerEnabled, p.WOLEnabled, p.WOLBroadcasts, m.AppPath, supported, supported}, nil
}
func (m *Manager) Apply(r Request) (Preferences, error) {
	if r.Action != "set" || (r.Autostart == nil && r.PowerEnabled == nil && r.WOLEnabled == nil && r.WOLBroadcasts == nil) {
		return Preferences{}, errors.New("no settings requested")
	}
	if r.AppPath != "" && !samePath(r.AppPath, m.AppPath) {
		return Preferences{}, errors.New("startup executable must be the bundled NexoDesk application")
	}
	p, err := m.load()
	if err != nil {
		return Preferences{}, err
	}
	if r.PowerEnabled != nil {
		p.PowerEnabled = *r.PowerEnabled
	}
	if r.WOLEnabled != nil {
		p.WOLEnabled = *r.WOLEnabled
	}
	if r.WOLBroadcasts != nil {
		p.WOLBroadcasts = append([]string{}, (*r.WOLBroadcasts)...)
	}
	if err = ValidateBroadcasts(p.WOLBroadcasts); err != nil {
		return Preferences{}, err
	}
	if p.WOLEnabled && len(p.WOLBroadcasts) == 0 {
		return Preferences{}, errors.New("configure a local broadcast address before enabling Wake-on-LAN")
	}
	previous := false
	changed := false
	if r.Autostart != nil {
		if m.Autostart == nil {
			return Preferences{}, ErrUnsupported
		}
		if *r.Autostart {
			if err = validateApplication(m.AppPath); err != nil {
				return Preferences{}, err
			}
		}
		previous, err = m.Autostart.Enabled(m.AppPath)
		if err != nil {
			return Preferences{}, err
		}
		if previous != *r.Autostart {
			if err = m.Autostart.Set(m.AppPath, *r.Autostart); err != nil {
				return Preferences{}, err
			}
			changed = true
		}
	}
	data, _ := json.MarshalIndent(p, "", "  ")
	if err = atomicWrite(m.path(), data); err != nil {
		if changed {
			_ = m.Autostart.Set(m.AppPath, previous)
		}
		return Preferences{}, err
	}
	return m.Get()
}
func samePath(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
func regularApplication(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("application executable must be a regular installed file")
	}
	return nil
}
func atomicWrite(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return errors.New("refusing to replace non-regular settings file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".nexodesk-settings-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return replaceFile(name, path)
}
func (m *Manager) TrustedToken(ctx context.Context, r TokenRequest) (string, error) {
	switch r.Action {
	case "read":
		if r.Token != "" {
			return "", errors.New("read must not contain a token")
		}
		return readTrustedToken(ctx, m.Dir)
	case "write":
		if !validToken(r.Token) {
			return "", errors.New("invalid trusted-device token")
		}
		return "", writeTrustedToken(ctx, m.Dir, r.Token)
	case "delete":
		if r.Token != "" {
			return "", errors.New("delete must not contain a token")
		}
		return "", deleteTrustedToken(ctx, m.Dir)
	default:
		return "", errors.New("invalid token action")
	}
}

type TokenRequest struct {
	Action string `json:"action"`
	Token  string `json:"token,omitempty"`
}

func validToken(token string) bool {
	if len(token) < 32 || len(token) > 256 {
		return false
	}
	for _, c := range token {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
