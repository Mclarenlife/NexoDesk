import 'dart:async';
import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_hbb/common.dart';
import 'package:flutter_hbb/models/file_model.dart';
import 'package:get/get.dart';
import 'package:path_provider/path_provider.dart';

import 'remote_policy.dart';
import 'transfer_history_store.dart';

class NexoTransferPane extends StatefulWidget {
  final String peerId;
  final JobController controller;
  final Widget child;
  const NexoTransferPane(
      {super.key,
      required this.peerId,
      required this.controller,
      required this.child});
  @override
  State<NexoTransferPane> createState() => _NexoTransferPaneState();
}

class _NexoTransferPaneState extends State<NexoTransferPane> {
  final _captured = <int>{};
  final _session = '${DateTime.now().microsecondsSinceEpoch}-$pid';
  late final Worker _worker;
  NexoTransferHistoryStore? _store;
  String? _storageError;
  @override
  void initState() {
    super.initState();
    _worker = ever(widget.controller.jobTable, (_) => _capture());
    _initialize();
  }

  Future<void> _initialize() async {
    try {
      final directory = await getApplicationSupportDirectory();
      _store = NexoTransferHistoryStore(
          Directory('${directory.path}/nexodesk-transfer-history'));
      _capture();
    } catch (_) {
      if (mounted) setState(() => _storageError = '无法保存本地传输记录');
    }
  }

  void _capture() {
    final store = _store;
    if (store == null) return;
    for (final job in widget.controller.jobTable) {
      if (job.type != JobType.transfer ||
          (job.state != JobState.done && job.state != JobState.error) ||
          !_captured.add(job.id)) continue;
      final status = job.err == 'cancel'
          ? '已取消'
          : job.err == 'skipped'
              ? '已跳过'
              : job.state == JobState.error
                  ? '失败'
                  : '完成';
      // No replay paths or credentials are stored. Native error text can contain
      // a path; it stays in this local, bounded diagnostic history.
      final name = job.fileName.split(RegExp(r'[/\\]')).last;
      unawaited(store
          .add(NexoTransferRecord(
              key: '$_session-${job.id}',
              peer: widget.peerId,
              session: _session,
              name: name,
              direction: job.isRemoteToLocal ? '接收' : '发送',
              status: status,
              error:
                  job.err.length > 1000 ? job.err.substring(0, 1000) : job.err,
              jobId: job.id,
              bytes: job.totalSize < 0 ? 0 : job.totalSize,
              time: DateTime.now().millisecondsSinceEpoch))
          .catchError((Object _) {
        if (mounted) setState(() => _storageError = '部分传输记录未能保存');
      }));
    }
  }

  @override
  void dispose() {
    _capture();
    _worker.dispose();
    super.dispose();
  }

  Future<void> _history() async {
    final store = _store;
    if (store == null) return;
    await showDialog<void>(
        context: context,
        builder: (context) =>
            _TransferHistoryDialog(store: store, peer: widget.peerId));
  }

  @override
  Widget build(BuildContext context) => Column(children: [
        Padding(
            padding: const EdgeInsets.only(top: 8, right: 16),
            child: Row(children: [
              const Expanded(
                  child: Padding(
                      padding: EdgeInsets.only(left: 12), child: Text('传输任务'))),
              TextButton.icon(
                  onPressed: _history,
                  icon: const Icon(Icons.history, size: 18),
                  label: const Text('历史')),
            ])),
        if (_storageError != null)
          Text(_storageError!, style: const TextStyle(fontSize: 12)),
        const Padding(
            padding: EdgeInsets.symmetric(horizontal: 12),
            child: Text('同名文件会先询问；“应用到全部”仅影响本次选择的批次。中断任务可在重连后继续。',
                style: TextStyle(fontSize: 11))),
        Expanded(child: widget.child),
      ]);
}

class _TransferHistoryDialog extends StatefulWidget {
  final NexoTransferHistoryStore store;
  final String peer;
  const _TransferHistoryDialog({required this.store, required this.peer});
  @override
  State<_TransferHistoryDialog> createState() => _TransferHistoryDialogState();
}

class _TransferHistoryDialogState extends State<_TransferHistoryDialog> {
  late Future<List<NexoTransferRecord>> _records =
      widget.store.read(widget.peer);
  @override
  Widget build(BuildContext context) => AlertDialog(
          title: const Text('传输历史'),
          content: SizedBox(
              width: 620,
              height: 380,
              child: FutureBuilder<List<NexoTransferRecord>>(
                  future: _records,
                  builder: (_, snapshot) {
                    if (snapshot.hasError) {
                      return const Center(child: Text('读取记录失败'));
                    }
                    if (!snapshot.hasData) {
                      return const Center(child: CircularProgressIndicator());
                    }
                    final records = snapshot.data!;
                    if (records.isEmpty) {
                      return const Center(child: Text('暂无历史记录'));
                    }
                    return ListView.builder(
                        itemCount: records.length,
                        itemBuilder: (_, index) {
                          final record = records[index];
                          final time =
                              DateTime.fromMillisecondsSinceEpoch(record.time)
                                  .toLocal()
                                  .toString()
                                  .split('.')
                                  .first;
                          return ListTile(
                              dense: true,
                              leading: Icon(record.status == '失败'
                                  ? Icons.error_outline
                                  : Icons.insert_drive_file_outlined),
                              title: Text(
                                  '${record.direction} · ${record.name}',
                                  maxLines: 2,
                                  overflow: TextOverflow.ellipsis),
                              subtitle: Text(
                                  '$time · ${record.status} · ${readableFileSize(record.bytes.toDouble())}${record.status == '失败' ? '\n${record.error}' : ''}'),
                              isThreeLine: record.status == '失败');
                        });
                  })),
          actions: [
            TextButton(
                onPressed: () async {
                  try {
                    await widget.store.clear(widget.peer);
                    if (mounted) {
                      setState(() => _records = widget.store.read(widget.peer));
                    }
                  } catch (_) {
                    if (context.mounted) {
                      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                          const SnackBar(content: Text('清空记录失败，请稍后重试')));
                    }
                  }
                },
                child: const Text('清空此设备记录')),
            TextButton(
                onPressed: () => Navigator.pop(context),
                child: const Text('关闭')),
          ]);
}

Widget nexoTransferEstimate(JobProgress job) {
  if (job.state != JobState.inProgress || job.type != JobType.transfer) {
    return const SizedBox.shrink();
  }
  final eta = nexoTransferEta(job.finishedSize, job.totalSize, job.speed);
  return eta.isEmpty
      ? const SizedBox.shrink()
      : Text('剩余 $eta', style: const TextStyle(fontSize: 11));
}

Future<void> retryNexoTransfer(
    BuildContext context, JobController controller, int id) async {
  try {
    final retried = await controller.nexoRetries.retry(id);
    if (retried && context.mounted) {
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          const SnackBar(content: Text('已按原始路径重新创建传输，同名文件仍会询问')));
    }
    controller.jobTable.refresh();
  } catch (_) {
    if (context.mounted) {
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(const SnackBar(content: Text('重试失败，请检查源文件和连接后重试')));
    }
  }
}
