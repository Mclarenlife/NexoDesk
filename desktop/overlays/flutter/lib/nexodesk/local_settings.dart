import 'dart:io';

import 'package:flutter/material.dart';

import 'helper.dart';

/// These controls grant capabilities only on this computer, never on a peer.
class NexoLocalSettings extends StatefulWidget {
  final NexoHelper helper;
  final VoidCallback? onChanged;
  const NexoLocalSettings({super.key, required this.helper, this.onChanged});

  @override
  State<NexoLocalSettings> createState() => _NexoLocalSettingsState();
}

class _NexoLocalSettingsState extends State<NexoLocalSettings> {
  final _broadcasts = TextEditingController();
  Map<String, dynamic>? _preferences;
  bool _busy = false;
  String _error = '';
  String _notice = '';

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _broadcasts.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      final settings = await widget.helper.preferences();
      if (!mounted) return;
      setState(() {
        _preferences = settings;
        _broadcasts.text =
            (settings['wol_broadcasts'] as List? ?? []).join(', ');
      });
    } catch (error) {
      if (mounted) setState(() => _error = _safeError(error));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  String _safeError(Object error) =>
      error is NexoHelperException ? error.message : '本机设置未完成，请稍后重试。';

  Future<bool> _confirm(String title, String message) async =>
      await showDialog<bool>(
          context: context,
          builder: (dialogContext) => AlertDialog(
                title: Text(title),
                content: Text(message),
                actions: [
                  TextButton(
                      onPressed: () => Navigator.pop(dialogContext, false),
                      child: const Text('取消')),
                  FilledButton(
                      onPressed: () => Navigator.pop(dialogContext, true),
                      child: const Text('允许')),
                ],
              )) ??
      false;

  List<String>? _addresses() {
    final values = _broadcasts.text
        .split(RegExp(r'[,，\s]+'))
        .where((v) => v.isNotEmpty)
        .toList();
    if (values.length > 8 ||
        values.toSet().length != values.length ||
        values.any((value) {
          final ip = InternetAddress.tryParse(value);
          if (ip == null ||
              ip.type != InternetAddressType.IPv4 ||
              ip.address != value) return true;
          final bytes = ip.rawAddress;
          return !(bytes[0] == 10 ||
              (bytes[0] == 172 && bytes[1] >= 16 && bytes[1] <= 31) ||
              (bytes[0] == 192 && bytes[1] == 168));
        })) {
      setState(() => _error = '请填写最多 8 个不同的局域网 IPv4 广播地址，例如 192.168.31.255。');
      return null;
    }
    return values;
  }

  Future<void> _save(
      {bool? autostart,
      bool? power,
      bool? wol,
      List<String>? addresses}) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = '';
      _notice = '';
    });
    try {
      final settings = await widget.helper.updatePreferences(
          autostart: autostart,
          powerEnabled: power,
          wolEnabled: wol,
          wolBroadcasts: addresses);
      if (!mounted) return;
      setState(() {
        _preferences = settings;
        _broadcasts.text =
            (settings['wol_broadcasts'] as List? ?? []).join(', ');
        _notice = autostart != null
            ? '登录启动设置已保存，下次登录系统时生效。'
            : '本机权限已保存。正在运行的管理连接已按新权限重启。';
      });
      widget.onChanged?.call();
    } catch (error) {
      if (mounted) setState(() => _error = _safeError(error));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _power(bool enabled) async {
    if (enabled &&
        !await _confirm('允许远程关机与重启？',
            '开启后，你可以从已登录的管理端对这台电脑发起关机或重启。未保存的工作可能丢失。每次操作仍需在管理端确认，可随时在本机关闭此授权。'))
      return;
    if (mounted) await _save(power: enabled);
  }

  Future<void> _wol(bool enabled) async {
    final addresses = _addresses();
    if (addresses == null) return;
    if (enabled && addresses.isEmpty) {
      setState(() => _error = '请先填写本机所在局域网的广播地址。');
      return;
    }
    if (enabled &&
        !await _confirm('允许本机转发远程开机请求？',
            '本机将作为局域网开机网关，需要保持开机、联网且运行 NexoDesk。只向下方允许的本地网段发送 WoL 请求，目标电脑仍需开启 WoL。'))
      return;
    if (mounted) await _save(wol: enabled, addresses: addresses);
  }

  @override
  Widget build(BuildContext context) {
    final p = _preferences;
    final enabled = !_busy && p != null;
    return Card(
        child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(children: [
                  const Icon(Icons.tune_rounded),
                  const SizedBox(width: 12),
                  const Expanded(
                      child: Text('本机启动与授权',
                          style: TextStyle(
                              fontSize: 20, fontWeight: FontWeight.w700))),
                  IconButton(
                      tooltip: '刷新本机设置',
                      onPressed: _busy ? null : _load,
                      icon: const Icon(Icons.refresh)),
                ]),
                const SizedBox(height: 8),
                const Text('这些设置只作用于当前电脑。远程电源操作和开机网关默认关闭。'),
                if (_busy)
                  const Padding(
                      padding: EdgeInsets.symmetric(vertical: 12),
                      child: LinearProgressIndicator()),
                const SizedBox(height: 12),
                SwitchListTile.adaptive(
                  contentPadding: EdgeInsets.zero,
                  title: Text(
                      Platform.isMacOS ? '登录 macOS 时启动' : '登录 Windows 时启动'),
                  subtitle: Text(Platform.isMacOS
                      ? '请先把 NexoDesk 移入“应用程序”。下次登录时启动，启动后异常退出会由系统恢复。'
                      : '使用当前用户的登录启动项。需要先登录 Windows 才能启动 NexoDesk。'),
                  value: p?['autostart'] == true,
                onChanged: enabled && p['autostart_supported'] == true
                      ? (value) => _save(autostart: value)
                      : null,
                ),
                SwitchListTile.adaptive(
                    contentPadding: EdgeInsets.zero,
                    title: const Text('允许远程关机与重启'),
                    subtitle: const Text('关闭时，本机拒绝执行关机和重启命令。'),
                    value: p?['power_enabled'] == true,
                    onChanged: enabled ? _power : null),
                const Divider(height: 32),
                SwitchListTile.adaptive(
                    contentPadding: EdgeInsets.zero,
                    title: const Text('作为局域网远程开机网关'),
                    subtitle: const Text('本机在线时，为同一局域网的设备转发 WoL 请求。'),
                    value: p?['wol_enabled'] == true,
                    onChanged: enabled ? _wol : null),
                const SizedBox(height: 12),
                TextField(
                  controller: _broadcasts,
                  enabled: enabled,
                  maxLength: 160,
                  decoration: const InputDecoration(
                      labelText: '允许的局域网广播地址',
                      hintText: '192.168.31.255',
                      helperText: '多个地址用逗号分隔，最多 8 个；须与本机当前联网网卡的广播地址一致。',
                      helperMaxLines: 2,
                      border: OutlineInputBorder()),
                ),
                Align(
                    alignment: Alignment.centerRight,
                    child: OutlinedButton(
                        onPressed: enabled
                            ? () {
                                final values = _addresses();
                                if (values != null) _save(addresses: values);
                              }
                            : null,
                        child: const Text('保存广播地址'))),
                const SizedBox(height: 16),
                Text(
                    Platform.isMacOS
                        ? '记住登录时使用 macOS 钥匙串保护凭据，管理密码不会保存。'
                        : '记住登录时使用 Windows 当前用户的系统加密保护凭据，管理密码不会保存。',
                    style: Theme.of(context).textTheme.bodySmall),
                const SizedBox(height: 8),
                const Text('辅助程序异常退出会自动重试，连续失败后暂停；完全退出应用或撤销绑定会停止恢复。退出管理登录不会停止本机远控服务。',
                    style: TextStyle(fontSize: 12)),
                if (_error.isNotEmpty)
                  Padding(
                      padding: const EdgeInsets.only(top: 16),
                      child: Text(_error,
                          style: TextStyle(
                              color: Theme.of(context).colorScheme.error))),
                if (_notice.isNotEmpty)
                  Padding(
                      padding: const EdgeInsets.only(top: 16),
                      child: Text(_notice,
                          style: const TextStyle(color: Color(0xFF147D57)))),
              ],
            )));
  }
}
