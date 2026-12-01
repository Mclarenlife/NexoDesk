package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nexodesk/internal/protocol"
)

func TestInspectAbsentBindingHasNoFilesystemSideEffects(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-created", "agent")
	status, err := InspectBinding(Config{Server: "https://desk.example.com", DataDir: dir})
	if err != nil || status.Enrolled || status.DeviceID != "" {
		t.Fatal("unexpected status for absent binding")
	}
	if _, err := os.Stat(filepath.Dir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status inspection created directories or files")
	}
}

func TestMemoryEnrollmentRequiresDurableCredentials(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.EnrollResponse{DeviceID: "device-1", DeviceToken: strings.Repeat("x", 43), ServerPublicKey: base64.StdEncoding.EncodeToString(pub)})
	}))
	defer srv.Close()
	a, err := New(Config{Server: srv.URL, Dev: true, DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.save = func(string, *state) error { return errors.New("disk write refused") }
	if err := a.EnrollWithToken(context.Background(), strings.Repeat("e", 43)); !errors.Is(err, ErrBindingPersistence) {
		t.Fatal("failed credential persistence was reported as enrollment success")
	}
	if a.BindingStatus().Enrolled {
		t.Fatal("failed persistence retained an active in-memory binding")
	}
	if _, err := os.Stat(a.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed persistence wrote credentials")
	}
}

func TestExistingEnrollmentCannotResetReplayLedger(t *testing.T) {
	a, _, command := readyAgent(t, false)
	if err := a.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(a.path)
	if err := a.EnrollWithToken(context.Background(), "not-even-a-valid-token"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(a.path)
	if !bytes.Equal(before, after) || len(a.state.Ledger) != 1 {
		t.Fatal("reenrollment replaced an existing identity or replay ledger")
	}
}

func TestCheckBindingValidatesIdentityAndNeverFollowsRedirect(t *testing.T) {
	mode, leaks := "wrong-id", 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/leak" {
			leaks++
		}
		if r.URL.Path != "/api/v1/agent/identity" {
			t.Error("identity check used a mutating endpoint")
		}
		if mode == "redirect" {
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
			return
		}
		if r.Method != http.MethodGet || r.URL.RawQuery != "" {
			t.Error("identity check used unsafe request shape")
		}
		_, _ = w.Write([]byte(`{"device_id":"other-device"}`))
	}))
	defer srv.Close()
	a, _, _ := readyAgent(t, false)
	a.config.Server, a.state.Server = srv.URL, srv.URL
	if err := a.persist(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(a.path)
	if _, err := CheckBinding(context.Background(), a.config); !errors.Is(err, ErrBindingRejected) {
		t.Fatal("wrong identity was accepted")
	}
	mode = "redirect"
	if _, err := CheckBinding(context.Background(), a.config); err == nil {
		t.Fatal("identity redirect accepted")
	}
	if leaks != 0 {
		t.Fatal("device token followed redirect")
	}
	after, _ := os.ReadFile(a.path)
	if !bytes.Equal(before, after) {
		t.Fatal("identity check changed local state")
	}
}
