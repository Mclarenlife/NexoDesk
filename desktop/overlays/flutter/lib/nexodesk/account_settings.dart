import 'dart:convert';
import 'dart:io';
import 'package:flutter/material.dart';
import 'api.dart';
import 'helper.dart';

class NexoAccountSettings extends StatefulWidget {
  final NexoApi api;
  final NexoHelper helper;
  final VoidCallback onSignedOut;
  const NexoAccountSettings(
      {super.key,
      required this.api,
      required this.helper,
      required this.onSignedOut});
  @override
  State<NexoAccountSettings> createState() => _NexoAccountSettingsState();
}

class _NexoAccountSettingsState extends State<NexoAccountSettings> {
  List<Map<String, dynamic>> _trusted = [];
  String _error = '';
  bool _busy = false;
  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final values = await widget.api.trustedDevices();
      if (mounted)
        setState(() {
          _trusted = values;
          _error = '';
        });
    } catch (e) {
      if (mounted) setState(() => _error = _message(e));
    }
  }

  String _message(Object e) => e is NexoApiException
      ? e.message
      : e is NexoHelperException
          ? e.message
          : '操作未完成，请重试。';
  void _notice(String value) {
    if (mounted)
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(value)));
  }

  Future<void> _credentials(
      {bool change = false, bool revokeAll = false}) async {
    final current = TextEditingController(),
        next = TextEditingController(),
        confirm = TextEditingController();
    String problem = '';
    bool saving = false;
    final result = await showDialog<bool>(
        context: context,
        barrierDismissible: false,
        builder: (dialogContext) => StatefulBuilder(
            builder: (context, update) => AlertDialog(
                  title: Text(change
                      ? '修改管理密码'
                      : revokeAll
                          ? '退出所有可信设备'
                          : '信任这台设备'),
                  content: SizedBox(
                      width: 390,
                      child: SingleChildScrollView(
                          child: Column(
                              mainAxisSize: MainAxisSize.min,
                              crossAxisAlignment: CrossAxisAlignment.stretch,
                              children: [
                            Text(change
                                ? '修改后需要在所有设备重新登录，已绑定的设备身份保留。'
                                : revokeAll
                                    ? '撤销全部可信设备与管理登录会话，随后需要重新输入管理密码。'
                                    : '30 天内可自动进入工作台。凭证保存在系统安全存储中，可以随时在此撤销。'),
                            const SizedBox(height: 16),
                            TextField(
                                controller: current,
                                obscureText: true,
                                enabled: !saving,
                                enableSuggestions: false,
                                autocorrect: false,
                                decoration:
                                    const InputDecoration(labelText: '当前管理密码')),
                            if (change) ...[
                              const SizedBox(height: 12),
                              TextField(
                                  controller: next,
                                  obscureText: true,
                                  enabled: !saving,
                                  enableSuggestions: false,
                                  autocorrect: false,
                                  decoration: const InputDecoration(
                                      labelText: '新密码（12–72 字节）')),
                              const SizedBox(height: 12),
                              TextField(
                                  controller: confirm,
                                  obscureText: true,
                                  enabled: !saving,
                                  enableSuggestions: false,
                                  autocorrect: false,
                                  decoration: const InputDecoration(
                                      labelText: '再次输入新密码')),
                            ],
                            if (problem.isNotEmpty)
                              Padding(
                                  padding: const EdgeInsets.only(top: 12),
                                  child: Text(problem,
                                      style:
                                          const TextStyle(color: Colors.red))),
                          ]))),
                  actions: [
                    TextButton(
                        onPressed: saving
                            ? null
                            : () => Navigator.pop(dialogContext, false),
                        child: const Text('取消')),
                    FilledButton(
                        onPressed: saving
                            ? null
                            : () async {
                                if (current.text.isEmpty) {
                                  update(() => problem = '请输入当前管理密码。');
                                  return;
                                }
                                if (change &&
                                    (utf8.encode(next.text).length < 12 ||
                                        utf8.encode(next.text).length > 72 ||
                                        next.text != confirm.text)) {
                                  update(() =>
                                      problem = '新密码需要 12–72 字节，且两次输入一致。');
                                  return;
                                }
                                update(() {
                                  saving = true;
                                  problem = '';
                                });
                                try {
                                  if (change) {
                                    await widget.api.changePassword(
                                        current.text, next.text);
                                    try {
                                      await widget.helper.deleteTrustedToken();
                                    } catch (_) {
                                      /* Server already revoked it. */
                                    }
                                  } else if (revokeAll) {
                                    await widget.api
                                        .revokeAllSessions(current.text);
                                    try {
                                      await widget.helper.deleteTrustedToken();
                                    } catch (_) {
                                      /* Server already revoked it. */
                                    }
                                  } else {
                                    if (await widget.helper
                                            .readTrustedToken() !=
                                        null) {
                                      throw const NexoHelperException(
                                          '本机已有可信登录凭证。若需重新授权，请退出登录后勾选“信任这台设备”。');
                                    }
                                    final record = await widget.api.trustDevice(
                                        current.text, Platform.localHostname);
                                    final token =
                                        record['token'] as String? ?? '';
                                    if (token.isEmpty)
                                      throw const NexoApiException(
                                          '未收到可信设备凭证。');
                                    try {
                                      await widget.helper
                                          .saveTrustedToken(token);
                                    } catch (_) {
                                      try {
                                        await widget.api.revokeTrustedDevice(
                                            record['id'] as String);
                                      } catch (_) {}
                                      rethrow;
                                    }
                                  }
                                  if (dialogContext.mounted)
                                    Navigator.pop(dialogContext, true);
                                } catch (e) {
                                  if (dialogContext.mounted)
                                    update(() {
                                      saving = false;
                                      problem = _message(e);
                                    });
                                }
                              },
                        child: Text(saving
                            ? '正在处理…'
                            : change
                                ? '修改密码并重新登录'
                                : revokeAll
                                    ? '确认退出全部'
                                    : '信任 30 天')),
                  ],
                )));
    for (final controller in [current, next, confirm]) {
      controller.clear();
      controller.dispose();
    }
    if (!mounted || result != true) return;
    if (change || revokeAll) {
      widget.onSignedOut();
      return;
    }
    _notice('已信任这台设备，管理密码不会保存在本机。');
    await _load();
  }

  Future<void> _revoke(Map<String, dynamic> device) async {
    final approved = await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
                title: const Text('撤销可信设备？'),
                content:
                    Text('${device['name'] ?? '设备'} 下次需要重新输入管理密码，其管理登录会话也会失效。'),
                actions: [
                  TextButton(
                      onPressed: () => Navigator.pop(c, false),
                      child: const Text('取消')),
                  FilledButton(
                      onPressed: () => Navigator.pop(c, true),
                      child: const Text('撤销'))
                ]));
    if (approved != true || !mounted) return;
    setState(() => _busy = true);
    try {
      await widget.api.revokeTrustedDevice(device['id'] as String);
      if (device['current'] == true) {
        try {
          await widget.helper.deleteTrustedToken();
        } catch (_) {}
        widget.onSignedOut();
      } else {
        await _load();
      }
    } catch (e) {
      if (mounted) setState(() => _error = _message(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) => Card(
      child: Padding(
          padding: const EdgeInsets.all(20),
          child:
              Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
            const Text('管理登录与可信设备',
                style: TextStyle(fontSize: 18, fontWeight: FontWeight.w600)),
            const SizedBox(height: 8),
            const Text('管理密码用于工作台；远控访问密码仍由每台被控电脑单独设置。',
                style: TextStyle(fontSize: 12)),
            const SizedBox(height: 12),
            Wrap(spacing: 10, runSpacing: 8, children: [
              OutlinedButton(
                  onPressed: _busy ? null : () => _credentials(change: true),
                  child: const Text('修改管理密码')),
              OutlinedButton(
                  onPressed: _busy ? null : () => _credentials(),
                  child: const Text('信任本机 30 天')),
              TextButton(
                  onPressed: _busy ? null : () => _credentials(revokeAll: true),
                  child: const Text('退出全部设备')),
              IconButton(
                  onPressed: _busy ? null : _load,
                  tooltip: '刷新可信设备',
                  icon: const Icon(Icons.refresh)),
            ]),
            if (_error.isNotEmpty)
              Padding(
                  padding: const EdgeInsets.only(top: 10),
                  child:
                      Text(_error, style: const TextStyle(color: Colors.red))),
            if (_trusted.isEmpty)
              const Padding(
                  padding: EdgeInsets.only(top: 12),
                  child: Text('暂无可信设备', style: TextStyle(color: Colors.grey))),
            for (final device in _trusted)
              ListTile(
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.verified_user_outlined),
                  title: Text(
                      '${device['name'] ?? '设备'}${device['current'] == true ? ' · 当前登录' : ''}'),
                  subtitle: Text(
                      '到期：${DateTime.fromMillisecondsSinceEpoch(((device['expires_at'] as num?)?.toInt() ?? 0) * 1000).toLocal().toString().split('.').first}'),
                  trailing: TextButton(
                      onPressed: _busy ? null : () => _revoke(device),
                      child: const Text('撤销'))),
          ])));
}
