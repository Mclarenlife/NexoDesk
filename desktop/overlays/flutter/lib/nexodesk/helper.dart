import 'dart:async';
import 'dart:convert';
import 'dart:io';

class NexoHelperException implements Exception {
  final String message;
  const NexoHelperException(this.message);
  @override
  String toString() => message;
}

/// The packaged helper is a child of the GUI, never a user-installed second app.
/// Windows builds use the windowsgui subsystem, so no terminal appears.
class NexoHelper {
  Process? _agent;
  String? _agentId;
  bool _disposed = false;
  Future<void> _agentOperation = Future<void>.value();
  void Function(String)? onUnexpectedExit;

  String get executable {
    final directory = File(Platform.resolvedExecutable).parent.path;
    return '$directory${Platform.pathSeparator}nexodesk-helper${Platform.isWindows ? '.exe' : ''}';
  }

  Future<Map<String, dynamic>> status() => _run('--status');

  Future<Map<String, dynamic>> bootstrap(
      {String? password, String? name, String? rustdeskId}) {
    return _run('--bootstrap', {
      if (password != null) 'password': password,
      if (name != null) 'name': name,
      if (rustdeskId != null) 'rustdesk_id': rustdeskId,
    });
  }

  Future<Map<String, dynamic>> _run(String mode,
      [Map<String, dynamic>? payload]) async {
    if (_disposed) throw const NexoHelperException('本机服务已关闭。');
    if (!await File(executable).exists()) {
      throw const NexoHelperException('安装包缺少本机组件，请完整解压或重新安装 NexoDesk。');
    }
    Process? process;
    try {
      process = await Process.start(executable, [mode], runInShell: false);
      final output = _readLimited(process.stdout);
      final stderr = process.stderr.drain<void>();
      final completion =
          Future.wait<dynamic>([process.exitCode, output, stderr]);
      if (payload != null) process.stdin.write(jsonEncode(payload));
      await process.stdin.flush();
      await process.stdin.close();
      final values = await completion.timeout(const Duration(seconds: 40));
      final exitCode = values[0] as int;
      final text = values[1] as String;
      Map<String, dynamic> result;
      try {
        result = Map<String, dynamic>.from(jsonDecode(text.trim()) as Map);
      } catch (_) {
        throw const NexoHelperException('本机组件返回了无法识别的结果，请重新打开应用。');
      }
      if (exitCode != 0) {
        throw NexoHelperException(result['error'] is String
            ? result['error'] as String
            : '本机绑定未完成，请重新登录后重试。');
      }
      return result;
    } on TimeoutException {
      process?.kill();
      throw const NexoHelperException('本机绑定超时，请检查网络后重试。');
    } on ProcessException {
      throw const NexoHelperException('无法启动本机组件，请确认安装包完整且允许运行。');
    } on NexoHelperException {
      process?.kill();
      rethrow;
    }
  }

  Future<String> _readLimited(Stream<List<int>> stream) async {
    final bytes = <int>[];
    await for (final chunk in stream) {
      if (bytes.length + chunk.length > 65536) {
        throw const NexoHelperException('本机组件响应异常。');
      }
      bytes.addAll(chunk);
    }
    return utf8.decode(bytes);
  }

  Future<void> _serializeAgent(Future<void> Function() operation) {
    final result = _agentOperation.then((_) => operation());
    // A failed operation is reported to its caller, but cannot poison later
    // restart/stop requests in the queue.
    _agentOperation = result.catchError((Object _) {});
    return result;
  }

  Future<void> startAgent(String rustdeskId) =>
      _serializeAgent(() => _startAgent(rustdeskId));

  Future<void> _startAgent(String rustdeskId) async {
    if (_disposed) return;
    if (_agent != null && _agentId == rustdeskId) return;
    await _stopAgent();
    if (_disposed) return;
    if (!await File(executable).exists()) {
      throw const NexoHelperException('安装包缺少本机组件。');
    }
    if (_disposed) return;
    try {
      final process = await Process.start(
          executable,
          [
            '--agent',
            '--rustdesk-id',
            rustdeskId,
            '--parent-pid',
            pid.toString()
          ],
          runInShell: false);
      if (_disposed) {
        process.kill();
        return;
      }
      _agent = process;
      _agentId = rustdeskId;
      await process.stdin.close();
      // Never forward helper output: it is an implementation detail, and could
      // contain local paths. Credentials are sent only through bootstrap stdin.
      unawaited(process.stdout.drain<void>());
      unawaited(process.stderr.drain<void>());
      unawaited(process.exitCode.then((_) {
        if (identical(_agent, process)) {
          _agent = null;
          _agentId = null;
          if (!_disposed) onUnexpectedExit?.call('本机管理连接已停止，请点击“重连本机”重试。');
        }
      }));
    } on ProcessException {
      throw const NexoHelperException('无法启动本机管理连接。');
    }
  }

  Future<void> stopAgent() => _serializeAgent(_stopAgent);

  Future<void> _stopAgent() async {
    final process = _agent;
    _agent = null;
    _agentId = null;
    if (process == null) return;
    process.kill();
    try {
      await process.exitCode.timeout(const Duration(seconds: 3));
    } on TimeoutException {
      process.kill(ProcessSignal.sigkill);
    }
  }

  void dispose() {
    _disposed = true;
    onUnexpectedExit = null;
    unawaited(stopAgent());
  }
}
