package server

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nexodesk/internal/protocol"
)

const testOrigin = "http://127.0.0.1:8080"
const testPassword = "test-only-long-password-123"

type fixture struct {
	s      *Server
	cookie *http.Cookie
	csrf   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	s, err := New(Config{DataDir: t.TempDir(), Origin: testOrigin, Dev: true, InitialPassword: testPassword, Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{s: s}
	w := f.call("POST", "/api/v1/auth/login", map[string]string{"password": testPassword}, false, "")
	if w.Code != 200 {
		t.Fatalf("login %d %s", w.Code, w.Body.String())
	}
	f.cookie = w.Result().Cookies()[0]
	var result struct {
		CSRF string `json:"csrf_token"`
	}
	json.Unmarshal(w.Body.Bytes(), &result)
	f.csrf = result.CSRF
	return f
}
func (f *fixture) call(method, path string, body any, admin bool, bearer string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", testOrigin)
	if admin {
		r.AddCookie(f.cookie)
		r.Header.Set("X-CSRF-Token", f.csrf)
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	return w
}
func (f *fixture) token(t *testing.T) string {
	t.Helper()
	w := f.call("POST", "/api/v1/enrollment-tokens", map[string]any{}, true, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Token string `json:"token"`
	}
	json.Unmarshal(w.Body.Bytes(), &result)
	return result.Token
}
func (f *fixture) enroll(t *testing.T) protocol.EnrollResponse {
	t.Helper()
	w := f.call("POST", "/api/v1/devices/enroll", protocol.EnrollRequest{Token: f.token(t), Name: "测试电脑", Hostname: "test-pc", OS: "windows", RustDeskID: "123456789", AgentVersion: "0.1.0"}, false, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result protocol.EnrollResponse
	json.Unmarshal(w.Body.Bytes(), &result)
	return result
}
func (f *fixture) poll(d protocol.EnrollResponse) *httptest.ResponseRecorder {
	return f.call("POST", "/api/v1/agent/poll", protocol.PollRequest{DeviceID: d.DeviceID, Hostname: "test-pc", OS: "windows", RustDeskID: "123456789", AgentVersion: "0.1.0"}, false, d.DeviceToken)
}
func (f *fixture) command(d protocol.EnrollResponse, action, id string, confirmed bool) *httptest.ResponseRecorder {
	return f.call("POST", "/api/v1/devices/"+d.DeviceID+"/commands", map[string]any{"action": action, "request_id": id, "confirmed": confirmed}, true, "")
}
func TestAuthenticationAndCSRF(t *testing.T) {
	f := newFixture(t)
	if w := f.call("GET", "/api/v1/devices", nil, false, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := f.call("POST", "/api/v1/auth/login", map[string]string{"password": "wrong"}, false, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("POST", "/api/v1/enrollment-tokens", strings.NewReader("{}"))
	r.AddCookie(f.cookie)
	r.Header.Set("Origin", testOrigin)
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("missing CSRF accepted", w.Code)
	}
	r.Header.Set("X-CSRF-Token", f.csrf)
	r.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("wrong origin accepted", w.Code)
	}
	f.call("POST", "/api/v1/auth/logout", nil, true, "")
	if w = f.call("GET", "/api/v1/devices", nil, true, ""); w.Code != 401 {
		t.Fatal("session not invalidated")
	}
}
func TestProductionCookieAndOrigin(t *testing.T) {
	s, err := New(Config{DataDir: t.TempDir(), Origin: "https://desk.example.com", InitialPassword: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"password":"`+testPassword+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://desk.example.com")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	c := w.Result().Cookies()[0]
	if !c.Secure || !c.HttpOnly || c.Name != "__Host-nexodesk" || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("unsafe cookie: %+v", c)
	}
	if _, err = New(Config{DataDir: t.TempDir(), Origin: "http://0.0.0.0:8080", Dev: true, InitialPassword: testPassword}); err == nil {
		t.Fatal("public development origin allowed")
	}
}
func TestSingleUseEnrollmentConcurrent(t *testing.T) {
	f := newFixture(t)
	token := f.token(t)
	body := protocol.EnrollRequest{Token: token, Name: "a", Hostname: "a", OS: "darwin", AgentVersion: "0.1.0"}
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- f.call("POST", "/api/v1/devices/enroll", body, false, "").Code }()
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for c := range codes {
		counts[c]++
	}
	if counts[201] != 1 || counts[401] != 1 {
		t.Fatal(counts)
	}
	token = f.token(t)
	f.s.db.Exec("UPDATE enrollment_tokens SET expires_at=1 WHERE hash=?", hashToken(token))
	body.Token = token
	if w := f.call("POST", "/api/v1/devices/enroll", body, false, ""); w.Code != 401 {
		t.Fatal("expired token allowed", w.Code)
	}
}
func TestCommandLifecycleAndAtMostOnce(t *testing.T) {
	f := newFixture(t)
	d := f.enroll(t)
	if w := f.command(d, "shutdown", "request-offline-0001", true); w.Code != 409 {
		t.Fatal("offline command allowed", w.Code)
	}
	if w := f.poll(d); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := f.command(d, "shell", "request-shell-00001", true); w.Code != 400 {
		t.Fatal("shell command allowed")
	}
	if w := f.command(d, "shutdown", "request-confirm-001", false); w.Code != 400 {
		t.Fatal("unconfirmed power command allowed")
	}
	w := f.command(d, "shutdown", "request-shutdown-01", true)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created struct {
		Command CommandRecord `json:"command"`
	}
	json.Unmarshal(w.Body.Bytes(), &created)
	pub, _ := base64.StdEncoding.DecodeString(d.ServerPublicKey)
	if err := protocol.Verify(created.Command.Command, ed25519.PublicKey(pub), d.DeviceID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if w = f.command(d, "shutdown", "request-shutdown-01", true); w.Code != 200 {
		t.Fatal("retry not idempotent", w.Code)
	}
	if w = f.command(d, "restart", "request-shutdown-01", true); w.Code != 409 {
		t.Fatal("request id payload conflict allowed")
	}
	if w = f.command(d, "shutdown", "request-shutdown-02", true); w.Code != 409 {
		t.Fatal("concurrent command allowed")
	}
	var polled protocol.PollResponse
	w = f.poll(d)
	json.Unmarshal(w.Body.Bytes(), &polled)
	if len(polled.Commands) != 1 {
		t.Fatal(w.Body.String())
	}
	w = f.poll(d)
	json.Unmarshal(w.Body.Bytes(), &polled)
	if len(polled.Commands) != 0 {
		t.Fatal("command dispatched more than once")
	}
	result := protocol.ResultRequest{DeviceID: d.DeviceID, CommandID: created.Command.ID, Status: "succeeded", Result: "power done"}
	if w = f.call("POST", "/api/v1/agent/results", result, false, d.DeviceToken); w.Code != 400 {
		t.Fatal("false power completion accepted")
	}
	result.Status = "simulated"
	result.Result = "dry-run"
	for i := 0; i < 2; i++ {
		if w = f.call("POST", "/api/v1/agent/results", result, false, d.DeviceToken); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	result.Status = "failed"
	if w = f.call("POST", "/api/v1/agent/results", result, false, d.DeviceToken); w.Code != 409 {
		t.Fatal("terminal result changed")
	}
}
func TestRevocationAndDeviceIsolation(t *testing.T) {
	f := newFixture(t)
	d := f.enroll(t)
	other := f.enroll(t)
	f.poll(d)
	body := protocol.PollRequest{DeviceID: d.DeviceID, Hostname: "spoofed", OS: "windows", AgentVersion: "0.1.0"}
	if w := f.call("POST", "/api/v1/agent/poll", body, false, other.DeviceToken); w.Code != 401 {
		t.Fatal("cross-device poll allowed")
	}
	w := f.command(d, "get_status", "request-before-revoke", true)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.call("POST", "/api/v1/devices/"+d.DeviceID+"/revoke", nil, true, ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w = f.poll(d); w.Code != 401 {
		t.Fatal("revoked device authenticated")
	}
	var status string
	f.s.db.QueryRow("SELECT status FROM commands WHERE device_id=?", d.DeviceID).Scan(&status)
	if status != "cancelled" {
		t.Fatal(status)
	}
	if w = f.command(d, "get_status", "request-after-revoke-1", true); w.Code != 409 {
		t.Fatal("revoked device command allowed")
	}
}
func TestExpiredAndUnknownNotRedelivered(t *testing.T) {
	f := newFixture(t)
	d := f.enroll(t)
	f.poll(d)
	f.command(d, "get_status", "request-will-expire-1", true)
	f.s.db.Exec("UPDATE commands SET expires_at=1 WHERE device_id=?", d.DeviceID)
	w := f.poll(d)
	var p protocol.PollResponse
	json.Unmarshal(w.Body.Bytes(), &p)
	if len(p.Commands) != 0 {
		t.Fatal("expired command dispatched")
	}
	var status string
	f.s.db.QueryRow("SELECT status FROM commands WHERE device_id=?", d.DeviceID).Scan(&status)
	if status != "expired" {
		t.Fatal(status)
	}
	f.command(d, "get_status", "request-lost-receipt-1", true)
	f.poll(d)
	f.s.db.Exec("UPDATE commands SET expires_at=1 WHERE status='dispatched'")
	w = f.poll(d)
	json.Unmarshal(w.Body.Bytes(), &p)
	if len(p.Commands) != 0 {
		t.Fatal("lost receipt command repeated")
	}
	f.s.db.QueryRow("SELECT status FROM commands WHERE request_id='request-lost-receipt-1'").Scan(&status)
	if status != "unknown" {
		t.Fatal(status)
	}
}
func TestCredentialHashingAndPersistedSigningKey(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{DataDir: dir, Origin: testOrigin, Dev: true, InitialPassword: testPassword}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	original := append([]byte(nil), s.key...)
	var h string
	s.db.QueryRow("SELECT value FROM settings WHERE key='password_hash'").Scan(&h)
	if h == testPassword || h == "" {
		t.Fatal("password not hashed")
	}
	s.Close()
	cfg.InitialPassword = ""
	s, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !bytes.Equal(original, s.key) {
		t.Fatal("signing key changed on restart")
	}
	var version string
	if err = s.db.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Log("SQLite", version)
}
func TestLoginRateLimitAndEmptyArrays(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"devices", "commands", "audit-logs"} {
		w := f.call("GET", "/api/v1/"+path, nil, true, "")
		if w.Code != 200 || strings.Contains(w.Body.String(), ":null") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	for i := 0; i < 8; i++ {
		w := f.call("POST", "/api/v1/auth/login", map[string]string{"password": fmt.Sprintf("bad%d", i)}, false, "")
		if i >= 5 && w.Code != 429 {
			t.Fatal("rate limiter failed", i, w.Code)
		}
	}
}

func TestPowerAuthorizationIsSignedAndIdempotent(t *testing.T) {
	f := newFixture(t)
	d := f.enroll(t)
	f.poll(d)
	body := map[string]any{"action": "shutdown", "confirmed": true, "allow_power": true, "request_id": "explicit-power-request-1"}
	path := "/api/v1/devices/" + d.DeviceID + "/commands"
	if w := f.call("POST", path, body, true, ""); w.Code != 409 {
		t.Fatal("power permission accepted while Agent is in dry run", w.Code)
	}
	f.s.db.Exec("UPDATE devices SET power_enabled=1 WHERE id=?", d.DeviceID)
	w := f.call("POST", path, body, true, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created struct {
		Command CommandRecord `json:"command"`
	}
	json.Unmarshal(w.Body.Bytes(), &created)
	if !created.Command.AllowPower {
		t.Fatal("explicit permission omitted")
	}
	pub, _ := base64.StdEncoding.DecodeString(d.ServerPublicKey)
	if err := protocol.Verify(created.Command.Command, ed25519.PublicKey(pub), d.DeviceID, time.Now()); err != nil {
		t.Fatal(err)
	}
	created.Command.AllowPower = false
	if err := protocol.Verify(created.Command.Command, ed25519.PublicKey(pub), d.DeviceID, time.Now()); err == nil {
		t.Fatal("execution mode not covered by signature")
	}
	body["allow_power"] = false
	if w = f.call("POST", path, body, true, ""); w.Code != 409 {
		t.Fatal("idempotency key permitted mode change")
	}
}
