import 'package:flutter/material.dart';
import 'package:flutter_hbb/models/model.dart';
import 'package:flutter_hbb/models/platform_model.dart';

import 'remote_policy.dart';

const nexoUploadLimitOption = 'nexo-upload-limit-kib';
const _defaultPresetKey = 'nexo-default-preset-v1';
const _peerPresetKey = 'nexo-preset-v1';

class _NativePeerSettings implements NexoPeerSettings {
  final FFI ffi;
  _NativePeerSettings(this.ffi);
  @override
  Future<String> readMarker() async =>
      await bind.sessionGetFlutterOption(
          sessionId: ffi.sessionId, k: _peerPresetKey) ??
      '';
  @override
  Future<void> writeMarker(String marker) => bind.sessionSetFlutterOption(
      sessionId: ffi.sessionId, k: _peerPresetKey, v: marker);
  @override
  Future<void> setQuality(int quality) => bind.sessionSetCustomImageQuality(
      sessionId: ffi.sessionId, value: quality);
  @override
  Future<void> setFps(int fps) =>
      bind.sessionSetCustomFps(sessionId: ffi.sessionId, fps: fps);
}

Future<void> applyNexoPeerPreset(FFI ffi, NexoQualityPreset preset) =>
    applyNexoPreset(_NativePeerSettings(ffi), preset);

final _initializingPeers = <String>{};
Future<void> initializeNexoPeerPreferences(FFI ffi) async {
  if (ffi.closed ||
      ffi.connType != ConnType.defaultConn ||
      !_initializingPeers.add(ffi.id)) return;
  try {
    final preset = NexoQualityPresetValues.parse(
        bind.mainGetLocalOption(key: _defaultPresetKey));
    await initializeNexoPreset(_NativePeerSettings(ffi), preset);
  } catch (error) {
    debugPrint(
        'NexoDesk: could not initialize peer display preferences: $error');
  } finally {
    _initializingPeers.remove(ffi.id);
  }
}

/// Reusable on the NexoDesk home page. No session is required.
class NexoRemotePreferencesCard extends StatefulWidget {
  const NexoRemotePreferencesCard({super.key});
  @override
  State<NexoRemotePreferencesCard> createState() =>
      _NexoRemotePreferencesCardState();
}

class _NexoRemotePreferencesCardState extends State<NexoRemotePreferencesCard> {
  NexoQualityPreset _preset = NexoQualityPreset.office;
  int _limit = 0;
  bool _loading = true;
  bool _saving = false;
  String? _message;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final limit = await bind.mainGetOption(key: nexoUploadLimitOption);
      if (!mounted) return;
      setState(() {
        _preset = NexoQualityPresetValues.parse(
            bind.mainGetLocalOption(key: _defaultPresetKey));
        final parsed = int.tryParse(limit) ?? 0;
        _limit = [0, 64, 128, 256, 512, 1024].contains(parsed) ? parsed : 0;
        _loading = false;
      });
    } catch (_) {
      if (mounted) {
        setState(() {
          _loading = false;
          _message = '读取设置失败，请稍后重试';
        });
      }
    }
  }

  Future<void> _save() async {
    setState(() {
      _saving = true;
      _message = null;
    });
    try {
      await bind.mainSetLocalOption(
          key: _defaultPresetKey, value: _preset.name);
      await bind.mainSetOption(key: nexoUploadLimitOption, value: '$_limit');
      if (mounted) setState(() => _message = '已保存。已连接过的设备保留各自的画质设置。');
    } catch (_) {
      if (mounted) setState(() => _message = '保存失败，请重试');
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) => Card(
        child: Padding(
            padding: const EdgeInsets.all(20),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('远控与传输偏好', style: Theme.of(context).textTheme.titleMedium),
                const SizedBox(height: 12),
                if (_loading)
                  const LinearProgressIndicator()
                else ...[
                  DropdownButtonFormField<NexoQualityPreset>(
                    value: _preset,
                    decoration: const InputDecoration(labelText: '首次连接设备时的画质'),
                    items: NexoQualityPreset.values
                        .map((p) =>
                            DropdownMenuItem(value: p, child: Text(p.label)))
                        .toList(),
                    onChanged: _saving
                        ? null
                        : (value) => setState(() => _preset = value!),
                  ),
                  const SizedBox(height: 12),
                  DropdownButtonFormField<int>(
                    value: _limit,
                    decoration: const InputDecoration(labelText: '本机文件发送限速'),
                    items: [0, 64, 128, 256, 512, 1024]
                        .map((limit) => DropdownMenuItem(
                            value: limit,
                            child:
                                Text(limit == 0 ? '不限速（默认）' : '$limit KiB/s')))
                        .toList(),
                    onChanged: _saving
                        ? null
                        : (value) => setState(() => _limit = value!),
                  ),
                  const SizedBox(height: 10),
                  const Text(
                      '3 Mbps 中继可从省流办公（10 FPS）开始；大文件建议 128 KiB/s。画质预设不是网络码率硬上限。文件限速在发送端生效，同一核心进程的任务共享额度；下载限速请在另一台设备设置。',
                      style: TextStyle(fontSize: 12)),
                  const SizedBox(height: 12),
                  FilledButton(
                      onPressed: _saving ? null : _save,
                      child: Text(_saving ? '保存中…' : '保存偏好')),
                  if (_message != null)
                    Padding(
                        padding: const EdgeInsets.only(top: 8),
                        child: Text(_message!)),
                ],
              ],
            )),
      );
}
