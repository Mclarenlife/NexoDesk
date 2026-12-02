import 'dart:convert';
import 'dart:io';

/// One atomic file per completed job avoids lost history when several session
/// windows write at the same time. No authentication or device secrets are stored.
class NexoTransferRecord {
  final String key, peer, session, name, direction, status, error;
  final int jobId, bytes, time;
  const NexoTransferRecord(
      {required this.key,
      required this.peer,
      required this.session,
      required this.name,
      required this.direction,
      required this.status,
      required this.error,
      required this.jobId,
      required this.bytes,
      required this.time});

  Map<String, Object> toJson() => {
        'version': 1,
        'key': key,
        'peer': peer,
        'session': session,
        'name': name,
        'direction': direction,
        'status': status,
        'error': error,
        'jobId': jobId,
        'bytes': bytes,
        'time': time
      };

  static NexoTransferRecord? fromJson(dynamic json) {
    if (json is! Map ||
        json['version'] != 1 ||
        !['key', 'peer', 'session', 'name', 'direction', 'status', 'error']
            .every((key) => json[key] is String) ||
        !['jobId', 'bytes', 'time'].every((key) => json[key] is int)) {
      return null;
    }
    if (!['完成', '失败', '已跳过', '已取消'].contains(json['status']) ||
        (json['bytes'] as int) < 0) return null;
    return NexoTransferRecord(
        key: json['key'],
        peer: json['peer'],
        session: json['session'],
        name: json['name'],
        direction: json['direction'],
        status: json['status'],
        error: json['error'],
        jobId: json['jobId'],
        bytes: json['bytes'],
        time: json['time']);
  }
}

class NexoTransferHistoryStore {
  final Directory directory;
  final int maxRecords;
  Future<void> _writes = Future.value();
  NexoTransferHistoryStore(this.directory, {this.maxRecords = 200});

  String _fileKey(String value) =>
      base64Url.encode(utf8.encode(value)).replaceAll('=', '');
  String _prefix(String peer) => '${_fileKey(peer)}_';

  Future<List<(File, NexoTransferRecord)>> _entries(String peer) async {
    if (!await directory.exists()) return [];
    final entries = <(File, NexoTransferRecord)>[];
    await for (final entity in directory.list(followLinks: false)) {
      if (entity is! File) continue;
      final name = entity.uri.pathSegments.last;
      if (!name.startsWith(_prefix(peer)) || !name.endsWith('.json')) continue;
      try {
        if (await entity.length() > 32768) continue;
        final value = NexoTransferRecord.fromJson(
            jsonDecode(await entity.readAsString()));
        if (value != null && value.peer == peer) entries.add((entity, value));
      } on FileSystemException {
        /* Concurrent window cleanup. */
      } on FormatException {/* Keep operating if a record was corrupted. */}
    }
    entries.sort((a, b) => b.$2.time.compareTo(a.$2.time));
    return entries;
  }

  Future<List<NexoTransferRecord>> read(String peer) async {
    await _writes;
    return (await _entries(peer)).take(maxRecords).map((e) => e.$2).toList();
  }

  Future<void> add(NexoTransferRecord record) {
    final operation = _writes.then((_) async {
      await directory.create(recursive: true);
      final filename = '${_prefix(record.peer)}${_fileKey(record.key)}.json';
      final target =
          File('${directory.path}${Platform.pathSeparator}$filename');
      final temporary = File('${target.path}.$pid.tmp');
      await temporary.writeAsString(jsonEncode(record.toJson()), flush: true);
      await temporary.rename(target.path);
      final entries = await _entries(record.peer);
      for (final stale in entries.skip(maxRecords)) {
        try {
          await stale.$1.delete();
        } on FileSystemException {/* Another window pruned it. */}
      }
    });
    _writes = operation.catchError((Object _) {});
    return operation;
  }

  Future<void> clear(String peer) async {
    await _writes;
    if (!await directory.exists()) return;
    await for (final entry in directory.list(followLinks: false)) {
      if (entry is! File) continue;
      final name = entry.uri.pathSegments.last;
      if (!name.startsWith(_prefix(peer)) || !name.endsWith('.json')) continue;
      try {
        await entry.delete();
      } on FileSystemException {/* Already removed. */}
    }
  }
}
