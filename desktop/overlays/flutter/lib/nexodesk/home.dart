import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_hbb/common.dart' as remote;
import 'package:flutter_hbb/models/platform_model.dart';
import 'package:url_launcher/url_launcher.dart';

import 'api.dart';
import 'engine.dart';
import 'helper.dart';
import 'account_settings.dart';
import 'local_settings.dart';
import 'remote_preferences.dart';
import 'device_settings.dart';
import 'updates.dart';

const _blue = Color(0xFF315BEA);
const _ink = Color(0xFF1B2B45);
const _muted = Color(0xFF7D8BA1);
const _line = Color(0xFFE5EAF3);
const _canvas = Color(0xFFF5F7FC);

class NexoDeskHomePage extends StatefulWidget {
  const NexoDeskHomePage({super.key});
  @override
  State<NexoDeskHomePage> createState() => _NexoDeskHomePageState();
}

class _NexoDeskHomePageState extends State<NexoDeskHomePage> {
  final _api = NexoApi();
  final _helper = NexoHelper();
  final _password = TextEditingController();
  final _search = TextEditingController();
  final _deviceName = TextEditingController(text: Platform.localHostname);
  late Future<void> _initialization;
  Timer? _pollTimer;
  Timer? _localTimer;
  List<NexoDevice> _devices = [];
  List<Map<String, dynamic>> _commands = [];
  bool _authenticated = false;
  bool _signingIn = false;
  bool _restoring = true;
  bool _recoveringSession = false;
  bool _trustThisDevice = false;
  bool _signingOut = false;
  bool _refreshing = false;
  bool _localRefreshing = false;
  bool _binding = false;
  bool _agentRunning = false;
  bool _showAccessPassword = false;
  bool _disposed = false;
  String _localId = '';
  String _temporaryPassword = '';
  String _deviceId = '';
  String _error = '';
  String _localError = '';
  String _filter = 'all';
  int _page = 0;
  int _sessionGeneration = 0;
  DateTime? _lastSync;

  @override
  void initState() {
    super.initState();
    _api.onSessionExpired = () {
      unawaited(_handleSessionExpired());
    };
    _search.addListener(_searchChanged);
    _helper.onUnexpectedExit = (message) {
      if (mounted) {
        setState(() {
          _agentRunning = false;
          _localError = message;
        });
      }
    };
    _helper.onRecovered = () {
      if (mounted)
        setState(() {
          _agentRunning = true;
          _localError = '';
        });
    };
    _initialization = _initialize();
    _pollTimer = Timer.periodic(const Duration(seconds: 15), (_) => _refresh());
    _localTimer =
        Timer.periodic(const Duration(seconds: 3), (_) => _refreshLocal());
  }

  Future<void> _initialize() async {
    try {
      // Also protects entry points that mount the page outside runMainApp.
      await configureNexoDeskEngine();
      await _refreshLocal();
      final status = await _helper.status();
      if (status['enrolled'] == true) {
        final bound = await _helper.bootstrap();
        if (_disposed) return;
        _deviceId = bound['device_id'] as String? ?? '';
        await _startLocalAgent();
      }
    } catch (error) {
      if (mounted) setState(() => _localError = _safeError(error));
    }
    await _restoreTrustedLogin();
  }

  Future<void> _restoreTrustedLogin() async {
    final generation = _sessionGeneration;
    try {
      // A trusted login never enrolls a fresh machine using a copied token.
      if (_deviceId.isEmpty || _disposed) return;
      final token = await _helper.readTrustedToken();
      if (token == null || _disposed || generation != _sessionGeneration)
        return;
      await _api.trustedLogin(token);
      if (!mounted || generation != _sessionGeneration) return;
      setState(() => _authenticated = true);
      await _refresh();
    } catch (error) {
      if (error is NexoApiException && error.statusCode == 401) {
        try {
          await _helper.deleteTrustedToken();
        } catch (_) {}
      }
      if (mounted && generation == _sessionGeneration) {
        setState(() => _error = '未能恢复可信登录，请输入管理密码。');
      }
    } finally {
      if (mounted) setState(() => _restoring = false);
    }
  }

  Future<void> _handleSessionExpired() async {
    if (!mounted || _disposed || _signingOut) return;
    // Explicit logout never restores a session. An expired eight-hour cookie
    // gets one attempt with the thirty-day token; a second 401 cannot loop.
    Navigator.of(context).popUntil((route) => route.isFirst);
    _endSession('登录已过期或已撤销，请重新输入管理密码。');
    if (_recoveringSession || _signingIn || _deviceId.isEmpty) return;
    _recoveringSession = true;
    setState(() => _restoring = true);
    try {
      await _restoreTrustedLogin();
    } finally {
      _recoveringSession = false;
    }
  }

  Future<void> _refreshLocal() async {
    if (_disposed || _localRefreshing) return;
    _localRefreshing = true;
    try {
      final id = (await bind.mainGetMyId()).replaceAll(' ', '');
      final accessPassword = await bind.mainGetTemporaryPassword();
      if (_disposed) return;
      final changed = _localId != id;
      if (mounted) {
        setState(() {
          _localId = id;
          _temporaryPassword = accessPassword;
        });
      }
      if (changed && _deviceId.isNotEmpty && !_binding && _validRemoteId(id)) {
        await _startLocalAgent();
      }
    } catch (_) {
      // Keep the last visible engine values; the main initialization reports
      // startup failures. A transient refresh must not erase device identity.
    } finally {
      _localRefreshing = false;
    }
  }

  bool _validRemoteId(String id) => RegExp(r'^[0-9]{6,16}$').hasMatch(id);

  Future<String> _waitForId() async {
    for (var attempt = 0; attempt < 15; attempt++) {
      if (_disposed) throw const NexoHelperException('应用正在退出。');
      await _refreshLocal();
      if (_validRemoteId(_localId)) return _localId;
      await Future<void>.delayed(const Duration(seconds: 1));
    }
    throw const NexoHelperException('本机设备 ID 尚未就绪，请稍后点击“重连本机”。');
  }

  Future<void> _startLocalAgent() async {
    final id = await _waitForId();
    if (_disposed) return;
    await _helper.startAgent(id);
    if (mounted) {
      setState(() {
        _agentRunning = true;
        _localError = '';
      });
    }
  }

  Future<void> _login() async {
    if (_signingIn || _restoring || _password.text.isEmpty) return;
    final enteredName = _deviceName.text.trim();
    final requestedName =
        enteredName.isEmpty ? Platform.localHostname : enteredName;
    if (utf8.encode(requestedName).length > 120) {
      setState(() => _error = '设备名称过长，请缩短后重试。');
      return;
    }
    setState(() {
      _signingIn = true;
      _error = '';
    });
    var password = _password.text;
    var loggedIn = false;
    try {
      await _api.login(password);
      if (_disposed) return;
      loggedIn = true;
      _sessionGeneration++;
      await _initialization;
      if (_disposed) return;
      _binding = true;
      try {
        final id = await _waitForId();
        final binding = await _helper.bootstrap(
            password: password, name: requestedName, rustdeskId: id);
        if (_disposed) return;
        _deviceId = binding['device_id'] as String? ?? '';
        await _startLocalAgent();
      } catch (error) {
        if (mounted) setState(() => _localError = _safeError(error));
      } finally {
        _binding = false;
      }
      if (!_disposed) {
        String? issuedId;
        try {
          // This is now a password session, so revoking the previous trusted
          // token cannot invalidate it. Unchecking trust also forgets old tokens.
          final previous = await _helper.readTrustedToken();
          if (previous != null) await _api.revokeTrustedToken(previous);
          await _helper.deleteTrustedToken();
          if (_trustThisDevice && _deviceId.isNotEmpty) {
            final credential = await _api.trustDevice(password, requestedName);
            issuedId = credential['id'] as String;
            await _helper.saveTrustedToken(credential['token'] as String);
          }
        } catch (_) {
          if (issuedId != null) {
            try {
              await _api.revokeTrustedDevice(issuedId);
            } catch (_) {}
          }
          if (mounted)
            setState(() => _localError = _trustThisDevice
                ? '已登录，但可信登录设置未完成。请在设置中核对本机凭证。'
                : '已登录，但旧的可信登录凭证未能完全清除。请在安全设置中撤销本机可信设备。');
        }
      }
      if (!_api.authenticated) {
        throw const NexoApiException('登录会话已失效，请重新输入管理密码。', 401);
      }
      if (mounted) {
        setState(() {
          _authenticated = true;
          _password.clear();
        });
      }
      await _refresh();
    } catch (error) {
      if (mounted) {
        setState(() {
          _authenticated = false;
          _error = _safeError(error);
        });
      }
      if (loggedIn) _api.clearSession();
    } finally {
      password = '';
      if (mounted) setState(() => _signingIn = false);
    }
  }

  Future<void> _reconnectLocal() async {
    if (_binding) return;
    setState(() {
      _binding = true;
      _localError = '';
    });
    try {
      final status = await _helper.status();
      if (status['enrolled'] != true) {
        throw const NexoHelperException('本机尚未绑定，请退出登录后重新登录，应用会自动绑定。');
      }
      final binding = await _helper.bootstrap();
      _deviceId = binding['device_id'] as String? ?? '';
      await _startLocalAgent();
      await _refresh();
    } catch (error) {
      if (mounted) setState(() => _localError = _safeError(error));
    } finally {
      if (mounted) setState(() => _binding = false);
    }
  }

  Future<void> _refresh() async {
    if (!_authenticated || _refreshing || _disposed) return;
    final generation = _sessionGeneration;
    setState(() => _refreshing = true);
    try {
      final devices = await _api.devices();
      final commands = await _api.commands();
      if (!mounted || generation != _sessionGeneration) return;
      setState(() {
        _devices = devices;
        _commands = commands;
        _lastSync = DateTime.now();
        _error = '';
      });
    } catch (error) {
      if (mounted && generation == _sessionGeneration) {
        if (error is NexoApiException && error.statusCode == 401) {
          _endSession('登录已过期，请重新输入管理密码。');
        } else {
          setState(() => _error = '${_safeError(error)} 当前保留上次同步结果。');
        }
      }
    } finally {
      if (mounted) setState(() => _refreshing = false);
    }
  }

  Future<void> _logout() async {
    if (_signingOut) return;
    final generation = _sessionGeneration;
    setState(() => _signingOut = true);
    var message = '';
    try {
      final token = await _helper.readTrustedToken();
      if (token != null) await _api.revokeTrustedToken(token);
    } catch (_) {
      message = '已退出本机登录。未确认服务器已撤销本机可信凭证，请稍后在安全设置中检查。';
    }
    try {
      await _api.logout();
    } on NexoApiException catch (error) {
      // Credential revocation intentionally invalidates its own session.
      if (error.statusCode != 401) message = '已退出本机登录，服务端会话撤销未确认。';
    } catch (_) {
      message = '已退出本机登录，服务端会话撤销未确认。';
    }
    try {
      await _helper.deleteTrustedToken();
    } catch (_) {
      message = '本机凭证未能清除。请在安全设置中撤销这台设备的可信登录。';
    }
    if (mounted && generation == _sessionGeneration) _endSession(message);
    if (mounted) setState(() => _signingOut = false);
  }

  void _endSession(String message) {
    _api.clearSession();
    _sessionGeneration++;
    setState(() {
      _authenticated = false;
      _page = 0;
      _devices = [];
      _commands = [];
      _error = message;
      _password.clear();
      _showAccessPassword = false;
      _trustThisDevice = false;
    });
  }

  Future<void> _localSettingsChanged() async {
    await _reconnectLocal();
    if (_disposed || !_authenticated || _deviceId.isEmpty) return;
    final generation = _sessionGeneration;
    try {
      final settings = await _helper.preferences();
      // A restarted helper first needs to report its capabilities. Synchronize
      // promptly instead of presenting the old power/WoL state for 15 seconds.
      for (var attempt = 0; attempt < 8; attempt++) {
        if (_disposed || generation != _sessionGeneration) return;
        await _refresh();
        final local = _devices.where((device) => device.id == _deviceId);
        if (local.isNotEmpty &&
            local.first.powerEnabled == (settings['power_enabled'] == true) &&
            local.first.wolEnabled == (settings['wol_enabled'] == true)) return;
        await Future<void>.delayed(const Duration(seconds: 1));
      }
    } catch (error) {
      if (mounted && generation == _sessionGeneration) {
        setState(() => _localError = _safeError(error));
      }
    }
  }

  String _safeError(Object error) {
    if (error is NexoApiException) return error.message;
    if (error is NexoHelperException) return error.message;
    return '操作未完成，请稍后重试。';
  }

  void _notice(String text) {
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(text), behavior: SnackBarBehavior.floating));
  }

  Widget _settingsView() =>
      Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        const Text('设置与安全',
            style: TextStyle(fontSize: 29, fontWeight: FontWeight.w700)),
        const SizedBox(height: 24),
        NexoLocalSettings(helper: _helper, onChanged: _localSettingsChanged),
        const SizedBox(height: 18),
        const NexoRemotePreferencesCard(),
        const SizedBox(height: 18),
        const NexoUpdatesCard(),
        const SizedBox(height: 18),
        NexoAccountSettings(
            api: _api,
            helper: _helper,
            onSignedOut: () {
              if (mounted) _endSession('安全设置已生效，请重新登录。');
            }),
      ]);

  Future<void> _deviceAction(NexoDevice device, String action) async {
    try {
      switch (action) {
        case 'favorite':
          await _api.updateDevice(device.id, favorite: !device.favorite);
          break;
        case 'rename':
          await showNexoRenameDevice(context, _api, device);
          break;
        case 'wake_profile':
          await showNexoWakeSettings(context, _api, device, _devices);
          break;
        case 'wake':
          final approved = await showDialog<bool>(
              context: context,
              builder: (dialog) => AlertDialog(
                    title: Text('尝试唤醒 ${device.displayName}？'),
                    content: const Text(
                        '会通过所选局域网网关发送唤醒包。需要目标电脑的 BIOS、网卡和供电支持；发送成功后，请等待设备重新上线。'),
                    actions: [
                      TextButton(
                          onPressed: () => Navigator.pop(dialog, false),
                          child: const Text('取消')),
                      FilledButton(
                          onPressed: () => Navigator.pop(dialog, true),
                          child: const Text('发送唤醒包'))
                    ],
                  ));
          if (approved != true) return;
          await _api.wakeDevice(device.id, NexoApi.requestId());
          _notice('唤醒请求已提交，请在操作记录中查看网关回执。');
          break;
        default:
          await _sendCommand(context, device, action);
          return;
      }
      await _refresh();
    } catch (error) {
      _notice(_safeError(error));
    }
  }

  Future<void> _connect(NexoDevice device, {bool fileTransfer = false}) async {
    if (!_validRemoteId(device.rustdeskId) ||
        device.rustdeskId == _localId ||
        device.revoked) return;
    try {
      await remote.connect(context, device.rustdeskId,
          isFileTransfer: fileTransfer);
    } catch (_) {
      _notice('未能打开连接窗口，请检查远控引擎与网络。');
    }
  }

  Future<void> _sendCommand(
      BuildContext context, NexoDevice device, String action) async {
    if (!device.online || device.revoked) return;
    final label = action == 'shutdown'
        ? '关机'
        : action == 'restart'
            ? '重启'
            : '查询状态';
    // Snapshot the authorization shown in the dialog; later heartbeats cannot
    // promote a simulated command into a real power operation.
    final allowPower = action != 'get_status' && device.powerEnabled;
    final requestId = NexoApi.requestId();
    var approved = action == 'get_status';
    if (!approved) {
      approved = await showDialog<bool>(
              context: context,
              builder: (dialogContext) => AlertDialog(
                    title: Text('${allowPower ? '' : '模拟'}$label这台设备？'),
                    content: SizedBox(
                        width: 380,
                        child: Column(
                            mainAxisSize: MainAxisSize.min,
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(device.displayName,
                                  style: const TextStyle(
                                      fontWeight: FontWeight.w700)),
                              const SizedBox(height: 14),
                              Text(allowPower
                                  ? '设备收到后会立即向系统发起$label请求，请先保存工作。已送达的指令无法保证撤回。'
                                  : '本次只验证指令通路，不会实际$label设备。'),
                            ])),
                    actions: [
                      TextButton(
                          onPressed: () => Navigator.pop(dialogContext, false),
                          child: const Text('取消')),
                      FilledButton(
                          onPressed: () => Navigator.pop(dialogContext, true),
                          child: Text(allowPower ? '确认$label' : '发送模拟$label'))
                    ],
                  )) ??
          false;
    }
    if (!approved || !mounted) return;
    try {
      await _api.command(device, action, requestId, allowPower: allowPower);
      _notice('指令已提交，可在操作记录中查看结果。');
      await _refresh();
    } catch (error) {
      _notice(_safeError(error));
    }
  }

  Future<void> _setAccessPassword(BuildContext context) async {
    final password = TextEditingController();
    final confirmation = TextEditingController();
    var busy = false;
    var error = '';
    await showDialog<void>(
        context: context,
        barrierDismissible: false,
        builder: (dialogContext) => StatefulBuilder(
            builder: (context, update) => AlertDialog(
                  title: const Text('设置本机访问密码'),
                  content: SizedBox(
                      width: 380,
                      child: Column(
                          mainAxisSize: MainAxisSize.min,
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            const Text('其他设备远程连接本机时使用。它与管理工作台的登录密码分开保存。',
                                style: TextStyle(color: _muted, height: 1.6)),
                            const SizedBox(height: 18),
                            TextField(
                                controller: password,
                                obscureText: true,
                                maxLength: 64,
                                enabled: !busy,
                                decoration: const InputDecoration(
                                    labelText: '访问密码（至少 12 个字符）')),
                            const SizedBox(height: 10),
                            TextField(
                                controller: confirmation,
                                obscureText: true,
                                maxLength: 64,
                                enabled: !busy,
                                decoration: const InputDecoration(
                                    labelText: '再次输入访问密码')),
                            if (error.isNotEmpty)
                              Padding(
                                  padding: const EdgeInsets.only(top: 10),
                                  child: Text(error,
                                      style:
                                          const TextStyle(color: Colors.red))),
                          ])),
                  actions: [
                    TextButton(
                        onPressed:
                            busy ? null : () => Navigator.pop(dialogContext),
                        child: const Text('取消')),
                    FilledButton(
                        onPressed: busy
                            ? null
                            : () async {
                                if (password.text.length < 12 ||
                                    password.text != confirmation.text) {
                                  update(
                                      () => error = '请使用至少 12 个字符，并确保两次输入一致。');
                                  return;
                                }
                                update(() {
                                  busy = true;
                                  error = '';
                                });
                                try {
                                  final ok = await bind
                                      .mainSetPermanentPasswordWithResult(
                                          password: password.text);
                                  if (!dialogContext.mounted) return;
                                  if (!ok) {
                                    update(() {
                                      busy = false;
                                      error = '引擎未接受密码，请重试。';
                                    });
                                    return;
                                  }
                                  Navigator.pop(dialogContext);
                                  _notice('本机访问密码已设置。');
                                } catch (_) {
                                  if (dialogContext.mounted) {
                                    update(() {
                                      busy = false;
                                      error = '设置失败，请稍后重试。';
                                    });
                                  }
                                }
                              },
                        child: Text(busy ? '正在保存…' : '保存访问密码'))
                  ],
                )));
    password.clear();
    confirmation.clear();
    password.dispose();
    confirmation.dispose();
  }

  Future<void> _requestMacPermission(String permission) async {
    if (!Platform.isMacOS) return;
    try {
      switch (permission) {
        case 'screen':
          bind.mainIsCanScreenRecording(prompt: true);
          // macOS only displays the initial prompt once. Keep the same
          // settings fallback as the upstream home page for later attempts.
          await launchUrl(Uri.parse(
              'x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture'));
          break;
        case 'accessibility':
          bind.mainIsProcessTrusted(prompt: true);
          break;
        case 'input':
          bind.mainIsCanInputMonitoring(prompt: true);
          break;
      }
      if (mounted) setState(() {});
    } catch (_) {
      _notice('请在 macOS 系统设置的“隐私与安全性”中为 NexoDesk 开启对应权限。');
    }
  }

  Widget _macPermissionsCard() {
    if (!Platform.isMacOS) return const SizedBox.shrink();
    Map<String, bool> permissions;
    try {
      permissions = {
        'screen': bind.mainIsCanScreenRecording(prompt: false),
        'accessibility': bind.mainIsProcessTrusted(prompt: false),
        'input': bind.mainIsCanInputMonitoring(prompt: false),
      };
    } catch (_) {
      return Padding(
          padding: const EdgeInsets.only(top: 14),
          child: _message('无法读取 macOS 权限状态。请检查系统设置中的屏幕录制、辅助功能和输入监控权限。',
              error: true));
    }
    if (permissions.values.every((granted) => granted)) {
      return const SizedBox.shrink();
    }
    const labels = {
      'screen': '屏幕录制',
      'accessibility': '辅助功能',
      'input': '输入监控',
    };
    return Container(
        margin: const EdgeInsets.only(top: 14),
        padding: const EdgeInsets.all(20),
        decoration: _box(),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Text('允许远程访问这台 Mac',
              style: TextStyle(fontWeight: FontWeight.w600)),
          const SizedBox(height: 8),
          const Text(
              '屏幕录制用于显示本机画面，辅助功能用于远程操作，输入监控用于捕获键盘输入。请在系统提示中授权；部分权限修改后需重新打开 NexoDesk。',
              style: TextStyle(color: _muted, fontSize: 12, height: 1.7)),
          const SizedBox(height: 12),
          Wrap(spacing: 10, runSpacing: 8, children: [
            for (final permission in permissions.entries)
              OutlinedButton.icon(
                  onPressed: permission.value
                      ? null
                      : () => _requestMacPermission(permission.key),
                  icon: Icon(permission.value ? Icons.check : Icons.open_in_new,
                      size: 16),
                  label: Text(
                      '${labels[permission.key]}${permission.value ? ' · 已允许' : ''}')),
          ]),
        ]));
  }

  void _searchChanged() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    _disposed = true;
    _sessionGeneration++;
    _pollTimer?.cancel();
    _localTimer?.cancel();
    _helper.dispose();
    _api.dispose();
    _password.dispose();
    _search.dispose();
    _deviceName.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final theme = ThemeData(
      useMaterial3: true,
      brightness: Brightness.light,
      fontFamily: Platform.isWindows ? 'Microsoft YaHei' : null,
      colorScheme: ColorScheme.fromSeed(
          seedColor: _blue, primary: _blue, surface: Colors.white),
      scaffoldBackgroundColor: _canvas,
      textTheme: ThemeData.light()
          .textTheme
          .apply(bodyColor: _ink, displayColor: _ink),
      inputDecorationTheme: InputDecorationTheme(
          filled: true,
          fillColor: const Color(0xFFFAFBFE),
          border: OutlineInputBorder(
              borderRadius: BorderRadius.circular(10),
              borderSide: const BorderSide(color: _line)),
          enabledBorder: OutlineInputBorder(
              borderRadius: BorderRadius.circular(10),
              borderSide: const BorderSide(color: _line)),
          contentPadding:
              const EdgeInsets.symmetric(horizontal: 14, vertical: 14)),
      filledButtonTheme: FilledButtonThemeData(
          style: FilledButton.styleFrom(
              padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 17),
              shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(10)))),
      outlinedButtonTheme: OutlinedButtonThemeData(
          style: OutlinedButton.styleFrom(
              side: const BorderSide(color: _line),
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 16),
              shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(10)))),
    );
    return Theme(
        data: theme,
        child: Builder(
            builder: (context) => Scaffold(
                  backgroundColor: _canvas,
                  body: _authenticated
                      ? _workspace(context)
                      : _loginView(context),
                )));
  }

  Widget _brand({bool compact = false}) =>
      Row(mainAxisSize: MainAxisSize.min, children: [
        Container(
            width: 37,
            height: 37,
            alignment: Alignment.center,
            decoration: BoxDecoration(
                color: _blue, borderRadius: BorderRadius.circular(11)),
            child: const Text('N',
                style: TextStyle(
                    fontSize: 26,
                    fontStyle: FontStyle.italic,
                    color: Colors.white,
                    fontWeight: FontWeight.w800))),
        const SizedBox(width: 10),
        Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Text('NexoDesk',
              style: TextStyle(
                  fontWeight: FontWeight.w800, fontSize: 20, color: _ink)),
          if (!compact)
            const Text('私有设备工作台',
                style: TextStyle(fontSize: 10, color: _muted, height: 1.9))
        ]),
      ]);

  Widget _loginView(BuildContext context) =>
      LayoutBuilder(builder: (context, constraints) {
        final wide = constraints.maxWidth > 900;
        return Row(children: [
          if (wide)
            Expanded(
                child: Container(
                    color: const Color(0xFF142B51),
                    padding: const EdgeInsets.all(46),
                    child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          const Text('NEXODESK',
                              style: TextStyle(
                                  color: Colors.white,
                                  fontSize: 18,
                                  letterSpacing: 3,
                                  fontWeight: FontWeight.w700)),
                          const Spacer(),
                          const Text('你的设备，\n就在身边。',
                              style: TextStyle(
                                  fontSize: 44,
                                  fontWeight: FontWeight.w600,
                                  color: Colors.white,
                                  height: 1.5)),
                          const SizedBox(height: 24),
                          const Text(
                              '登录一次，自动绑定本机。\n远程桌面、文件传输和设备管理，\n都在同一个 NexoDesk 中完成。',
                              style: TextStyle(
                                  color: Color(0xFF9EB0CF),
                                  fontSize: 15,
                                  height: 2)),
                          const Spacer(),
                          const Text('私人服务器 · 直连优先 · 明确授权',
                              style: TextStyle(
                                  color: Color(0xFF8298BC), fontSize: 11)),
                        ]))),
          Expanded(
              child: Center(
                  child: SingleChildScrollView(
                      padding: const EdgeInsets.all(34),
                      child: ConstrainedBox(
                          constraints: const BoxConstraints(maxWidth: 370),
                          child: Column(
                              crossAxisAlignment: CrossAxisAlignment.stretch,
                              children: [
                                _brand(),
                                const SizedBox(height: 44),
                                const Text('欢迎回来',
                                    style: TextStyle(
                                        fontSize: 29,
                                        fontWeight: FontWeight.w700)),
                                const SizedBox(height: 12),
                                const Text('输入私有工作台的管理密码，应用会自动完成本机绑定。',
                                    style: TextStyle(
                                        color: _muted,
                                        fontSize: 13,
                                        height: 1.8)),
                                const SizedBox(height: 26),
                                TextField(
                                    controller: _deviceName,
                                    enabled: !_signingIn && _deviceId.isEmpty,
                                    maxLength: 60,
                                    decoration: const InputDecoration(
                                        labelText: '首次绑定时的设备名称',
                                        counterText: '')),
                                const SizedBox(height: 15),
                                TextField(
                                    controller: _password,
                                    enabled: !_signingIn && !_restoring,
                                    obscureText: true,
                                    enableSuggestions: false,
                                    autocorrect: false,
                                    onSubmitted: (_) => _login(),
                                    decoration: const InputDecoration(
                                        labelText: '管理密码')),
                                CheckboxListTile(
                                    contentPadding: EdgeInsets.zero,
                                    controlAffinity:
                                        ListTileControlAffinity.leading,
                                    title: const Text('信任这台设备 30 天',
                                        style: TextStyle(fontSize: 12)),
                                    value: _trustThisDevice,
                                    onChanged: _signingIn || _restoring
                                        ? null
                                        : (value) => setState(() =>
                                            _trustThisDevice = value ?? false)),
                                if (_error.isNotEmpty)
                                  Padding(
                                      padding: const EdgeInsets.only(top: 15),
                                      child: _message(_error, error: true)),
                                const SizedBox(height: 23),
                                FilledButton(
                                    onPressed: _signingIn || _restoring
                                        ? null
                                        : _login,
                                    child: Text(_restoring
                                        ? '正在恢复本机状态…'
                                        : _signingIn
                                            ? '正在登录并绑定本机…'
                                            : '进入我的工作台')),
                                const SizedBox(height: 18),
                                const Text(
                                    '管理密码不保存在本机。可信登录凭证由系统加密保存，可随时在安全设置中撤销。',
                                    style: TextStyle(
                                        color: _muted,
                                        height: 1.8,
                                        fontSize: 11)),
                                if (_localError.isNotEmpty)
                                  Padding(
                                      padding: const EdgeInsets.only(top: 18),
                                      child: Text(_localError,
                                          style: const TextStyle(
                                              color: _muted,
                                              fontSize: 11,
                                              height: 1.6))),
                                const SizedBox(height: 22),
                                TextButton(
                                    onPressed: () => _about(context),
                                    child: const Text('关于 NexoDesk 与开源许可',
                                        style: TextStyle(fontSize: 11))),
                              ]))))),
        ]);
      });

  Widget _workspace(BuildContext context) =>
      LayoutBuilder(builder: (context, constraints) {
        final narrow = constraints.maxWidth < 850;
        return Row(children: [
          Container(
              width: narrow ? 72 : 202,
              decoration: const BoxDecoration(
                  color: Colors.white,
                  border: Border(right: BorderSide(color: _line))),
              padding: EdgeInsets.symmetric(
                  horizontal: narrow ? 12 : 20, vertical: 27),
              child: Column(children: [
                narrow ? _brandMark() : _brand(),
                const SizedBox(height: 40),
                _navItem(0, Icons.devices_outlined, '我的设备', narrow),
                _navItem(1, Icons.history_outlined, '操作记录', narrow),
                _navItem(2, Icons.settings_outlined, '设置与安全', narrow),
                const Spacer(),
                if (!narrow)
                  const Padding(
                      padding: EdgeInsets.only(bottom: 16),
                      child: Text('保持 NexoDesk 运行可接收管理指令。\n最小化不会中断连接。',
                          style: TextStyle(
                              color: _muted, fontSize: 10, height: 1.8))),
                IconButton(
                    tooltip: '关于与开源许可',
                    onPressed: () => _about(context),
                    icon: const Icon(Icons.info_outline,
                        size: 21, color: _muted)),
                const SizedBox(height: 10),
                if (narrow)
                  IconButton(
                      tooltip: _signingOut ? '正在退出' : '退出登录',
                      onPressed: _signingOut ? null : _logout,
                      icon: const Icon(Icons.logout, size: 18))
                else
                  OutlinedButton(
                      onPressed: _signingOut ? null : _logout,
                      child: Text(_signingOut ? '正在退出…' : '退出登录')),
              ])),
          Expanded(
              child: Column(children: [
            Container(
                height: 68,
                padding: const EdgeInsets.symmetric(horizontal: 30),
                decoration: const BoxDecoration(
                    color: Colors.white,
                    border: Border(bottom: BorderSide(color: _line))),
                child: Row(children: [
                  Text('工作空间  /  ${['我的设备', '操作记录', '设置与安全'][_page]}',
                      style: const TextStyle(fontSize: 12, color: _muted)),
                  const Spacer(),
                  Text(
                      _refreshing
                          ? '正在同步'
                          : _lastSync == null
                              ? '等待同步'
                              : '已同步 ${_time(_lastSync!)}',
                      style: const TextStyle(fontSize: 10, color: _muted)),
                  const SizedBox(width: 10),
                  IconButton(
                      onPressed: _refreshing ? null : _refresh,
                      tooltip: '刷新设备和操作记录',
                      icon: const Icon(Icons.refresh, size: 20)),
                ])),
            if (_refreshing || _binding)
              const LinearProgressIndicator(minHeight: 2),
            Expanded(
                child: SingleChildScrollView(
                    padding: EdgeInsets.all(narrow ? 22 : 32),
                    child: Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          if (_error.isNotEmpty)
                            Padding(
                                padding: const EdgeInsets.only(bottom: 18),
                                child: _message(_error, error: true)),
                          _page == 0
                              ? _devicesView(context)
                              : _page == 1
                                  ? _historyView()
                                  : _settingsView(),
                        ]))),
          ])),
        ]);
      });

  Widget _brandMark() => Container(
      width: 36,
      height: 36,
      alignment: Alignment.center,
      decoration:
          BoxDecoration(color: _blue, borderRadius: BorderRadius.circular(11)),
      child: const Text('N',
          style: TextStyle(
              color: Colors.white,
              fontSize: 25,
              fontStyle: FontStyle.italic,
              fontWeight: FontWeight.w800)));

  Widget _navItem(int page, IconData icon, String label, bool narrow) =>
      Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: Tooltip(
              message: narrow ? label : '',
              child: InkWell(
                  onTap: () => setState(() => _page = page),
                  borderRadius: BorderRadius.circular(10),
                  child: Container(
                      padding: EdgeInsets.symmetric(
                          horizontal: narrow ? 10 : 14, vertical: 14),
                      decoration: BoxDecoration(
                          color: _page == page
                              ? const Color(0xFFEDF2FF)
                              : Colors.transparent,
                          borderRadius: BorderRadius.circular(10)),
                      child: Row(children: [
                        Icon(icon,
                            color: _page == page ? _blue : _muted, size: 21),
                        if (!narrow) ...[
                          const SizedBox(width: 12),
                          Text(label,
                              style: TextStyle(
                                  color: _page == page ? _blue : _muted,
                                  fontSize: 13,
                                  fontWeight: FontWeight.w600))
                        ]
                      ])))));

  Widget _devicesView(BuildContext context) {
    final active = _devices.where((device) => !device.revoked).toList();
    final query = _search.text.trim().toLowerCase();
    final filtered = active.where((device) {
      if (_filter == 'online' && !device.online) return false;
      if (_filter == 'offline' && device.online) return false;
      return '${device.name} ${device.hostname} ${device.rustdeskId}'
          .toLowerCase()
          .contains(query);
    }).toList()
      ..sort((a, b) {
        if (a.id == b.id) return 0;
        if (a.id == _deviceId) return -1;
        if (b.id == _deviceId) return 1;
        if (a.favorite != b.favorite) return a.favorite ? -1 : 1;
        return a.displayName.compareTo(b.displayName);
      });
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      const Text('DEVICE OVERVIEW',
          style: TextStyle(fontSize: 10, color: _muted, letterSpacing: 1.8)),
      const SizedBox(height: 10),
      const Text('我的设备',
          style: TextStyle(fontSize: 29, fontWeight: FontWeight.w700)),
      const SizedBox(height: 8),
      Text(
          '${active.length} 台已绑定 · ${active.where((device) => device.online).length} 台管理连接在线',
          style: const TextStyle(color: _muted, fontSize: 12)),
      const SizedBox(height: 24),
      _localCard(context),
      if (Platform.isMacOS) _macPermissionsCard(),
      if (_localError.isNotEmpty)
        Padding(
            padding: const EdgeInsets.only(top: 14),
            child: _message(_localError, error: true)),
      const SizedBox(height: 24),
      LayoutBuilder(builder: (context, constraints) {
        final filters = Wrap(spacing: 8, children: [
          for (final entry
              in {'all': '全部设备', 'online': '在线', 'offline': '离线'}.entries)
            ChoiceChip(
                label: Text(entry.value, style: const TextStyle(fontSize: 11)),
                selected: _filter == entry.key,
                onSelected: (_) => setState(() => _filter = entry.key),
                showCheckmark: false)
        ]);
        final search = SizedBox(
            width: constraints.maxWidth < 600 ? double.infinity : 240,
            child: TextField(
                controller: _search,
                decoration: const InputDecoration(
                    hintText: '搜索设备名称或 ID',
                    isDense: true,
                    prefixIcon: Icon(Icons.search, size: 19)),
                style: const TextStyle(fontSize: 12)));
        return constraints.maxWidth < 600
            ? Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [filters, const SizedBox(height: 12), search])
            : Row(children: [filters, const Spacer(), search]);
      }),
      const SizedBox(height: 19),
      if (filtered.isEmpty)
        Container(
            padding: const EdgeInsets.all(35),
            decoration: _box(),
            child: Column(children: [
              const Icon(Icons.devices, color: _muted, size: 36),
              const SizedBox(height: 14),
              Text(active.isEmpty ? '正在等待本机加入' : '没有匹配的设备',
                  style: const TextStyle(fontWeight: FontWeight.w600)),
              const SizedBox(height: 10),
              Text(
                  active.isEmpty
                      ? '应用会自动绑定并上报在线状态。其他电脑安装 NexoDesk 后，登录同一个管理密码即可加入。'
                      : '试试其他筛选条件或设备名称。',
                  textAlign: TextAlign.center,
                  style:
                      const TextStyle(color: _muted, fontSize: 12, height: 1.8))
            ])),
      LayoutBuilder(builder: (context, constraints) {
        final columns = constraints.maxWidth >= 1050
            ? 3
            : constraints.maxWidth >= 620
                ? 2
                : 1;
        final width = (constraints.maxWidth - (columns - 1) * 16) / columns;
        return Wrap(
            spacing: 16,
            runSpacing: 16,
            children: filtered
                .map((device) =>
                    SizedBox(width: width, child: _deviceCard(context, device)))
                .toList());
      }),
      const SizedBox(height: 22),
      _message('“在线”表示设备管理连接正常，远控连接仍需访问密码。中继带宽为 3Mbps；直连失败时，建议降低画质并避免同时传输大文件。'),
    ]);
  }

  BoxDecoration _box() => BoxDecoration(
      color: Colors.white,
      borderRadius: BorderRadius.circular(15),
      border: Border.all(color: _line));

  Widget _localCard(BuildContext context) => Container(
      padding: const EdgeInsets.all(23),
      decoration: _box(),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          const Icon(Icons.computer, color: _blue, size: 23),
          const SizedBox(width: 10),
          const Text('这台电脑',
              style: TextStyle(fontWeight: FontWeight.w700, fontSize: 14)),
          const Spacer(),
          _chip(_agentRunning ? '管理连接已启动' : '管理连接未启动',
              _agentRunning ? const Color(0xFF238868) : _muted)
        ]),
        const SizedBox(height: 20),
        Wrap(spacing: 32, runSpacing: 17, children: [
          SizedBox(
              width: 220,
              child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    const Text('本机设备 ID',
                        style: TextStyle(color: _muted, fontSize: 11)),
                    const SizedBox(height: 7),
                    Row(children: [
                      Expanded(
                          child: SelectableText(
                              _validRemoteId(_localId) ? _localId : '正在生成…',
                              style: const TextStyle(
                                  fontSize: 23,
                                  fontWeight: FontWeight.w600,
                                  letterSpacing: 1))),
                      IconButton(
                          tooltip: '复制本机 ID',
                          onPressed: !_validRemoteId(_localId)
                              ? null
                              : () {
                                  Clipboard.setData(
                                      ClipboardData(text: _localId));
                                  _notice('本机设备 ID 已复制');
                                },
                          icon: const Icon(Icons.copy_outlined,
                              size: 16, color: _muted))
                    ])
                  ])),
          SizedBox(
              width: 220,
              child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    const Text('临时访问密码',
                        style: TextStyle(color: _muted, fontSize: 11)),
                    const SizedBox(height: 7),
                    Row(children: [
                      Expanded(
                          child: SelectableText(
                              _temporaryPassword.isEmpty
                                  ? '正在生成…'
                                  : _showAccessPassword
                                      ? _temporaryPassword
                                      : '••••••',
                              style: const TextStyle(
                                  fontSize: 22, letterSpacing: 2))),
                      IconButton(
                          tooltip: _showAccessPassword ? '隐藏访问密码' : '显示访问密码',
                          onPressed: () => setState(
                              () => _showAccessPassword = !_showAccessPassword),
                          icon: Icon(
                              _showAccessPassword
                                  ? Icons.visibility_off_outlined
                                  : Icons.visibility_outlined,
                              size: 18,
                              color: _muted)),
                      IconButton(
                          tooltip: '刷新临时访问密码',
                          onPressed: () async {
                            await bind.mainUpdateTemporaryPassword();
                            await _refreshLocal();
                          },
                          icon: const Icon(Icons.refresh,
                              size: 18, color: _muted))
                    ])
                  ])),
        ]),
        const SizedBox(height: 10),
        Wrap(spacing: 12, runSpacing: 8, children: [
          TextButton.icon(
              onPressed: () => _setAccessPassword(context),
              icon: const Icon(Icons.lock_outline, size: 16),
              label: const Text('设置固定访问密码', style: TextStyle(fontSize: 11))),
          TextButton.icon(
              onPressed: _binding ? null : _reconnectLocal,
              icon: const Icon(Icons.sync, size: 16),
              label: Text(_binding ? '正在重连…' : '重连本机',
                  style: const TextStyle(fontSize: 11)))
        ]),
        if (Platform.isMacOS)
          const Padding(
              padding: EdgeInsets.only(top: 10),
              child: Text('Mac 首次使用需在系统设置中允许 NexoDesk 的屏幕录制与辅助功能权限。',
                  style: TextStyle(color: _muted, fontSize: 11, height: 1.7))),
      ]));

  Widget _deviceCard(BuildContext context, NexoDevice device) {
    final self = device.id == _deviceId || device.rustdeskId == _localId;
    final connectable = _validRemoteId(device.rustdeskId) && !self;
    return Container(
        padding: const EdgeInsets.all(20),
        decoration: _box(),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            Container(
                width: 39,
                height: 39,
                alignment: Alignment.center,
                decoration: BoxDecoration(
                    color: const Color(0xFFEEF3FF),
                    borderRadius: BorderRadius.circular(10)),
                child: Icon(
                    device.os == 'darwin'
                        ? Icons.laptop_mac
                        : Icons.desktop_windows_outlined,
                    size: 22,
                    color: _blue)),
            const SizedBox(width: 12),
            Expanded(
                child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                  Text('${device.favorite ? '★ ' : ''}${device.displayName}',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                          fontSize: 14, fontWeight: FontWeight.w700)),
                  const SizedBox(height: 4),
                  Text('${device.platformName}${self ? ' · 本机' : ''}',
                      style: const TextStyle(fontSize: 10, color: _muted))
                ])),
            const SizedBox(width: 6),
            _chip(device.online ? '在线' : '离线',
                device.online ? const Color(0xFF238868) : _muted)
          ]),
          const SizedBox(height: 20),
          _metadata('设备 ID',
              device.rustdeskId.isEmpty ? '等待引擎生成' : device.rustdeskId),
          _metadata(
              '最近心跳',
              device.lastSeenAt == 0
                  ? '尚未上报'
                  : _date(DateTime.fromMillisecondsSinceEpoch(
                      device.lastSeenAt * 1000))),
          const SizedBox(height: 9),
          Row(children: [
            Expanded(
                child: FilledButton.icon(
                    onPressed: connectable ? () => _connect(device) : null,
                    icon: const Icon(Icons.open_in_new, size: 16),
                    label: const Text('远程桌面', style: TextStyle(fontSize: 11)))),
            const SizedBox(width: 9),
            Expanded(
                child: OutlinedButton.icon(
                    onPressed: connectable
                        ? () => _connect(device, fileTransfer: true)
                        : null,
                    icon: const Icon(Icons.folder_outlined, size: 16),
                    label: const Text('文件传输', style: TextStyle(fontSize: 11))))
          ]),
          const SizedBox(height: 13),
          Row(children: [
            Expanded(
                child: Text(
                    self
                        ? '正在使用的这台电脑'
                        : !device.online
                            ? '管理离线，仍可尝试远控连接'
                            : '点击直接打开会话窗口',
                    style: const TextStyle(color: _muted, fontSize: 10))),
            PopupMenuButton<String>(
                tooltip: '设备管理操作',
                icon: const Icon(Icons.more_horiz, size: 20, color: _muted),
                onSelected: (action) => _deviceAction(device, action),
                itemBuilder: (context) => [
                      const PopupMenuItem(
                          value: 'rename', child: Text('修改设备名称')),
                      PopupMenuItem(
                          value: 'favorite',
                          child: Text(device.favorite ? '取消收藏' : '收藏设备')),
                      const PopupMenuItem(
                          value: 'wake_profile', child: Text('配置远程开机…')),
                      PopupMenuItem(
                          value: 'wake',
                          enabled: !device.online && device.wakeProfile != null,
                          child: const Text('发送开机请求…')),
                      PopupMenuItem(
                          enabled: device.online,
                          value: 'get_status',
                          child: Text('查询设备状态')),
                      PopupMenuItem(
                          enabled: device.online,
                          value: 'shutdown',
                          child: Text(device.powerEnabled ? '关机…' : '模拟关机…')),
                      PopupMenuItem(
                          enabled: device.online,
                          value: 'restart',
                          child: Text(device.powerEnabled ? '重启…' : '模拟重启…'))
                    ])
          ]),
        ]));
  }

  Widget _metadata(String label, String value) => Padding(
      padding: const EdgeInsets.only(bottom: 10),
      child: Row(children: [
        SizedBox(
            width: 72,
            child: Text(label,
                style: const TextStyle(color: _muted, fontSize: 11))),
        Expanded(
            child: Text(value,
                style: const TextStyle(fontSize: 11),
                maxLines: 1,
                overflow: TextOverflow.ellipsis))
      ]));
  Widget _chip(String text, Color color) => Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 5),
      decoration: BoxDecoration(
          color: color.withOpacity(0.08),
          borderRadius: BorderRadius.circular(6)),
      child: Text(text, style: TextStyle(color: color, fontSize: 9)));
  Widget _message(String text, {bool error = false}) => Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
          color: error ? const Color(0xFFFFF0F1) : const Color(0xFFEDF2F9),
          borderRadius: BorderRadius.circular(10)),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Icon(error ? Icons.error_outline : Icons.info_outline,
            size: 17, color: error ? const Color(0xFFB85B61) : _muted),
        const SizedBox(width: 9),
        Expanded(
            child: Text(text,
                style: TextStyle(
                    color: error ? const Color(0xFFB85B61) : _muted,
                    fontSize: 11,
                    height: 1.7)))
      ]));

  Widget _historyView() {
    const labels = {
      'queued': '等待下发',
      'dispatched': '已下发',
      'simulated': '已模拟',
      'accepted': '系统已接受',
      'succeeded': '查询完成',
      'failed': '执行失败',
      'expired': '已过期',
      'unknown': '结果未知',
      'cancelled': '已取消',
      'sent': '唤醒包已发出'
    };
    const actions = {
      'get_status': '查询状态',
      'shutdown': '关机',
      'restart': '重启',
      'wake': '远程开机'
    };
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      const Text('ACTIVITY',
          style: TextStyle(fontSize: 10, letterSpacing: 2, color: _muted)),
      const SizedBox(height: 10),
      const Text('设备操作记录',
          style: TextStyle(fontSize: 29, fontWeight: FontWeight.w700)),
      const SizedBox(height: 10),
      const Text('明确区分请求已接受、模拟结果与实际执行回执。',
          style: TextStyle(color: _muted, fontSize: 12)),
      const SizedBox(height: 24),
      if (_commands.isEmpty)
        Container(
            padding: const EdgeInsets.all(35),
            decoration: _box(),
            child: const Center(
                child: Text('尚未发送设备管理指令。', style: TextStyle(color: _muted)))),
      ..._commands.map((command) {
        final wake = command['wake'];
        final targetId = command['action'] == 'wake' && wake is Map
            ? wake['target_id']
            : command['device_id'];
        final matches = _devices.where((device) => device.id == targetId);
        final name = matches.isEmpty ? '设备' : matches.first.displayName;
        final gateway = command['action'] == 'wake'
            ? _devices.where((device) => device.id == command['device_id'])
            : <NexoDevice>[];
        final status = command['status'] as String? ?? '';
        final created = (command['created_at'] as num?)?.toInt() ?? 0;
        return Container(
            margin: const EdgeInsets.only(bottom: 12),
            padding: const EdgeInsets.all(20),
            decoration: _box(),
            child:
                Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Row(children: [
                Expanded(
                    child: Text(
                        '$name · ${actions[command['action']] ?? command['action']}',
                        style: const TextStyle(
                            fontWeight: FontWeight.w600, fontSize: 13))),
                _chip(labels[status] ?? status,
                    status == 'failed' ? const Color(0xFFB85B61) : _blue)
              ]),
              const SizedBox(height: 10),
              Text(_date(DateTime.fromMillisecondsSinceEpoch(created * 1000)),
                  style: const TextStyle(color: _muted, fontSize: 10)),
              if (gateway.isNotEmpty)
                Text('唤醒网关：${gateway.first.displayName}',
                    style: const TextStyle(color: _muted, fontSize: 11)),
              if ((command['result'] as String? ?? '').isNotEmpty)
                Padding(
                    padding: const EdgeInsets.only(top: 10),
                    child: Text(command['result'] as String,
                        style: const TextStyle(
                            color: _muted, fontSize: 11, height: 1.6))),
            ]));
      }),
      const SizedBox(height: 14),
      _message('“系统已接受”不代表已完成关机或重启；“唤醒包已发出”不代表设备已开机。“结果未知”不会自动重试，请以设备实际状态为准。'),
    ]);
  }

  String _time(DateTime date) =>
      '${date.hour.toString().padLeft(2, '0')}:${date.minute.toString().padLeft(2, '0')}';
  String _date(DateTime date) =>
      '${date.month.toString().padLeft(2, '0')}/${date.day.toString().padLeft(2, '0')} ${_time(date)}';

  void _about(BuildContext context) => showAboutDialog(
          context: context,
          applicationName: 'NexoDesk',
          applicationVersion: '0.3.0 预览版',
          applicationIcon: _brandMark(),
          applicationLegalese:
              '个人私有远程控制软件\n远控引擎与原生会话界面基于 RustDesk 1.5.3。\n保留 RustDesk 原作者版权，遵循 AGPL-3.0。',
          children: [
            const SizedBox(height: 18),
            const Text(
                'NexoDesk 提供独立的登录、自动绑定与设备管理界面。源代码及对应上游许可随发布包提供；关于页面保留原项目来源说明。',
                style: TextStyle(fontSize: 12, height: 1.7)),
            TextButton(
                onPressed: () => launchUrl(
                    Uri.parse(
                        'https://github.com/rustdesk/rustdesk/tree/1.5.3'),
                    mode: LaunchMode.externalApplication),
                child: const Text('查看上游项目与许可'))
          ]);
}
