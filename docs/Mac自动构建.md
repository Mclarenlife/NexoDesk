# Apple Silicon 自动构建

工作流位于 `.github/workflows/macos-arm64.yml`，仅构建 Apple Silicon 版本。对 `main` 推送相关源码或构建脚本会自动触发，也可以在 GitHub 仓库的 **Actions → Build NexoDesk for Apple Silicon → Run workflow** 手动运行。工作流文件存在不代表构建或双机远控已经通过，实际结果以对应运行记录和实机测试为准。

默认在 `macos-15` 原生 ARM64 机器上编译。手动运行可选择 `macos-26` 原生 ARM64 备用机器，或在原生机器容量不足时选择 `macos-15-intel` 交叉编译备用机器。三个选项都是[公开仓库的免费标准 runner](https://docs.github.com/en/actions/reference/runners/github-hosted-runners)，最终产物均仅包含 ARM64。Intel 宿主不能执行 ARM64 应用的启动测试，构建信息和运行摘要会明确记录这一限制，不能把交叉编译成功视为 Apple Silicon 实机运行通过。

## 下载测试包

成功运行后，打开该次运行的 **Artifacts**，下载 `NexoDesk-macos-arm64-<运行编号>-<重试编号>`。GitHub 外层 ZIP 内包含应用 ZIP、DMG、对应源码 ZIP、`SHA256SUMS.txt` 和构建信息；安装应用使用其中的应用 ZIP 或 DMG。产物保留 14 天，不自动创建 Release。Artifacts 访问权限随仓库权限：公开仓库的产物不能视为私有文件。

在 Mac 上进入解压后的产物目录执行：

```bash
shasum -a 256 --check SHA256SUMS.txt
```

应用仅支持 Apple Silicon，最低 macOS 12.3，使用 ad-hoc 本地签名，尚未获得 Apple Developer ID 签名或公证。首次启动和屏幕录制、辅助功能授权需要在使用者自己的 Mac 上完成。CI 能检查架构、动态库依赖、签名和包结构，但无法代替 Windows↔Mac 的真实远控、双向文件传输和系统权限测试。

## 构建边界与复现

- 使用所选 runner 的原生工具，启动时校验宿主架构；自动推送默认使用 `macos-15`。只有手动选择 `macos-15-intel` 才传入 `--cross-arm64`；不会生成 Intel 应用或使用付费大型 runner。
- 固定 RustDesk 1.5.3 主提交 `95cca3f661f635b3cc85c04935fe8d96d8f432ef`、hbb_common 提交 `fae47e024dd83cef6aaecde0aa7d11731df11649`；逐文件核对 Git blob 哈希后应用 NexoDesk 源码修改。
- 固定 Flutter 3.44.9 官方宿主 SDK 及 SHA-256、Rust 1.98.1、Go 1.27.4 和 vcpkg 提交 `9e593bb18ea69cc5095e012465dcd675a822ed0d`。Flutter ARM64 SDK 校验值为 `9b5849dec51d5f6f9ee55f5e8fb67d07236369e2f5ab4c834a9a81d96f826dc0`；Intel 宿主 SDK 校验值为 `4ffed93b2059aa4cfa829723ce3a31c48988bbdbfc014af870c7dfe937ecc0fa`。两者均与[官方发布清单](https://storage.googleapis.com/flutter_infra_release/releases/releases_macos.json)核对。
- NASM 固定为 2.16.03，官方源码包 SHA-256 为 `5bc940dd8a4245686976a8f7e96ba9340a0915f2d5b88356874890e207bdb581`；用宿主的原生 Apple Clang 编译，并检查版本和宿主架构。该值已与 [Bazel 官方注册表的固定版本记录](https://github.com/bazelbuild/bazel-central-registry/blob/7d2b698bb51cb467457f3ad9940f15851e5cb66d/modules/nasm/2.16.03/source.json)核对。
- 实际构建调用 `scripts/build-desktop-macos.sh`，完整编译自有界面、远控核心与辅助程序，再生成安装包和对应源码归档。并行编译限制为 2，Mac SDK、Cargo、Dart、vcpkg 与生成源码使用独立目录，不复用 Windows 缓存。
- 失败后也保存已完成的依赖和 Cargo 编译缓存。缓存按 runner、宿主架构、固定工具版本及 macOS/Xcode 版本隔离，避免桥接工具或 NASM 混用架构；每次运行写入独立 key，Cargo 指纹和 vcpkg ABI 再决定哪些内容可以复用。缓存不包含登录信息或运行数据。
- GitHub Actions 组件固定到已核对的提交；runner 的 Xcode 和 Homebrew 原生工具来自该次托管镜像，不承诺二进制逐字节复现。
- 仅授予 `contents: read`。GitHub 自动提供的短期只读 token 仅用于公共上游源码树查询；构建不需要服务器 root 密码、后台密码、Apple 账号、签名证书或私有 SSH 密钥。
- 安装包上传已经封装的 ZIP/DMG，不直接上传 `.app` 目录，保留可执行位、framework 符号链接和签名结构。

发生失败时先检查该次运行的失败步骤；构建脚本、NASM 和 vcpkg 的诊断日志另存为 `NexoDesk-macos-arm64-logs-<运行编号>-<重试编号>`，保留 7 天。仅上传指定日志文件，不打包整个依赖目录或凭证配置。准备依赖阶段失败可能尚无此日志，此时以 Actions 步骤日志为准。

参考：[GitHub 托管 runner 规格](https://docs.github.com/en/actions/reference/runners/github-hosted-runners)、[Flutter 官方 macOS 发布清单](https://storage.googleapis.com/flutter_infra_release/releases/releases_macos.json)、[Artifact 权限和归档注意事项](https://github.com/actions/upload-artifact)。
