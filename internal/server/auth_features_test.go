package server

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type trustedGrant struct {
	ID      string `json:"id"`
	Token   string `json:"token"`
	Expires int64  `json:"expires_at"`
}

func (f *fixture) trust(t *testing.T) trustedGrant {
	t.Helper()
	w := f.call("POST", "/api/v1/auth/trusted-devices", map[string]string{"password": testPassword, "name": "Test Mac"}, true, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var grant trustedGrant
	if err := json.Unmarshal(w.Body.Bytes(), &grant); err != nil {
		t.Fatal(err)
	}
	return grant
}
func fromLogin(t *testing.T, s *Server, w *httptest.ResponseRecorder) *fixture {
	t.Helper()
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var body struct {
		CSRF string `json:"csrf_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(w.Result().Cookies()) != 1 || body.CSRF == "" {
		t.Fatal("login missed cookie or csrf")
	}
	return &fixture{s: s, cookie: w.Result().Cookies()[0], csrf: body.CSRF}
}
func clearRate(f *fixture) { f.s.mu.Lock(); clear(f.s.rateSources); f.s.mu.Unlock() }

func TestTrustedDeviceHashOnlyExpiryCSRFAndRevocation(t *testing.T) {
	f := newFixture(t)
	grant := f.trust(t)
	var stored string
	var expires int64
	if err := f.s.db.QueryRow("SELECT token_hash,expires_at FROM trusted_devices WHERE id=?", grant.ID).Scan(&stored, &expires); err != nil {
		t.Fatal(err)
	}
	if stored != hashToken(grant.Token) || stored == grant.Token || len(grant.Token) != 43 || expires < time.Now().Add(30*24*time.Hour-time.Minute).Unix() {
		t.Fatal("unsafe trusted grant")
	}
	trusted := fromLogin(t, f.s, f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, ""))
	w := trusted.call("GET", "/api/v1/auth/trusted-devices", nil, true, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"current":true`) || strings.Contains(w.Body.String(), grant.Token) || strings.Contains(w.Body.String(), stored) {
		t.Fatal("trusted list leaks secrets or omits current state", w.Body.String())
	}
	var after int64
	f.s.db.QueryRow("SELECT expires_at FROM trusted_devices WHERE id=?", grant.ID).Scan(&after)
	if after != expires {
		t.Fatal("login extended fixed token lifetime")
	}
	// Trusted login produces the same CSRF-protected session as password login.
	bad := *trusted
	bad.csrf = "wrong"
	if got := bad.call("PATCH", "/api/v1/devices/none", map[string]string{"name": "x"}, true, "").Code; got != 403 {
		t.Fatal("trusted session bypasses CSRF", got)
	}
	w = f.call("POST", "/api/v1/auth/trusted-devices/revoke-token", map[string]string{"token": grant.Token}, true, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if trusted.call("GET", "/api/v1/auth/session", nil, true, "").Code != 401 {
		t.Fatal("revoked trusted session survived")
	}
	if f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, "").Code != 401 {
		t.Fatal("revoked token survived")
	}
	if f.call("GET", "/api/v1/auth/session", nil, true, "").Code != 200 {
		t.Fatal("token revoke also removed unrelated password session")
	}
	w = f.call("GET", "/api/v1/audit-logs", nil, true, "")
	if strings.Contains(w.Body.String(), grant.Token) || strings.Contains(w.Body.String(), testPassword) {
		t.Fatal("audit leaked credentials")
	}
}

func TestTrustedLoginOriginRateLimitsAndBoundedTokens(t *testing.T) {
	f := newFixture(t)
	grant := f.trust(t)
	r := httptest.NewRequest("POST", "/api/v1/auth/trusted-login", strings.NewReader(`{"token":"`+grant.Token+`"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://other.example")
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin trusted login accepted")
	}
	if _, err := f.s.db.Exec("UPDATE trusted_devices SET expires_at=1 WHERE id=?", grant.ID); err != nil {
		t.Fatal(err)
	}
	if f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, "").Code != 401 {
		t.Fatal("expired token accepted")
	}
	clearRate(f)
	for i := 0; i < 7; i++ {
		w = f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": strings.Repeat("x", 43)}, false, "")
		want := 401
		if i == 6 {
			want = 429
		}
		if w.Code != want {
			t.Fatalf("attempt %d got %d", i, w.Code)
		}
	}
	clearRate(f)
	for i := 0; i < 16; i++ {
		if _, err := f.s.db.Exec("INSERT INTO trusted_devices(id,name,token_hash,created_at,expires_at) VALUES(?,?,?,?,?)", fmt.Sprint(i), "test", hashToken(fmt.Sprint(i)), time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	w = f.call("POST", "/api/v1/auth/trusted-devices", map[string]string{"password": testPassword, "name": "overflow"}, true, "")
	if w.Code != 409 {
		t.Fatal("trusted device cap ignored", w.Code, w.Body.String())
	}
}

func TestPasswordChangeInvalidatesSessionsTokensAndPersists(t *testing.T) {
	f := newFixture(t)
	grant := f.trust(t)
	trusted := fromLogin(t, f.s, f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, ""))
	newPassword := "test-new-1234" // 13 bytes, independent of the user's real password.
	for _, test := range []struct {
		current, new string
		want         int
	}{{"wrong", newPassword, 401}, {testPassword, "too-short", 400}, {testPassword, strings.Repeat("a", 73), 400}} {
		w := f.call("POST", "/api/v1/auth/password", map[string]string{"current_password": test.current, "new_password": test.new}, true, "")
		if w.Code != test.want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	clearRate(f)
	matched, busy, oldEpoch := f.s.verifyPassword(testPassword)
	if !matched || busy {
		t.Fatal("pre-change password verification failed")
	}
	w := f.call("POST", "/api/v1/auth/password", map[string]string{"current_password": testPassword, "new_password": newPassword}, true, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.s.authEpoch == oldEpoch {
		t.Fatal("in-flight old password validation remains valid")
	}
	if f.call("GET", "/api/v1/auth/session", nil, true, "").Code != 401 || trusted.call("GET", "/api/v1/auth/session", nil, true, "").Code != 401 {
		t.Fatal("password change left an active session")
	}
	if f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, "").Code != 401 {
		t.Fatal("password change left trusted credentials")
	}
	if f.call("POST", "/api/v1/auth/login", map[string]string{"password": testPassword}, false, "").Code != 401 {
		t.Fatal("old password survived")
	}
	_ = fromLogin(t, f.s, f.call("POST", "/api/v1/auth/login", map[string]string{"password": newPassword}, false, ""))
	key := append([]byte(nil), f.s.key...)
	cfg := f.s.cfg
	cfg.InitialPassword = "must-never-reset-current-password"
	f.s.Close()
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	f.s = restarted
	clearRate(f)
	if !bytes.Equal(key, restarted.key) {
		t.Fatal("restart replaced signing key")
	}
	_ = fromLogin(t, restarted, f.call("POST", "/api/v1/auth/login", map[string]string{"password": newPassword}, false, ""))
	var count int
	restarted.db.QueryRow("SELECT count(*) FROM trusted_devices").Scan(&count)
	if count != 0 {
		t.Fatal("revoked token reappeared on restart")
	}
}

func TestConcurrentLoginsCannotSurvivePasswordEpochChange(t *testing.T) {
	f := newFixture(t)
	grant := f.trust(t)
	clearRate(f)
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			if index%2 == 0 {
				responses <- f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, "")
			} else {
				responses <- f.call("POST", "/api/v1/auth/login", map[string]string{"password": testPassword}, false, "")
			}
		}(i)
	}
	close(start)
	// bcrypt can be at capacity while those logins run. Retry only the explicitly
	// busy response, then verify every session against the completed revocation.
	body := map[string]string{"current_password": testPassword, "new_password": "test-race-new-12345"}
	w := f.call("POST", "/api/v1/auth/password", body, true, "")
	wg.Wait()
	close(responses)
	if w.Code == 503 {
		clearRate(f)
		w = f.call("POST", "/api/v1/auth/password", body, true, "")
	}
	if w.Code != 200 {
		t.Fatal("revocation failed", w.Code, w.Body.String())
	}
	for response := range responses {
		if response.Code == 200 {
			logged := fromLogin(t, f.s, response)
			if logged.call("GET", "/api/v1/auth/session", nil, true, "").Code != 401 {
				t.Fatal("pre-revocation authentication issued a live session after epoch changed")
			}
		} else if response.Code != 401 && response.Code != 503 {
			t.Fatal("unexpected concurrent login status", response.Code)
		}
	}
	clearRate(f)
	if f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, "").Code != 401 {
		t.Fatal("all-session revocation did not revoke tokens")
	}
}

func TestRevokeAllSessionsRequiresPasswordAndRetainsPassword(t *testing.T) {
	f := newFixture(t)
	grant := f.trust(t)
	if w := f.call("POST", "/api/v1/auth/revoke-sessions", map[string]string{"password": "wrong"}, true, ""); w.Code != 401 {
		t.Fatal("revocation ignored password confirmation")
	}
	if w := f.call("POST", "/api/v1/auth/revoke-sessions", map[string]string{"password": testPassword}, true, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.call("GET", "/api/v1/auth/session", nil, true, "").Code != 401 {
		t.Fatal("session survived revoke all")
	}
	if f.call("POST", "/api/v1/auth/trusted-login", map[string]string{"token": grant.Token}, false, "").Code != 401 {
		t.Fatal("token survived revoke all")
	}
	_ = fromLogin(t, f.s, f.call("POST", "/api/v1/auth/login", map[string]string{"password": testPassword}, false, ""))
}

func TestMigrationPreservesExistingThirteenBytePasswordAndIdentity(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "nexodesk.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	password := "test-old-1234"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	original := newFixture(t)
	key := base64.StdEncoding.EncodeToString(original.s.key)
	for _, item := range []struct{ key, value string }{{"password_hash", string(hash)}, {"signing_key", key}} {
		if _, err = db.Exec("INSERT INTO settings(key,value) VALUES(?,?)", item.key, item.value); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec("INSERT INTO devices(id,name,hostname,os,rustdesk_id,agent_version,token_hash,created_at) VALUES('existing','Existing','mac','darwin','123456789','0.1.0','existing-token-hash',1)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := New(Config{DataDir: dir, Origin: testOrigin, Dev: true, InitialPassword: "this-must-never-replace-it"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if string(s.passwordHash) != string(hash) || base64.StdEncoding.EncodeToString(s.key) != key {
		t.Fatal("migration replaced existing credentials")
	}
	f := &fixture{s: s}
	_ = fromLogin(t, s, f.call("POST", "/api/v1/auth/login", map[string]string{"password": password}, false, ""))
	var token string
	var favorite, wol bool
	if err = s.db.QueryRow("SELECT token_hash,favorite,wol_enabled FROM devices WHERE id='existing'").Scan(&token, &favorite, &wol); err != nil || token != "existing-token-hash" || favorite || wol {
		t.Fatal("migration altered binding or enabled capability", err)
	}
	if err = migrateStore(s.db); err != nil {
		t.Fatal("migration is not idempotent", err)
	}
}
