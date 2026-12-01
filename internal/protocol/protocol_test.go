package protocol

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"
)

func TestSignedCommandValidation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1796112000, 0)
	command := Command{ID: "cmd-1", DeviceID: "dev-1", Action: "shutdown", CreatedAt: now.Unix(), ExpiresAt: now.Unix() + 45}
	if err := Sign(&command, priv); err != nil {
		t.Fatal(err)
	}
	if err := Verify(command, pub, "dev-1", now); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(*Command)
		device string
		now    time.Time
	}{
		{"wrong target", func(*Command) {}, "dev-2", now},
		{"expired at boundary", func(*Command) {}, "dev-1", now.Add(45 * time.Second)},
		{"action tampering", func(c *Command) { c.Action = "restart" }, "dev-1", now},
		{"power permission tampering", func(c *Command) { c.AllowPower = true }, "dev-1", now},
		{"arbitrary shell", func(c *Command) { c.Action = "rm -rf /" }, "dev-1", now},
		{"missing signature", func(c *Command) { c.Signature = "" }, "dev-1", now},
		{"signature newline", func(c *Command) { c.Signature += "\n" }, "dev-1", now},
		{"ambiguous ID", func(c *Command) { c.ID += "\n" }, "dev-1", now},
		{"too far in future", func(*Command) {}, "dev-1", now.Add(-31 * time.Second)},
		{"long lifetime", func(c *Command) { c.ExpiresAt = c.CreatedAt + 61 }, "dev-1", now},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			modified := command
			tt.change(&modified)
			if err := Verify(modified, pub, tt.device, tt.now); err == nil {
				t.Fatal("unsafe command was accepted")
			}
		})
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if Verify(command, other, "dev-1", now) == nil {
		t.Fatal("wrong signing key was accepted")
	}
}

func TestCanonicalWireContract(t *testing.T) {
	c := Command{ID: "command", DeviceID: "device", Action: "get_status", CreatedAt: 10, ExpiresAt: 55, Signature: "excluded"}
	if string(Canonical(c)) != "command\ndevice\nget_status\n10\n55\nfalse" {
		t.Fatal("canonical wire encoding changed")
	}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	c.ID = strings.Repeat("a", 129)
	if Sign(&c, key) == nil || Sign(nil, key) == nil || Sign(&c, nil) == nil {
		t.Fatal("invalid signing input must return an error")
	}
}
