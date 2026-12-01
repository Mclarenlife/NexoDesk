package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAgentIdentityIsScopedAndReadOnly(t *testing.T) {
	f := newFixture(t)
	a, b := f.enroll(t), f.enroll(t)
	if w := f.poll(a); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	if w := f.command(a, "get_status", "identity-side-effect-test", true); w.Code != http.StatusCreated {
		t.Fatal(w.Code)
	}
	var lastSeen int64
	if err := f.s.db.QueryRow("SELECT last_seen_at FROM devices WHERE id=?", a.DeviceID).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	w := f.call("GET", "/api/v1/agent/identity?device_id="+b.DeviceID, nil, false, a.DeviceToken)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	var response map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response) != 3 || response["device_id"] != a.DeviceID || response["name"] != "测试电脑" || response["rustdesk_id"] != "123456789" {
		t.Fatal("identity did not return exactly the authenticated device's public metadata")
	}
	if strings.Contains(w.Body.String(), a.DeviceToken) || strings.Contains(w.Body.String(), b.DeviceID) {
		t.Fatal("identity leaked another identity or credential")
	}
	var afterSeen int64
	var commandStatus string
	if err := f.s.db.QueryRow("SELECT last_seen_at FROM devices WHERE id=?", a.DeviceID).Scan(&afterSeen); err != nil {
		t.Fatal(err)
	}
	if err := f.s.db.QueryRow("SELECT status FROM commands WHERE request_id='identity-side-effect-test'").Scan(&commandStatus); err != nil {
		t.Fatal(err)
	}
	if afterSeen != lastSeen || commandStatus != "queued" {
		t.Fatal("identity request changed heartbeat or consumed a command")
	}
	for _, token := range []string{"", strings.Repeat("x", 43)} {
		if w := f.call("GET", "/api/v1/agent/identity", nil, false, token); w.Code != http.StatusUnauthorized {
			t.Fatal("unauthenticated identity was accepted", w.Code)
		}
	}
	if w := f.call("POST", "/api/v1/devices/"+a.DeviceID+"/revoke", nil, true, ""); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	if w := f.call("GET", "/api/v1/agent/identity", nil, false, a.DeviceToken); w.Code != http.StatusUnauthorized {
		t.Fatal("revoked credential still has an identity", w.Code)
	}
	if w := f.call("GET", "/api/v1/agent/identity", nil, false, b.DeviceToken); w.Code != http.StatusOK {
		t.Fatal("revoking one device affected another", w.Code)
	}
}
