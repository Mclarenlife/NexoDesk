package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"nexodesk/internal/agent"
)

// Exercise the real HTTP client, persistent credentials, signatures, polling,
// dry-run executor and result receipt together. No real power action is enabled.
func TestRealAgentEndToEndDryRun(t *testing.T) {
	f := newFixture(t)
	endpoint := httptest.NewServer(f.s.Handler())
	defer endpoint.Close()
	tokenFile := filepath.Join(t.TempDir(), "enroll.token")
	if err := os.WriteFile(tokenFile, []byte(f.token(t)), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := agent.New(agent.Config{Server: endpoint.URL, DataDir: t.TempDir(), EnrollTokenFile: tokenFile, Name: "integration-agent", RustDeskID: "987654321", Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	if err = a.Enroll(ctx); err != nil {
		t.Fatal(err)
	}
	if err = a.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	w := f.call("GET", "/api/v1/devices", nil, true, "")
	var devices struct {
		Devices []Device `json:"devices"`
	}
	json.Unmarshal(w.Body.Bytes(), &devices)
	if len(devices.Devices) != 1 || !devices.Devices[0].Online {
		t.Fatal(w.Body.String())
	}
	d := devices.Devices[0]
	for _, action := range []string{"get_status", "shutdown", "restart"} {
		w = f.call("POST", "/api/v1/devices/"+d.ID+"/commands", map[string]any{"action": action, "confirmed": true, "allow_power": false, "request_id": "integration-request-" + action}, true, "")
		if w.Code != 201 {
			t.Fatal(w.Code, w.Body.String())
		}
		if err = a.Poll(ctx); err != nil {
			t.Fatal(err)
		}
		var status string
		if err = f.s.db.QueryRow("SELECT status FROM commands WHERE request_id=?", "integration-request-"+action).Scan(&status); err != nil {
			t.Fatal(err)
		}
		want := "simulated"
		if action == "get_status" {
			want = "succeeded"
		}
		if status != want {
			t.Fatal(action, status)
		}
		if err = a.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	w = f.call("POST", "/api/v1/devices/"+d.ID+"/revoke", nil, true, "")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	if err = a.Poll(ctx); err == nil {
		t.Fatal("revoked real Agent continued authenticating")
	}
}
