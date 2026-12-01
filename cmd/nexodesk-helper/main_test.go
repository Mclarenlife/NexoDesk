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
	for _, args := range [][]string{nil, {"--status", "--bootstrap"}, {"--agent", "--status"}, {"--status", "--parent-pid", "1"}} {
		var out bytes.Buffer
		if run(context.Background(), args, strings.NewReader(""), &out, io.Discard) == 0 {
			t.Fatal("ambiguous mode accepted")
		}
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
