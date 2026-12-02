# NexoDesk

面向个人 Windows / Mac 设备的私有远控软件，基于 RustDesk 源码整合独立的 NexoDesk 桌面入口。登录后自动配置私有服务器、读取本机设备 ID、完成绑定并启动随包管理组件；在同一个客户端的设备列表中直接打开远程桌面和文件传输。

服务端采用 RustDesk Server OSS + Go 管理 API + SQLite，适配现有 2 核 / 2GB / 3Mbps 服务器。远程画面优先 P2P 直连，穿透失败时使用私有中继。当前实施范围以本 README 和 [开始使用](docs/开始使用.md) 为准；资源与架构评估见 [方案评估与优化](docs/方案评估与优化.md)。

## 当前状态

| 部分 | 状态 |
| --- | --- |
| 私有服务器 | 已部署，管理地址为 [desk.mclary.site](https://desk.mclary.site) |
| 管理后台与 API | 登录、设备凭证、指令签名、审计、模拟执行链路已验证 |
| Windows 随包管理组件 | 自动绑定、复用已有身份、拒绝已撤销凭证已验证 |
| 独立 NexoDesk Windows 客户端 | Windows x64 预览版已完成源码编译和原生窗口验收；双机远控尚待实测 |
| 独立 NexoDesk Mac 客户端 | Apple Silicon 预览版已完成原生源码编译、打包及命令行启动自检；双机远控和文件传输待实测 |
| 远程开机 | 尚未接入路由器或 WoL 网关 |

使用 `dist/NexoDesk-0.2.0-preview-windows-x64.zip`，完整解压后打开 `NexoDesk.exe`。同目录保留 DLL、data 和随包组件。对应源码为 `dist/NexoDesk-0.2.0-preview-source.zip`，附 SHA-256 清单和核心构建记录。`dist/` 中此前的 `v0.1.0` 分包属于旧方案。

Mac 使用 `dist/macos/NexoDesk-0.2.0-preview-macos-arm64.dmg`，把应用拖入“应用程序”。仅支持 Apple Silicon、macOS 13 或更新版本；也提供 ZIP 和对应源码。[本次 GitHub 构建产物](https://github.com/Mclarenlife/NexoDesk/actions/runs/46830065901/artifacts/15580732610)保留 14 天，本地文件不受此期限影响。首次打开和权限设置见 [Mac 测试说明](docs/Mac测试说明.md)，验证记录见 [Mac 源码构建记录](docs/Mac源码构建状态.md)。

## 独立客户端的使用流程

1. 在自己的电脑上打开完整的 NexoDesk 客户端包。
2. 输入私有工作台的管理密码；首次登录时填写设备名称，应用自动绑定本机。
3. 在被控电脑的 NexoDesk 中设置独立的访问密码，保持应用运行。
4. 在另一台已登录的 NexoDesk 设备列表中，点击“远程桌面”或“文件传输”，输入目标电脑的访问密码。

日常使用不需要复制注册码、手动填写本机 ID，或另开终端运行 Agent。管理密码与远控访问密码分别使用：前者登录个人设备列表，后者由目标电脑的远控引擎验证。详细步骤与当前发布边界见 [开始使用](docs/开始使用.md)。

## 代码组成

| 目录 | 作用 |
| --- | --- |
| `desktop/overlays/flutter/` | NexoDesk 原生登录、自动绑定、设备首页和真实远控连接入口 |
| `desktop/UPSTREAM.md` | RustDesk 来源、版本及源码构建说明 |
| `cmd/nexodesk-helper/` | 随桌面应用启动的绑定与心跳组件，不要求用户独立操作 |
| `cmd/nexodesk-server/`、`internal/server/` | 个人管理 API、认证、SQLite、指令调度与审计 |
| `internal/agent/`、`internal/protocol/` | 设备身份、签名校验、持久化防重放与受限电源调用 |
| `internal/webui/` | 可选的浏览器管理后台 |
| `deploy/` | 服务端部署模板与说明 |

桌面代码保留上游远控、多窗口、文件传输和接收连接能力，直接调用原生引擎。自己的管理 API 不填入 RustDesk Pro 的 API Server 配置。上游来源和许可保留在源码及“关于”页面。

## 管理与指令边界

- 单管理员登录、8 小时会话、CSRF 验证及来源地址限速；桌面会话 Cookie 和管理密码只保存在内存。
- 每台设备使用独立凭证。重新打开已绑定客户端时会验证并复用身份，不清空防重放账本；撤销后的凭证不能继续使用。
- 每 15 秒心跳，约 90 秒未收到心跳判定管理离线。该状态不保证远控引擎可连接，也不等于设备已关机。
- 关机、重启使用短时有效的 Ed25519 签名命令，签名包含目标、动作与真实执行授权；发送后不自动重复投递。
- 随包组件默认模拟电源操作。模拟授权不会因本机运行模式变化而升级为真实操作；真实调用需要本机能力开启和本次明确授权同时成立。
- “系统已接受”仅说明系统接受电源请求；未收到回执显示结果未知，不能据此宣称关机或重启完成。
- 解绑撤销后续管理权限，无法保证撤回已送达操作，也不会自动修改目标电脑的远控访问密码。

WoL、原生自启动安装器、自动更新、TOTP/Passkey，以及真实跨设备画质与电源操作仍需后续验收。保持 NexoDesk 运行可持续接收管理指令，最小化不会主动结束随包组件；退出 GUI 进程后，该组件会随父进程退出。

## 开发与验证

管理服务和设备组件使用 Go 1.26 或更新版本：

```powershell
go test ./...
go vet ./...
./scripts/build.ps1
```

上面的脚本构建 Go 组件。桌面源码入口、需要保留的上游行为和依赖说明见 [桌面覆盖层说明](desktop/overlays/README.md) 与 [上游来源](desktop/UPSTREAM.md)。Windows 源码构建已通过；Mac 自动构建入口见 [Mac 自动构建](docs/Mac自动构建.md)，安装和双机测试步骤见 [Mac 测试说明](docs/Mac测试说明.md)。

仅做管理服务本地开发时，可启动回环 HTTP 服务：

```powershell
$env:NEXODESK_ADMIN_PASSWORD = '<新生成的独立管理密码，16–72字节>'
go run ./cmd/nexodesk-server --dev --listen 127.0.0.1:8080 --origin http://127.0.0.1:8080 --data .run/server
```

命令行 Agent 的调试参数、手动注册和权限说明保留在 [Agent 使用说明](docs/Agent使用.md)，供开发与排障使用。独立客户端的正常使用流程不需要这些命令。

## 服务端运维

见 [部署指南](deploy/部署指南.md) 和 [实际部署记录](docs/部署记录.md)。管理 API 只监听回环地址，由现有 Nginx 反向代理提供 HTTPS；RustDesk 信令与中继使用独立端口。

3Mbps 中继的理论上限约为 0.375MB/s，尚未扣除协议开销；画质、帧率和大文件中继会受限制。P2P 成功率需要在自己的两台设备、不同网络下实际验证。小米 BE3600 是否提供可安全调用的 WoL 接口，仍需结合固件和实机菜单确认。

管理密码与 SSH 密码应独立。服务器签名私钥、设备凭证和防重放记录需要持久化；备份加密并保存在服务器之外。SQLite 在线备份使用 backup API，或停服务后同时处理数据库与 WAL/SHM，不只复制正在写入的主文件。

RustDesk 及其衍生桌面代码保留原作者版权和 AGPL-3.0 许可，发布时提供对应源码与许可材料。构建通过、HTTP 冒烟通过和真实跨设备远控验收是不同的检查，按实际结果记录。
