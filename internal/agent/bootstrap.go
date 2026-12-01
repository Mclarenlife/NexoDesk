package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"nexodesk/internal/protocol"
)

var (
	ErrNotEnrolled           = errors.New("device is not enrolled")
	ErrBindingRejected       = errors.New("device credential is unknown or revoked")
	ErrServerUpgradeRequired = errors.New("server does not support device identity verification")
	ErrOriginMismatch        = errors.New("saved device identity belongs to another server")
	ErrBindingState          = errors.New("local device identity is unreadable or invalid")
	ErrBindingPersistence    = errors.New("device identity could not be durably saved")
)

// BindingStatus contains no token, signing key, password or command ledger.
type BindingStatus struct {
	DeviceID string `json:"device_id"`
	Enrolled bool   `json:"enrolled"`
}

// NormalizeServer exposes the existing HTTPS/loopback policy to the desktop
// bootstrapper without exposing or changing device credentials.
func NormalizeServer(raw string, dev bool) (string, error) {
	return normalizedServer(raw, dev)
}

func (e persistenceError) Is(target error) bool { return target == ErrBindingPersistence }
func (e statusError) Is(target error) bool {
	return target == ErrBindingRejected && (e == http.StatusUnauthorized || e == http.StatusForbidden)
}

func (a *Agent) BindingStatus() BindingStatus {
	if a.state == nil {
		return BindingStatus{}
	}
	return BindingStatus{DeviceID: a.state.DeviceID, Enrolled: true}
}

func readBinding(config Config) (*state, error) {
	server, err := normalizedServer(config.Server, config.Dev)
	if err != nil || config.DataDir == "" {
		return nil, ErrBindingState
	}
	info, err := os.Lstat(config.DataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrBindingState
	}
	s, err := loadState(filepath.Join(config.DataDir, "agent.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrBindingState
	}
	if s.Server != server {
		return nil, ErrOriginMismatch
	}
	if _, err := decodeKey(s.ServerPublicKey); err != nil {
		return nil, ErrBindingState
	}
	return s, nil
}

// InspectBinding is a read-only, local inspection. It creates no directory,
// state file or lock and may be called while the Agent is running.
func InspectBinding(config Config) (BindingStatus, error) {
	s, err := readBinding(config)
	if err != nil || s == nil {
		return BindingStatus{}, err
	}
	return BindingStatus{DeviceID: s.DeviceID, Enrolled: true}, nil
}

// CheckBinding uses the dedicated read-only identity endpoint. It never polls,
// acknowledges commands, updates the heartbeat, or rewrites the local ledger.
func CheckBinding(ctx context.Context, config Config) (BindingStatus, error) {
	s, err := readBinding(config)
	if err != nil {
		return BindingStatus{}, err
	}
	if s == nil {
		return BindingStatus{}, ErrNotEnrolled
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("device identity redirects are forbidden")
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Server+"/api/v1/agent/identity", nil)
	if err != nil {
		return BindingStatus{}, errors.New("cannot create identity verification request")
	}
	req.Header.Set("Authorization", "Bearer "+s.DeviceToken)
	response, err := client.Do(req)
	if err != nil {
		return BindingStatus{}, errors.New("device identity verification connection failed")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return BindingStatus{}, ErrBindingRejected
	case http.StatusNotFound:
		return BindingStatus{}, ErrServerUpgradeRequired
	case http.StatusOK:
	default:
		return BindingStatus{}, fmt.Errorf("device identity verification returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return BindingStatus{}, errors.New("invalid device identity verification response")
	}
	var identity struct {
		DeviceID string `json:"device_id"`
	}
	if json.Unmarshal(data, &identity) != nil || identity.DeviceID != s.DeviceID {
		return BindingStatus{}, ErrBindingRejected
	}
	return BindingStatus{DeviceID: s.DeviceID, Enrolled: true}, nil
}

// EnrollWithToken is the desktop bootstrap entry point. The one-time token
// stays in memory, and an existing identity/ledger is never replaced.
func (a *Agent) EnrollWithToken(ctx context.Context, token string) error {
	if a.state != nil {
		return nil
	}
	if len(token) < 16 || len(token) > 512 {
		return errors.New("invalid enrollment token length")
	}
	var result protocol.EnrollResponse
	err := a.request(ctx, "/api/v1/devices/enroll", protocol.EnrollRequest{
		Token: token, Name: a.config.Name, Hostname: a.hostname, OS: runtime.GOOS,
		RustDeskID: a.config.RustDeskID, AgentVersion: protocol.AgentVersion,
	}, &result, false)
	if err != nil {
		return err
	}
	pub, err := decodeKey(result.ServerPublicKey)
	if err != nil || result.DeviceID == "" || len(result.DeviceID) > 128 || len(result.DeviceToken) < 32 || len(result.DeviceToken) > 512 {
		return errors.New("management API returned invalid device credentials")
	}
	s := &state{Version: 1, Server: a.config.Server, DeviceID: result.DeviceID, DeviceToken: result.DeviceToken,
		ServerPublicKey: result.ServerPublicKey, Ledger: map[string]*record{}}
	if err := a.save(a.path, s); err != nil {
		return persistenceError{err}
	}
	a.state, a.pub = s, pub
	return nil
}
