package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// powerCommand uses fixed executables and arguments only. Device/HTTP input
// must never supply an executable, arguments or shell fragment.
func powerCommand(platform, systemRoot, action string) (string, []string, error) {
	if action != "shutdown" && action != "restart" {
		return "", nil, fmt.Errorf("unsupported power action")
	}
	switch platform {
	case "windows":
		if systemRoot == "" {
			systemRoot = `C:\Windows`
		}
		verb := "/s"
		if action == "restart" {
			verb = "/r"
		}
		// A positive /t implicitly enables /f on Windows. /t 0 intentionally
		// permits applications to block shutdown instead of forcing their exit.
		return filepath.Join(systemRoot, "System32", "shutdown.exe"), []string{verb, "/t", "0"}, nil
	case "linux":
		verb := "poweroff"
		if action == "restart" {
			verb = "reboot"
		}
		return "/usr/bin/systemctl", []string{verb}, nil
	case "darwin":
		verb := "-h"
		if action == "restart" {
			verb = "-r"
		}
		return "/sbin/shutdown", []string{verb, "now"}, nil
	default:
		return "", nil, fmt.Errorf("power control is not implemented for %s", platform)
	}
}

type boundedOutput struct{ bytes.Buffer }

func (b *boundedOutput) Write(data []byte) (int, error) {
	n := len(data)
	remaining := 1024 - b.Len()
	if remaining > 0 {
		if len(data) > remaining {
			data = data[:remaining]
		}
		_, _ = b.Buffer.Write(data)
	}
	return n, nil
}

func executePower(ctx context.Context, action string) (string, string) {
	if ctx.Err() != nil {
		return "failed", "Agent stopped before system operation"
	}
	program, args, err := powerCommand(runtime.GOOS, os.Getenv("SystemRoot"), action)
	if err != nil {
		return "failed", err.Error()
	}
	if !filepath.IsAbs(program) {
		return "failed", "Power executable must have an absolute path"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	output := &boundedOutput{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "unknown", "System command interrupted; outcome unknown, automatic retry disabled"
		}
		return "failed", "System rejected the power operation: " + err.Error()
	}
	return "accepted", "Operating system accepted " + action + "; completion is not confirmed"
}
