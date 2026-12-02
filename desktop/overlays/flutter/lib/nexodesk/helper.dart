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
  String? _desiredId;
  int _generation = 0;
  int _restartAttempt = 0;
  Timer? _restartTimer;
  Timer? _healthyTimer;
  bool _disposed = false;
  Future<void> _agentOperation = Future<void>.value();
  void Function(String)? onUnexpectedExit;
  void Function()? onRecovered;

  List<Duration> get restartDelays => const [
        Duration(seconds: 2),
        Duration(seconds: 4),
        Duration(seconds: 8),
        Duration(seconds: 16),
        Duration(seconds: 30),
      ];
  Duration get healthyWindow => const Duration(seconds: 60);

  String get executable {
    final directory = File(Platform.resolvedExecutable).parent.path;
    return '$directory${Platform.pathSeparator}nexodesk-helper${Platform.isWindows ? '.exe' : ''}';
  }

  Future<Map<String, dynamic>> status() => _run('--status');

  Future<Map<String, dynamic>> preferences() =>
      _run('--preferences', {'action': 'get'});

  Future<Map<String, dynamic>> updatePreferences(
      {bool? autostart,
      bool? powerEnabled,
      bool? wolEnabled,
      List<String>? wolBroadcasts}) async {
    final result = await _run('--preferences', {
      'action': 'set',
      if (autostart != null) 'autostart': autostart,
      if (powerEnabled != null) 'power_enabled': powerEnabled,
      if (wolEnabled != null) 'wol_enabled': wolEnabled,
      if (wolBroadcasts != null) 'wol_broadcasts': wolBroadcasts,
    });
    // Existing local identity stays intact. Restart only this GUI's helper so
    // changed authorizations take effect without waiting for the next login.
    final id = _desiredId;
    final generation = _generation;
    if (id != null &&
        (powerEnabled != null || wolEnabled != null || wolBroadcasts != null)) {
      await _serializeAgent(() async {
        if (!_wanted(id, generation)) return;
        _cancelRecovery();
        _restartAttempt = 0;
        await _startAgent(id, generation);
      });
    }
    return result;
  }

  Future<String?> readTrustedToken() async {
    final result = await _run('--trust-token', {'action': 'read'});
    final token = result['token'];
    return token is String && token.isNotEmpty ? token : null;
  }

  Future<void> saveTrustedToken(String token) async {
    await _run('--trust-token', {'action': 'write', 'token': token});
  }

  Future<void> deleteTrustedToken() async {
    await _run('--trust-token', {'action': 'delete'});
  }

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

  Future<void> startAgent(String rustdeskId) {
    if (_disposed) return Future<void>.value();
    if (_agent != null && _agentId == rustdeskId && _desiredId == rustdeskId) {
      return _agentOperation;
    }
    _cancelRecovery();
    _restartAttempt = 0;
    _desiredId = rustdeskId;
    final generation = ++_generation;
    return _serializeAgent(() => _startAgent(rustdeskId, generation));
  }

  bool _wanted(String id, int generation) =>
      !_disposed && _desiredId == id && _generation == generation;

  void _cancelRecovery() {
    _restartTimer?.cancel();
    _restartTimer = null;
    _healthyTimer?.cancel();
    _healthyTimer = null;
  }

  Future<void> _startAgent(String rustdeskId, int generation) async {
    if (!_wanted(rustdeskId, generation)) return;
    await _stopAgent();
    if (!_wanted(rustdeskId, generation)) return;
    if (!await File(executable).exists()) {
      throw const NexoHelperException('安装包缺少本机组件。');
    }
    if (!_wanted(rustdeskId, generation)) return;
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
      if (!_wanted(rustdeskId, generation)) {
        process.kill();
        return;
      }
      _agent = process;
      _agentId = rustdeskId;
      await process.stdin.close();
      // Read only a bounded public status; never forward helper diagnostics.
      final output = _agentPublicStatus(process.stdout);
      final diagnostics =
          process.stderr.drain<void>().catchError((Object _) {});
      _healthyTimer = Timer(healthyWindow, () {
        if (identical(_agent, process) && _wanted(rustdeskId, generation)) {
          final recovered = _restartAttempt > 0;
          _restartAttempt = 0;
          if (recovered) onRecovered?.call();
        }
      });
      unawaited(Future.wait<dynamic>([process.exitCode, output, diagnostics])
          .then((values) => _serializeAgent(() async {
                if (!identical(_agent, process)) return;
                _agent = null;
                _agentId = null;
                _healthyTimer?.cancel();
                if (!_wanted(rustdeskId, generation)) return;
                if (values[0] == 3 ||
                    values[1] == 'rebind_required' ||
                    values[1] == 'not_enrolled') {
                  _desiredId = null;
                  ++_generation;
                  _cancelRecovery();
                  onUnexpectedExit?.call('本机设备凭证已失效或被撤销，已停止自动重试。请核对绑定后重新登录。');
                  return;
                }
                _scheduleRecovery(rustdeskId, generation);
              }))
          .catchError((Object _) {}));
    } on ProcessException {
      throw const NexoHelperException('无法启动本机管理连接。');
    }
  }

  Future<String?> _agentPublicStatus(Stream<List<int>> stream) async {
    try {
      final text = await _readLimited(stream);
      final result = jsonDecode(text.trim());
      return result is Map && result['status'] is String
          ? result['status'] as String
          : null;
    } catch (_) {
      return null;
    }
  }

  void _scheduleRecovery(String id, int generation) {
    if (!_wanted(id, generation)) return;
    _restartTimer?.cancel();
    if (_restartAttempt >= restartDelays.length) {
      _restartTimer = null;
      onUnexpectedExit?.call('本机管理连接连续重试失败，已暂停自动重试。网络恢复后请点击“重连本机”。');
      return;
    }
    final delay = restartDelays[_restartAttempt++];
    onUnexpectedExit?.call(
        '本机管理连接中断，将在 ${delay.inSeconds} 秒后自动重试（$_restartAttempt/${restartDelays.length}）。');
    _restartTimer = Timer(delay, () {
      _restartTimer = null;
      unawaited(_serializeAgent(() => _startAgent(id, generation))
          .catchError((Object _) => _scheduleRecovery(id, generation)));
    });
  }

  Future<void> stopAgent() {
    _desiredId = null;
    ++_generation;
    _cancelRecovery();
    return _serializeAgent(_stopAgent);
  }

  Future<void> _stopAgent() async {
    final process = _agent;
    _agent = null;
    _agentId = null;
    _healthyTimer?.cancel();
    _healthyTimer = null;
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
    onRecovered = null;
    unawaited(stopAgent());
  }
}
