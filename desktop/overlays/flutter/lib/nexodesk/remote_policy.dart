// Pure policy shared by the native controls and regression tests.
enum NexoQualityPreset { office, balanced, detail, existing }

extension NexoQualityPresetValues on NexoQualityPreset {
  String get label => const ['省流办公', '均衡办公', '清晰文字', '保留引擎默认'][index];
  int get quality => const [35, 60, 85, 50][index];
  int get fps => const [10, 15, 20, 15][index];

  static NexoQualityPreset parse(String value) =>
      NexoQualityPreset.values.firstWhere((p) => p.name == value,
          orElse: () => NexoQualityPreset.office);
}

abstract class NexoPeerSettings {
  Future<String> readMarker();
  Future<void> writeMarker(String marker);
  Future<void> setQuality(int quality);
  Future<void> setFps(int fps);
}

Future<void> applyNexoPreset(
    NexoPeerSettings settings, NexoQualityPreset preset) async {
  if (preset != NexoQualityPreset.existing) {
    await settings.setQuality(preset.quality);
    await settings.setFps(preset.fps);
  }
  // Only mark initialized after both native updates have succeeded.
  await settings.writeMarker(preset.name);
}

Future<void> initializeNexoPreset(
    NexoPeerSettings settings, NexoQualityPreset preset) async {
  if ((await settings.readMarker()).isNotEmpty) return;
  await applyNexoPreset(settings, preset);
}

int nexoReconnectDelay(int previous) => (previous * 2).clamp(1, 30);

/// Avoid negative/overflowing progress when native resume metadata is stale.
double nexoTransferFraction(int done, int total) =>
    total <= 0 ? 0 : (done / total).clamp(0, 1);

String nexoTransferEta(int done, int total, double bytesPerSecond) {
  if (total <= done || bytesPerSecond <= 0 || !bytesPerSecond.isFinite) {
    return '';
  }
  final seconds = ((total - done) / bytesPerSecond).ceil();
  if (seconds < 60) return '约 $seconds 秒';
  if (seconds < 3600) return '约 ${(seconds / 60).ceil()} 分钟';
  return '约 ${(seconds / 3600).toStringAsFixed(1)} 小时';
}
