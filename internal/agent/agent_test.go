package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nexodesk/internal/protocol"
)

func readyAgent(t *testing.T, enabled bool) (*Agent, ed25519.PrivateKey, protocol.Command) {
	t.Helper()
	a, err := New(Config{Server: "http://127.0.0.1:8080", DataDir: t.TempDir(), Dev: true, EnablePower: enabled})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a.pub = pub
	a.state = &state{Version: 1, Server: a.config.Server, DeviceID: "dev-1", DeviceToken: strings.Repeat("s", 43),
		ServerPublicKey: base64.StdEncoding.EncodeToString(pub), Ledger: map[string]*record{}}
	if err := a.persist(); err != nil {
		t.Fatal(err)
	}
	command := protocol.Command{ID: "cmd-1", DeviceID: "dev-1", Action: "shutdown", AllowPower: enabled, CreatedAt: time.Now().Unix(), ExpiresAt: time.Now().Unix() + 45}
	if err := protocol.Sign(&command, key); err != nil {
		t.Fatal(err)
	}
	return a, key, command
}

func TestDryRunAndGetStatusNeverExecute(t *testing.T) {
	a, key, command := readyAgent(t, false)
	a.execute = func(context.Context, string) (string, string) {
		t.Fatal("dry run called the operating system")
		return "", ""
	}
	if err := a.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if a.state.Ledger[command.ID].Result.Status != "simulated" {
		t.Fatal("dry run should be visibly simulated")
	}
	command.ID, command.Action = "cmd-2", "get_status"
	_ = protocol.Sign(&command, key)
	if err := a.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if a.state.Ledger[command.ID].Result.Status != "succeeded" {
		t.Fatal("status query did not succeed")
	}
}

func TestDurableReplayProtectionAcrossRestart(t *testing.T) {
	a, _, command := readyAgent(t, true)
	calls := 0
	executor := func(context.Context, string) (string, string) { calls++; return "accepted", "test fake" }
	a.execute = executor
	if err := a.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if err := a.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	a.Close()
	b, err := New(a.config)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.execute = executor
	if err := b.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("expected exactly one execution across restart, got %d", calls)
	}
}

func TestSimulationCannotEscalateWhenLocalPowerIsEnabled(t *testing.T) {
	a, key, command := readyAgent(t, true)
	command.AllowPower = false
	if err := protocol.Sign(&command, key); err != nil {
		t.Fatal(err)
	}
	a.execute = func(context.Context, string) (string, string) {
		t.Fatal("a signed simulation was escalated to a real power operation")
		return "", ""
	}
	if err := a.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if a.state.Ledger[command.ID].Result.Status != "simulated" {
		t.Fatal("a simulation must remain simulated regardless of local enable-power flag")
	}
}

func TestPersistenceFailurePreventsExecution(t *testing.T) {
	a, _, command := readyAgent(t, true)
	a.save = func(string, *state) error { return errors.New("disk unavailable") }
	a.execute = func(context.Context, string) (string, string) {
		t.Fatal("system operation occurred without durable replay record")
		return "", ""
	}
	var persistence persistenceError
	if err := a.Handle(context.Background(), command); !errors.As(err, &persistence) {
		t.Fatalf("expected persistence error, got %v", err)
	}
}

func TestCrashAfterExecutionLeavesUnknownAndNeverRetries(t *testing.T) {
	a, _, command := readyAgent(t, true)
	saves, calls := 0, 0
	a.save = func(path string, s *state) error {
		saves++
		if saves == 2 {
			return errors.New("simulated crash before recording result")
		}
		return atomicSave(path, s)
	}
	executor := func(context.Context, string) (string, string) { calls++; return "accepted", "test fake" }
	a.execute = executor
	if a.Handle(context.Background(), command) == nil {
		t.Fatal("expected post-execution persistence failure")
	}
	a.Close()
	b, err := New(a.config)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.execute = executor
	if err := b.Handle(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	rec := b.state.Ledger[command.ID]
	if calls != 1 || rec.Result.Status != "unknown" || !rec.Pending {
		t.Fatalf("ambiguous operation must remain unknown without reexecution: %#v, calls=%d", rec, calls)
	}
}

func TestSignatureAndDeadlineCheckedBeforeExecution(t *testing.T) {
	a, _, command := readyAgent(t, true)
	a.execute = func(context.Context, string) (string, string) {
		t.Fatal("invalid command reached executor")
		return "", ""
	}
	bad := command
	bad.Action = "restart"
	if a.Handle(context.Background(), bad) == nil {
		t.Fatal("tampered command accepted")
	}
	a.now = func() time.Time { return time.Unix(command.ExpiresAt, 0) }
	if a.Handle(context.Background(), command) == nil {
		t.Fatal("expired command accepted")
	}
	if len(a.state.Ledger) != 0 {
		t.Fatal("invalid commands polluted the execution ledger")
	}
}

func TestHTTPOriginValidation(t *testing.T) {
	tests := []struct {
		url string
		dev bool
		ok  bool
	}{
		{"https://panel.example.com", false, true},
		{"http://panel.example.com", true, false},
		{"http://127.0.0.1:8080", false, false},
		{"http://127.0.0.1:8080/", true, true},
		{"http://[::1]:8080", true, true},
		{"https://user:secret@example.com", false, false},
		{"https://example.com/path", false, false},
		{"https://example.com?token=x", false, false},
		{"file:///etc/passwd", true, false},
	}
	for _, tt := range tests {
		_, err := normalizedServer(tt.url, tt.dev)
		if (err == nil) != tt.ok {
			t.Errorf("origin %q dev=%v: %v", tt.url, tt.dev, err)
		}
	}
}

func TestRedirectCannotLeakCredentials(t *testing.T) {
	redirected := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			redirected = true
		}
		http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	a, _, _ := readyAgent(t, false)
	a.config.Server = srv.URL
	if a.request(context.Background(), "/source", struct{}{}, nil, true) == nil {
		t.Fatal("redirect should fail")
	}
	if redirected {
		t.Fatal("credentials followed an HTTP redirect")
	}
}

func TestUntrustedTLSAndOversizedResponsesRejected(t *testing.T) {
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer tlsServer.Close()
	a, _, _ := readyAgent(t, false)
	a.config.Server = tlsServer.URL
	if err := a.request(context.Background(), "/api/v1/agent/poll", struct{}{}, nil, true); err == nil {
		t.Fatal("untrusted HTTPS certificate must be rejected")
	}
	largeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", (64<<10)+1))
	}))
	defer largeServer.Close()
	a.config.Server = largeServer.URL
	if err := a.request(context.Background(), "/api/v1/agent/poll", struct{}{}, nil, true); err == nil {
		t.Fatal("oversized response must be rejected")
	}
}

func TestCancelledRequestNeverExecutes(t *testing.T) {
	a, _, command := readyAgent(t, true)
	a.execute = func(context.Context, string) (string, string) {
		t.Fatal("cancelled context reached executor")
		return "", ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.Handle(ctx, command); err != nil {
		t.Fatal(err)
	}
	if a.state.Ledger[command.ID].Result.Status != "failed" {
		t.Fatal("cancelled command must be reported as not executed")
	}
}

func TestEnrollmentPollAndResultRetry(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	command := protocol.Command{ID: "cmd-1", DeviceID: "dev-1", Action: "restart", CreatedAt: time.Now().Unix(), ExpiresAt: time.Now().Unix() + 45}
	_ = protocol.Sign(&command, key)
	enrolls, polls, resultPosts := 0, 0, 0
	deviceToken := strings.Repeat("x", 43)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/devices/enroll" && r.Header.Get("Authorization") != "Bearer "+deviceToken {
			t.Error("missing independent device credential")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/devices/enroll":
			enrolls++
			var req protocol.EnrollRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Token != strings.Repeat("e", 32) || req.Name != "Test device" {
				t.Error("unexpected enrollment input")
			}
			_ = json.NewEncoder(w).Encode(protocol.EnrollResponse{DeviceID: "dev-1", DeviceToken: deviceToken,
				ServerPublicKey: base64.StdEncoding.EncodeToString(pub)})
		case "/api/v1/agent/poll":
			polls++
			_ = json.NewEncoder(w).Encode(protocol.PollResponse{Commands: []protocol.Command{command}})
		case "/api/v1/agent/results":
			resultPosts++
			var req protocol.ResultRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Status != "simulated" || req.CommandID != command.ID {
				t.Error("unexpected power result")
			}
			if resultPosts == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "enroll.txt")
	if err := os.WriteFile(tokenFile, []byte(strings.Repeat("e", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{Server: srv.URL, DataDir: filepath.Join(dir, "state"), Name: "Test device", Dev: true, EnrollTokenFile: tokenFile})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.execute = func(context.Context, string) (string, string) {
		t.Fatal("integration test must never execute power operations")
		return "", ""
	}
	if err := a.Enroll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.Enroll(context.Background()); err != nil || enrolls != 1 {
		t.Fatal("existing credentials should avoid consuming enrollment token again")
	}
	if a.Poll(context.Background()) == nil {
		t.Fatal("first result submission should have failed")
	}
	if !a.state.Ledger[command.ID].Pending {
		t.Fatal("unacknowledged result must remain pending")
	}
	if err := a.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if resultPosts != 2 || polls != 2 || a.state.Ledger[command.ID].Pending {
		t.Fatalf("unexpected retry behavior: results=%d, polls=%d", resultPosts, polls)
	}
}

func TestOriginPinAndExclusiveStateLock(t *testing.T) {
	a, _, _ := readyAgent(t, false)
	if b, err := New(a.config); err == nil {
		b.Close()
		t.Fatal("two processes must not share a replay ledger concurrently")
	}
	a.Close()
	config := a.config
	config.Server = "https://another.example.com"
	if b, err := New(config); err == nil {
		b.Close()
		t.Fatal("saved credential must not be sent to another server")
	}
}

func TestFixedPowerCommands(t *testing.T) {
	tests := []struct {
		platform, action string
		args             []string
	}{
		{"windows", "shutdown", []string{"/s", "/t", "0"}},
		{"windows", "restart", []string{"/r", "/t", "0"}},
		{"linux", "shutdown", []string{"poweroff"}},
		{"darwin", "restart", []string{"-r", "now"}},
	}
	for _, tt := range tests {
		program, args, err := powerCommand(tt.platform, `C:\Windows`, tt.action)
		if err != nil || program == "" || !reflect.DeepEqual(args, tt.args) {
			t.Fatalf("unexpected command for %s/%s: %q %q %v", tt.platform, tt.action, program, args, err)
		}
		for _, arg := range args {
			if arg == "/f" || strings.Contains(arg, ";") {
				t.Fatal("unsafe command argument")
			}
		}
	}
	if _, _, err := powerCommand("windows", `C:\Windows`, "shell"); err == nil {
		t.Fatal("arbitrary action must be rejected")
	}
}
