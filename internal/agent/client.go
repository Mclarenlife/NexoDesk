package agent

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nexodesk/internal/protocol"
)

type Config struct {
	Server          string
	DataDir         string
	EnrollTokenFile string
	Name            string
	RustDeskID      string
	Dev             bool
	EnablePower     bool
	EnableWOL       bool
	WOLBroadcasts   []string
	PollInterval    time.Duration
}

type Agent struct {
	config   Config
	state    *state
	pub      ed25519.PublicKey
	client   *http.Client
	path     string
	hostname string
	save     func(string, *state) error
	execute  func(context.Context, string) (string, string)
	wake     func(context.Context, protocol.WakeTarget) (string, string)
	now      func() time.Time
	lock     *os.File
}

type statusError int

func (e statusError) Error() string { return fmt.Sprintf("management API returned HTTP %d", e) }

type persistenceError struct{ err error }

func (e persistenceError) Error() string {
	return "cannot safely persist agent state: " + e.err.Error()
}
func (e persistenceError) Unwrap() error { return e.err }

func normalizedServer(raw string, dev bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("server must be an HTTPS origin without path, query or credentials")
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		local := strings.EqualFold(u.Hostname(), "localhost") || ip != nil && ip.IsLoopback()
		if !(dev && u.Scheme == "http" && local) {
			return "", errors.New("HTTPS required; --dev permits HTTP only on loopback")
		}
	}
	return u.Scheme + "://" + u.Host, nil
}

func New(config Config) (*Agent, error) {
	server, err := normalizedServer(config.Server, config.Dev)
	if err != nil {
		return nil, err
	}
	config.Server = server
	if len(config.WOLBroadcasts) > 8 || config.EnableWOL && len(config.WOLBroadcasts) == 0 {
		return nil, errors.New("WoL requires one to eight allowed LAN broadcasts")
	}
	seenBroadcasts := map[string]bool{}
	for _, broadcast := range config.WOLBroadcasts {
		if err := ValidateWOLBroadcast(broadcast); err != nil {
			return nil, err
		}
		if seenBroadcasts[broadcast] {
			return nil, errors.New("duplicate WoL broadcast")
		}
		seenBroadcasts[broadcast] = true
	}
	config.WOLBroadcasts = append([]string(nil), config.WOLBroadcasts...)
	if config.DataDir == "" {
		return nil, errors.New("agent data directory is required")
	}
	if config.PollInterval == 0 {
		config.PollInterval = 15 * time.Second
	}
	if config.PollInterval < time.Second || config.PollInterval > 30*time.Second {
		return nil, errors.New("poll interval must be between 1 and 30 seconds")
	}
	if len(config.Name) > 120 || len(config.RustDeskID) > 64 {
		return nil, errors.New("device name or RustDesk ID is too long")
	}
	if err := os.MkdirAll(config.DataDir, 0700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(config.DataDir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("agent data directory must be a real directory")
	}
	lock, err := acquireLock(filepath.Join(config.DataDir, "agent.lock"))
	if err != nil {
		return nil, err
	}
	keepLock := false
	defer func() {
		if !keepLock {
			lock.Close()
		}
	}()
	hostname, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	if config.Name == "" {
		config.Name = hostname
	}
	a := &Agent{
		config: config, path: filepath.Join(config.DataDir, "agent.json"), hostname: hostname,
		save: atomicSave, execute: executePower, now: time.Now, lock: lock,
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("redirects are forbidden for device credentials")
			},
		},
	}
	a.wake = func(ctx context.Context, target protocol.WakeTarget) (string, string) {
		return executeWake(ctx, target, a.config.WOLBroadcasts)
	}
	s, err := loadState(a.path)
	if err == nil {
		if s.Server != server {
			return nil, errors.New("saved device credentials belong to another server; use a separate data directory")
		}
		a.state = s
		a.pub, err = decodeKey(s.ServerPublicKey)
		if err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	keepLock = true
	return a, nil
}

func (a *Agent) Close() error {
	if a.lock == nil {
		return nil
	}
	err := a.lock.Close()
	a.lock = nil
	return err
}

func decodeKey(encoded string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid pinned command signing key")
	}
	return ed25519.PublicKey(b), nil
}

func (a *Agent) request(ctx context.Context, path string, body, response any, authenticate bool) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.config.Server+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if authenticate {
		if a.state == nil {
			return errors.New("device is not enrolled")
		}
		req.Header.Set("Authorization", "Bearer "+a.state.DeviceToken)
	}
	res, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return statusError(res.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
	if err != nil {
		return err
	}
	if len(data) > 64<<10 {
		return errors.New("management API response is too large")
	}
	if response != nil {
		if err := json.Unmarshal(data, response); err != nil {
			return errors.New("invalid management API JSON response")
		}
	}
	return nil
}

func (a *Agent) Enroll(ctx context.Context) error {
	if a.state != nil {
		return nil
	}
	if a.config.EnrollTokenFile == "" {
		return errors.New("first start requires --enroll-token-file")
	}
	f, err := os.Open(a.config.EnrollTokenFile)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	f.Close()
	if err != nil || len(data) > 1024 {
		return errors.New("invalid enrollment token file")
	}
	token := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	return a.EnrollWithToken(ctx, token)
}

func (a *Agent) persist() error {
	if err := a.save(a.path, a.state); err != nil {
		return persistenceError{err}
	}
	return nil
}

// Handle verifies before consulting the ledger, and writes a durable claim
// before touching the OS. An interrupted claim is reported as unknown, never
// executed a second time. This deliberately favours at-most-once execution.
func (a *Agent) Handle(ctx context.Context, command protocol.Command) error {
	if a.state == nil {
		return errors.New("device is not enrolled")
	}
	if err := protocol.Verify(command, a.pub, a.state.DeviceID, a.now()); err != nil {
		return err
	}
	if _, exists := a.state.Ledger[command.ID]; exists {
		return nil
	}
	for id, rec := range a.state.Ledger {
		if !rec.Pending && rec.ExpiresAt < a.now().Add(-24*time.Hour).Unix() {
			delete(a.state.Ledger, id)
		}
	}
	if len(a.state.Ledger) >= 4096 {
		return errors.New("local command ledger is full; refusing another command")
	}
	rec := &record{
		ExpiresAt: command.ExpiresAt, Pending: true,
		Result: protocol.ResultRequest{DeviceID: a.state.DeviceID, CommandID: command.ID,
			Status: "unknown", Result: "Agent interrupted near execution; outcome unknown and automatic retry is disabled"},
	}
	a.state.Ledger[command.ID] = rec
	if err := a.persist(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		rec.Result.Status, rec.Result.Result = "failed", "Agent stopped before execution"
	} else if a.now().Unix() >= command.ExpiresAt {
		rec.Result.Status, rec.Result.Result = "failed", "Command expired before execution"
	} else if command.Action == "get_status" {
		rec.Result.Status, rec.Result.Result = "succeeded", "Agent is responding; this does not verify RustDesk availability"
	} else if command.Action == "wake" {
		if !a.config.EnableWOL {
			rec.Result.Status, rec.Result.Result = "failed", "LAN wake is disabled in this gateway's local settings"
		} else {
			rec.Result.Status, rec.Result.Result = a.wake(ctx, *command.Wake)
		}
	} else if !a.config.EnablePower || !command.AllowPower {
		rec.Result.Status, rec.Result.Result = "simulated", "Dry run: "+command.Action+" was validated; no system power action was performed"
	} else {
		rec.Result.Status, rec.Result.Result = a.execute(ctx, command.Action)
	}
	return a.persist()
}

func (a *Agent) flushResults(ctx context.Context) error {
	for _, rec := range a.state.Ledger {
		if !rec.Pending {
			continue
		}
		var result struct {
			OK bool `json:"ok"`
		}
		if err := a.request(ctx, "/api/v1/agent/results", rec.Result, &result, true); err != nil {
			return err
		}
		if !result.OK {
			return errors.New("management API did not acknowledge command result")
		}
		rec.Pending = false
		if err := a.persist(); err != nil {
			return err
		}
	}
	return nil
}

func (a *Agent) Poll(ctx context.Context) error {
	if a.state == nil {
		return errors.New("device is not enrolled")
	}
	if err := a.flushResults(ctx); err != nil {
		return err
	}
	var response protocol.PollResponse
	if err := a.request(ctx, "/api/v1/agent/poll", protocol.PollRequest{
		DeviceID: a.state.DeviceID, Hostname: a.hostname, OS: runtime.GOOS,
		RustDeskID: a.config.RustDeskID, AgentVersion: protocol.AgentVersion, PowerEnabled: a.config.EnablePower, WOLEnabled: a.config.EnableWOL,
	}, &response, true); err != nil {
		return err
	}
	if len(response.Commands) > 16 {
		return errors.New("management API returned too many commands")
	}
	for _, command := range response.Commands {
		if err := a.Handle(ctx, command); err != nil {
			var persistence persistenceError
			if errors.As(err, &persistence) {
				return err
			}
			log.Printf("Rejected command: %v", err)
		}
	}
	return a.flushResults(ctx)
}

func wait(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (a *Agent) Run(ctx context.Context) error {
	defer a.Close()
	if err := a.Enroll(ctx); err != nil {
		return err
	}
	log.Printf("Agent %s started; power_enabled=%t", protocol.AgentVersion, a.config.EnablePower)
	backoff := 2 * time.Second
	for {
		err := a.Poll(ctx)
		if ctx.Err() != nil {
			return nil
		}
		delay := a.config.PollInterval
		if err != nil {
			var persistence persistenceError
			var status statusError
			if errors.As(err, &persistence) || errors.As(err, &status) && (status == 401 || status == 403) {
				return err
			}
			log.Printf("Agent connection failed: %v; retry in %s", err, backoff)
			delay = backoff
			backoff *= 2
			if backoff > time.Minute {
				backoff = time.Minute
			}
		} else {
			backoff = 2 * time.Second
		}
		if wait(ctx, delay) != nil {
			return nil
		}
	}
}
