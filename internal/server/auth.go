package server

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

const trustedLifetime = 30 * 24 * time.Hour

func (s *Server) allowAuthAttempt(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Origin") != s.cfg.Origin {
		problem(w, 403, "来源不匹配")
		return false
	}
	if !s.limitLogin(r) {
		w.Header().Set("Retry-After", "60")
		problem(w, 429, "尝试过多，请稍后重试")
		return false
	}
	return true
}

// Caller holds authMu (R or exclusive); lock order is always authMu -> mu -> DB.
func (s *Server) issueSession(w http.ResponseWriter, epoch uint64, trustedID string) {
	token := randomToken()
	entry := session{CSRF: randomToken(), Expires: time.Now().Add(8 * time.Hour), Epoch: epoch, TrustedID: trustedID}
	s.mu.Lock()
	for k, v := range s.sessions {
		if time.Now().After(v.Expires) {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= 16 {
		for k := range s.sessions {
			delete(s.sessions, k)
			break
		}
	}
	s.sessions[hashToken(token)] = entry
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: token, Path: "/", HttpOnly: true, Secure: !s.cfg.Dev, SameSite: http.SameSiteStrictMode, MaxAge: 28800})
	respond(w, 200, map[string]any{"csrf_token": entry.CSRF, "trusted_device_id": trustedID})
}
func (s *Server) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Path: "/", HttpOnly: true, Secure: !s.cfg.Dev, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}
func (s *Server) sessionValidLocked(r *http.Request, epoch uint64) bool {
	c, e := r.Cookie(s.cookieName())
	if e != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.sessions[hashToken(c.Value)]
	return ok && entry.Epoch == epoch && epoch == s.authEpoch && time.Now().Before(entry.Expires)
}
func (s *Server) reauthenticate(w http.ResponseWriter, r *http.Request, password string) (uint64, bool) {
	if !s.allowAuthAttempt(w, r) {
		return 0, false
	}
	if len(password) == 0 || len(password) > 72 {
		problem(w, 401, "当前管理密码不正确")
		return 0, false
	}
	matched, busy, epoch := s.verifyPassword(password)
	if busy {
		problem(w, 503, "验证繁忙，请稍后重试")
		return 0, false
	}
	if !matched {
		s.audit("reauthentication_failed", "", "管理密码复核失败")
		problem(w, 401, "当前管理密码不正确")
		return 0, false
	}
	return epoch, true
}
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.New) < 12 || len(body.New) > 72 || subtle.ConstantTimeCompare([]byte(body.New), []byte(body.Current)) == 1 {
		problem(w, 400, "新密码需为12–72字节且不同于当前密码")
		return
	}
	epoch, ok := s.reauthenticate(w, r, body.Current)
	if !ok {
		return
	}
	select {
	case s.bcryptSlots <- struct{}{}:
	default:
		problem(w, 503, "验证繁忙，请稍后重试")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.New), bcrypt.DefaultCost)
	<-s.bcryptSlots
	if err != nil {
		s.fail(w, err)
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if !s.sessionValidLocked(r, epoch) {
		problem(w, 401, "会话或密码已更改，请重新登录")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE settings SET value=? WHERE key='password_hash'", string(hash))
	if err != nil {
		s.fail(w, err)
		return
	}
	count, _ := res.RowsAffected()
	if count != 1 {
		s.fail(w, errors.New("password row missing"))
		return
	}
	if _, err = tx.Exec("DELETE FROM trusted_devices"); err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.passwordHash = hash
	s.authEpoch++
	s.mu.Lock()
	clear(s.sessions)
	s.mu.Unlock()
	s.clearCookie(w)
	s.audit("admin_password_changed", "", "已更改密码并撤销所有管理会话及可信设备")
	respond(w, 200, map[string]bool{"ok": true, "reauthenticate": true})
}
func validLabel(s string) bool {
	return s != "" && len(s) <= 120 && !strings.ContainsFunc(s, unicode.IsControl)
}
func (s *Server) createTrustedDevice(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if !validLabel(body.Name) {
		problem(w, 400, "可信设备名称无效")
		return
	}
	epoch, ok := s.reauthenticate(w, r, body.Password)
	if !ok {
		return
	}
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	if !s.sessionValidLocked(r, epoch) {
		problem(w, 401, "会话已失效")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	now := time.Now()
	if _, err = tx.Exec("DELETE FROM trusted_devices WHERE expires_at<=?", now.Unix()); err != nil {
		s.fail(w, err)
		return
	}
	var count int
	if err = tx.QueryRow("SELECT count(*) FROM trusted_devices").Scan(&count); err != nil {
		s.fail(w, err)
		return
	}
	if count >= 16 {
		problem(w, 409, "可信设备最多16台，请先撤销不再使用的设备")
		return
	}
	id, token := randomToken(), randomToken()
	expires := now.Add(trustedLifetime).Unix()
	_, err = tx.Exec("INSERT INTO trusted_devices(id,name,token_hash,created_at,expires_at) VALUES(?,?,?,?,?)", id, body.Name, hashToken(token), now.Unix(), expires)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("trusted_device_created", id, "授权可信设备，有效期30天")
	respond(w, 201, map[string]any{"id": id, "token": token, "expires_at": expires})
}
func (s *Server) trustedLogin(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthAttempt(w, r) {
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.Token) != 43 {
		problem(w, 401, "可信设备凭证无效或已过期")
		return
	}
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	var id string
	now := time.Now().Unix()
	err := s.db.QueryRow("SELECT id FROM trusted_devices WHERE token_hash=? AND expires_at>?", hashToken(body.Token), now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 401, "可信设备凭证无效或已过期")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	// Explicit revocation also holds authMu exclusively, preventing issuance after
	// a token has been deleted. Tokens have a fixed expiry; logins never extend it.
	if _, err = s.db.Exec("UPDATE trusted_devices SET last_used_at=? WHERE id=?", now, id); err != nil {
		s.fail(w, err)
		return
	}
	s.issueSession(w, s.authEpoch, id)
	s.audit("trusted_login", id, "可信设备登录")
}
func (s *Server) listTrustedDevices(w http.ResponseWriter, r *http.Request) {
	entry, _ := s.getSession(r)
	rows, err := s.db.Query("SELECT id,name,created_at,last_used_at,expires_at FROM trusted_devices WHERE expires_at>? ORDER BY created_at DESC,id", time.Now().Unix())
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name string
		var created, used, expires int64
		if err = rows.Scan(&id, &name, &created, &used, &expires); err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "name": name, "created_at": created, "last_used_at": used, "expires_at": expires, "current": id == entry.TrustedID})
	}
	if err = rows.Err(); err != nil {
		s.fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"devices": out})
}
func (s *Server) revokeTrustedIDLocked(w http.ResponseWriter, id string) {
	if _, err := s.db.Exec("DELETE FROM trusted_devices WHERE id=?", id); err != nil {
		s.fail(w, err)
		return
	}
	s.mu.Lock()
	for token, entry := range s.sessions {
		if entry.TrustedID == id {
			delete(s.sessions, token)
		}
	}
	s.mu.Unlock()
	s.audit("trusted_device_revoked", id, "撤销可信设备及其管理会话")
	respond(w, 200, map[string]bool{"ok": true})
}
func (s *Server) revokeTrustedDevice(w http.ResponseWriter, r *http.Request) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if !s.sessionValidLocked(r, s.authEpoch) {
		problem(w, 401, "会话已失效")
		return
	}
	s.revokeTrustedIDLocked(w, r.PathValue("id"))
}
func (s *Server) revokeTrustedToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &body) {
		return
	}
	if len(body.Token) != 43 {
		problem(w, 400, "可信设备凭证格式无效")
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if !s.sessionValidLocked(r, s.authEpoch) {
		problem(w, 401, "会话已失效")
		return
	}
	var id string
	err := s.db.QueryRow("SELECT id FROM trusted_devices WHERE token_hash=?", hashToken(body.Token)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		respond(w, 200, map[string]bool{"ok": true})
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.revokeTrustedIDLocked(w, id)
}
func (s *Server) revokeSessions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &body) {
		return
	}
	epoch, ok := s.reauthenticate(w, r, body.Password)
	if !ok {
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if !s.sessionValidLocked(r, epoch) {
		problem(w, 401, "会话已失效")
		return
	}
	if _, err := s.db.Exec("DELETE FROM trusted_devices"); err != nil {
		s.fail(w, err)
		return
	}
	s.authEpoch++
	s.mu.Lock()
	clear(s.sessions)
	s.mu.Unlock()
	s.clearCookie(w)
	s.audit("admin_sessions_revoked", "", "撤销所有管理会话及可信设备")
	respond(w, 200, map[string]bool{"ok": true, "reauthenticate": true})
}
func (s *Server) updateDevice(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     *string `json:"name"`
		Favorite *bool   `json:"favorite"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Name == nil && body.Favorite == nil {
		problem(w, 400, "没有可更新的设备信息")
		return
	}
	if body.Name != nil {
		*body.Name = strings.TrimSpace(*body.Name)
		if !validLabel(*body.Name) {
			problem(w, 400, "设备名称无效")
			return
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	var name string
	var favorite bool
	err = tx.QueryRow("SELECT name,favorite FROM devices WHERE id=? AND revoked=0", r.PathValue("id")).Scan(&name, &favorite)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "设备不存在或已解绑")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if body.Name != nil {
		name = *body.Name
	}
	if body.Favorite != nil {
		favorite = *body.Favorite
	}
	if _, err = tx.Exec("UPDATE devices SET name=?,favorite=? WHERE id=?", name, favorite, r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("device_updated", r.PathValue("id"), "更新设备名称或收藏状态")
	respond(w, 200, map[string]bool{"ok": true})
}
