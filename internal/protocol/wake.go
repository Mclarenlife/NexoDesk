package protocol

import (
	"errors"
	"net"
	"net/netip"
)

// WakeTarget describes only a fixed-format LAN magic packet, never arbitrary UDP data.
type WakeTarget struct {
	TargetID  string `json:"target_id"`
	MAC       string `json:"mac"`
	Broadcast string `json:"broadcast"`
}

func NormalizeWakeMAC(value string) (string, error) {
	mac, err := net.ParseMAC(value)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 {
		return "", errors.New("wake MAC must be a six-byte unicast address")
	}
	zero := true
	for _, b := range mac {
		zero = zero && b == 0
	}
	if zero {
		return "", errors.New("wake MAC cannot be zero")
	}
	return mac.String(), nil
}

// ValidateWakeBroadcast performs syntax and RFC1918 checks. The gateway must
// additionally prove this is a directed broadcast of an active local interface.
func ValidateWakeBroadcast(value string) error {
	ip, err := netip.ParseAddr(value)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.String() != value {
		return errors.New("wake broadcast must be a canonical private IPv4 address")
	}
	return nil
}
