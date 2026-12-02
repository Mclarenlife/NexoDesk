# Apple Silicon 应用构建

本脚本从 NexoDesk 的固定分支源码编译 Rust 引擎、Flutter 界面及 Go 辅助程序，不下载或套壳官方 RustDesk 客户端。只生成 `arm64`，成品最低 macOS 13.0。Windows 的源码目录、SDK、缓存与已有产物不参与 Mac 构建。

2026-12-02：脚本在 Windows 上已完成 Python 语法、Bash 语法、隔离源码补丁幂等和版本拒绝检查。真实编译、签名验证及应用功能以 macOS CI 和双机测试结果为准，脚本存在不代表已有可用安装包。

## 固定版本和构建主机

默认使用 Apple Silicon Mac 或 GitHub 的 `macos-15` / `macos-26` arm64 runner，准备完整 Xcode（含 macOS SDK）、已接受的 Xcode 许可、CocoaPods、CMake、pkg-config、LLVM、Git、Python 3.9+，以及以下 SDK。ARM64 构建机器暂时不可用时，可显式选择 Intel Mac 交叉构建备用路径，产物仍只包含 ARM64：

| 组件 | 固定版本或提交 |
| --- | --- |
| RustDesk 源码 | `95cca3f661f635b3cc85c04935fe8d96d8f432ef`（1.5.3） |
| hbb_common | `fae47e024dd83cef6aaecde0aa7d11731df11649` |
| Flutter | `3.44.9`，必须使用独立 Mac SDK 目录 |
| Rust | `1.98.1`，目标 `aarch64-apple-darwin` |
| Go | CI 固定 `1.27.4`，至少满足项目 `go.mod` 的 1.26 |
| vcpkg | `9e593bb18ea69cc5095e012465dcd675a822ed0d` |
| NASM | `2.16.03`；上游音视频端口即使在 arm64 构建也会检查此工具 |
| flutter_rust_bridge_codegen | `1.80.1`，启用 `uuid` |
| cargo-expand | `1.0.95` |

完整 Xcode 是必要条件，不能在这台 Windows 主机或 Linux 服务器上完成原生应用构建。首次依赖下载及 release 编译需要较多磁盘、内存和时间；2 核 2 GB 的服务端继续只承担会合、中继和管理功能。

## 源码准备与执行

仓库工作流 `.github/workflows/macos-arm64.yml` 自动下载并校验两个固定源码树，再应用 `scripts/apply-desktop-overlay.py`。本地可执行同样步骤：

```bash
python3 scripts/fetch-rustdesk-source.py \
  --destination .tools/rustdesk-macos/rustdesk-1.5.3
python3 scripts/fetch-rustdesk-source.py \
  --repository rustdesk/hbb_common \
  --commit fae47e024dd83cef6aaecde0aa7d11731df11649 \
  --tag pinned \
  --destination .tools/rustdesk-macos/rustdesk-1.5.3/libs/hbb_common
python3 scripts/apply-desktop-overlay.py \
  --source .tools/rustdesk-macos/rustdesk-1.5.3

export LIBCLANG_PATH="$(brew --prefix llvm)/lib"
bash scripts/build-desktop-macos.sh \
  --source .tools/rustdesk-macos/rustdesk-1.5.3 \
  --flutter-root /absolute/path/to/dedicated/flutter-3.44.9 \
  --output-dir dist/macos \
  --jobs 2
```

脚本可传 `--vcpkg-root` 指定已有固定版本的 vcpkg；目录不存在时会自动获取并 bootstrap。可传 `--version` 更改包版本。输出已存在时拒绝覆盖，重新构建请使用新的 `--output-dir` 或版本。源码与 SDK 路径可以包含空格。

Intel Mac 备用构建须额外传 `--cross-arm64`，使用 x64 宿主版 Flutter 3.44.9 和 amd64 Go SDK。脚本仅在 Darwin/x86_64 宿主接受该开关，vcpkg 宿主 triplet 为 `x64-osx`，目标仍为 `arm64-osx`；Rust 目标、Go 输出与 Xcode `ARCHS` 仍固定 ARM64。Flutter 3.44.9 的 `gen_snapshot_arm64` 包含可在 Intel 上运行的宿主切片，能够生成 ARM64 AOT。交叉构建同时设置 `ONLY_ACTIVE_ARCH=NO`，避免 Intel 宿主架构过滤目标切片。使用本机 Apple Silicon 时不要传此开关。

`CARGO_TARGET_DIR`、`PUB_CACHE` 可由 CI 指定，默认置于项目 `.tools/macos` 下。设置 `CARGO_HOME`、`RUSTUP_HOME` 后，需要事先把固定 Rust 工具链安装到对应位置。默认并行度为 2，Rust 使用 `CARGO_PROFILE_RELEASE_LTO=thin`，保留上游 `codegen-units=1`，并顺序完成引擎和 service 的最终链接，以降低 7 GB CI 主机上的内存峰值。可以用 `--jobs` 和相应环境变量调整；实际设置记入构建报告。脚本默认不安装系统服务，不修改用户权限，也不读取或写入管理账号密码。

## 构建取舍

Mac 使用固定上游的 Flutter 3.44.9 arm64 路径，避开上游已记录的旧版输入法崩溃；Windows 仍使用自身版本。`prepare-macos-build.py` 只修改隔离 Mac 树：应用上游 3.44 主题和依赖变更、设置 macOS 12.3、统一 FFI bridging header，并在独立 Flutter SDK 中应用上游 scheduler 修复。所有替换检查固定上下文，可重复执行；不接受 Windows 工作树作为目标。

构建重新生成 FFI 桥接和 freezed 文件，随后运行相关 Dart 分析。Rust 功能明确选为 `flutter,screencapturekit`，不启用 `hwcodec`、`vram`。视频采用软件编码；固定上游的屏幕采集仍使用 Quartz `CGDisplayStream`。这里的 `screencapturekit` 功能映射到 `cpal/screencapturekit`，为 macOS 音频采集启用相应系统 API，沿用上游 arm64 的 macOS 12.3 基线，不代表切换屏幕采集实现或启用硬件视频编码。原生文件传输不依赖额外的 `unix-file-copy-paste` 功能。

vcpkg 仅构建 `aom`、`libvpx`、`libyuv`、`opus`、`libjpeg-turbo`，以静态 arm64 库链接，避免引入 FFmpeg 和硬件编解码依赖。自有 AppKit 图标脚本从矢量几何生成完整尺寸的 `.icns`，不放大低分辨率 Windows 图片。

Rust、Flutter 和 vcpkg 原生库继续按 macOS 12.3 编译，这些组件可以用于 macOS 13。使用 Go 1.27.4 构建的随包辅助程序在 Mach-O 的 `LC_BUILD_VERSION` 中声明最低 macOS 13.0，因此整套应用的最低版本必须为 13.0。打包脚本据此设置 `Info.plist` 的 `LSMinimumSystemVersion` 与构建报告的 `minimum_macos`，并拒绝任何要求高于 13.0 的组件；不为调整成品声明而重编已有的 12.3 依赖。

## 打包、签名与输出

`macos-bundle.py` 检查应用身份、Flutter 资源和引擎来源，将 `nexodesk-helper`、`nexodesk-updater`、`nexodesk-keychain` 与 `service` 放入 `Contents/MacOS`。钥匙串桥接程序由 Swift 编译为 arm64、最低 macOS 13；Go 组件使用 CGO=0。辅助程序随主进程启动，打包不会安装登录前服务。脚本将可能包含多架构的 Flutter 框架裁剪为 arm64，再检查每个 Mach-O 的最低系统版本及动态库引用，拒绝 `/opt/homebrew` 等构建机器路径泄漏、逃出应用的链接、缺失 arm64 和未打包依赖。

默认使用本机自用 ad-hoc 签名：关闭 hardened runtime，逐个从内向外签名，最后运行严格签名验证。它验证应用完整性，不具备 Developer ID 身份，也未通过 Apple 公证。Gatekeeper 首次打开的处理见 `Mac测试说明.md`。可以通过 `--signing-identity 'Developer ID Application: ...'` 使用已安装的签名身份；该分支开启 hardened runtime，但本脚本仍不申请、上传或宣称已完成公证。

签名后，原生 Apple Silicon 构建会实际执行应用主程序的 `--version`，限时 20 秒，要求正常退出并准确输出 Rust 引擎版本 `1.5.3`。该命令在固定上游源码中先于远控服务和 Flutter 界面启动返回，不启动远控或请求录屏等系统权限。检查清除 `DYLD_*` 注入变量并使用临时工作目录；真实 stdout、stderr、退出码记入应用外的构建报告，不改动已签名资源。此检查证明签名后的程序能完成动态加载并进入 Rust 核心；应用包版本仍为 `0.2.0-preview`，不能替代双机功能测试。

Intel 交叉构建无法执行 ARM64 成品，因此只在显式 `--cross-arm64` 且宿主为 x86_64 时跳过这项运行检查；架构、最低系统版本、依赖、签名和源码一致性检查照常执行。构建报告记录 `build_host.cross_compiled=true`、`smoke_check.status=not_run`、空退出码和原因，不写入已实测的 `engine_version`。必须由 M 芯片 Mac 验证首次启动及双机功能，不能将该备用构建称为启动测试通过。

成功后 `dist/macos` 包含：

- `NexoDesk-0.2.0-preview-macos-arm64.zip` 和 `.dmg`。
- `SHA256SUMS.txt`、`-build.json`，覆盖 ZIP、DMG、构建报告与对应源码校验，并记录真实工具链、源码摘要、Mach-O 依赖和最终签名信息。
- 带有 `NexoDesk.app` 的暂存目录，应用资源内保留上游许可和构建记录。
- `package-macos-source.py` 生成的对应源码归档，包含本次补丁、依赖锁及生成桥接代码，排除 SDK、缓存、部署密钥和运行状态。

CI 构建成功也不等于已测试远程控制和文件传输。还需用户在 Mac 上授权屏幕录制、辅助功能等系统权限，按测试说明验证 Windows↔Mac 的两个方向。

参考：[Flutter macOS 环境准备](https://docs.flutter.dev/platform-integration/macos/setup)、[固定上游 macOS/arm64 工作流](https://github.com/rustdesk/rustdesk/blob/95cca3f661f635b3cc85c04935fe8d96d8f432ef/.github/workflows/flutter-build.yml)、[Apple 嵌套代码签名说明](https://developer.apple.com/library/archive/technotes/tn2206/)。
