# NexoDesk Agent 0.1 使用说明

Agent 负责设备登记、在线心跳和限定的电源指令。远程画面、键鼠、文件传输仍由独立安装的官方 RustDesk 客户端提供。本版 Agent 是命令行程序，不是完整的 Windows Service 或 macOS LaunchDaemon 安装包；关闭进程后设备会在后台的心跳超时后显示离线。

## 先用模拟模式接入

1. 启动管理服务，在管理页面创建一次性注册令牌。
2. 在待管理的电脑上，将令牌单独保存在当前用户可读的 UTF-8 文本文件中，例如 `enroll-token.txt`。不要放到共享目录或提交到 Git。
3. 安装官方 RustDesk，按部署指南配置自建服务器。把客户端显示的 ID 填到下面的 `--rustdesk-id` 参数；Agent 不会自动修改 RustDesk 配置或读取它的访问密码。
4. 启动 Agent，保持进程运行。首次成功注册后凭证保存在指定的 `--data` 目录，后续启动沿用同一目录，无需再次提供注册令牌。

Windows PowerShell 示例（先替换域名、路径和 ID）：

```powershell
.\nexodesk-agent.exe --server https://panel.example.com --data "$env:LOCALAPPDATA\NexoDesk\agent" --enroll-token-file .\enroll-token.txt --name "我的 Windows 电脑" --rustdesk-id 123456789
```

macOS 示例：

```sh
./nexodesk-agent --server https://panel.example.com --data "$HOME/Library/Application Support/NexoDesk/agent" --enroll-token-file ./enroll-token.txt --name '我的 Mac' --rustdesk-id 123456789
```

首次注册成功后，移除 `--enroll-token-file` 参数即可重启；`--server`、`--data`、`--rustdesk-id` 继续保持一致。妥善删除不再使用的令牌文件。若注册响应在网络中丢失，令牌可能已经消耗：在后台撤销可能创建的孤立设备，重新生成令牌注册，不要反复复用已消耗令牌。

默认不含 `--enable-power`，因此后台点击关机或重启只会得到 `simulated`（模拟完成），不会执行系统命令。请先用这个模式验证注册、在线状态、查询状态和电源任务流程。

## 本机开发联调

仅本机环回 HTTP 可以配合 `--dev` 使用；不支持公网 HTTP 或跳过 HTTPS 证书验证。

```powershell
.\nexodesk-agent.exe --server http://127.0.0.1:8080 --dev --data .\local-agent-data --enroll-token-file .\enroll-token.txt --name "本机模拟设备"
```

更换服务端地址必须用新的数据目录重新注册，避免把旧设备凭证误发给另一台服务器。Agent 拒绝 HTTP 重定向，不通过 URL 参数传递设备令牌。

## 启用真实电源操作

完成模拟验收并保存工作后，启动 Agent 时显式加上 `--enable-power`，并在后台对本次任务明确授权真实电源操作。两者都开启时关机/重启才可能立即发生。任务的 `allow_power` 权限包含在服务端签名内；模拟任务不会因为 Agent 后来启用了真实电源模式而升级为真实操作。Agent 仅接受 `get_status`、`shutdown`、`restart`，不提供终端、脚本或任意命令接口。

| 平台 | 固定系统操作 | 权限与行为 |
| --- | --- | --- |
| Windows | `shutdown.exe /s /t 0` 或 `/r /t 0` | 运行账户须有关闭系统权限；不显式或隐含加 `/f`，应用可能阻止关机 |
| Linux | `/usr/bin/systemctl poweroff` 或 `reboot` | 需要管理员权限或精确的系统授权；本程序不会自动改 sudoers/polkit |
| macOS | `/sbin/shutdown -h now` 或 `-r now` | 通常需要管理员/root 权限；本程序不会自动提升权限 |

Windows 官方说明指出，`/t` 大于零会隐含 `/f`，可能强制关闭未保存的应用，所以此处采用 `/t 0`。后台确认是主要操作保护；不要把“不加 `/f`”理解为所有平台都保证保存应用内容。[微软 shutdown 文档](https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/shutdown)

本版不会自动安装自启动服务、请求管理员权限或触发本机真实关机测试。需要常驻运行时，后续应分别配置 Windows Service、macOS LaunchDaemon 或 Linux systemd，再在真实设备上验收权限与开机上线。

## 结果状态的含义

| 状态 | 含义 |
| --- | --- |
| `simulated` | 已校验指令，未执行真实关机/重启 |
| `succeeded` | `get_status` 查询完成，仅说明 Agent 能响应 |
| `accepted` | 系统调用接受了电源请求，尚未证实设备关机或重启完成 |
| `failed` | 明确没有完成该操作，例如权限不足或执行前已取消 |
| `unknown` | 在执行附近中断或超时，无法确定结果；不会自动重执行 |

Agent 在线不等于 RustDesk 可连接。设备离线也不能单独证明已关机：断网、进程退出和系统休眠都会使心跳消失。断网期间的指令可能过期或结果未知，应重新核对设备状态，再决定是否手动发起新任务。

## 凭证、时钟和重复执行保护

- 每个设备目录包含独立设备令牌、固定的服务端 Ed25519 公钥以及本地去重记录。服务端只保存设备令牌的哈希。
- Agent 校验指令签名、设备 ID、白名单动作和有效期；命令寿命上限 60 秒，未来时钟偏差容忍 30 秒。设备与服务器应启用系统时间同步。
- 执行前，先将任务 ID 和结果未知记录写入文件并刷新磁盘、原子替换。持久化失败时拒绝执行并停止 Agent。
- Windows 使用 `MoveFileExW` 的 `REPLACE_EXISTING | WRITE_THROUGH`；Unix 使用原子替换并刷新目录。保障依赖本机文件系统与存储正确完成刷新，不能通过恢复旧备份或手动清空账本来继续沿用原凭证。[微软文件移动语义](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-movefileexw)
- 执行后将结果再次持久化，成功上报后才移除待回传标记。结果回传失败会重试，系统操作不会重试。
- 若恰好在“执行完成、结果尚未落盘”的窗口崩溃，重启后报告 `unknown`。这是有意的至多一次执行，不承诺分布式环境中的严格恰好一次。
- 相同数据目录只能由一个 Agent 进程使用；不要复制正在使用的设备目录到其他电脑。重新注册其他电脑使用新的目录和令牌。
- 收到服务端 401/403（凭证被撤销等）后 Agent 停止；网络失败采用指数退避，最高 60 秒。正常轮询间隔 15 秒，后台按约 90 秒未收到心跳判定离线。
- Unix 上目录/文件按 `0700`/`0600` 创建。Windows 的 `0600` 不能替代 NTFS ACL：请放到当前用户专用目录，并按实际运行账户限制该目录的读取和写入权限。系统服务账户应有自己独立的数据目录。
- 不要清空去重账本后继续沿用原凭证。需要重置时，先在后台撤销设备，再用新令牌重新注册。

## 当前范围

已提供 Windows、Linux、macOS 的固定电源调用代码和安全边界测试。本地测试使用模拟执行器或默认模拟模式，不会在开发电脑上执行关机。交叉编译只能证明能构建，不能证明目标平台的权限、网络、系统行为或硬件唤醒已经验收。

这一版不含 WoL 广播网关、路由器集成、原生服务安装器、自动更新器、凭证自动轮换或 RustDesk 自定义客户端。支持 WoL 的家用路由器是后续远程开机的候选网关，但还需确认它能否运行安全的常驻客户端或提供受保护的本地唤醒接口。
