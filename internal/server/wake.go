package server

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"nexodesk/internal/protocol"
)

type WakeProfile struct {
	GatewayID string `json:"gateway_id"`
	MAC       string `json:"mac"`
	Broadcast string `json:"broadcast"`
}

func (s *Server) setWakeProfile(w http.ResponseWriter, r *http.Request) {
	var profile WakeProfile
	if !decode(w, r, &profile) {
		return
	}
	id := r.PathValue("id")
	mac, err := protocol.NormalizeWakeMAC(profile.MAC)
	if err != nil || protocol.ValidateWakeBroadcast(profile.Broadcast) != nil || profile.GatewayID == id || profile.GatewayID == "" {
		problem(w, 400, "请选择另一台网关设备，并填写有效网卡MAC和私有LAN广播地址")
		return
	}
	profile.MAC = mac
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRow("SELECT count(*) FROM devices WHERE id IN (?,?) AND revoked=0", id, profile.GatewayID).Scan(&count); err != nil {
		s.fail(w, err)
		return
	}
	if count != 2 {
		problem(w, 404, "目标或网关设备不存在或已解绑")
		return
	}
	_, err = tx.Exec("INSERT INTO wake_profiles(device_id,gateway_id,mac,broadcast) VALUES(?,?,?,?) ON CONFLICT(device_id) DO UPDATE SET gateway_id=excluded.gateway_id,mac=excluded.mac,broadcast=excluded.broadcast", id, profile.GatewayID, profile.MAC, profile.Broadcast)
	if err != nil {
		s.fail(w, err)
		return
	}
	// A changed profile cannot leave an older, undelivered wake packet queued.
	if _, err = tx.Exec("UPDATE commands SET status='cancelled',result='唤醒配置已更改',updated_at=? WHERE wake_target=? AND status='queued'", time.Now().Unix(), id); err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("wake_profile_updated", id, "更新LAN唤醒配置 / 网关 "+profile.GatewayID)
	respond(w, 200, map[string]any{"ok": true, "wake_profile": profile})
}

func (s *Server) deleteWakeProfile(w http.ResponseWriter, r *http.Request) {
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	id := r.PathValue("id")
	if _, err = tx.Exec("DELETE FROM wake_profiles WHERE device_id=?", id); err != nil {
		s.fail(w, err)
		return
	}
	if _, err = tx.Exec("UPDATE commands SET status='cancelled',result='唤醒配置已删除',updated_at=? WHERE wake_target=? AND status='queued'", time.Now().Unix(), id); err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("wake_profile_deleted", id, "删除LAN唤醒配置")
	respond(w, 200, map[string]bool{"ok": true})
}

func (s *Server) createWake(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RequestID string `json:"request_id"`
		Confirmed bool   `json:"confirmed"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !body.Confirmed || !requestPattern.MatchString(body.RequestID) {
		problem(w, 400, "唤醒需要明确确认和有效请求ID")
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
	id := r.PathValue("id")
	existing, err := readCommand(tx.QueryRow("SELECT "+commandColumns+" FROM commands WHERE request_id=?", body.RequestID))
	if err == nil {
		if existing.Action != "wake" || existing.Wake == nil || existing.Wake.TargetID != id {
			problem(w, 409, "请求ID已被其他指令使用")
			return
		}
		respond(w, 200, map[string]any{"command": existing})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		s.fail(w, err)
		return
	}
	var targetSeen int64
	var revoked bool
	err = tx.QueryRow("SELECT last_seen_at,revoked FROM devices WHERE id=?", id).Scan(&targetSeen, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "目标设备不存在")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	now := time.Now().Unix()
	if revoked || targetSeen > now-90 {
		problem(w, 409, "仅能向已绑定且离线的目标发送唤醒包")
		return
	}
	var profile WakeProfile
	err = tx.QueryRow("SELECT gateway_id,mac,broadcast FROM wake_profiles WHERE device_id=?", id).Scan(&profile.GatewayID, &profile.MAC, &profile.Broadcast)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "请先配置此设备的LAN唤醒网关")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	var gatewaySeen int64
	var gatewayRevoked, enabled bool
	err = tx.QueryRow("SELECT last_seen_at,revoked,wol_enabled FROM devices WHERE id=?", profile.GatewayID).Scan(&gatewaySeen, &gatewayRevoked, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "唤醒网关不存在")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if gatewayRevoked || !enabled || gatewaySeen <= now-90 {
		problem(w, 409, "网关必须在线并在其本地设置中启用LAN唤醒")
		return
	}
	var pending int
	if err = tx.QueryRow("SELECT count(*) FROM commands WHERE (device_id=? AND status IN ('queued','dispatched')) OR (wake_target=? AND created_at>?)", profile.GatewayID, id, now-15).Scan(&pending); err != nil {
		s.fail(w, err)
		return
	}
	if pending != 0 {
		problem(w, 409, "网关有未完成的指令或目标刚收到唤醒请求，请稍后重试")
		return
	}
	c := CommandRecord{Command: protocol.Command{ID: randomToken(), DeviceID: profile.GatewayID, Action: "wake", CreatedAt: now, ExpiresAt: now + 45, Wake: &protocol.WakeTarget{TargetID: id, MAC: profile.MAC, Broadcast: profile.Broadcast}}, Status: "queued", RequestID: body.RequestID}
	if err = protocol.Sign(&c.Command, s.key); err != nil {
		s.fail(w, err)
		return
	}
	_, err = tx.Exec("INSERT INTO commands(id,device_id,action,request_id,created_at,expires_at,signature,allow_power,status,updated_at,wake_target,wake_mac,wake_broadcast) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)", c.ID, c.DeviceID, c.Action, c.RequestID, c.CreatedAt, c.ExpiresAt, c.Signature, false, c.Status, now, id, profile.MAC, profile.Broadcast)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("wake_requested", id, c.ID+" / 网关 "+profile.GatewayID)
	respond(w, 201, map[string]any{"command": c})
}
