package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"time"

	"nexodesk/internal/updates"
)

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout)) }
func failure(out io.Writer, message string) int {
	_ = json.NewEncoder(out).Encode(map[string]string{"status": "error", "error": message})
	return 1
}
func run(args []string, in io.Reader, out io.Writer) int {
	f := flag.NewFlagSet("nexodesk-updater", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	check := f.Bool("check", false, "")
	stage := f.Bool("stage", false, "")
	status := f.Bool("status", false, "")
	install := f.Bool("install", false, "")
	rollback := f.Bool("rollback", false, "")
	recoverMode := f.Bool("recover", false, "")
	cancelMode := f.Bool("cancel", false, "")
	applyState := f.String("apply-state", "", "")
	parent := f.Int("parent-pid", 0, "")
	operation := f.String("operation", "", "")
	if f.Parse(args) != nil || f.NArg() != 0 {
		return failure(out, "更新参数无效。")
	}
	modes := 0
	for _, v := range []bool{*check, *stage, *status, *install, *rollback, *recoverMode, *cancelMode, *applyState != ""} {
		if v {
			modes++
		}
	}
	if modes != 1 {
		return failure(out, "必须选择且只选择一种更新操作。")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	if *applyState != "" {
		manager, err := updates.OpenState(*applyState)
		if err != nil {
			return failure(out, "更新状态无法验证，未修改应用。")
		}
		waitCtx, stop := context.WithTimeout(ctx, 10*time.Minute)
		defer stop()
		if manager.WaitAndApply(waitCtx, *parent, *operation) != nil {
			return failure(out, "退出后安装未完成，请在应用更新页查看状态。")
		}
		_ = json.NewEncoder(out).Encode(map[string]bool{"ok": true})
		return 0
	}
	exe, err := os.Executable()
	if err != nil {
		return failure(out, "无法识别当前安装位置。")
	}
	manager, err := updates.Open(exe)
	if err != nil {
		return failure(out, "当前安装包不支持更新，请使用完整的 NexoDesk 安装目录。")
	}
	var result any
	switch {
	case *check:
		result, err = manager.Check(ctx)
		if err != nil {
			return failure(out, "检查更新失败。请检查网络；仅接受官方仓库中签名有效的更新信息。")
		}
	case *status:
		result, err = manager.Status()
	case *cancelMode:
		err = manager.CancelWaiting()
		if err == nil {
			result, err = manager.Status()
		}
	case *stage:
		var request struct {
			Version string `json:"version"`
		}
		d := json.NewDecoder(io.LimitReader(in, 2049))
		d.DisallowUnknownFields()
		if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || len(request.Version) > 80 {
			return failure(out, "所选版本无效。")
		}
		result, err = manager.Stage(ctx, request.Version)
	case *install || *rollback || *recoverMode:
		if *parent <= 0 || *parent != os.Getppid() {
			return failure(out, "请从 NexoDesk 的更新页面安排安装。")
		}
		action := "install"
		if *rollback {
			action = "rollback"
		}
		if *recoverMode {
			action = "recover"
		}
		err = manager.Prepare(action)
		if err == nil {
			err = manager.Launch(exe, *parent)
			if err != nil {
				_ = manager.FailWaiting(manager.PreparedOperationID(), "无法启动独立更新程序，当前版本保持不变。")
			}
		}
		if err == nil {
			result, err = manager.Status()
		}
	}
	if err != nil {
		return failure(out, "更新操作未完成。下载校验、安装目录权限或版本完整性检查未通过；当前应用和已保留备份不会被强制删除。")
	}
	if json.NewEncoder(out).Encode(result) != nil {
		return 1
	}
	return 0
}
