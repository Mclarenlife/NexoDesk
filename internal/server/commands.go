package server

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"nexodesk/internal/protocol"
)

type CommandRecord struct {
	protocol.Command
	Status    string `json:"status"`
	Result    string `json:"result"`
	RequestID string `json:"request_id"`
}

const commandColumns = "id,device_id,action,created_at,expires_at,signature,allow_power,status,result,request_id,wake_target,wake_mac,wake_broadcast"

type scanner interface{ Scan(...any) error }

func readCommand(row scanner) (CommandRecord, error) {
	var c CommandRecord
	var wake protocol.WakeTarget
	err := row.Scan(&c.ID, &c.DeviceID, &c.Action, &c.CreatedAt, &c.ExpiresAt, &c.Signature, &c.AllowPower, &c.Status, &c.Result, &c.RequestID, &wake.TargetID, &wake.MAC, &wake.Broadcast)
	if c.Action == "wake" {
		c.Wake = &wake
	}
	return c, err
}
func (s *Server) createCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action     string `json:"action"`
		RequestID  string `json:"request_id"`
		Confirmed  bool   `json:"confirmed"`
		AllowPower bool   `json:"allow_power"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !protocol.AllowedAction(body.Action) || body.Action == "wake" || !requestPattern.MatchString(body.RequestID) {
		problem(w, 400, "指令类型或请求ID无效")
		return
	}
	if body.Action != "get_status" && !body.Confirmed {
		problem(w, 400, "电源操作需要明确确认")
		return
	}
	if body.Action == "get_status" && body.AllowPower {
		problem(w, 400, "状态查询不需要电源执行授权")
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
		if existing.DeviceID != id || existing.Action != body.Action || existing.AllowPower != body.AllowPower {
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
	var lastSeen int64
	var revoked, powerEnabled bool
	err = tx.QueryRow("SELECT last_seen_at,revoked,power_enabled FROM devices WHERE id=?", id).Scan(&lastSeen, &revoked, &powerEnabled)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "设备不存在")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if revoked || lastSeen <= time.Now().Unix()-90 {
		problem(w, 409, "设备已解绑或Agent离线，指令未创建")
		return
	}
	if body.AllowPower && !powerEnabled {
		problem(w, 409, "Agent未启用真实电源操作，请刷新设备状态")
		return
	}
	var pending int
	if err = tx.QueryRow("SELECT count(*) FROM commands WHERE device_id=? AND status IN ('queued','dispatched')", id).Scan(&pending); err != nil {
		s.fail(w, err)
		return
	}
	if pending > 0 {
		problem(w, 409, "该设备有尚未完成的指令，请等待结果")
		return
	}
	now := time.Now().Unix()
	c := CommandRecord{Command: protocol.Command{ID: randomToken(), DeviceID: id, Action: body.Action, CreatedAt: now, ExpiresAt: now + 45, AllowPower: body.AllowPower}, Status: "queued", RequestID: body.RequestID}
	if err = protocol.Sign(&c.Command, s.key); err != nil {
		s.fail(w, err)
		return
	}
	_, err = tx.Exec("INSERT INTO commands(id,device_id,action,request_id,created_at,expires_at,signature,allow_power,status,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)", c.ID, c.DeviceID, c.Action, c.RequestID, c.CreatedAt, c.ExpiresAt, c.Signature, c.AllowPower, c.Status, now)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("command_created", id, body.Action+" / "+c.ID)
	respond(w, 201, map[string]any{"command": c})
}
func (s *Server) results(w http.ResponseWriter, r *http.Request) {
	var body protocol.ResultRequest
	if !decode(w, r, &body) || !s.authenticateAgent(w, r, body.DeviceID) {
		return
	}
	if len(body.Result) > 2048 {
		problem(w, 400, "结果过长")
		return
	}
	switch body.Status {
	case "simulated", "accepted", "succeeded", "failed", "unknown", "sent":
	default:
		problem(w, 400, "结果状态无效")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.fail(w, err)
		return
	}
	defer tx.Rollback()
	c, err := readCommand(tx.QueryRow("SELECT "+commandColumns+" FROM commands WHERE id=? AND device_id=?", body.CommandID, body.DeviceID))
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "指令不存在")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	if body.Status == "succeeded" && c.Action != "get_status" {
		problem(w, 400, "电源操作不能声明设备已完成关机或重启")
		return
	}
	if body.Status == "sent" && c.Action != "wake" || c.Action == "wake" && body.Status != "sent" && body.Status != "failed" && body.Status != "unknown" {
		problem(w, 400, "唤醒结果仅能表示数据包已发送、失败或未知")
		return
	}
	if body.Status == "accepted" && (!c.AllowPower || c.Action == "get_status") {
		problem(w, 400, "该指令没有真实电源执行授权")
		return
	}
	if c.Status == body.Status && c.Result == body.Result {
		respond(w, 200, map[string]bool{"ok": true})
		return
	}
	if c.Status != "dispatched" && c.Status != "unknown" {
		problem(w, 409, "指令状态已终结或未送达")
		return
	}
	_, err = tx.Exec("UPDATE commands SET status=?,result=?,updated_at=? WHERE id=?", body.Status, body.Result, time.Now().Unix(), c.ID)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		s.fail(w, err)
		return
	}
	s.audit("command_result", body.DeviceID, body.CommandID+" / "+body.Status)
	respond(w, 200, map[string]bool{"ok": true})
}
func (s *Server) listCommands(w http.ResponseWriter, r *http.Request) {
	if err := s.sweep(); err != nil {
		s.fail(w, err)
		return
	}
	rows, err := s.db.Query("SELECT " + commandColumns + " FROM commands ORDER BY created_at DESC,rowid DESC LIMIT 100")
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()
	out := []CommandRecord{}
	for rows.Next() {
		c, err := readCommand(rows)
		if err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, c)
	}
	if err = rows.Err(); err != nil {
		s.fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"commands": out})
}
func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query("SELECT id,created_at,action,device_id,detail FROM audit_logs ORDER BY id DESC LIMIT 100")
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()
	type item struct {
		ID        int64  `json:"id"`
		CreatedAt int64  `json:"created_at"`
		Action    string `json:"action"`
		DeviceID  string `json:"device_id"`
		Detail    string `json:"detail"`
	}
	out := []item{}
	for rows.Next() {
		var a item
		if err = rows.Scan(&a.ID, &a.CreatedAt, &a.Action, &a.DeviceID, &a.Detail); err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, a)
	}
	if err = rows.Err(); err != nil {
		s.fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"logs": out})
}
