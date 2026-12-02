package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"nexodesk/internal/agent"
	"nexodesk/internal/desktopbootstrap"
	"nexodesk/internal/desktopsettings"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func writeError(out io.Writer, err error) int {
	public := desktopbootstrap.PublicError(err)
	_ = json.NewEncoder(out).Encode(map[string]string{"status": public.Code, "error": public.Message})
	if public.Code == "rebind_required" || public.Code == "not_enrolled" {
		return 3
	}
	return 1
}

func run(ctx context.Context, args []string, in io.Reader, out, diagnostic io.Writer) int {
	flags := flag.NewFlagSet("nexodesk-helper", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	bootstrapMode := flags.Bool("bootstrap", false, "bind from one stdin JSON object")
	statusMode := flags.Bool("status", false, "read local public binding status")
	agentMode := flags.Bool("agent", false, "run the already-bound device Agent with local opt-in capabilities")
	preferencesMode := flags.Bool("preferences", false, "read or change explicit current-user desktop preferences via stdin JSON")
	trustMode := flags.Bool("trust-token", false, "use OS protected trusted-login credential storage via stdin JSON")
	server := flags.String("server", desktopbootstrap.DefaultServer, "fixed management HTTPS origin")
	data := flags.String("data", "", "current-user private Agent directory")
	dev := flags.Bool("dev", false, "allow loopback HTTP for development")
	rustDeskID := flags.String("rustdesk-id", "", "local engine ID when running Agent")
	parentPID := flags.Int("parent-pid", 0, "stop Agent when the desktop parent exits")
	if err := flags.Parse(args); err != nil {
		return writeError(out, &desktopbootstrap.Error{Code: "invalid_arguments", Message: "启动参数无效，请由 NexoDesk 客户端启动此辅助程序。"})
	}
	modes := 0
	for _, enabled := range []bool{*bootstrapMode, *statusMode, *agentMode, *preferencesMode, *trustMode} {
		if enabled {
			modes++
		}
	}
	if modes != 1 || flags.NArg() != 0 || *parentPID < 0 || (!*agentMode && (*parentPID != 0 || *rustDeskID != "")) {
		return writeError(out, &desktopbootstrap.Error{Code: "invalid_arguments", Message: "必须选择且只选择一种辅助程序模式。"})
	}
	config, err := desktopbootstrap.ResolveConfig(desktopbootstrap.Config{Server: *server, DataDir: *data, Dev: *dev})
	if err != nil {
		return writeError(out, err)
	}
	if *preferencesMode || *trustMode {
		manager, err := desktopsettings.New(config.DataDir)
		if err != nil {
			return writeError(out, err)
		}
		if *preferencesMode {
			var request desktopsettings.Request
			if err = decodeRequest(in, &request); err != nil {
				return writeError(out, err)
			}
			var result desktopsettings.Preferences
			switch request.Action {
			case "get":
				if request.Autostart != nil || request.PowerEnabled != nil || request.WOLEnabled != nil || request.WOLBroadcasts != nil || request.AppPath != "" {
					return invalidRequest(out)
				}
				result, err = manager.Get()
			case "set":
				result, err = manager.Apply(request)
			default:
				return invalidRequest(out)
			}
			if err != nil {
				return writeError(out, &desktopbootstrap.Error{Code: "preferences_failed", Message: "本机设置未完成。请检查应用的安装位置、启动项权限及局域网广播地址；Mac 请先把应用移入“应用程序”。"})
			}
			if json.NewEncoder(out).Encode(result) != nil {
				return 1
			}
			return 0
		}
		var request desktopsettings.TokenRequest
		if err = decodeRequest(in, &request); err != nil {
			return writeError(out, err)
		}
		token, err := manager.TrustedToken(ctx, request)
		if err != nil {
			return writeError(out, &desktopbootstrap.Error{Code: "credential_storage_failed", Message: "无法访问系统保护的登录凭据，请检查系统钥匙串/用户权限，或使用管理密码登录。"})
		}
		result := map[string]any{"ok": true}
		if request.Action == "read" {
			result["token"] = token
		}
		if json.NewEncoder(out).Encode(result) != nil {
			return 1
		}
		return 0
	}
	if *statusMode {
		status, err := agent.InspectBinding(config.AgentConfig())
		if err != nil {
			return writeError(out, err)
		}
		if json.NewEncoder(out).Encode(status) != nil {
			return 1
		}
		return 0
	}
	if *bootstrapMode {
		data, err := io.ReadAll(io.LimitReader(in, 16385))
		if err != nil || len(data) > 16384 {
			return writeError(out, &desktopbootstrap.Error{Code: "invalid_request", Message: "登录输入无效或超出大小限制。"})
		}
		var request desktopbootstrap.Request
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return writeError(out, &desktopbootstrap.Error{Code: "invalid_request", Message: "登录输入必须是单个有效 JSON 对象。"})
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
			return writeError(out, &desktopbootstrap.Error{Code: "invalid_request", Message: "登录输入必须是单个有效 JSON 对象。"})
		}
		result, err := desktopbootstrap.Run(ctx, config, request)
		if err != nil {
			return writeError(out, err)
		}
		if json.NewEncoder(out).Encode(result) != nil {
			return 1
		}
		return 0
	}
	if !desktopbootstrap.EngineIDReady(*rustDeskID) {
		return writeError(out, &desktopbootstrap.Error{Code: "invalid_request", Message: "本机远程控制 ID 尚未就绪。"})
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	if *parentPID != 0 {
		watch, closeWatch, err := parentWatch(*parentPID)
		if err != nil {
			return writeError(out, &desktopbootstrap.Error{Code: "parent_unavailable", Message: "无法确认 NexoDesk 主进程，辅助程序未启动。"})
		}
		if !watch() {
			closeWatch()
			return 0
		}
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			watchParent(ctx, stop, watch)
		}()
		defer func() { stop(); <-watchDone; closeWatch() }()
	}
	if _, err := agent.CheckBinding(ctx, config.AgentConfig()); err != nil {
		if ctx.Err() != nil {
			return 0
		}
		return writeError(out, err)
	}
	agentConfig := config.AgentConfig()
	agentConfig.RustDeskID = *rustDeskID
	power, wol, broadcasts, err := desktopsettings.Capabilities(config.DataDir)
	if err != nil {
		return writeError(out, &desktopbootstrap.Error{Code: "preferences_failed", Message: "本机授权设置无法读取；为保护设备，管理连接已停止。请检查本机设置后重连。"})
	}
	agentConfig.EnablePower = power
	agentConfig.EnableWOL = wol
	agentConfig.WOLBroadcasts = broadcasts
	a, err := agent.New(agentConfig)
	if err != nil {
		return writeError(out, &desktopbootstrap.Error{Code: "local_state_error", Message: "设备辅助程序可能已在运行，或本机数据目录无法访问。"})
	}
	defer a.Close()
	log.SetOutput(diagnostic)
	if err := a.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return writeError(out, err)
	}
	return 0
}

func invalidRequest(out io.Writer) int {
	return writeError(out, &desktopbootstrap.Error{Code: "invalid_request", Message: "输入必须是单个有效 JSON 对象，且只包含该操作允许的字段。"})
}
func decodeRequest(in io.Reader, target any) error {
	data, err := io.ReadAll(io.LimitReader(in, desktopsettings.MaxSettingsSize+1))
	trimmed := bytes.TrimSpace(data)
	if err != nil || len(data) > desktopsettings.MaxSettingsSize || len(trimmed) == 0 || trimmed[0] != '{' {
		return &desktopbootstrap.Error{Code: "invalid_request", Message: "输入必须是单个有效 JSON 对象。"}
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return &desktopbootstrap.Error{Code: "invalid_request", Message: "输入必须是单个有效 JSON 对象。"}
	}
	return nil
}

func watchParent(ctx context.Context, stop context.CancelFunc, alive func() bool) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !alive() {
				stop()
				return
			}
		}
	}
}
