//go:build darwin

package desktopsettings

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

const launchLabel = "site.mclary.nexodesk"
const managedMarker = "<!-- NexoDesk managed login agent -->"

type platformAutostart struct{}

func launchPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchLabel+".plist"), nil
}
func escapeXML(value string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}
func launchPlist(app string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
` + managedMarker + `
<plist version="1.0"><dict><key>Label</key><string>` + launchLabel + `</string><key>ProgramArguments</key><array><string>` + escapeXML(app) + `</string></array><key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict><key>ThrottleInterval</key><integer>30</integer><key>LimitLoadToSessionType</key><string>Aqua</string><key>ProcessType</key><string>Interactive</string></dict></plist>
`)
}
func (platformAutostart) Enabled(app string) (bool, error) {
	path, err := launchPath()
	if err != nil {
		return false, err
	}
	data, err := readFile(path, MaxSettingsSize)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(data, launchPlist(app)) {
		return false, errors.New("login agent belongs to another app location or was modified")
	}
	return true, nil
}
func (platformAutostart) Set(app string, enabled bool) error {
	path, err := launchPath()
	if err != nil {
		return err
	}
	if data, e := readFile(path, MaxSettingsSize); e == nil {
		if !bytes.Equal(data, launchPlist(app)) {
			return errors.New("refusing to replace a different login agent")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if enabled {
		// Register for the next login. Bootstrapping now would launch a duplicate GUI
		// while the user's current app (and helper) are already running.
		if err = atomicWrite(path, launchPlist(app)); err != nil {
			return err
		}
		if err = setLaunchEnabled(true); err != nil {
			_ = os.Remove(path)
			return err
		}
		return nil
	}
	// Unlike bootout, disable preserves the currently running GUI. Login settings
	// apply on the next login; quitting the GUI cleanly does not trigger KeepAlive.
	if err = setLaunchEnabled(false); err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func setLaunchEnabled(enabled bool) error {
	target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + launchLabel
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	verb := "disable"
	if enabled {
		verb = "enable"
	}
	if exec.CommandContext(ctx, "/bin/launchctl", verb, target).Run() != nil {
		return errors.New("cannot update login agent in the current graphical session")
	}
	return nil
}
func validateApplication(path string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	suffix := filepath.Join("NexoDesk.app", "Contents", "MacOS", "NexoDesk")
	allowed := path == filepath.Join("/Applications", suffix) || path == filepath.Join(home, "Applications", suffix)
	if !allowed {
		return errors.New("move NexoDesk.app to Applications before enabling login startup")
	}
	return regularApplication(path)
}
func replaceFile(source, target string) error { return os.Rename(source, target) }
func keychain(ctx context.Context, r TokenRequest) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	tool := filepath.Join(filepath.Dir(executable), "nexodesk-keychain")
	if err = regularApplication(tool); err != nil {
		return "", errors.New("bundled Keychain component is missing")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	input, _ := json.Marshal(r)
	cmd := exec.CommandContext(ctx, tool)
	cmd.Stdin = bytes.NewReader(input)
	var output bytes.Buffer
	cmd.Stdout = &output
	if cmd.Run() != nil || output.Len() > 8192 {
		return "", errors.New("Keychain operation failed or access was denied")
	}
	var result struct {
		Token string `json:"token"`
		OK    bool   `json:"ok"`
	}
	if json.Unmarshal(output.Bytes(), &result) != nil || !result.OK {
		return "", errors.New("invalid Keychain response")
	}
	if r.Action == "read" && result.Token != "" && !validToken(result.Token) {
		return "", fmt.Errorf("invalid Keychain credential")
	}
	return result.Token, nil
}
func readTrustedToken(ctx context.Context, _ string) (string, error) {
	return keychain(ctx, TokenRequest{Action: "read"})
}
func writeTrustedToken(ctx context.Context, _, token string) error {
	_, err := keychain(ctx, TokenRequest{Action: "write", Token: token})
	return err
}
func deleteTrustedToken(ctx context.Context, _ string) error {
	_, err := keychain(ctx, TokenRequest{Action: "delete"})
	return err
}
