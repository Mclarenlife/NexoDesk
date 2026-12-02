package server

import (
	"crypto/ed25519"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"nexodesk/internal/webui"
)

type Config struct {
	DataDir, Origin, InitialPassword string
	Dev                              bool
	TrustProxy                       bool
	Logger                           *log.Logger
}
type session struct {
	CSRF      string
	Expires   time.Time
	Epoch     uint64
	TrustedID string
}

type rateBucket struct {
	Login    []time.Time
	Enroll   []time.Time
	LastSeen time.Time
}

const maxRateSources = 4096

type Server struct {
	db            *sql.DB
	key           ed25519.PrivateKey
	passwordHash  []byte
	cfg           Config
	logger        *log.Logger
	mu            sync.Mutex
	authMu        sync.RWMutex
	authEpoch     uint64
	sessions      map[string]session
	rateSources   map[string]*rateBucket
	rateCleanupAt time.Time
	bcryptSlots   chan struct{}
	handler       http.Handler
}

func New(cfg Config) (*Server, error) {
	u, err := url.Parse(cfg.Origin)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || (!cfg.Dev && u.Scheme != "https") || (cfg.Dev && (u.Scheme != "http" || !loopback(u.Hostname()))) {
		return nil, errors.New("origin must be an HTTPS origin, or loopback HTTP with --dev")
	}
	db, key, hash, err := openStore(cfg.DataDir, cfg.InitialPassword)
	if err != nil {
		return nil, err
	}
	if cfg.Logger == nil {
		cfg.Logger = log.Default()
	}
	s := &Server{db: db, key: key, passwordHash: hash, cfg: cfg, logger: cfg.Logger, sessions: make(map[string]session), rateSources: make(map[string]*rateBucket), bcryptSlots: make(chan struct{}, 2)}
	if err := s.sweep(); err != nil {
		db.Close()
		return nil, err
	}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]string{"status": "ok"}) })
	m.HandleFunc("POST /api/v1/auth/login", s.login)
	m.HandleFunc("POST /api/v1/auth/password", s.admin(s.changePassword))
	m.HandleFunc("POST /api/v1/auth/trusted-devices", s.admin(s.createTrustedDevice))
	m.HandleFunc("GET /api/v1/auth/trusted-devices", s.admin(s.listTrustedDevices))
	m.HandleFunc("DELETE /api/v1/auth/trusted-devices/{id}", s.admin(s.revokeTrustedDevice))
	m.HandleFunc("POST /api/v1/auth/trusted-devices/revoke-token", s.admin(s.revokeTrustedToken))
	m.HandleFunc("POST /api/v1/auth/trusted-login", s.trustedLogin)
	m.HandleFunc("POST /api/v1/auth/revoke-sessions", s.admin(s.revokeSessions))
	m.HandleFunc("PATCH /api/v1/devices/{id}", s.admin(s.updateDevice))
	m.HandleFunc("PUT /api/v1/devices/{id}/wake-profile", s.admin(s.setWakeProfile))
	m.HandleFunc("DELETE /api/v1/devices/{id}/wake-profile", s.admin(s.deleteWakeProfile))
	m.HandleFunc("POST /api/v1/devices/{id}/wake", s.admin(s.createWake))
	m.HandleFunc("GET /api/v1/auth/session", s.admin(s.currentSession))
	m.HandleFunc("POST /api/v1/auth/logout", s.admin(s.logout))
	m.HandleFunc("GET /api/v1/devices", s.admin(s.listDevices))
	m.HandleFunc("POST /api/v1/enrollment-tokens", s.admin(s.createEnrollment))
	m.HandleFunc("POST /api/v1/devices/{id}/revoke", s.admin(s.revoke))
	m.HandleFunc("POST /api/v1/devices/{id}/commands", s.admin(s.createCommand))
	m.HandleFunc("GET /api/v1/commands", s.admin(s.listCommands))
	m.HandleFunc("GET /api/v1/audit-logs", s.admin(s.listAudit))
	m.HandleFunc("POST /api/v1/devices/enroll", s.enroll)
	m.HandleFunc("POST /api/v1/agent/poll", s.poll)
	m.HandleFunc("POST /api/v1/agent/results", s.results)
	m.HandleFunc("GET /api/v1/agent/identity", s.agentIdentity)
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { problem(w, 404, "接口不存在") })
	m.Handle("/", webui.Handler())
	s.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("Cache-Control", "no-store")
		m.ServeHTTP(w, r)
	})
	return s, nil
}

func loopback(host string) bool         { return host == "127.0.0.1" || host == "localhost" || host == "::1" }
func (s *Server) Handler() http.Handler { return s.handler }
func (s *Server) Close() error          { return s.db.Close() }
func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func problem(w http.ResponseWriter, status int, msg string) {
	respond(w, status, map[string]string{"error": msg})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		problem(w, 415, "需要 application/json")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		problem(w, 400, "请求内容无效")
		return false
	}
	if err := d.Decode(new(any)); err != io.EOF {
		problem(w, 400, "请求包含多余内容")
		return false
	}
	return true
}
func (s *Server) fail(w http.ResponseWriter, err error) {
	s.logger.Printf("request failed: %v", err)
	problem(w, 500, "服务暂时不可用")
}
func (s *Server) cookieName() string {
	if s.cfg.Dev {
		return "nexodesk"
	}
	return "__Host-nexodesk"
}

// sourceIP ignores forwarded headers by default. When explicitly enabled, only
// a loopback reverse proxy may provide one syntactically valid X-Real-IP value.
// The proxy must overwrite this header, rather than forwarding client input.
func (s *Server) sourceIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(host)
	if peer == nil {
		return "unknown"
	}
	if s.cfg.TrustProxy && peer.IsLoopback() {
		values := r.Header.Values("X-Real-IP")
		if len(values) == 1 {
			if forwarded := net.ParseIP(values[0]); forwarded != nil {
				return forwarded.String()
			}
		}
	}
	return peer.String()
}

func recentAttempts(attempts []time.Time, now time.Time) []time.Time {
	kept := attempts[:0]
	for _, at := range attempts {
		if now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	return kept
}

func (s *Server) allowSource(source string, enrollment bool, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rateSources == nil {
		s.rateSources = make(map[string]*rateBucket)
	}
	// Periodic cleanup keeps request cost bounded even while the map is full.
	if !now.Before(s.rateCleanupAt) {
		for source, bucket := range s.rateSources {
			if now.Sub(bucket.LastSeen) >= time.Minute {
				delete(s.rateSources, source)
			}
		}
		s.rateCleanupAt = now.Add(10 * time.Second)
	}
	bucket := s.rateSources[source]
	if bucket == nil {
		if len(s.rateSources) >= maxRateSources {
			return false
		}
		bucket = &rateBucket{}
		s.rateSources[source] = bucket
	}
	bucket.Login = recentAttempts(bucket.Login, now)
	bucket.Enroll = recentAttempts(bucket.Enroll, now)
	attempts, limit := &bucket.Login, 6
	if enrollment {
		attempts, limit = &bucket.Enroll, 30
	}
	if len(*attempts) >= limit {
		return false
	}
	*attempts = append(*attempts, now)
	bucket.LastSeen = now
	return true
}

func (s *Server) limitLogin(r *http.Request) bool {
	return s.allowSource(s.sourceIP(r), false, time.Now())
}

func (s *Server) limitEnroll(r *http.Request) bool {
	return s.allowSource(s.sourceIP(r), true, time.Now())
}

// Password verification deliberately releases authMu during bcrypt. The epoch
// is rechecked while issuing a session, so an old in-flight login cannot survive
// a password change or an explicit global revocation.
func (s *Server) verifyPassword(password string) (matches, busy bool, epoch uint64) {
	s.authMu.RLock()
	hash, epoch := append([]byte(nil), s.passwordHash...), s.authEpoch
	s.authMu.RUnlock()
	select {
	case s.bcryptSlots <- struct{}{}:
		defer func() { <-s.bcryptSlots }()
		return bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil, false, epoch
	default:
		return false, true, epoch
	}
}
func (s *Server) comparePassword(password string) (bool, bool) {
	matched, busy, _ := s.verifyPassword(password)
	return matched, busy
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	matched, busy, epoch := false, false, uint64(0)
	if len(body.Password) <= 72 {
		matched, busy, epoch = s.verifyPassword(body.Password)
	}
	if busy {
		w.Header().Set("Retry-After", "1")
		problem(w, 503, "登录验证繁忙，请稍后重试")
		return
	}
	if !matched {
		s.audit("login_failed", "", "密码认证失败")
		problem(w, 401, "密码错误")
		return
	}
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	if epoch != s.authEpoch {
		problem(w, 401, "凭证已更改，请重新登录")
		return
	}
	s.issueSession(w, epoch, "")
	s.audit("login", "", "管理员登录")
}

func (s *Server) getSession(r *http.Request) (session, bool) {
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	c, e := r.Cookie(s.cookieName())
	if e != nil {
		return session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sessions[hashToken(c.Value)]
	if !ok || entry.Epoch != s.authEpoch || time.Now().After(entry.Expires) {
		delete(s.sessions, hashToken(c.Value))
		return session{}, false
	}
	return entry, true
}
func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entry, ok := s.getSession(r)
		if !ok {
			problem(w, 401, "请先登录")
			return
		}
		if r.Method != "GET" && (r.Header.Get("Origin") != s.cfg.Origin || subtle.ConstantTimeCompare([]byte(entry.CSRF), []byte(r.Header.Get("X-CSRF-Token"))) != 1) {
			problem(w, 403, "请求验证失败")
			return
		}
		next(w, r)
	}
}
func (s *Server) currentSession(w http.ResponseWriter, r *http.Request) {
	entry, _ := s.getSession(r)
	respond(w, 200, map[string]string{"csrf_token": entry.CSRF})
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Cookie(s.cookieName())
	s.mu.Lock()
	delete(s.sessions, hashToken(c.Value))
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: "", Path: "/", MaxAge: -1, Secure: !s.cfg.Dev, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	respond(w, 200, map[string]bool{"ok": true})
}
