package server

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"nexodesk/internal/protocol"
)

type Device struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Hostname     string       `json:"hostname"`
	OS           string       `json:"os"`
	RustDeskID   string       `json:"rustdesk_id"`
	AgentVersion string       `json:"agent_version"`
	LastSeenAt   int64        `json:"last_seen_at"`
	CreatedAt    int64        `json:"created_at"`
	Revoked      bool         `json:"revoked"`
	PowerEnabled bool         `json:"power_enabled"`
	Online       bool         `json:"online"`
	Favorite     bool         `json:"favorite"`
	WOLEnabled   bool         `json:"wol_enabled"`
	WakeProfile  *WakeProfile `json:"wake_profile"`
}

var rustdeskPattern = regexp.MustCompile(`^[0-9]{6,16}$`)
var requestPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

func validInfo(hostname, osName, rd, version string) bool {
	return len(hostname) > 0 && len(hostname) <= 128 && (osName == "windows" || osName == "darwin" || osName == "linux") && (rd == "" || rustdeskPattern.MatchString(rd)) && len(version) > 0 && len(version) <= 32
}
func (s *Server) createEnrollment(w http.ResponseWriter, r *http.Request) {
	if err := s.sweep(); err != nil {
		s.fail(w, err)
		return
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM enrollment_tokens WHERE used=0 AND expires_at>?", time.Now().Unix()).Scan(&n); err != nil {
		s.fail(w, err)
		return
	}
	if n >= 20 {
		problem(w, 429, "有效注册码过多，请稍后再生成")
		return
	}
	token := randomToken()
	expires := time.Now().Add(10 * time.Minute).Unix()
	if _, err := s.db.Exec("INSERT INTO enrollment_tokens(hash,expires_at) VALUES(?,?)", hashToken(token), expires); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("enrollment_created", "", "生成10分钟有效的一次性注册码")
	respond(w, 201, map[string]any{"token": token, "expires_at": expires})
}
func (s *Server) enroll(w http.ResponseWriter, r *http.Request) {
	if !s.limitEnroll(r) {
		problem(w, 429, "请求过多，请稍后重试")
		return
	}
	var body protocol.EnrollRequest
	if !decode(w, r, &body) {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" || len(body.Name) > 128 || len(body.Token) != 43 || !validInfo(body.Hostname, body.OS, body.RustDeskID, body.AgentVersion) {
		problem(w, 400, "设备信息或注册码格式无效")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE enrollment_tokens SET used=1 WHERE hash=? AND used=0 AND expires_at>?", hashToken(body.Token), time.Now().Unix())
	if err != nil {
		s.fail(w, err)
		return
	}
	count, _ := res.RowsAffected()
	if count != 1 {
		problem(w, 401, "注册码已失效或已使用")
		return
	}
	id := randomToken()
	token := randomToken()
	_, err = tx.Exec("INSERT INTO devices(id,name,hostname,os,rustdesk_id,agent_version,token_hash,created_at) VALUES(?,?,?,?,?,?,?,?)", id, body.Name, body.Hostname, body.OS, body.RustDeskID, body.AgentVersion, hashToken(token), time.Now().Unix())
	if err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("device_enrolled", id, "设备绑定")
	respond(w, 201, protocol.EnrollResponse{DeviceID: id, DeviceToken: token, ServerPublicKey: base64.StdEncoding.EncodeToString(s.key.Public().(ed25519.PublicKey))})
}
func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query("SELECT d.id,d.name,d.hostname,d.os,d.rustdesk_id,d.agent_version,d.last_seen_at,d.created_at,d.revoked,d.power_enabled,d.favorite,d.wol_enabled,COALESCE(w.gateway_id,''),COALESCE(w.mac,''),COALESCE(w.broadcast,'') FROM devices d LEFT JOIN wake_profiles w ON w.device_id=d.id ORDER BY d.favorite DESC,d.created_at DESC,d.id")
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		var profile WakeProfile
		if err = rows.Scan(&d.ID, &d.Name, &d.Hostname, &d.OS, &d.RustDeskID, &d.AgentVersion, &d.LastSeenAt, &d.CreatedAt, &d.Revoked, &d.PowerEnabled, &d.Favorite, &d.WOLEnabled, &profile.GatewayID, &profile.MAC, &profile.Broadcast); err != nil {
			s.fail(w, err)
			return
		}
		d.Online = !d.Revoked && d.LastSeenAt > time.Now().Unix()-90
		if profile.GatewayID != "" {
			d.WakeProfile = &profile
		}
		out = append(out, d)
	}
	if err = rows.Err(); err != nil {
		s.fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"devices": out})
}
func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE devices SET revoked=1 WHERE id=?", id)
	if err != nil {
		s.fail(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		problem(w, 404, "设备不存在")
		return
	}
	_, err = tx.Exec("UPDATE commands SET status='cancelled',result='设备已解绑',updated_at=? WHERE (device_id=? OR wake_target=?) AND status='queued'", time.Now().Unix(), id, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if _, err = tx.Exec("DELETE FROM wake_profiles WHERE device_id=? OR gateway_id=?", id, id); err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("device_revoked", id, "已撤销Agent凭证；已送达指令不能保证撤回，RustDesk访问权限需单独撤销")
	respond(w, 200, map[string]bool{"ok": true})
}
func (s *Server) authenticateAgent(w http.ResponseWriter, r *http.Request, deviceID string) bool {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || len(header) != 50 {
		problem(w, 401, "设备身份无效")
		return false
	}
	var id string
	err := s.db.QueryRow("SELECT id FROM devices WHERE token_hash=? AND revoked=0", hashToken(strings.TrimPrefix(header, "Bearer "))).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) || id != deviceID {
		problem(w, 401, "设备身份无效或已撤销")
		return false
	}
	if err != nil {
		s.fail(w, err)
		return false
	}
	return true
}
func (s *Server) poll(w http.ResponseWriter, r *http.Request) {
	var body protocol.PollRequest
	if !decode(w, r, &body) || !s.authenticateAgent(w, r, body.DeviceID) {
		return
	}
	if !validInfo(body.Hostname, body.OS, body.RustDeskID, body.AgentVersion) {
		problem(w, 400, "设备信息无效")
		return
	}
	if err := s.sweep(); err != nil {
		s.fail(w, err)
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE devices SET hostname=?,os=?,rustdesk_id=?,agent_version=?,power_enabled=?,wol_enabled=?,last_seen_at=? WHERE id=? AND revoked=0", body.Hostname, body.OS, body.RustDeskID, body.AgentVersion, body.PowerEnabled, body.WOLEnabled, time.Now().Unix(), body.DeviceID)
	if err != nil {
		s.fail(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		problem(w, 401, "设备已撤销")
		return
	}
	rows, err := tx.Query("SELECT "+commandColumns+" FROM commands WHERE device_id=? AND status='queued' AND expires_at>? AND (action!='wake' OR ?=1) ORDER BY created_at,id LIMIT 1", body.DeviceID, time.Now().Unix(), body.WOLEnabled)
	if err != nil {
		s.fail(w, err)
		return
	}
	commands := []protocol.Command{}
	for rows.Next() {
		c, readErr := readCommand(rows)
		if readErr != nil {
			rows.Close()
			s.fail(w, readErr)
			return
		}
		commands = append(commands, c.Command)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, c := range commands {
		if _, err = tx.Exec("UPDATE commands SET status='dispatched',updated_at=? WHERE id=? AND status='queued'", time.Now().Unix(), c.ID); err != nil {
			s.fail(w, err)
			return
		}
	}
	// Delivery is recorded before responding: lost responses must not cause a repeat.
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	respond(w, 200, protocol.PollResponse{Commands: commands})
}
