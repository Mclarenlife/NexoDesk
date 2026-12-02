//go:build windows

package desktopsettings

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestWindowsDPAPIProtectedCredentialLifecycle(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{Dir: dir}
	ctx := context.Background()
	token := strings.Repeat("aB3_", 12)
	if got, err := m.TrustedToken(ctx, TokenRequest{Action: "read"}); err != nil || got != "" {
		t.Fatal("missing credential was not empty", err)
	}
	if _, err := m.TrustedToken(ctx, TokenRequest{Action: "write", Token: token}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "trusted-token.dpapi")
	ciphertext, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, []byte(token)) {
		t.Fatal("credential stored in plaintext")
	}
	if got, err := m.TrustedToken(ctx, TokenRequest{Action: "read"}); err != nil || got != token {
		t.Fatal("protected credential roundtrip failed", err)
	}
	if err = os.WriteFile(path, []byte("not a valid DPAPI envelope"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := m.TrustedToken(ctx, TokenRequest{Action: "read"}); err == nil || got != "" {
		t.Fatal("corrupt credential accepted")
	}
	if _, err := m.TrustedToken(ctx, TokenRequest{Action: "delete"}); err != nil {
		t.Fatal(err)
	}
	if got, err := m.TrustedToken(ctx, TokenRequest{Action: "read"}); err != nil || got != "" {
		t.Fatal("credential delete did not remove local token", err)
	}
}

func TestWindowsStartupEntryRoundtripIsolatedRegistry(t *testing.T) {
	// Exercise the native HKCU implementation under a disposable non-autorun key.
	// A crash during this test can never make a program run at the next login.
	keyPath := fmt.Sprintf(`Software\NexoDesk-Test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() {
		if err := registry.DeleteKey(registry.CURRENT_USER, keyPath); err != nil && err != registry.ErrNotExist {
			t.Error(err)
		}
	})
	app := filepath.Join(t.TempDir(), "directory with spaces", "NexoDesk.exe")
	if err := setRunValue(keyPath, "NexoDesk-test", app, true); err != nil {
		t.Fatal(err)
	}
	if got, err := readRunValue(keyPath, "NexoDesk-test"); err != nil || got != `"`+app+`"` {
		t.Fatal("startup path not quoted correctly", err)
	}
	if err := setRunValue(keyPath, "NexoDesk-test", app+".other", false); err == nil {
		t.Fatal("removed another installation's startup entry")
	}
	if err := setRunValue(keyPath, "NexoDesk-test", app, false); err != nil {
		t.Fatal(err)
	}
	if got, err := readRunValue(keyPath, "NexoDesk-test"); err != nil || got != "" {
		t.Fatal("startup entry remains", err)
	}
	if err := setRunValue(keyPath, "NexoDesk-test", app, false); err != nil {
		t.Fatal("disable is not idempotent", err)
	}
}
