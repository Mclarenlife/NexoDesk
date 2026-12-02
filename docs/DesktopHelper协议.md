# NexoDesk 桌面辅助程序协议

`nexodesk-helper` 随 NexoDesk 客户端分发。GUI 负责从本机 RustDesk 引擎取得 ID，通过子进程标准输入传递首次绑定信息；用户不需要复制注册令牌。管理员密码、会话 Cookie 和设备绑定令牌不出现在标准输出中；`--trust-token read` 只向调用它的 GUI 私有管道返回可信登录令牌，不写诊断日志。

## 固定配置

默认管理服务器为 `https://desk.mclary.site`。默认数据目录为当前用户的 `os.UserConfigDir()/NexoDesk/agent`：

- Windows：`%APPDATA%\NexoDesk\agent`。
- macOS：`~/Library/Application Support/NexoDesk/agent`。
- Linux：`$XDG_CONFIG_HOME/NexoDesk/agent`，未指定时为 `~/.config/NexoDesk/agent`。

开发和诊断可传 `--server`、`--data`。HTTP 仅在显式 `--dev` 且地址为本机环回时允许。GUI 不开放任意服务器/数据目录输入。HTTPS 验证证书，不跟随重定向；首次绑定把规范化服务器来源写入状态，后续不能更换来源覆盖身份。

`agent.json` 包含设备凭证、服务器公钥与防重放账本。写入采用持久化原子替换，失败不报告绑定成功；文件权限尽力设为 `0600`。Windows 的实际访问隔离依赖当前用户目录 ACL，应避免将此目录放在共享位置。不要删除此文件来处理普通网络故障。

## 命令与输出

一次调用只能选择一个模式。成功退出码为 `0`，失败为 `1`；失败输出为一行 JSON：`{"status":"错误代码","error":"可显示的简短说明"}`。GUI 根据 `status` 决策，不解析诊断文字。`--agent` 的日常日志仅写标准错误。

### `--status`

只读取本机状态，不连接服务器；目录或状态不存在时不创建目录、锁或文件。

```json
{"device_id":"","enrolled":false}
```

已有本机绑定时返回 `{"device_id":"设备标识","enrolled":true}`。这只表示存在有效格式的本机记录，不证明服务端凭证仍有效。

### `--bootstrap`

GUI 使用 `Process.start`，向 stdin 写入一个 UTF-8 JSON 对象后关闭 stdin。不要把密码放进命令行、环境变量或日志。输入上限为 16 KiB，拒绝未知字段和多个对象。

```json
{"password":"管理员密码","name":"我的笔记本","rustdesk_id":"123456789"}
```

首次绑定要求密码长度为 12–72 字节、名称最多 120 字节、引擎 ID 为 6–16 位数字；名称上限按 UTF-8 字节计算。GUI 应等待引擎 ID 就绪再提交。初次创建服务端数据库的独立引导密码仍要求 16–72 字节；已有管理密码允许通过验证后的改密接口设置为 12–72 字节。

首次绑定依次调用 `POST /api/v1/auth/login`、携带 Cookie 和 CSRF 的 `POST /api/v1/enrollment-tokens`，再在内存中使用一次性令牌调用 `POST /api/v1/devices/enroll`。凭证保存成功后才返回：

```json
{"device_id":"设备标识","status":"enrolled"}
```

已有绑定时不需要密码，不申请新令牌；调用 `GET /api/v1/agent/identity`，验证服务端返回当前设备 ID 后返回 `status:"reused"`。这个接口不刷新心跳、不领取命令、不提交回执。旧身份及操作账本保持完整。

登录 Cookie 只驻留在本次进程内存中，正常离开登录流程时尝试退出登录；网络中断可能使服务端会话存活到其自然到期。GUI 的设备列表登录属于独立会话。

### `--agent --rustdesk-id ID --parent-pid GUI_PID`

启动前验证已绑定凭证，随后以 15 秒轮询周期运行 Agent。GUI 主进程退出后，辅助进程约 2 秒内取消运行；隐藏窗口或缩到托盘不退出 GUI，因此心跳继续。Windows 固定观察父进程句柄，避免 PID 被重用后误判；父进程无法确认时拒绝启动。

桌面辅助程序默认 **dry-run**。0.3 从本机偏好读取显式的电源授权；真实调用必须同时满足本机开启和签名命令的 `allow_power`。WoL 同样默认关闭，并要求本机配置允许的 LAN 广播地址。配置损坏时拒绝开启能力，不回退为真实执行。

`--preferences` 的 JSON 输入支持 `action:get|set`，可设置 `autostart`、`power_enabled`、`wol_enabled`、`wol_broadcasts`。`--trust-token` 支持 `action:read|write|delete`，写入通过 stdin 传 `token`；固定管理来源，Windows 使用当前用户 DPAPI，Mac 调用同目录签名的 `nexodesk-keychain`。登录自启动仅面向当前用户。

意外退出按 2/4/8/16/30 秒有界恢复，稳定运行后重置预算；凭证撤销退出码 3 不重试。主动停止和 GUI dispose 会取消已排队恢复，异步启动完成后仍检查调用代次，避免重新拉起已停止的组件。

正常运行没有成功 JSON；只有启动或运行失败时输出错误 JSON。GUI 应持续消费 stdout/stderr，避免管道阻塞，退出时等待子进程或由父进程监测收尾。Windows GUI 打包使用 `go build -ldflags="-H=windowsgui"` 避免弹出控制台。

## GUI 错误处理

| `status` | 含义与动作 |
| --- | --- |
| `authentication_failed` | 管理员密码错误，可重新输入。 |
| `try_again_later` | 登录限流或验证繁忙，延迟重试。 |
| `rebind_required` | 服务端返回 401/403，凭证未知或已撤销；提示用户在账户中核对，不能自动覆盖本机账本。 |
| `server_upgrade_required` | 必需的登录或 identity 接口不存在；先升级服务端。 |
| `origin_mismatch` | 本机状态属于另一服务器；禁止自动替换身份。 |
| `not_enrolled` | 先完成首次绑定。 |
| `local_state_error` | 状态不可读、锁冲突或凭证未能保存；不要清空目录。保存失败时服务端可能已有设备，需要账户中核对。 |
| `invalid_request` / `invalid_arguments` / `invalid_config` | 修正输入、调用参数或 HTTPS 配置。 |
| `connection_failed` / `enrollment_failed` / `invalid_response` / `operation_failed` | 显示简短错误并允许稍后重试，不输出服务端原始响应或凭证。 |
| `parent_unavailable` | GUI 父进程不符合要求，辅助程序未启动。 |

服务端 identity 响应只含 `device_id`、`name`、`rustdesk_id`。服务端根据 Bearer 凭证选择当前 active 设备，调用方不能通过传入另一个 ID 读取其他设备身份。

## 验证范围

已有自动测试覆盖首次绑定、身份复用、来源不匹配、凭证撤销、旧服务缺接口、拒绝重定向、保存失败、输入限制，以及父进程退出监测。正式服务器已验证自动绑定、复用和撤销；桌面 GUI 的系统电源命令仍为模拟验收。
