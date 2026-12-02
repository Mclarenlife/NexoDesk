import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter_hbb/models/model.dart';
import 'package:flutter_hbb/models/platform_model.dart';

import 'remote_policy.dart';
import 'remote_preferences.dart';

Future<void> showNexoSessionSettings(BuildContext context, FFI ffi) =>
    showDialog<void>(
        context: context, builder: (_) => _SessionSettings(ffi: ffi));

class _SessionSettings extends StatefulWidget {
  final FFI ffi;
  const _SessionSettings({required this.ffi});
  @override
  State<_SessionSettings> createState() => _SessionSettingsState();
}

class _SessionSettingsState extends State<_SessionSettings> {
  FFI get ffi => widget.ffi;
  bool _busy = false;
  String _quality = '读取中…';
  String? _error;
  @override
  void initState() {
    super.initState();
    _readQuality();
  }

  Future<void> _readQuality() async {
    try {
      final quality =
          await bind.sessionGetImageQuality(sessionId: ffi.sessionId);
      final custom =
          await bind.sessionGetCustomImageQuality(sessionId: ffi.sessionId);
      final fps = await bind.sessionGetOption(
          sessionId: ffi.sessionId, arg: 'custom-fps');
      if (mounted) {
        setState(() => _quality =
            '${quality == 'custom' ? '自定义画质 ${custom?.isNotEmpty == true ? custom!.first : '—'}' : quality ?? '默认画质'} · ${fps?.isNotEmpty == true ? fps : '自动'} FPS 上限');
      }
    } catch (_) {
      if (mounted) setState(() => _quality = '暂时无法读取画质');
    }
  }

  Future<void> _run(Future<void> Function() operation) async {
    if (_busy || ffi.closed) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await operation();
      await _readQuality();
    } catch (_) {
      if (mounted) setState(() => _error = '设置未成功，请检查连接后重试');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Widget _toggle(String title, String option,
      {bool invert = false, bool enabled = true, String? subtitle}) {
    final value =
        bind.sessionGetToggleOptionSync(sessionId: ffi.sessionId, arg: option);
    return SwitchListTile(
      contentPadding: EdgeInsets.zero,
      title: Text(title),
      subtitle: subtitle == null
          ? null
          : Text(subtitle, style: const TextStyle(fontSize: 12)),
      value: invert ? !value : value,
      onChanged: _busy || !enabled
          ? null
          : (_) => _run(() async {
                await bind.sessionToggleOption(
                    sessionId: ffi.sessionId, value: option);
                if (option == 'show-quality-monitor') {
                  await ffi.qualityMonitorModel
                      .checkShowQualityMonitor(ffi.sessionId);
                }
              }),
    );
  }

  @override
  Widget build(BuildContext context) {
    final model = ffi.ffiModel;
    final canInput = model.keyboard && !model.viewOnly;
    final crossMac = Platform.isMacOS != (model.pi.platform == 'Mac OS');
    return AlertDialog(
        title: const Text('会话体验'),
        content: SizedBox(
          width: 560,
          child: SingleChildScrollView(
              child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                NexoConnectionMetrics(ffi: ffi),
                const Divider(height: 26),
                Text(_quality),
                const SizedBox(height: 8),
                Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: NexoQualityPreset.values
                        .where((p) => p != NexoQualityPreset.existing)
                        .map((p) => OutlinedButton(
                            onPressed: _busy
                                ? null
                                : () => _run(() => applyNexoPeerPreset(ffi, p)),
                            child: Text('${p.label} · ${p.fps} FPS')))
                        .toList()),
                const Padding(
                    padding: EdgeInsets.only(top: 8),
                    child: Text('画质和帧率按这台设备记住。大幅缩放或多屏会增加流量；清晰度仍可从显示菜单微调。',
                        style: TextStyle(fontSize: 12))),
                _toggle('显示实时连接指标', 'show-quality-monitor'),
                _toggle('剪贴板同步', 'disable-clipboard',
                    invert: true,
                    enabled:
                        canInput && model.permissions['clipboard'] != false,
                    subtitle: '文字与支持的图片格式共用开关；只读或被控端禁用时不可用。文件请使用文件传输窗口。'),
                _toggle('远程声音', 'disable-audio',
                    invert: true, enabled: model.permissions['audio'] != false),
                if (crossMac)
                  _toggle('交换 Control / Command', 'allow_swap_key',
                      enabled: canInput,
                      subtitle: 'Windows 与 Mac 跨系统操作时可切换；键盘模式沿用原生键盘菜单。'),
                _toggle('结束会话后锁定远端', 'lock-after-session-end',
                    enabled: canInput),
                Text(
                    '显示器：${model.pi.displays.length} 个。使用工具栏显示菜单切换屏幕、原始尺寸或自适应缩放（含 Retina / HiDPI）。',
                    style: const TextStyle(fontSize: 12)),
                const SizedBox(height: 8),
                const Text('短暂断网后自动重连，等待间隔最多 30 秒；手动关闭连接会停止重试。',
                    style: TextStyle(fontSize: 12)),
                if (_error != null)
                  Padding(
                      padding: const EdgeInsets.only(top: 8),
                      child: Text(_error!,
                          style: TextStyle(
                              color: Theme.of(context).colorScheme.error))),
              ])),
        ),
        actions: [
          TextButton(
              onPressed: () => Navigator.pop(context), child: const Text('完成'))
        ]);
  }
}

/// Uses engine telemetry, never estimates a successful direct connection.
class NexoConnectionMetrics extends StatelessWidget {
  final FFI ffi;
  const NexoConnectionMetrics({super.key, required this.ffi});
  @override
  Widget build(BuildContext context) => AnimatedBuilder(
        animation: Listenable.merge([ffi.ffiModel, ffi.qualityMonitorModel]),
        builder: (_, __) {
          final data = ffi.qualityMonitorModel.data;
          final direct = ffi.ffiModel.direct;
          final route = direct == null
              ? '正在协商'
              : direct
                  ? '直连'
                  : '中继';
          final transport = ffi.ffiModel.cachedPeerData.streamType;
          String metric(String? v, [String unit = '']) =>
              v == null || v.isEmpty ? '等待采样' : '$v$unit';
          return Wrap(spacing: 18, runSpacing: 8, children: [
            Text('连接：$route${transport.isEmpty ? '' : ' · $transport'}'),
            Text('延迟：${metric(data.delay, ' ms')}'),
            Text('FPS：${metric(data.fps)}'),
            Text('接收速率：${metric(data.speed)}'),
            Text('编码目标码率：${metric(data.targetBitrate, ' Kb/s')}'),
            Text('编码：${metric(data.codecFormat)}'),
          ]);
        },
      );
}
