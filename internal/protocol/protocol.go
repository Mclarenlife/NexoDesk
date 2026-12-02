// Package protocol defines the small, versioned control-plane contract. It is
// independent of RustDesk: no desktop session or file data passes through it.
package protocol

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

const AgentVersion = "0.3.0"

type Command struct {
	ID         string      `json:"id"`
	DeviceID   string      `json:"device_id"`
	Action     string      `json:"action"`
	AllowPower bool        `json:"allow_power"`
	CreatedAt  int64       `json:"created_at"`
	ExpiresAt  int64       `json:"expires_at"`
	Signature  string      `json:"signature"`
	Wake       *WakeTarget `json:"wake,omitempty"`
}

type EnrollRequest struct {
	Token        string `json:"token"`
	Name         string `json:"name"`
	Hostname     string `json:"hostname"`
	OS           string `json:"os"`
	RustDeskID   string `json:"rustdesk_id"`
	AgentVersion string `json:"agent_version"`
}

type EnrollResponse struct {
	DeviceID        string `json:"device_id"`
	DeviceToken     string `json:"device_token"`
	ServerPublicKey string `json:"server_public_key"`
}

type PollRequest struct {
	DeviceID     string `json:"device_id"`
	Hostname     string `json:"hostname"`
	OS           string `json:"os"`
	RustDeskID   string `json:"rustdesk_id"`
	AgentVersion string `json:"agent_version"`
	PowerEnabled bool   `json:"power_enabled"`
	WOLEnabled   bool   `json:"wol_enabled,omitempty"`
}

type PollResponse struct {
	Commands []Command `json:"commands"`
}

type ResultRequest struct {
	DeviceID  string `json:"device_id"`
	CommandID string `json:"command_id"`
	Status    string `json:"status"`
	Result    string `json:"result"`
}

func AllowedAction(action string) bool {
	return action == "get_status" || action == "shutdown" || action == "restart" || action == "wake"
}

// Canonical returns the exact signed bytes. Each field is validated to exclude
// line separators, so separate commands cannot produce the same representation.
func Canonical(c Command) []byte {
	value := c.ID + "\n" + c.DeviceID + "\n" + c.Action + "\n" +
		strconv.FormatInt(c.CreatedAt, 10) + "\n" + strconv.FormatInt(c.ExpiresAt, 10) + "\n" + strconv.FormatBool(c.AllowPower)
	if c.Action == "wake" && c.Wake != nil {
		value += "\n" + c.Wake.TargetID + "\n" + c.Wake.MAC + "\n" + c.Wake.Broadcast
	}
	return []byte(value)
}

func validIdentifier(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func validate(c Command) error {
	if !validIdentifier(c.ID) || !validIdentifier(c.DeviceID) || !AllowedAction(c.Action) {
		return errors.New("invalid command identity or action")
	}
	if c.CreatedAt <= 0 || c.ExpiresAt <= c.CreatedAt || c.ExpiresAt-c.CreatedAt > 60 {
		return errors.New("command lifetime must be between 1 and 60 seconds")
	}
	if c.Action == "wake" {
		if c.AllowPower || c.Wake == nil || !validIdentifier(c.Wake.TargetID) || c.Wake.TargetID == c.DeviceID {
			return errors.New("invalid wake target or authorization")
		}
		mac, err := NormalizeWakeMAC(c.Wake.MAC)
		if err != nil || mac != c.Wake.MAC {
			return errors.New("invalid canonical wake MAC")
		}
		if err := ValidateWakeBroadcast(c.Wake.Broadcast); err != nil {
			return err
		}
	} else if c.Wake != nil {
		return errors.New("wake payload is not allowed for this action")
	}
	return nil
}

func Sign(c *Command, privateKey ed25519.PrivateKey) error {
	if c == nil || len(privateKey) != ed25519.PrivateKeySize {
		return errors.New("invalid signing key or command")
	}
	if err := validate(*c); err != nil {
		return err
	}
	c.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, Canonical(*c)))
	return nil
}

func Verify(c Command, publicKey ed25519.PublicKey, deviceID string, now time.Time) error {
	if err := validate(c); err != nil {
		return err
	}
	if c.DeviceID != deviceID {
		return errors.New("command belongs to a different device")
	}
	if c.CreatedAt > now.Unix()+30 || c.ExpiresAt <= now.Unix() {
		return errors.New("command expired or clock skew exceeds 30 seconds")
	}
	if len(publicKey) != ed25519.PublicKeySize || strings.ContainsAny(c.Signature, "\r\n") {
		return errors.New("invalid verification key or signature")
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(c.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize || !ed25519.Verify(publicKey, Canonical(c), signature) {
		return errors.New("command signature verification failed")
	}
	return nil
}
