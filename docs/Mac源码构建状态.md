# macOS 源码构建记录与实机测试

最近验证：2026-12-03。本页记录源码配置和验证范围；具体安装包的编译、签名与启动检查结果以同版本的 `macos-arm64-build.json` 为准。系统权限和双机功能仍需在自己的 Mac 上验收。

## 2026-12-03：0.3 功能补全版

`0.3.0-preview` 对应业务源码提交 `1324e4845c215c9440af5cfebd151cc6087182df`。[原生 Apple Silicon 构建](https://github.com/Mclarenlife/NexoDesk/actions/runs/46932629148)全部 18 步成功。全仓 Go 竞态检查、Dart 分析、Rust 文件传输完成与公平限速测试通过；新增辅助程序、更新器与 Swift 钥匙串桥接均完成 ARM64 编译。

最终应用中 25 个 Mach-O 均为 ARM64，最低系统版本 macOS 13；严格签名验证通过。签名后主程序 `--version` 实际退出码为 0，输出引擎版本 `1.5.3`，标准错误为空。应用包版本为 0.3.0，构建记录版本为 `0.3.0-preview`。下载后复核 GitHub artifact 摘要、25 个签名后二进制、可执行权限，以及对应源码归档中 1,313 个文件的摘要。

[0.3 预览版下载页](https://github.com/Mclarenlife/NexoDesk/releases/tag/v0.3.0-preview)同时提供 DMG、ZIP、对应源码、构建报告与 SHA-256 清单；本地文件位于 `dist/macos/0.3.0-preview/`：

| 文件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `NexoDesk-0.3.0-preview-macos-arm64.dmg` | 40,080,647 | `dfef6b6d8aae85a0a162d565e270ea10f50e176d5771ae7380ea0c9d41f09624` |
| `NexoDesk-0.3.0-preview-macos-arm64.zip` | 35,530,064 | `04db63db64a050b3a131755276133e04dcda2b86c913ddba2a4a1b0b80e744d5` |
| `NexoDesk-0.3.0-preview-macos-arm64-source.zip` | 8,805,019 | `77732b0da06891b76097433403dbe2518c48752d3711d6b58dc9d0a17f4918fb` |

此版本使用 ad-hoc 签名，未做 Apple Developer ID 公证。系统钥匙串实际交互、权限授权、Windows↔Mac 远控及双向文件传输仍按 [Mac 测试说明](Mac测试说明.md)由使用者实测；构建和命令行启动检查不替代双机验收。

## 2026-12-02 交付记录

已生成 NexoDesk `0.2.0-preview` Apple Silicon 完整应用，最低 macOS 13。源码提交为 `2ae573fad2c841c8b42f3348571fddc816bfdc6b`；[GitHub Actions 构建 #12](https://github.com/Mclarenlife/NexoDesk/actions/runs/46830065901)全部成功，[安装包与对应源码](https://github.com/Mclarenlife/NexoDesk/actions/runs/46830065901/artifacts/15580732610)保留 14 天。

本次在原生 ARM64 Mac 上完成编译和验证。25 项打包测试、相关 Dart 分析、全部 23 个 Mach-O 组件的 ARM64 架构与动态库检查、`codesign --verify --deep --strict` 均通过。签名后的 `NexoDesk --version` 实际运行返回退出码 0、输出 `1.5.3`，标准错误为空；该输出是上游引擎版本，应用预览版版本为 0.2.0。

下载后再次核对 GitHub 产物摘要、所有交付文件 SHA-256、应用身份、可执行权限、23 个签名后二进制的内容与 ARM64 头，以及对应源码包的 1,254 个文件摘要。文件保存在 `dist/macos/`：

| 文件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `NexoDesk-0.2.0-preview-macos-arm64.dmg` | 36,774,168 | `4fe793da44b2ce670c47f1b6983d9f39bb1502aadf4625d0f741ed6949a1adc1` |
| `NexoDesk-0.2.0-preview-macos-arm64.zip` | 32,511,715 | `24895352782a04a5bd68e8f98c1e537fa7073c239a2b596af0dbbdc33d81f438` |
| `NexoDesk-0.2.0-preview-macos-arm64-source.zip` | 8,657,867 | `86c3aae7befdc64ef4e293697ccc0020c4ee95db899689c71ef88bf20a232631` |

同目录的 `NexoDesk-0.2.0-preview-macos-arm64-build.json` 记录工具链、源码与二进制摘要、签名和启动自检结果，`SHA256SUMS.txt` 覆盖全部交付文件。应用采用 ad-hoc 签名，未做 Apple Developer ID 签名或公证。GUI 登录与自动绑定、系统权限、Windows↔Mac 远控和双向文件传输仍由使用者按测试说明完成实机验收；命令行启动自检不代表这些功能已通过双机测试。

## 源码身份

`scripts/apply-desktop-overlay.py` 对固定 RustDesk 1.5.3 源码应用以下修改：

| 项目 | NexoDesk 值 |
| --- | --- |
| 产品名和应用目录 | `NexoDesk`、`NexoDesk.app` |
| Bundle ID | `site.mclary.nexodesk` |
| URL 类型名称 | `site.mclary.nexodesk` |
| 注册的 URL 协议 | `nexodesk://`，不注册 `rustdesk://` |
| Swift/XIB 模块名 | `NexoDesk` |
| 开发者团队 | 清空上游团队 ID，发行时配置自己的签名身份 |

AppInfo.xcconfig 与 Xcode 项目内 Debug、Profile、Release 的 Bundle ID 一致；Runner scheme 的目标应用路径和 XIB 类定位同步改名。Info.plist 的应用名和可执行文件仍使用 Xcode 构建变量，Flutter 生成的 `.app_filename` 使用 `PRODUCT_NAME`。保留上游版权声明、许可证、Rust 动态库名称和进程内部的 FFI/MethodChannel 名称。

完整应用 overlay 时会自动包含上述修改。仅更新 Mac 身份可运行：

```text
python scripts/apply-desktop-overlay.py --macos-only
```

可传 `--source <固定上游源码目录>`。脚本检查源提交和预期文本数量，重复执行不重复修改；`--macos-only` 不复制其他 overlay，也不改 Windows、Rust 或 Dart 代码。

引擎已有启动前配置：`APP_NAME=NexoDesk`，macOS 的配置组织名为 `site.mclary`；设备辅助程序单独使用 `~/Library/Application Support/NexoDesk/agent`。外部 `custom.txt` 与内联上游自定义配置不会覆盖私有服务器设置。

Apple Silicon 专用构建入口为 `scripts/build-desktop-macos.sh`，使用隔离源码和 Flutter 3.44.9 SDK，生成自己的 Rust 核心、Flutter 界面、Go 辅助程序与应用图标，支持本机 ad-hoc 签名和 ZIP/DMG 打包。具体版本、依赖、构建校验与产物见 [Mac构建指南](Mac构建指南.md)。构建结果需区分原生 ARM64 主机执行的启动检查与 Intel 主机交叉编译后的静态包检查；后者不能证明 ARM64 应用已运行。

仍需在真实 Mac 上验证屏幕录制、辅助功能等权限和 Windows↔Mac 双机连接，按 [Mac测试说明](Mac测试说明.md) 执行。首次权限授权必须由设备使用者在系统界面完成；应用改名和 Bundle ID 修改不会继承原 RustDesk 的权限。URL 协议注册、配置目录隔离与退出后的辅助进程收尾也需运行验收。
