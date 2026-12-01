package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func requestFrom(s *Server, path, remote, realIP, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.RemoteAddr = remote
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", testOrigin)
	if realIP != "" {
		r.Header.Set("X-Real-IP", realIP)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestRateLimitDifferentSourcesRemainIndependent(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 6; i++ {
		w := requestFrom(f.s, "/api/v1/auth/login", "198.51.100.10:1234", "", "malformed")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	passwordBody := `{"password":"` + testPassword + `"}`
	if w := requestFrom(f.s, "/api/v1/auth/login", "198.51.100.10:5678", "", passwordBody); w.Code != http.StatusTooManyRequests {
		t.Fatalf("source port change bypassed source limit: %d", w.Code)
	}
	if w := requestFrom(f.s, "/api/v1/auth/login", "198.51.100.11:1234", "", passwordBody); w.Code != http.StatusOK {
		t.Fatalf("another source exhausted the owner's login quota: %d %s", w.Code, w.Body.String())
	}
}

func TestRateLimitForwardedHeaderCannotBypassDefault(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 6; i++ {
		w := requestFrom(f.s, "/api/v1/auth/login", "127.0.0.1:1234", fmt.Sprintf("203.0.113.%d", i+1), "malformed")
		if w.Code != http.StatusBadRequest {
			t.Fatal(w.Code)
		}
	}
	if w := requestFrom(f.s, "/api/v1/auth/login", "127.0.0.1:5678", "203.0.113.99", "malformed"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("untrusted X-Real-IP bypassed limit: %d", w.Code)
	}
}

func TestRateLimitTrustedLoopbackProxySeparatesClients(t *testing.T) {
	f := newFixture(t)
	f.s.cfg.TrustProxy = true
	for i := 0; i < 6; i++ {
		w := requestFrom(f.s, "/api/v1/auth/login", "127.0.0.1:1234", "203.0.113.10", "malformed")
		if w.Code != http.StatusBadRequest {
			t.Fatal(w.Code)
		}
	}
	if w := requestFrom(f.s, "/api/v1/auth/login", "127.0.0.1:5678", "203.0.113.10", "malformed"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("same forwarded source was not limited: %d", w.Code)
	}
	if w := requestFrom(f.s, "/api/v1/auth/login", "127.0.0.1:5678", "203.0.113.11", `{"password":"`+testPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("trusted proxy clients shared a quota: %d %s", w.Code, w.Body.String())
	}
}

func TestProxySourceParsingRejectsAmbiguity(t *testing.T) {
	tests := []struct {
		name      string
		trusted   bool
		remote    string
		forwarded []string
		want      string
	}{
		{"default ignores proxy", false, "127.0.0.1:1", []string{"203.0.113.1"}, "127.0.0.1"},
		{"public peer ignores proxy", true, "198.51.100.1:1", []string{"203.0.113.1"}, "198.51.100.1"},
		{"trusted loopback", true, "127.0.0.1:1", []string{"203.0.113.1"}, "203.0.113.1"},
		{"trusted IPv6 loopback", true, "[::1]:1", []string{"2001:db8::1"}, "2001:db8::1"},
		{"normalize mapped IPv4", true, "127.0.0.1:1", []string{"::ffff:203.0.113.1"}, "203.0.113.1"},
		{"multiple values", true, "127.0.0.1:1", []string{"203.0.113.1", "203.0.113.2"}, "127.0.0.1"},
		{"comma list", true, "127.0.0.1:1", []string{"203.0.113.1, 203.0.113.2"}, "127.0.0.1"},
		{"hostname", true, "127.0.0.1:1", []string{"localhost"}, "127.0.0.1"},
		{"address with port", true, "127.0.0.1:1", []string{"203.0.113.1:1234"}, "127.0.0.1"},
		{"whitespace", true, "127.0.0.1:1", []string{" 203.0.113.1 "}, "127.0.0.1"},
		{"no header", true, "127.0.0.1:1", nil, "127.0.0.1"},
		{"invalid peer", true, "not-an-address", []string{"203.0.113.1"}, "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Server{cfg: Config{TrustProxy: tt.trusted}}
			r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
			r.RemoteAddr = tt.remote
			for _, header := range tt.forwarded {
				r.Header.Add("X-Real-IP", header)
			}
			if got := s.sourceIP(r); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEnrollmentLimitIsIndependentBySourceAndEndpoint(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 30; i++ {
		if w := requestFrom(f.s, "/api/v1/devices/enroll", "198.51.100.20:1234", "", "malformed"); w.Code != http.StatusBadRequest {
			t.Fatalf("registration attempt %d: %d", i, w.Code)
		}
	}
	if w := requestFrom(f.s, "/api/v1/devices/enroll", "198.51.100.20:1234", "", "malformed"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("registration quota not enforced: %d", w.Code)
	}
	if w := requestFrom(f.s, "/api/v1/devices/enroll", "198.51.100.21:1234", "", "malformed"); w.Code != http.StatusBadRequest {
		t.Fatalf("registration quota leaked between sources: %d", w.Code)
	}
	if w := requestFrom(f.s, "/api/v1/auth/login", "198.51.100.20:1234", "", `{"password":"`+testPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("registration quota consumed login quota: %d", w.Code)
	}
}

func TestRateBucketsExpireAndRemainBounded(t *testing.T) {
	s := &Server{}
	now := time.Unix(1796112000, 0)
	for i := 0; i < maxRateSources; i++ {
		if !s.allowSource(fmt.Sprintf("198.51.%d.%d", i/256, i%256), false, now) {
			t.Fatalf("bucket %d rejected before capacity", i)
		}
	}
	if s.allowSource("203.0.113.1", false, now) || len(s.rateSources) != maxRateSources {
		t.Fatal("unbounded source allocation")
	}
	if !s.allowSource("198.51.0.0", true, now.Add(30*time.Second)) {
		t.Fatal("existing source cannot use its independent endpoint quota")
	}
	if !s.allowSource("203.0.113.1", false, now.Add(61*time.Second)) {
		t.Fatal("expired buckets were not reclaimed")
	}
	if len(s.rateSources) != 2 || s.rateSources["198.51.0.0"] == nil {
		t.Fatalf("cleanup should preserve recent source, got %d buckets", len(s.rateSources))
	}
}

func TestConcurrentSourceQuotaDoesNotOvershoot(t *testing.T) {
	s := &Server{}
	now := time.Unix(1796112000, 0)
	for _, enrollment := range []bool{false, true} {
		var allowed atomic.Int32
		var group sync.WaitGroup
		for i := 0; i < 100; i++ {
			group.Add(1)
			go func() {
				defer group.Done()
				if s.allowSource("203.0.113.1", enrollment, now) {
					allowed.Add(1)
				}
			}()
		}
		group.Wait()
		want := int32(6)
		if enrollment {
			want = 30
		}
		if allowed.Load() != want {
			t.Fatalf("enrollment=%t: allowed %d, want %d", enrollment, allowed.Load(), want)
		}
	}
}

func TestBcryptConcurrencyBoundAndOriginPrecedence(t *testing.T) {
	f := newFixture(t)
	if cap(f.s.bcryptSlots) != 2 {
		t.Fatal("password verification must be bounded to two concurrent operations")
	}
	f.s.bcryptSlots <- struct{}{}
	f.s.bcryptSlots <- struct{}{}
	passwordBody := `{"password":"` + testPassword + `"}`
	w := requestFrom(f.s, "/api/v1/auth/login", "203.0.113.1:1234", "", passwordBody)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("busy verifier must reject without queueing: %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(passwordBody))
	r.RemoteAddr = "203.0.113.2:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://attacker.example")
	w = httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || f.s.rateSources["203.0.113.2"] != nil {
		t.Fatal("wrong Origin must be rejected before rate or bcrypt admission")
	}
	<-f.s.bcryptSlots
	if w := requestFrom(f.s, "/api/v1/auth/login", "203.0.113.1:1234", "", passwordBody); w.Code != http.StatusOK {
		t.Fatalf("login did not recover after verifier slot released: %d", w.Code)
	}
	if len(f.s.bcryptSlots) != 1 {
		t.Fatal("verification leaked its concurrency slot")
	}
	<-f.s.bcryptSlots
}
