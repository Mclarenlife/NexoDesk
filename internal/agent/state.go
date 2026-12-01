package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"nexodesk/internal/protocol"
)

const maxStateSize = 8 << 20

type record struct {
	ExpiresAt int64                  `json:"expires_at"`
	Pending   bool                   `json:"pending"`
	Result    protocol.ResultRequest `json:"result"`
}

type state struct {
	Version         int                `json:"version"`
	Server          string             `json:"server"`
	DeviceID        string             `json:"device_id"`
	DeviceToken     string             `json:"device_token"`
	ServerPublicKey string             `json:"server_public_key"`
	Ledger          map[string]*record `json:"ledger"`
}

// atomicSave must succeed before any power action is attempted. The temporary
// file is in the same directory, flushed and closed before replacement.
func atomicSave(path string, s *state) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxStateSize {
		return errors.New("agent state size limit exceeded")
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("refusing to replace a symlinked agent state")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".agent-state-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := replaceState(tmp, path); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer dir.Close()
		if err := dir.Sync(); err != nil {
			return err
		}
	}
	return nil
}

func loadState(path string) (*state, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxStateSize {
		return nil, errors.New("invalid agent state file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var s state
	dec := json.NewDecoder(io.LimitReader(f, maxStateSize+1))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("invalid agent state: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("invalid trailing agent state content")
	}
	if s.Version != 1 || s.DeviceID == "" || len(s.DeviceToken) < 32 || s.ServerPublicKey == "" {
		return nil, errors.New("agent state credentials are missing or incompatible")
	}
	if s.Ledger == nil {
		s.Ledger = map[string]*record{}
	}
	for id, rec := range s.Ledger {
		if rec == nil || rec.Result.CommandID != id || rec.Result.DeviceID != s.DeviceID {
			return nil, errors.New("agent state ledger is invalid")
		}
	}
	return &s, nil
}
