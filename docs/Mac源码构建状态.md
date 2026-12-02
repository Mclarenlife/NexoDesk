# macOS 源码身份与待验证项目

记录日期：2026-12-02。已补齐源码中的独立应用身份。本页记录源码配置和验证范围；具体安装包的编译、签名与启动检查结果以同包的 `macos-arm64-build.json` 为准。系统权限和双机功能仍需在自己的 Mac 上验收。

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
