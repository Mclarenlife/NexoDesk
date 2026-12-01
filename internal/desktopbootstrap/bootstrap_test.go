package desktopbootstrap_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nexodesk/internal/agent"
	"nexodesk/internal/desktopbootstrap"
	"nexodesk/internal/server"
)

const password = "desktop-bootstrap-test-password"

type observedServer struct {
	endpoint       *httptest.Server
	backend        *server.Server
	mu             sync.Mutex
	paths          map[string]int
	cookie         *http.Cookie
	csrf           string
	identityStatus int
	denyToken      bool
}

func newServer(t *testing.T) *observedServer {
	t.Helper()
	o := &observedServer{paths: map[string]int{}}
	o.endpoint = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.paths[r.URL.Path]++
		identityStatus, denyToken := o.identityStatus, o.denyToken
		o.mu.Unlock()
		if r.URL.Path == "/api/v1/agent/identity" && identityStatus != 0 {
			w.WriteHeader(identityStatus)
			return
		}
		if r.URL.Path == "/api/v1/enrollment-tokens" && denyToken {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		recorder := httptest.NewRecorder()
		o.backend.Handler().ServeHTTP(recorder, r)
		if r.URL.Path == "/api/v1/auth/login" && recorder.Code == http.StatusOK {
			var login struct {
				CSRF string `json:"csrf_token"`
			}
			_ = json.Unmarshal(recorder.Body.Bytes(), &login)
			o.mu.Lock()
			o.cookie = recorder.Result().Cookies()[0]
			o.csrf = login.CSRF
			o.mu.Unlock()
		}
		for key, values := range recorder.Header() {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(recorder.Code)
		_, _ = w.Write(recorder.Body.Bytes())
	}))
	origin := "http://" + o.endpoint.Listener.Addr().String()
	backend, err := server.New(server.Config{DataDir: t.TempDir(), Origin: origin, Dev: true, InitialPassword: password, Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	o.backend = backend
	o.endpoint.Start()
	t.Cleanup(func() { o.endpoint.Close(); o.backend.Close() })
	return o
}

func request() desktopbootstrap.Request {
	return desktopbootstrap.Request{Password: password, Name: "integrated-desktop", RustDeskID: "123456789"}
}

func TestDesktopBootstrapRegistersWithoutExposingSecretsAndReuses(t *testing.T) {
	srv := newServer(t)
	config := desktopbootstrap.Config{Server: srv.endpoint.URL, DataDir: filepath.Join(t.TempDir(), "agent"), Dev: true}
	result, err := desktopbootstrap.Run(context.Background(), config, request())
	if err != nil {
		t.Fatal(err)
	}
	if result.DeviceID == "" || result.Status != "enrolled" {
		t.Fatal("missing public enrollment result")
	}
	encoded, _ := json.Marshal(result)
	var public map[string]any
	_ = json.Unmarshal(encoded, &public)
	if len(public) != 2 || strings.Contains(string(encoded), password) {
		t.Fatal("UI result exposed more than device ID and status")
	}
	path := filepath.Join(config.DataDir, "agent.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(before, []byte(password)) {
		t.Fatal("owner password persisted in device state")
	}
	entries, err := os.ReadDir(config.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "agent.json" && entry.Name() != "agent.lock" {
			t.Fatal("bootstrap wrote an unexpected credential artifact")
		}
	}
	// Retain a valid old replay entry to ensure reuse never resets the ledger.
	var state map[string]any
	if json.Unmarshal(before, &state) != nil {
		t.Fatal("invalid persisted state")
	}
	state["ledger"] = map[string]any{"historic-command": map[string]any{"expires_at": 1, "pending": false, "result": map[string]any{"device_id": result.DeviceID, "command_id": "historic-command", "status": "unknown", "result": "previous interrupted operation"}}}
	before, _ = json.Marshal(state)
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	// Status is readable even while the Agent owns its exclusive execution lock.
	a, err := agent.New(config.AgentConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	status, err := agent.InspectBinding(config.AgentConfig())
	if err != nil || !status.Enrolled || status.DeviceID != result.DeviceID {
		t.Fatal("status unavailable while Agent is running")
	}
	reused, err := desktopbootstrap.Run(context.Background(), config, desktopbootstrap.Request{})
	if err != nil || reused.Status != "reused" || reused.DeviceID != result.DeviceID {
		t.Fatal("existing binding did not reuse without a password", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("reuse changed credentials or replay ledger")
	}
	srv.mu.Lock()
	logins, enrolls, logouts := srv.paths["/api/v1/auth/login"], srv.paths["/api/v1/devices/enroll"], srv.paths["/api/v1/auth/logout"]
	cookie := srv.cookie
	srv.mu.Unlock()
	if logins != 1 || enrolls != 1 || logouts != 1 {
		t.Fatal("reuse repeated enrollment or bootstrap session was not logged out")
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/auth/session", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	srv.backend.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatal("owner bootstrap session survived logout")
	}
}

func TestInvalidOrOldServerBindingIsPreserved(t *testing.T) {
	for _, test := range []struct {
		status int
		code   string
	}{{401, "rebind_required"}, {403, "rebind_required"}, {404, "server_upgrade_required"}, {500, "operation_failed"}} {
		t.Run(test.code+http.StatusText(test.status), func(t *testing.T) {
			srv := newServer(t)
			config := desktopbootstrap.Config{Server: srv.endpoint.URL, DataDir: t.TempDir(), Dev: true}
			if _, err := desktopbootstrap.Run(context.Background(), config, request()); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(config.DataDir, "agent.json")
			before, _ := os.ReadFile(path)
			srv.mu.Lock()
			srv.identityStatus = test.status
			srv.mu.Unlock()
			if _, err := desktopbootstrap.Run(context.Background(), config, request()); err == nil || desktopbootstrap.PublicError(err).Code != test.code {
				t.Fatalf("unexpected public failure: %v", err)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("failed verification changed existing identity")
			}
			srv.mu.Lock()
			enrolls := srv.paths["/api/v1/devices/enroll"]
			srv.mu.Unlock()
			if enrolls != 1 {
				t.Fatal("invalid binding silently enrolled a replacement")
			}
		})
	}
}

func TestBootstrapOriginPinAndDamagedStateNeverOverwrite(t *testing.T) {
	srv := newServer(t)
	config := desktopbootstrap.Config{Server: srv.endpoint.URL, DataDir: t.TempDir(), Dev: true}
	if _, err := desktopbootstrap.Run(context.Background(), config, request()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config.DataDir, "agent.json")
	before, _ := os.ReadFile(path)
	wrong := config
	wrong.Server = "https://another.example.com"
	if _, err := desktopbootstrap.Run(context.Background(), wrong, request()); err == nil || desktopbootstrap.PublicError(err).Code != "origin_mismatch" {
		t.Fatal("server pin was ignored")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("origin mismatch changed state")
	}
	if err := os.WriteFile(path, []byte("corrupt-state"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopbootstrap.Run(context.Background(), config, request()); err == nil || desktopbootstrap.PublicError(err).Code != "local_state_error" {
		t.Fatal("corrupt state was treated as unbound")
	}
	after, _ = os.ReadFile(path)
	if string(after) != "corrupt-state" {
		t.Fatal("damaged ledger was silently replaced")
	}
}

func TestBootstrapLogoutOnEnrollmentFailure(t *testing.T) {
	srv := newServer(t)
	srv.denyToken = true
	config := desktopbootstrap.Config{Server: srv.endpoint.URL, DataDir: t.TempDir(), Dev: true}
	if _, err := desktopbootstrap.Run(context.Background(), config, request()); err == nil {
		t.Fatal("token failure was accepted")
	}
	srv.mu.Lock()
	logouts := srv.paths["/api/v1/auth/logout"]
	srv.mu.Unlock()
	if logouts != 1 {
		t.Fatal("failed enrollment left owner session open")
	}
	status, err := agent.InspectBinding(config.AgentConfig())
	if err != nil || status.Enrolled {
		t.Fatal("failed enrollment marked local device as bound")
	}
}

func TestBootstrapRejectsRedirectAndUntrustedTLS(t *testing.T) {
	leaks := 0
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/leak" {
			leaks++
		}
		http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	if _, err := desktopbootstrap.Run(context.Background(), desktopbootstrap.Config{Server: redirect.URL, DataDir: t.TempDir(), Dev: true}, request()); err == nil {
		t.Fatal("authentication redirect was followed")
	}
	if leaks != 0 {
		t.Fatal("login credentials followed redirect")
	}
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted TLS request reached handler") }))
	defer tlsServer.Close()
	if _, err := desktopbootstrap.Run(context.Background(), desktopbootstrap.Config{Server: tlsServer.URL, DataDir: t.TempDir()}, request()); err == nil {
		t.Fatal("untrusted certificate was accepted")
	}
}
