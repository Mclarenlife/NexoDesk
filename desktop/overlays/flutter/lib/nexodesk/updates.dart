import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/material.dart';

class NexoUpdateException implements Exception {
  final String message;
  const NexoUpdateException(this.message);
  @override
  String toString() => message;
}

class NexoUpdater {
  String get executable =>
      '${File(Platform.resolvedExecutable).parent.path}${Platform.pathSeparator}nexodesk-updater${Platform.isWindows ? '.exe' : ''}';
  Future<Map<String, dynamic>> status() => _run('--status');
  Future<Map<String, dynamic>> check() => _run('--check');
  Future<Map<String, dynamic>> stage(String version) =>
      _run('--stage', payload: {'version': version});
  Future<Map<String, dynamic>> schedule(String action) {
    if (!const ['install', 'rollback', 'recover'].contains(action))
      throw const NexoUpdateException('无效更新操作。');
    return _run('--$action', waitForExit: true);
  }

  Future<Map<String, dynamic>> cancel() => _run('--cancel');

  Future<String> _read(Stream<List<int>> stream) async {
    final bytes = <int>[];
    await for (final chunk in stream) {
      if (bytes.length + chunk.length > 65536)
        throw const NexoUpdateException('更新组件响应异常。');
      bytes.addAll(chunk);
    }
    return utf8.decode(bytes);
  }

  Future<Map<String, dynamic>> _run(String mode,
      {Map<String, dynamic>? payload, bool waitForExit = false}) async {
    if (!await File(executable).exists())
      throw const NexoUpdateException('安装包缺少更新组件，请使用完整安装包。');
    Process? process;
    try {
      process = await Process.start(
          executable,
          [
            mode,
            if (waitForExit) ...['--parent-pid', pid.toString()]
          ],
          runInShell: false);
      final completed = Future.wait<dynamic>([
        process.exitCode,
        _read(process.stdout),
        process.stderr.drain<void>()
      ]);
      if (payload != null) process.stdin.write(jsonEncode(payload));
      await process.stdin.flush();
      await process.stdin.close();
      final values = await completed.timeout(const Duration(minutes: 20));
      final data = jsonDecode((values[1] as String).trim());
      if (data is! Map) throw const NexoUpdateException('更新组件返回了无法识别的结果。');
      final result = Map<String, dynamic>.from(data);
      if (values[0] != 0)
        throw NexoUpdateException(result['error'] is String
            ? result['error'] as String
            : '更新操作未完成，请重试。');
      return result;
    } on TimeoutException {
      process?.kill();
      throw const NexoUpdateException('更新操作超时，当前版本保持不变，请稍后重试。');
    } on ProcessException {
      throw const NexoUpdateException('无法启动更新组件，请检查安装目录权限。');
    } on NexoUpdateException {
      process?.kill();
      rethrow;
    } catch (_) {
      process?.kill();
      throw const NexoUpdateException('更新组件响应异常，请重新打开应用后查看更新状态。');
    }
  }
}

class NexoUpdatesCard extends StatefulWidget {
  const NexoUpdatesCard({super.key});
  @override
  State<NexoUpdatesCard> createState() => _NexoUpdatesCardState();
}

class _NexoUpdatesCardState extends State<NexoUpdatesCard> {
  final _updater = NexoUpdater();
  Map<String, dynamic>? _status;
  Map<String, dynamic>? _release;
  bool _busy = false;
  bool _polling = false;
  String _error = '';
  String _notice = '';
  String _activity = '';
  Timer? _timer;

  @override
  void initState() {
    super.initState();
    _loadStatus();
    _timer = Timer.periodic(const Duration(seconds: 3), (_) {
      if (_busy || _status?['status'] == 'waiting') _loadStatus();
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  String _safeError(Object error) =>
      error is NexoUpdateException ? error.message : '更新未完成，请稍后重试。';
  Future<void> _loadStatus() async {
    if (_polling) return;
    _polling = true;
    try {
      final status = await _updater.status();
      if (mounted) setState(() => _status = status);
    } catch (error) {
      if (mounted && !_busy) setState(() => _error = _safeError(error));
    } finally {
      _polling = false;
    }
  }

  Future<void> _perform(
      String activity, Future<void> Function() operation) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _activity = activity;
      _error = '';
      _notice = '';
    });
    try {
      await operation();
    } catch (error) {
      if (mounted) setState(() => _error = _safeError(error));
    } finally {
      if (mounted) {
        setState(() => _busy = false);
        await _loadStatus();
      }
    }
  }

  Future<void> _check() => _perform('正在检查更新…', () async {
        final release = await _updater.check();
        if (!mounted) return;
        setState(() {
          _release = release;
          _notice = release['available'] == true
              ? '发现新版本，可以下载并验证。'
              : '当前已是此更新通道的最新版本。';
        });
      });
  Future<void> _stage() => _perform('正在下载并验证更新，当前版本可继续使用…', () async {
        final version = _release?['version'];
        if (version is! String) return;
        final status = await _updater.stage(version);
        if (!mounted) return;
        setState(() {
          _status = status;
          _notice = '更新已通过签名与完整性校验。你可以选择在退出后安装。';
        });
      });
  Future<void> _schedule(String action) async {
    final title = action == 'rollback'
        ? '退出后回滚到保留版本？'
        : action == 'recover'
            ? '退出后恢复更新前版本？'
            : '退出后安装已验证更新？';
    final confirm = await showDialog<bool>(
            context: context,
            builder: (dialogContext) => AlertDialog(
                  title: Text(title),
                  content: Text(action == 'rollback'
                      ? '回滚版本来自本机更新前的完整备份，会先校验备份完整性。请结束远程会话，再从退出菜单完全退出 NexoDesk。等待最多 10 分钟，不会强制结束会话。'
                      : '请先结束远程会话，再从退出菜单完全退出 NexoDesk。安装会等待当前应用自行退出，最多 10 分钟；不会强制结束会话。旧版将保留为可恢复备份。'),
                  actions: [
                    TextButton(
                        onPressed: () => Navigator.pop(dialogContext, false),
                        child: const Text('取消')),
                    FilledButton(
                        onPressed: () => Navigator.pop(dialogContext, true),
                        child: const Text('安排退出后执行'))
                  ],
                )) ??
        false;
    if (!confirm || !mounted) return;
    await _perform('正在验证并安排退出后执行…', () async {
      final status = await _updater.schedule(action);
      if (!mounted) return;
      setState(() {
        _status = status;
        _notice = '已安排。请结束远程会话并从退出菜单完全退出 NexoDesk；10 分钟内未退出会自动取消。完成后重新打开应用。';
      });
    });
  }

  String _stateLabel() {
    switch (_status?['status']) {
      case 'downloading':
        return '正在下载更新';
      case 'verifying':
        return '正在校验下载内容';
      case 'staged':
        return '更新已就绪，等待你安排安装';
      case 'waiting':
        return '正在等待你退出应用';
      case 'installed':
        return '上次更新或回滚已完成';
      case 'recovered':
        return '已恢复更新前版本';
      case 'recovery_required':
        return '上次替换中断，旧版备份仍保留';
      case 'failed':
        return '上次更新未完成';
      case 'cancelled':
        return '本次安装已取消';
      default:
        return '可手动检查新版本';
    }
  }

  @override
  Widget build(BuildContext context) {
    final waiting = _status?['status'] == 'waiting';
    final recovery = _status?['recovery_path'] is String &&
        (_status?['recovery_path'] as String).isNotEmpty;
    final staged = _status?['staged_version'] is String &&
        (_status?['staged_version'] as String).isNotEmpty;
    final canAct = !_busy && !waiting && !recovery;
    return Card(
        child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  const Row(children: [
                    Icon(Icons.system_update_alt_rounded),
                    SizedBox(width: 12),
                    Text('应用更新',
                        style: TextStyle(
                            fontSize: 20, fontWeight: FontWeight.w700))
                  ]),
                  const SizedBox(height: 12),
                  Text(
                      '当前版本：${_status?['current_version'] ?? '读取中…'}   ·   ${Platform.isMacOS ? 'Apple 芯片' : 'Windows x64'}'),
                  const SizedBox(height: 6),
                  Text(_stateLabel()),
                  if (_busy) ...[
                    const SizedBox(height: 12),
                    const LinearProgressIndicator(),
                    const SizedBox(height: 8),
                    Text(_activity)
                  ],
                  if (_release != null && _release?['available'] == true) ...[
                    const SizedBox(height: 16),
                    Text(
                        '新版本 ${_release!['version']} · ${((_release!['size'] as num? ?? 0) / 1048576).toStringAsFixed(1)} MB',
                        style: const TextStyle(fontWeight: FontWeight.w600)),
                    if ((_release!['release_notes'] as String? ?? '')
                        .isNotEmpty)
                      Padding(
                          padding: const EdgeInsets.only(top: 8),
                          child: Text(_release!['release_notes'] as String)),
                  ],
                  const SizedBox(height: 16),
                  Wrap(spacing: 12, runSpacing: 8, children: [
                    OutlinedButton.icon(
                        onPressed: _busy || waiting ? null : _check,
                        icon: const Icon(Icons.refresh),
                        label: const Text('检查更新')),
                    if (_release?['available'] == true)
                      FilledButton(
                          onPressed: canAct ? _stage : null,
                          child: const Text('下载并验证')),
                    if (staged)
                      FilledButton(
                          onPressed: canAct ? () => _schedule('install') : null,
                          child: Text('退出后安装 ${_status!['staged_version']}')),
                    if (_status?['can_rollback'] == true)
                      OutlinedButton(
                          onPressed:
                              canAct ? () => _schedule('rollback') : null,
                          child: Text('回滚到 ${_status!['backup_version']}')),
                    if (recovery)
                      FilledButton(
                          onPressed: !_busy && !waiting
                              ? () => _schedule('recover')
                              : null,
                          child: const Text('恢复更新前版本')),
                    if (waiting)
                      OutlinedButton(
                          onPressed: _busy
                              ? null
                              : () => _perform('正在取消…', () async {
                                    final status = await _updater.cancel();
                                    if (mounted)
                                      setState(() => _status = status);
                                  }),
                          child: const Text('取消本次安装')),
                  ]),
                  const SizedBox(height: 16),
                  Text('更新只接受签名有效的官方发布包。安装保留旧版，已有设备身份和本机设置保留。',
                      style: Theme.of(context).textTheme.bodySmall),
                  if (recovery)
                    Padding(
                        padding: const EdgeInsets.only(top: 12),
                        child: SelectableText(
                            '恢复备份位置：${_status!['recovery_path']}')),
                  if ((_status?['error'] as String? ?? '').isNotEmpty)
                    Padding(
                        padding: const EdgeInsets.only(top: 12),
                        child: Text(_status!['error'] as String)),
                  if (_notice.isNotEmpty)
                    Padding(
                        padding: const EdgeInsets.only(top: 12),
                        child: Text(_notice,
                            style: const TextStyle(color: Color(0xFF147D57)))),
                  if (_error.isNotEmpty)
                    Padding(
                        padding: const EdgeInsets.only(top: 12),
                        child: Text(_error,
                            style: TextStyle(
                                color: Theme.of(context).colorScheme.error))),
                ])));
  }
}
