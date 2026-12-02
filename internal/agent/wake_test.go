package agent

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"

	"nexodesk/internal/protocol"
)

func TestMagicPacketAndLANBroadcastPolicy(t *testing.T) {
	packet, err := magicPacket("02:11:22:33:44:55")
	if err != nil || len(packet) != 102 || !bytes.Equal(packet[:6], bytes.Repeat([]byte{255}, 6)) {
		t.Fatal("invalid magic packet", err)
	}
	mac := []byte{2, 17, 34, 51, 68, 85}
	for i := 6; i < 102; i += 6 {
		if !bytes.Equal(packet[i:i+6], mac) {
			t.Fatal("incorrect magic payload")
		}
	}
	networks := []*net.IPNet{{IP: net.ParseIP("192.168.31.12"), Mask: net.CIDRMask(24, 32)}, {IP: net.ParseIP("10.1.2.3"), Mask: net.CIDRMask(16, 32)}}
	for _, value := range []string{"192.168.31.255", "10.1.255.255"} {
		if _, err := sourceForBroadcast(value, networks); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"192.168.31.12", "192.168.32.255", "10.1.2.255", "8.8.8.8", "255.255.255.255"} {
		if _, err := sourceForBroadcast(value, networks); err == nil {
			t.Fatalf("not a local directed broadcast: %s", value)
		}
	}
	if _, err := sourceForBroadcast("192.168.31.255", nil); err == nil {
		t.Fatal("no interface was accepted")
	}
	// Denial happens before any socket is created; this test never emits a packet.
	status, _ := executeWake(context.Background(), protocol.WakeTarget{MAC: "02:11:22:33:44:55", Broadcast: "192.168.31.255"}, []string{"192.168.32.255"})
	if status != "failed" {
		t.Fatal("local allowlist bypass")
	}
}

func TestWakeRequiresLocalOptInAndDurableReplayClaim(t *testing.T) {
	for _, mode := range []string{"disabled", "persistence-failure", "enabled"} {
		t.Run(mode, func(t *testing.T) {
			a, key, c := readyAgent(t, false)
			c.Action = "wake"
			c.Wake = &protocol.WakeTarget{TargetID: "target", MAC: "02:11:22:33:44:55", Broadcast: "192.168.31.255"}
			if err := protocol.Sign(&c, key); err != nil {
				t.Fatal(err)
			}
			a.config.EnableWOL = mode != "disabled"
			a.config.WOLBroadcasts = []string{"192.168.31.255"}
			calls := 0
			executor := func(context.Context, protocol.WakeTarget) (string, string) {
				calls++
				return "sent", "test fake; no packet emitted"
			}
			a.wake = executor
			a.execute = func(context.Context, string) (string, string) { t.Fatal("wake called power executor"); return "", "" }
			if mode == "persistence-failure" {
				a.save = func(string, *state) error { return errors.New("disk full") }
			}
			err := a.Handle(context.Background(), c)
			if mode == "persistence-failure" {
				if err == nil || calls != 0 {
					t.Fatal("wake escaped failed replay claim")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "disabled" {
				if calls != 0 || a.state.Ledger[c.ID].Result.Status != "failed" {
					t.Fatal("wake ignored opt-in")
				}
				return
			}
			if a.state.Ledger[c.ID].Result.Status != "sent" {
				t.Fatal("wake result must only confirm packet sending")
			}
			if err = a.Handle(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			a.Close()
			b, err := New(a.config)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			b.wake = executor
			if err = b.Handle(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("wake replayed %d times", calls)
			}
		})
	}
}
