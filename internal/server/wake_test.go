package server

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"nexodesk/internal/protocol"
)

func (f *fixture) pollWOL(d protocol.EnrollResponse, enabled bool) int {
	return f.call("POST", "/api/v1/agent/poll", protocol.PollRequest{DeviceID: d.DeviceID, Hostname: "gateway", OS: "darwin", AgentVersion: protocol.AgentVersion, WOLEnabled: enabled}, false, d.DeviceToken).Code
}
func TestWakeRequiresOfflineTargetOnlineOptedInGatewayAndSignedProfile(t *testing.T) {
	f := newFixture(t)
	target, gateway := f.enroll(t), f.enroll(t)
	path := "/api/v1/devices/" + target.DeviceID
	profile := WakeProfile{GatewayID: gateway.DeviceID, MAC: "02-11-22-33-44-55", Broadcast: "192.168.31.255"}
	w := f.call("PUT", path+"/wake-profile", profile, true, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	wakeBody := map[string]any{"request_id": "test-wake-request-001", "confirmed": true}
	if f.call("POST", path+"/wake", wakeBody, true, "").Code != 409 {
		t.Fatal("offline gateway was allowed")
	}
	if f.pollWOL(gateway, false) != 200 {
		t.Fatal("poll failed")
	}
	if f.call("POST", path+"/wake", wakeBody, true, "").Code != 409 {
		t.Fatal("gateway without local opt-in was allowed")
	}
	if f.pollWOL(gateway, true) != 200 {
		t.Fatal("poll failed")
	}
	if f.poll(target).Code != 200 {
		t.Fatal("target poll failed")
	}
	if f.call("POST", path+"/wake", wakeBody, true, "").Code != 409 {
		t.Fatal("online target was allowed")
	}
	if _, err := f.s.db.Exec("UPDATE devices SET last_seen_at=0 WHERE id=?", target.DeviceID); err != nil {
		t.Fatal(err)
	}
	w = f.call("POST", path+"/wake", wakeBody, true, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var created struct {
		Command CommandRecord `json:"command"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	c := created.Command
	if c.DeviceID != gateway.DeviceID || c.Action != "wake" || c.Wake == nil || c.Wake.TargetID != target.DeviceID || c.Wake.MAC != "02:11:22:33:44:55" || c.AllowPower {
		t.Fatal("incorrect wake command", c)
	}
	if err := protocol.Verify(c.Command, f.s.key.Public().(ed25519.PublicKey), gateway.DeviceID, time.Now()); err != nil {
		t.Fatal("wake signature invalid", err)
	}
	if f.call("POST", path+"/wake", wakeBody, true, "").Code != 200 {
		t.Fatal("wake request is not idempotent")
	}
	w = f.call("POST", "/api/v1/agent/poll", protocol.PollRequest{DeviceID: gateway.DeviceID, Hostname: "gateway", OS: "darwin", AgentVersion: protocol.AgentVersion, WOLEnabled: true}, false, gateway.DeviceToken)
	var polled protocol.PollResponse
	if err := json.Unmarshal(w.Body.Bytes(), &polled); err != nil || len(polled.Commands) != 1 || polled.Commands[0].Wake == nil {
		t.Fatal("wake payload not delivered", w.Body.String(), err)
	}
	if err := protocol.Verify(polled.Commands[0], f.s.key.Public().(ed25519.PublicKey), gateway.DeviceID, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"succeeded", "accepted", "simulated"} {
		w = f.call("POST", "/api/v1/agent/results", protocol.ResultRequest{DeviceID: gateway.DeviceID, CommandID: c.ID, Status: status, Result: "unverified"}, false, gateway.DeviceToken)
		if w.Code != 400 {
			t.Fatal("wake incorrectly claimed power state", status, w.Code)
		}
	}
	w = f.call("POST", "/api/v1/agent/results", protocol.ResultRequest{DeviceID: gateway.DeviceID, CommandID: c.ID, Status: "sent", Result: "test fake packet; no real network send"}, false, gateway.DeviceToken)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.pollWOL(gateway, true) != 200 {
		t.Fatal("repeated poll failed")
	}
	var seen int64
	f.s.db.QueryRow("SELECT last_seen_at FROM devices WHERE id=?", target.DeviceID).Scan(&seen)
	if seen != 0 {
		t.Fatal("sending packet incorrectly marked target online")
	}
}

func TestWakeProfileInvalidTargetsRevocationAndOldAgentCompatibility(t *testing.T) {
	f := newFixture(t)
	target, gateway := f.enroll(t), f.enroll(t)
	path := "/api/v1/devices/" + target.DeviceID
	for _, profile := range []WakeProfile{
		{target.DeviceID, "02:11:22:33:44:55", "192.168.31.255"},
		{gateway.DeviceID, "ff:ff:ff:ff:ff:ff", "192.168.31.255"},
		{gateway.DeviceID, "02:11:22:33:44:55", "8.8.8.8"},
	} {
		if w := f.call("PUT", path+"/wake-profile", profile, true, ""); w.Code != 400 {
			t.Fatal("unsafe wake profile", w.Code, w.Body.String())
		}
	}
	profile := WakeProfile{gateway.DeviceID, "02:11:22:33:44:55", "192.168.31.255"}
	if w := f.call("PUT", path+"/wake-profile", profile, true, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.pollWOL(gateway, true)
	if w := f.call("POST", path+"/wake", map[string]any{"request_id": "test-wake-revoke-001", "confirmed": true}, true, ""); w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	// An old client polling without the new capability cannot receive a wake action.
	w := f.poll(gateway)
	var polled protocol.PollResponse
	json.Unmarshal(w.Body.Bytes(), &polled)
	if w.Code != 200 || len(polled.Commands) != 0 {
		t.Fatal("old agent received unsupported wake command")
	}
	if w = f.call("POST", path+"/revoke", nil, true, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var count int
	f.s.db.QueryRow("SELECT count(*) FROM wake_profiles WHERE device_id=?", target.DeviceID).Scan(&count)
	if count != 0 {
		t.Fatal("revoked target retained profile")
	}
	var status string
	f.s.db.QueryRow("SELECT status FROM commands WHERE wake_target=?", target.DeviceID).Scan(&status)
	if status != "cancelled" {
		t.Fatal("revoked target retained queued wake", status)
	}
	if w = f.command(gateway, "wake", "test-bypass-wake-001", true); w.Code != 400 {
		t.Fatal("generic command endpoint bypassed wake profile")
	}
}

func TestRenameFavoriteSurviveAgentPollAndRejectRevokedDevice(t *testing.T) {
	f := newFixture(t)
	d := f.enroll(t)
	path := "/api/v1/devices/" + d.DeviceID
	if w := f.call("PATCH", path, map[string]any{"name": "  Home Mac  ", "favorite": true}, true, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.poll(d)
	w := f.call("GET", "/api/v1/devices", nil, true, "")
	var body struct {
		Devices []Device `json:"devices"`
	}
	json.Unmarshal(w.Body.Bytes(), &body)
	if len(body.Devices) != 1 || body.Devices[0].Name != "Home Mac" || !body.Devices[0].Favorite {
		t.Fatal("agent poll overwrote user metadata", w.Body.String())
	}
	if f.call("PATCH", path, map[string]string{"name": "\n"}, true, "").Code != 400 {
		t.Fatal("invalid name accepted")
	}
	f.call("POST", path+"/revoke", nil, true, "")
	if f.call("PATCH", path, map[string]bool{"favorite": false}, true, "").Code != 404 {
		t.Fatal("revoked device metadata changed")
	}
}
