// Run with the bundled dart executable. These tests do not load a native DLL.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../overlays/flutter/lib/nexodesk/remote_policy.dart';
import '../overlays/flutter/lib/nexodesk/transfer_history_store.dart';
import '../overlays/flutter/lib/nexodesk/transfer_retry.dart';

void expect(bool condition, String reason) {
  if (!condition) throw StateError(reason);
}

class MemoryPeer implements NexoPeerSettings {
  String marker = '';
  final writes = <String>[];
  bool failFps = false;
  @override
  Future<String> readMarker() async => marker;
  @override
  Future<void> writeMarker(String value) async {
    marker = value;
    writes.add('marker:$value');
  }

  @override
  Future<void> setQuality(int quality) async => writes.add('quality:$quality');
  @override
  Future<void> setFps(int fps) async {
    if (failFps) throw StateError('disconnected');
    writes.add('fps:$fps');
  }
}

Future<void> main() async {
  final peer = MemoryPeer();
  await initializeNexoPreset(peer, NexoQualityPreset.office);
  expect(peer.writes.join(',') == 'quality:35,fps:10,marker:office',
      'office sends actual quality and FPS before persisting');
  await initializeNexoPreset(peer, NexoQualityPreset.detail);
  expect(peer.writes.length == 3,
      'reconnection must preserve existing per-device settings');
  await applyNexoPreset(peer, NexoQualityPreset.balanced);
  expect(peer.writes.last == 'marker:balanced',
      'explicit user changes are persisted');
  final failedPeer = MemoryPeer()..failFps = true;
  try {
    await initializeNexoPreset(failedPeer, NexoQualityPreset.office);
  } catch (_) {}
  expect(failedPeer.marker.isEmpty,
      'a disconnected update cannot be marked initialized');
  failedPeer.failFps = false;
  await initializeNexoPreset(failedPeer, NexoQualityPreset.office);
  expect(failedPeer.marker == 'office',
      'reconnect retries incomplete initialization');
  final retained = MemoryPeer();
  await initializeNexoPreset(retained, NexoQualityPreset.existing);
  expect(retained.writes.join(',') == 'marker:existing',
      'retain mode leaves native quality untouched');

  var delay = 1;
  for (var i = 0; i < 100; i++) delay = nexoReconnectDelay(delay);
  expect(delay == 30,
      'network outage retries remain bounded instead of overflowing');
  expect(
      nexoTransferFraction(120, 100) == 1 && nexoTransferFraction(-1, 10) == 0,
      'stale resume totals cannot break progress widgets');
  expect(nexoTransferEta(10, 110, 25) == '约 4 秒',
      'ETA uses the actual remaining bytes');
  expect(
      nexoTransferEta(0, 100, double.nan).isEmpty &&
          nexoTransferEta(0, 100, 0).isEmpty,
      'no fictitious ETA without throughput');

  final retries = NexoTransferRetryActions();
  final gate = Completer<void>();
  var sends = 0;
  retries.remember(7, () async {
    sends++;
    await gate.future;
  });
  final pending = retries.retry(7);
  expect(!await retries.retry(7),
      'double-click must not create duplicate transfer jobs');
  gate.complete();
  expect(await pending && sends == 1 && !retries.contains(7),
      'successful retry consumes its old descriptor');
  retries.remember(8, () async {
    throw StateError('offline');
  });
  try {
    await retries.retry(8);
  } catch (_) {}
  expect(retries.contains(8), 'failed retry is available after reconnect');
  retries.clear();
  expect(!await retries.retry(8),
      'closed session cannot replay old transfer callbacks');

  final temp =
      await Directory.systemTemp.createTemp('nexo-transfer-history-test-');
  try {
    final store = NexoTransferHistoryStore(temp, maxRecords: 3);
    NexoTransferRecord record(int index, {String peer = '123456789'}) =>
        NexoTransferRecord(
            key: 'window-$index',
            peer: peer,
            session: 'window',
            name: '文档-$index.txt',
            direction: '发送',
            status: '完成',
            error: '',
            jobId: index,
            bytes: index,
            time: 1000 + index);
    await Future.wait(List.generate(6, (i) => store.add(record(i))));
    final reopened = NexoTransferHistoryStore(temp, maxRecords: 3);
    final history = await reopened.read('123456789');
    expect(history.map((r) => r.jobId).join(',') == '5,4,3',
        'durable bounded newest-first history survives reopening');
    await store.add(record(6, peer: '../another/device'));
    expect((await store.read('../another/device')).length == 1,
        'peer identifiers cannot escape the history directory');
    final invalid = File(
        '${temp.path}/${base64Url.encode(utf8.encode('123456789')).replaceAll('=', '')}_bad.json');
    await invalid.writeAsString('{not-json');
    expect((await reopened.read('123456789')).length == 3,
        'corruption cannot hide valid records');
    await reopened.clear('123456789');
    expect((await reopened.read('123456789')).isEmpty,
        'clear only removes the selected peer history');
    expect((await store.read('../another/device')).length == 1,
        'other peers retain their history');
    final fields = record(1).toJson();
    expect(!fields.containsKey('password') && !fields.containsKey('path'),
        'record schema contains no authentication or source paths');
  } finally {
    await temp.delete(recursive: true);
  }
  print('Remote experience policy, retry and durable history tests passed.');
}
