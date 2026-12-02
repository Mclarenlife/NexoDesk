package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWakeSignatureBindsEveryPacketField(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now()
	c := Command{ID: "wake-command", DeviceID: "gateway", Action: "wake", CreatedAt: now.Unix(), ExpiresAt: now.Unix() + 45, Wake: &WakeTarget{TargetID: "target", MAC: "02:11:22:33:44:55", Broadcast: "192.168.31.255"}}
	if err := Sign(&c, key); err != nil {
		t.Fatal(err)
	}
	if err := Verify(c, pub, "gateway", now); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Command){
		"target":          func(c *Command) { c.Wake.TargetID = "other" },
		"mac":             func(c *Command) { c.Wake.MAC = "02:11:22:33:44:66" },
		"broadcast":       func(c *Command) { c.Wake.Broadcast = "192.168.32.255" },
		"power":           func(c *Command) { c.AllowPower = true },
		"missing":         func(c *Command) { c.Wake = nil },
		"injected action": func(c *Command) { c.Action = "get_status" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := c
			target := *c.Wake
			changed.Wake = &target
			mutate(&changed)
			if Verify(changed, pub, "gateway", now) == nil {
				t.Fatal("tampered wake accepted")
			}
		})
	}
	for _, invalid := range []string{"8.8.8.8", "255.255.255.255", "127.0.0.1", "169.254.255.255", "224.0.0.1", "::ffff:192.168.31.255", "192.168.031.255", "192.168.31.255\n"} {
		if ValidateWakeBroadcast(invalid) == nil {
			t.Fatalf("unsafe broadcast accepted: %s", invalid)
		}
	}
	for _, invalid := range []string{"ff:ff:ff:ff:ff:ff", "01:11:22:33:44:55", "00:00:00:00:00:00", "02:11:22:33:44:55:66:77"} {
		if _, err := NormalizeWakeMAC(invalid); err == nil {
			t.Fatalf("unsafe MAC accepted: %s", invalid)
		}
	}
}

func TestOldClientsHaveUnchangedOptionalWireFields(t *testing.T) {
	poll, _ := json.Marshal(PollRequest{DeviceID: "old", AgentVersion: "0.1.0"})
	command, _ := json.Marshal(Command{Action: "get_status"})
	if strings.Contains(string(poll), "wol_enabled") || strings.Contains(string(command), "wake") {
		t.Fatal("disabled optional features changed old-client contract")
	}
}
