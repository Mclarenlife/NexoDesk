package agent

import (
	"context"
	"errors"
	"net"
	"slices"
	"time"

	"nexodesk/internal/protocol"
)

func ValidateWOLBroadcast(value string) error { return protocol.ValidateWakeBroadcast(value) }

func magicPacket(macText string) ([]byte, error) {
	canonical, err := protocol.NormalizeWakeMAC(macText)
	if err != nil {
		return nil, err
	}
	mac, _ := net.ParseMAC(canonical)
	packet := make([]byte, 102)
	for i := 0; i < 6; i++ {
		packet[i] = 0xff
	}
	for i := 6; i < len(packet); i += 6 {
		copy(packet[i:], mac)
	}
	return packet, nil
}

func sourceForBroadcast(broadcast string, networks []*net.IPNet) (net.IP, error) {
	if err := ValidateWOLBroadcast(broadcast); err != nil {
		return nil, err
	}
	target := net.ParseIP(broadcast).To4()
	for _, network := range networks {
		ip := network.IP.To4()
		ones, bits := network.Mask.Size()
		if ip == nil || !ip.IsPrivate() || bits != 32 || ones < 8 || ones > 30 {
			continue
		}
		candidate := make(net.IP, 4)
		for i := range candidate {
			candidate[i] = ip[i] | ^network.Mask[i]
		}
		if candidate.Equal(target) {
			return append(net.IP(nil), ip...), nil
		}
	}
	return nil, errors.New("wake broadcast is not on an active local LAN")
}

func localBroadcastSource(broadcast string) (net.IP, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var networks []*net.IPNet
	for _, device := range interfaces {
		if device.Flags&net.FlagUp == 0 || device.Flags&net.FlagBroadcast == 0 || device.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := device.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if network, ok := address.(*net.IPNet); ok {
				networks = append(networks, network)
			}
		}
	}
	return sourceForBroadcast(broadcast, networks)
}

func executeWake(ctx context.Context, target protocol.WakeTarget, allowed []string) (string, string) {
	if !slices.Contains(allowed, target.Broadcast) {
		return "failed", "Broadcast is not permitted by this gateway's local settings"
	}
	packet, err := magicPacket(target.MAC)
	if err != nil {
		return "failed", "Invalid wake MAC"
	}
	source, err := localBroadcastSource(target.Broadcast)
	if err != nil {
		return "failed", "Configured broadcast does not match an active local LAN"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	dialer := net.Dialer{LocalAddr: &net.UDPAddr{IP: source}}
	connection, err := dialer.DialContext(ctx, "udp4", net.JoinHostPort(target.Broadcast, "9"))
	if err != nil {
		return "failed", "Cannot open the local LAN wake socket"
	}
	defer connection.Close()
	deadline, _ := ctx.Deadline()
	if err = connection.SetWriteDeadline(deadline); err != nil {
		return "failed", "Cannot set LAN wake timeout"
	}
	if ctx.Err() != nil {
		return "failed", "LAN wake cancelled before sending"
	}
	n, err := connection.Write(packet)
	if err != nil || n != len(packet) {
		return "failed", "LAN wake packet could not be sent"
	}
	return "sent", "Magic packet sent on the local LAN; device power-on has not been verified"
}
