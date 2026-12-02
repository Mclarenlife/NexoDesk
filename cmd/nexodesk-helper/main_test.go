package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nexodesk/internal/agent"
)

func TestStatusCLIIsReadOnlyAndPublic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "never-created", "agent")
	var out bytes.Buffer
	code := run(context.Background(), []string{"--status", "--data", dir}, strings.NewReader(""), &out, io.Discard)
	if code != 0 {
		t.Fatal(code, out.String())
	}
	var status map[string]any
	if json.Unmarshal(out.Bytes(), &status) != nil || len(status) != 2 || status["enrolled"] != false || status["device_id"] != "" {
		t.Fatal("status output exposed unexpected fields")
	}
	if _, err := os.Stat(filepath.Dir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status CLI created data or lock files")
	}
}

func TestBootstrapCLIRejectsMalformedInputWithoutEchoingSecrets(t *testing.T) {
	secret := "must-not-appear-in-output"
	inputs := []string{
		`{"password":"` + secret + `", "unexpected":"value"}`,
		`{"password":"` + secret + `"} {}`,
		`{"password":"` + secret,
		`null`,
		`[]`,
		strings.Repeat(secret, 1000),
	}
	for _, input := range inputs {
		var out, diagnostics bytes.Buffer
		code := run(context.Background(), []string{"--bootstrap", "--data", filepath.Join(t.TempDir(), "agent")}, strings.NewReader(input), &out, &diagnostics)
		if code == 0 {
			t.Fatal("invalid stdin was accepted")
		}
		if strings.Contains(out.String(), secret) || strings.Contains(diagnostics.String(), secret) {
			t.Fatal("malformed login input leaked its password")
		}
		var failure map[string]any
		if json.Unmarshal(out.Bytes(), &failure) != nil || failure["status"] != "invalid_request" || len(failure) != 2 {
			t.Fatal("invalid error contract")
		}
	}
}

func TestHelperRequiresExactlyOneMode(t *testing.T) {
	for _, args := range [][]string{nil, {"--status", "--bootstrap"}, {"--agent", "--status"}, {"--status", "--parent-pid", "1"}, {"--preferences", "--trust-token"}} {
		var out bytes.Buffer
		if run(context.Background(), args, strings.NewReader(""), &out, io.Discard) == 0 {
			t.Fatal("ambiguous mode accepted")
		}
	}
}

func TestPreferencesCLIIsReadOnlyAndRejectsUnexpectedFields(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "unused", "agent")
	var out bytes.Buffer
	if run(context.Background(), []string{"--preferences", "--data", dir}, strings.NewReader(`{"action":"get"}`), &out, io.Discard) != 0 {
		t.Fatal(out.String())
	}
	var settings map[string]any
	if json.Unmarshal(out.Bytes(), &settings) != nil || settings["power_enabled"] != false || settings["wol_enabled"] != false {
		t.Fatal("unsafe preference defaults")
	}
	if _, err := os.Stat(filepath.Dir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read preferences created files")
	}
	for _, input := range []string{`{"action":"get","power_enabled":true}`, `{"action":"get","secret":"never-echo-me"}`, `{"action":"set","power_enabled":true} {}`, `null`} {
		out.Reset()
		if run(context.Background(), []string{"--preferences", "--data", dir}, strings.NewReader(input), &out, io.Discard) == 0 {
			t.Fatal("invalid settings input accepted")
		}
		if strings.Contains(out.String(), "never-echo-me") {
			t.Fatal("settings input leaked")
		}
	}
}

func TestProtectedTokenCLIRejectsSecretsInErrorOutput(t *testing.T) {
	var out, diagnostic bytes.Buffer
	input := `{"action":"write","token":"never-echo-private-token"}`
	if run(context.Background(), []string{"--trust-token", "--data", t.TempDir()}, strings.NewReader(input), &out, &diagnostic) == 0 {
		t.Fatal("malformed credential accepted")
	}
	if strings.Contains(out.String()+diagnostic.String(), "never-echo-private-token") {
		t.Fatal("credential leaked")
	}
}

func TestRevokedBindingExitCodeStopsAutomaticRestart(t *testing.T) {
	var out bytes.Buffer
	if code := writeError(&out, agent.ErrBindingRejected); code != 3 || !strings.Contains(out.String(), `"status":"rebind_required"`) {
		t.Fatal("revocation was not distinguished from transient failure")
	}
}

func TestParentWatchStopsAgentContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); watchParent(ctx, cancel, func() bool { return false }) }()
	select {
	case <-done:
		if ctx.Err() == nil {
			t.Fatal("parent death did not cancel Agent")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("parent watcher did not stop")
	}
	if _, _, err := parentWatch(-1); err == nil {
		t.Fatal("invalid parent PID accepted")
	}
	alive, release, err := parentWatch(os.Getppid())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !alive() {
		t.Fatal("actual test parent should be alive")
	}
}
