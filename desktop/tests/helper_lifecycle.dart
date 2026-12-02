// Run against the disposable Go testdata/lifecycle-fixture, never a real helper.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../overlays/flutter/lib/nexodesk/helper.dart';

class TestHelper extends NexoHelper {
  final String fixture;
  TestHelper(this.fixture);
  @override
  String get executable => fixture;
  @override
  List<Duration> get restartDelays => const [
        Duration(milliseconds: 30),
        Duration(milliseconds: 40),
        Duration(milliseconds: 50)
      ];
  @override
  Duration get healthyWindow => const Duration(milliseconds: 300);
}

Future<void> until(bool Function() check, String message) async {
  for (var i = 0; i < 250; i++) {
    if (check()) return;
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
  throw StateError(message);
}

Future<void> main(List<String> args) async {
  if (args.length != 1)
    throw ArgumentError('Pass the isolated lifecycle-fixture executable path');
  final executable = File(args.single).absolute.path;
  final log = File(
      '${File(executable).parent.path}${Platform.pathSeparator}launches.jsonl');
  List<Map<String, dynamic>> records() => !log.existsSync()
      ? []
      : log
          .readAsLinesSync()
          .where((v) => v.isNotEmpty)
          .map((v) => Map<String, dynamic>.from(jsonDecode(v) as Map))
          .toList();
  int count(String id) => records().where((r) => r['id'] == id).length;
  if (log.existsSync())
    throw StateError('Fixture directory must be new for every test');

  var helper = TestHelper(executable);
  try {
    await Future.wait(List.generate(20, (_) => helper.startAgent('555555555')));
    await until(
        () => count('555555555') == 1, 'Concurrent starts did not launch once');
    await Future.wait([
      helper.stopAgent(),
      ...List.generate(10, (_) => helper.startAgent('555555555'))
    ]);
    await until(() => count('555555555') == 2,
        'Stop/restart did not produce one replacement');
    final pending = helper.startAgent('666666666');
    helper.dispose();
    await pending;
    await helper.stopAgent();
    if (count('666666666') != 0)
      throw StateError('Dispose allowed queued start');
    print('PASS: concurrent starts, stop/restart, and queued dispose');

    helper = TestHelper(executable);
    var recovery = '';
    helper.onUnexpectedExit = (m) => recovery = m;
    await helper.startAgent('123456789');
    await until(
        () => recovery.contains('连续重试失败'), 'Backoff budget was not exhausted');
    await Future<void>.delayed(const Duration(milliseconds: 250));
    if (count('123456789') != 4)
      throw StateError('Restart budget was not bounded');
    if (records()
        .where((r) => r['id'] == '123456789')
        .any((r) => r['id'] != '123456789'))
      throw StateError('Identity changed during recovery');
    helper.dispose();
    await helper.stopAgent();
    print('PASS: unexpected exits use bounded recovery with the same identity');

    helper = TestHelper(executable);
    recovery = '';
    helper.onUnexpectedExit = (m) => recovery = m;
    await helper.startAgent('333333333');
    await until(
        () => recovery.contains('已停止自动重试'), 'Revocation was not surfaced');
    await Future<void>.delayed(const Duration(milliseconds: 250));
    if (count('333333333') != 1) throw StateError('Revoked helper restarted');
    helper.dispose();
    await helper.stopAgent();
    print('PASS: revoked identity stops recovery');

    helper = TestHelper(executable);
    var recovered = false;
    helper.onRecovered = () => recovered = true;
    await helper.startAgent('444444444');
    await until(() => recovered, 'Stable replacement did not report recovery');
    if (count('444444444') != 2)
      throw StateError('Recovered helper count incorrect');
    helper.dispose();
    await helper.stopAgent();
    print('PASS: stable recovery notifies the GUI');

    helper = TestHelper(executable);
    final retry = Completer<void>();
    helper.onUnexpectedExit = (_) {
      if (!retry.isCompleted) retry.complete();
    };
    final before = count('123456789');
    await helper.startAgent('123456789');
    await retry.future;
    await helper.stopAgent();
    await Future<void>.delayed(const Duration(milliseconds: 250));
    if (count('123456789') != before + 1)
      throw StateError('Intentional stop left a pending recovery timer');
    print('PASS: intentional stop cancels pending backoff');
  } finally {
    helper.dispose();
    await helper.stopAgent();
  }
}
