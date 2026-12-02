import 'dart:convert';
import 'package:flutter/material.dart';
import 'api.dart';

Future<void> showNexoRenameDevice(
    BuildContext context, NexoApi api, NexoDevice device) async {
  final name = TextEditingController(text: device.displayName);
  var busy = false;
  var error = '';
  await showDialog<void>(
      context: context,
      barrierDismissible: false,
      builder: (dialog) => StatefulBuilder(
          builder: (context, update) => AlertDialog(
                title: const Text('修改设备名称'),
                content: SizedBox(
                    width: 380,
                    child: Column(mainAxisSize: MainAxisSize.min, children: [
                      TextField(
                          controller: name,
                          enabled: !busy,
                          maxLength: 60,
                          decoration: const InputDecoration(labelText: '名称')),
                      if (error.isNotEmpty)
                        Text(error, style: const TextStyle(color: Colors.red)),
                    ])),
                actions: [
                  TextButton(
                      onPressed: busy ? null : () => Navigator.pop(dialog),
                      child: const Text('取消')),
                  FilledButton(
                      onPressed: busy
                          ? null
                          : () async {
                              final value = name.text.trim();
                              if (value.isEmpty ||
                                  utf8.encode(value).length > 120) {
                                update(() => error = '请输入名称，长度不超过 120 字节。');
                                return;
                              }
                              update(() {
                                busy = true;
                                error = '';
                              });
                              try {
                                await api.updateDevice(device.id, name: value);
                                if (dialog.mounted) Navigator.pop(dialog);
                              } catch (e) {
                                if (dialog.mounted)
                                  update(() {
                                    busy = false;
                                    error = e is NexoApiException
                                        ? e.message
                                        : '保存失败，请重试。';
                                  });
                              }
                            },
                      child: Text(busy ? '正在保存…' : '保存'))
                ],
              )));
  name.dispose();
}

Future<void> showNexoWakeSettings(BuildContext context, NexoApi api,
    NexoDevice device, List<NexoDevice> devices) async {
  final profile = device.wakeProfile;
  final mac = TextEditingController(text: profile?['mac'] as String? ?? '');
  final broadcast =
      TextEditingController(text: profile?['broadcast'] as String? ?? '');
  final gateways = devices
      .where((item) => item.id != device.id && !item.revoked && item.wolEnabled)
      .toList();
  String? gateway = profile?['gateway_id'] as String?;
  if (!gateways.any((item) => item.id == gateway)) gateway = null;
  var busy = false;
  var error = '';
  await showDialog<void>(
      context: context,
      barrierDismissible: false,
      builder: (dialog) => StatefulBuilder(
          builder: (context, update) => AlertDialog(
                title: Text('${device.displayName} · 远程开机'),
                content: SizedBox(
                    width: 460,
                    child: SingleChildScrollView(
                        child: Column(
                            mainAxisSize: MainAxisSize.min,
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                          const Text(
                              '需要目标电脑同网段内有一台保持在线的 NexoDesk 网关，并在该网关的本机设置中允许发送唤醒包。'),
                          const SizedBox(height: 12),
                          const Text(
                              '小米 BE3600 原厂固件的直接接入尚未验证。UU 路由器插件不能作为这里的 NexoDesk 网关使用。只有路由器常开时，请暂时保留已有的 UU 开机方式。',
                              style: TextStyle(
                                  fontSize: 12, color: Colors.blueGrey)),
                          const SizedBox(height: 18),
                          if (gateways.isEmpty)
                            const Text('当前没有已启用唤醒功能的 NexoDesk 网关。',
                                style: TextStyle(color: Colors.orange)),
                          DropdownButtonFormField<String>(
                              value: gateway,
                              isExpanded: true,
                              decoration:
                                  const InputDecoration(labelText: '同网段网关'),
                              items: gateways
                                  .map((item) => DropdownMenuItem(
                                      value: item.id,
                                      child: Text(
                                          '${item.displayName} · ${item.online ? '在线' : '离线'}',
                                          overflow: TextOverflow.ellipsis)))
                                  .toList(),
                              onChanged: busy
                                  ? null
                                  : (value) => update(() => gateway = value)),
                          const SizedBox(height: 12),
                          TextField(
                              controller: mac,
                              enabled: !busy,
                              decoration: const InputDecoration(
                                  labelText: '目标有线网卡 MAC 地址',
                                  hintText: 'AA:BB:CC:DD:EE:FF')),
                          const SizedBox(height: 12),
                          TextField(
                              controller: broadcast,
                              enabled: !busy,
                              decoration: const InputDecoration(
                                  labelText: '局域网广播地址',
                                  hintText: '例如 192.168.31.255（按实际子网填写）')),
                          const SizedBox(height: 12),
                          const Text(
                              '广播地址必须与网关本机允许的地址一致。目标电脑仍需开启 BIOS/网卡唤醒；Mac 能否从睡眠唤醒取决于机型和网络，不能据此保证从关机状态启动。',
                              style: TextStyle(fontSize: 12)),
                          if (error.isNotEmpty)
                            Padding(
                                padding: const EdgeInsets.only(top: 12),
                                child: Text(error,
                                    style: const TextStyle(color: Colors.red))),
                        ]))),
                actions: [
                  if (profile != null)
                    TextButton(
                        onPressed: busy
                            ? null
                            : () async {
                                update(() {
                                  busy = true;
                                  error = '';
                                });
                                try {
                                  await api.deleteWakeProfile(device.id);
                                  if (dialog.mounted) Navigator.pop(dialog);
                                } catch (e) {
                                  if (dialog.mounted)
                                    update(() {
                                      busy = false;
                                      error = e is NexoApiException
                                          ? e.message
                                          : '删除失败。';
                                    });
                                }
                              },
                        child: const Text('删除配置')),
                  TextButton(
                      onPressed: busy ? null : () => Navigator.pop(dialog),
                      child: const Text('关闭')),
                  FilledButton(
                      onPressed: busy || gateway == null
                          ? null
                          : () async {
                              update(() {
                                busy = true;
                                error = '';
                              });
                              try {
                                await api.setWakeProfile(device.id, gateway!,
                                    mac.text.trim(), broadcast.text.trim());
                                if (dialog.mounted) Navigator.pop(dialog);
                              } catch (e) {
                                if (dialog.mounted)
                                  update(() {
                                    busy = false;
                                    error = e is NexoApiException
                                        ? e.message
                                        : '保存失败，请重试。';
                                  });
                              }
                            },
                      child: Text(busy ? '正在保存…' : '保存')),
                ],
              )));
  mac.dispose();
  broadcast.dispose();
}
