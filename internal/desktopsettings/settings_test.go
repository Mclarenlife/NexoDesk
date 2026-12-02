package desktopsettings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func boolPointer(v bool) *bool { return &v }

type fakeAutostart struct {
	enabled  bool
	calls    []bool
	afterSet func()
}

func (f *fakeAutostart) Enabled(string) (bool, error) { return f.enabled, nil }
func (f *fakeAutostart) Set(_ string, v bool) error {
	f.calls = append(f.calls, v)
	f.enabled = v
	if f.afterSet != nil {
		f.afterSet()
	}
	return nil
}

func TestDefaultsReadOnlyAndCapabilitiesOptIn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-created", "agent")
	m := &Manager{Dir: dir, Autostart: &fakeAutostart{}}
	p, err := m.Get()
	if err != nil || p.Autostart || p.PowerEnabled || p.WOLEnabled || len(p.WOLBroadcasts) != 0 {
		t.Fatalf("unsafe defaults: %+v %v", p, err)
	}
	if _, err = os.Stat(filepath.Dir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read created data")
	}
	list := []string{"192.168.2.255"}
	p, err = m.Apply(Request{Action: "set", PowerEnabled: boolPointer(true), WOLEnabled: boolPointer(true), WOLBroadcasts: &list})
	if err != nil || !p.PowerEnabled || !p.WOLEnabled {
		t.Fatal(p, err)
	}
	power, wol, got, err := Capabilities(dir)
	if err != nil || !power || !wol || !reflect.DeepEqual(got, list) {
		t.Fatal("capability reload lost explicit preferences")
	}
	p, err = m.Apply(Request{Action: "set", PowerEnabled: boolPointer(false), WOLEnabled: boolPointer(false)})
	if err != nil || p.PowerEnabled || p.WOLEnabled {
		t.Fatal("could not revoke local opt-in", err)
	}
}

func TestBroadcastValidationCannotAuthorizePublicNetworks(t *testing.T) {
	for _, values := range [][]string{{"255.255.255.255"}, {"8.8.8.8"}, {"127.0.0.1"}, {"169.254.1.255"}, {"::1"}, {"::ffff:192.168.1.255"}, {"192.168.1.255", "192.168.1.255"}, {"192.168.1.255 "}, make([]string, 9)} {
		if ValidateBroadcasts(values) == nil {
			t.Fatalf("invalid broadcast accepted: %q", values)
		}
	}
	if err := ValidateBroadcasts([]string{"10.1.2.255", "172.16.8.255", "192.168.0.255"}); err != nil {
		t.Fatal(err)
	}
	m := &Manager{Dir: t.TempDir(), Autostart: &fakeAutostart{}}
	if _, err := m.Apply(Request{Action: "set", WOLEnabled: boolPointer(true)}); err == nil {
		t.Fatal("enabled gateway without explicit allowlist")
	}
}

func TestCorruptPreferencesFailClosed(t *testing.T) {
	for _, contents := range []string{`{"version":1,"power_enabled":true,"wol_enabled":true}`, `{"version":2,"power_enabled":true}`, `{"version":1,"power_enabled":true,"admin_password":"private"}`, `{"version":1,"power_enabled":true} {}`, strings.Repeat("x", MaxSettingsSize+1)} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "desktop-preferences.json"), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		power, wol, _, err := Capabilities(dir)
		if err == nil || power || wol {
			t.Fatal("corrupt preferences enabled capabilities")
		}
	}
}

func TestApplicationCannotBeSubstitutedAndFailedSaveRollsBackStartup(t *testing.T) {
	dir := t.TempDir()
	backend := &fakeAutostart{enabled: true}
	m := &Manager{Dir: dir, AppPath: filepath.Join(dir, "NexoDesk.exe"), Autostart: backend}
	if _, err := m.Apply(Request{Action: "set", Autostart: boolPointer(false), AppPath: filepath.Join(dir, "unrelated.exe")}); err == nil || len(backend.calls) != 0 {
		t.Fatal("arbitrary startup path accepted")
	}
	backend.afterSet = func() { _ = os.Mkdir(m.path(), 0700) }
	if _, err := m.Apply(Request{Action: "set", Autostart: boolPointer(false)}); err == nil {
		t.Fatal("save unexpectedly succeeded")
	}
	if !backend.enabled || !reflect.DeepEqual(backend.calls, []bool{false, true}) {
		t.Fatal("startup was not rolled back after failed save")
	}
}

func TestTokensRejectMalformedValuesWithoutEchoing(t *testing.T) {
	m := &Manager{Dir: t.TempDir()}
	bad := "secret-that-must-not-be-echoed!"
	for _, request := range []TokenRequest{{Action: "write", Token: bad}, {Action: "read", Token: bad}, {Action: "delete", Token: bad}, {Action: bad}} {
		if token, err := m.TrustedToken(context.Background(), request); err == nil || token != "" || strings.Contains(err.Error(), bad) {
			t.Fatal("malformed credential accepted or echoed")
		}
	}
}
