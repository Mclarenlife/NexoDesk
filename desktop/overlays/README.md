# NexoDesk 桌面界面覆盖层

这些文件针对固定的 RustDesk `1.5.3` 源码。`apply-desktop-overlay.py` 复制覆盖层并应用品牌/入口修改，随后调用 `apply-remote-experience.py` 应用会话、文件历史和 Rust 文件发送限速的最小差异；脚本校验固定提交及预期源码上下文，并可重复执行。

## 入口挂载

`flutter/lib/main.dart` 由主构建流程作两处小修改：

1. 导入 `package:flutter_hbb/nexodesk/engine.dart`。
2. 在 `runMainApp()` 的 `await initEnv(kAppTypeMain);` 之后、启动本地远控服务之前调用 `await configureNexoDeskEngine();`。

覆盖后的 `desktop/pages/desktop_tab_page.dart` 用 `NexoDeskHomePage` 作为唯一主标签页，保留上游 `DesktopTab` 的窗口、多会话和关闭隐藏逻辑。主入口不再显示上游账户、服务器配置菜单和 Logo。必要的原生权限设置静态入口保留，供上游平台权限逻辑引用。

## 实际整合接口

| 功能 | 使用的上游 API |
| --- | --- |
| 本机设备 ID | `bind.mainGetMyId()` |
| 私有信令与中继、公钥 | `bind.mainSetOption()` |
| 原生远程桌面 | `common.connect(context, id)` |
| 原生文件传输 | `common.connect(context, id, isFileTransfer: true)` |
| 临时访问密码 | `bind.mainGetTemporaryPassword()`、`bind.mainUpdateTemporaryPassword()` |
| 固定访问密码 | `bind.mainSetPermanentPasswordWithResult()` |

`api-server` 保持为空：NexoDesk 的设备管理 API 与 RustDesk Pro API 是不同协议。管理密码只用于 `https://desk.mclary.site`，不会作为远控会话密码使用，也不会保存到磁盘。

## 随包本机组件

可执行程序同目录必须包含 `nexodesk-helper.exe` 与 `nexodesk-updater.exe`；macOS 同目录为无扩展名组件，另包含 Swift 编译的 `nexodesk-keychain`。Windows 随包组件使用 `windowsgui` 子系统构建以避免弹出控制台。Mac 组件统一随应用签名，源码一并归档。

- `--status`：读取已有本机绑定状态。
- `--bootstrap`：从标准输入接收 JSON；管理密码仅经管道传递，不进入命令行参数或日志。
- `--agent --rustdesk-id ID --parent-pid PID`：建立后台管理连接；GUI 真正退出后由父进程监测结束 helper。
- `--preferences`：本机登录启动、电源和 WoL 明确授权。
- `--trust-token`：通过私有管道操作系统加密的可信登录凭证。

已有绑定会在启动时验证并恢复，不要求用户运行命令或另装 Agent。最小化不会中断管理连接；关闭按钮继续遵循上游窗口生命周期，在最后一个活动窗口退出时可能结束 GUI 进程，不能据此承诺后台常驻。退出管理账户不等于解绑设备。新绑定通过首页登录自动完成。缺少组件、旧绑定被撤销或网络失败会明确提示，不展示虚构的在线状态。

组件启动与停止在单一异步队列中执行，避免自动重连和用户重连同时产生重复进程。管理会话按代次处理，旧请求的退出结果不会清除后来建立的新登录。

设备列表中的“在线”来自管理 Agent；远程桌面是否能连接由实际会话决定。因此管理离线时仍可尝试远控，且不允许连接本机 ID。电源操作默认模拟；真实/模拟授权在确认时冻结并传给服务端的签名命令，避免模式切换升级权限。

## 保留范围与验证

0.3 在原生远控工具栏增加设置入口、在文件窗口增加历史/重试与预计时间，调整有界重连等待，并在共享 `TransferJob` 发送路径实现限速与公平排队。采集、输入、会话密码校验及多屏实现仍来自固定上游。接收连接通知与断开继续使用真实连接管理器，管理凭证撤销不等于关闭已存在的远控会话。

已完成 Dart 语法格式化，以及基于已生成 FFI bridge 的 `lib/nexodesk`、`desktop_tab_page.dart` 完整目标静态分析：无错误和警告，保留上游一项颜色 API 弃用提示。原生 Dart `HttpClient` 已实际通过生产管理服务的登录、设备列表、退出冒烟测试。Windows 源码构建后的实际程序已验证登录页、关于与许可列表、最大化还原和最小化恢复；未通过 UI 自动化填写认证密码，登录后的完整桌面流程仍需实机确认。不能以这些检查代替跨设备远控验收。

上游来源：[RustDesk 1.5.3](https://github.com/rustdesk/rustdesk/tree/1.5.3)。分发时保留上游版权、AGPL-3.0 许可和对应源码；应用“关于”页保留原项目来源，不冒充从零开发的远控引擎。
