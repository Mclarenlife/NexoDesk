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
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func writeError(out io.Writer, err error) int {
	public := desktopbootstrap.PublicError(err)
	_ = json.NewEncoder(out).Encode(map[string]string{"status": public.Code, "error": public.Message})
	return 1
}

func run(ctx context.Context, args []string, in io.Reader, out, diagnostic io.Writer) int {
	flags := flag.NewFlagSet("nexodesk-helper", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	bootstrapMode := flags.Bool("bootstrap", false, "bind from one stdin JSON object")
	statusMode := flags.Bool("status", false, "read local public binding status")
	agentMode := flags.Bool("agent", false, "run the already-bound device Agent in dry-run mode")
	server := flags.String("server", desktopbootstrap.DefaultServer, "fixed management HTTPS origin")
	data := flags.String("data", "", "current-user private Agent directory")
	dev := flags.Bool("dev", false, "allow loopback HTTP for development")
	rustDeskID := flags.String("rustdesk-id", "", "local engine ID when running Agent")
	parentPID := flags.Int("parent-pid", 0, "stop Agent when the desktop parent exits")
	if err := flags.Parse(args); err != nil {
		return writeError(out, &desktopbootstrap.Error{Code: "invalid_arguments", Message: "启动参数无效，请由 NexoDesk 客户端启动此辅助程序。"})
	}
	modes := 0
	for _, enabled := range []bool{*bootstrapMode, *statusMode, *agentMode} {
		if enabled {
			modes++
		}
	}
	if modes != 1 || flags.NArg() != 0 || *parentPID < 0 || (!*agentMode && (*parentPID != 0 || *rustDeskID != "")) {
		return writeError(out, &desktopbootstrap.Error{Code: "invalid_arguments", Message: "必须选择且只选择 bootstrap、status 或 agent 模式。"})
	}
	config, err := desktopbootstrap.ResolveConfig(desktopbootstrap.Config{Server: *server, DataDir: *data, Dev: *dev})
	if err != nil {
		return writeError(out, err)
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
