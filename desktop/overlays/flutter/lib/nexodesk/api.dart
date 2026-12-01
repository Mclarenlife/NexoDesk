import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'config.dart';

class NexoApiException implements Exception {
  final String message;
  final int? statusCode;
  const NexoApiException(this.message, [this.statusCode]);
  @override
  String toString() => message;
}

class NexoDevice {
  final String id, name, hostname, os, rustdeskId, agentVersion;
  final bool online, revoked, powerEnabled;
  final int lastSeenAt;
  NexoDevice.fromJson(Map<String, dynamic> json)
      : id = json['id'] as String? ?? '',
        name = json['name'] as String? ?? '',
        hostname = json['hostname'] as String? ?? '',
        os = json['os'] as String? ?? '',
        rustdeskId = json['rustdesk_id'] as String? ?? '',
        agentVersion = json['agent_version'] as String? ?? '',
        online = json['online'] == true,
        revoked = json['revoked'] == true,
        powerEnabled = json['power_enabled'] == true,
        lastSeenAt = (json['last_seen_at'] as num?)?.toInt() ?? 0;
  String get displayName => name.isNotEmpty ? name : hostname;
  String get platformName => os == 'darwin'
      ? 'macOS'
      : os == 'windows'
          ? 'Windows'
          : os;
}

/// Only the fixed private origin receives credentials. Cookies stay in memory;
/// redirects are rejected, and TLS uses the platform's normal verification.
class NexoApi {
  final HttpClient _http = HttpClient()
    ..connectionTimeout = const Duration(seconds: 12);
  String? _cookie;
  String _csrf = '';
  int _generation = 0;
  bool get authenticated => _cookie != null && _csrf.isNotEmpty;

  Future<void> login(String password) async {
    clearSession();
    final generation = _generation;
    final result =
        await _request('POST', '/api/v1/auth/login', {'password': password});
    if (generation != _generation) {
      throw const NexoApiException('登录会话已改变，请重新登录。');
    }
    _csrf = result['csrf_token'] as String? ?? '';
    if (!authenticated) {
      clearSession();
      throw const NexoApiException('管理服务未返回有效会话，请重试。');
    }
  }

  Future<void> logout() async {
    final generation = _generation;
    try {
      if (authenticated) await _request('POST', '/api/v1/auth/logout', {});
    } finally {
      if (generation == _generation) clearSession();
    }
  }

  void clearSession() {
    _generation++;
    _cookie = null;
    _csrf = '';
  }

  Future<List<NexoDevice>> devices() async {
    final response = await _request('GET', '/api/v1/devices');
    final items = response['devices'];
    if (items is! List) throw const NexoApiException('设备列表格式不完整。');
    return items
        .map((item) =>
            NexoDevice.fromJson(Map<String, dynamic>.from(item as Map)))
        .toList();
  }

  Future<List<Map<String, dynamic>>> commands() async {
    final response = await _request('GET', '/api/v1/commands');
    final items = response['commands'];
    if (items is! List) throw const NexoApiException('操作记录格式不完整。');
    return items.map((item) => Map<String, dynamic>.from(item as Map)).toList();
  }

  Future<void> command(NexoDevice device, String action, String requestId,
      {required bool allowPower}) async {
    await _request(
        'POST', '/api/v1/devices/${Uri.encodeComponent(device.id)}/commands', {
      'action': action,
      'request_id': requestId,
      'confirmed': true,
      'allow_power': action == 'get_status' ? false : allowPower,
    });
  }

  static String requestId() {
    final random = Random.secure();
    return List.generate(
            24, (_) => random.nextInt(256).toRadixString(16).padLeft(2, '0'))
        .join();
  }

  Future<Map<String, dynamic>> _request(String method, String path,
      [Map<String, dynamic>? body]) async {
    final generation = _generation;
    final cookie = _cookie;
    final csrf = _csrf;
    HttpClientRequest? request;
    try {
      request = await _http
          .openUrl(method, Uri.parse('$nexoManagementOrigin$path'))
          .timeout(const Duration(seconds: 15));
      request.followRedirects = false;
      request.headers.set(HttpHeaders.acceptHeader, 'application/json');
      request.headers.set('Origin', nexoManagementOrigin);
      if (cookie != null) {
        request.headers.set(HttpHeaders.cookieHeader, cookie);
      }
      if (method != 'GET' && csrf.isNotEmpty) {
        request.headers.set('X-CSRF-Token', csrf);
      }
      if (body != null) {
        request.headers.contentType = ContentType.json;
        request.write(jsonEncode(body));
      }
      final response =
          await request.close().timeout(const Duration(seconds: 20));
      if (response.isRedirect ||
          (response.statusCode >= 300 && response.statusCode < 400)) {
        throw const NexoApiException('管理服务发生重定向，已停止发送凭证。');
      }
      final bytes = <int>[];
      await for (final chunk in response.timeout(const Duration(seconds: 20))) {
        if (bytes.length + chunk.length > 1024 * 1024) {
          throw const NexoApiException('管理服务响应过大。');
        }
        bytes.addAll(chunk);
      }
      Map<String, dynamic> result;
      try {
        result =
            Map<String, dynamic>.from(jsonDecode(utf8.decode(bytes)) as Map);
      } catch (_) {
        throw NexoApiException('管理服务返回了无法识别的内容。', response.statusCode);
      }
      if (response.statusCode < 200 || response.statusCode >= 300) {
        if (response.statusCode == 401 && generation == _generation) {
          clearSession();
        }
        throw NexoApiException(
            result['error'] is String ? result['error'] as String : '管理请求未完成。',
            response.statusCode);
      }
      if (path == '/api/v1/auth/login' && generation == _generation) {
        final cookies = response.cookies.where((cookie) =>
            cookie.name == '__Host-nexodesk' &&
            cookie.secure &&
            cookie.httpOnly &&
            cookie.path == '/');
        if (cookies.isNotEmpty) {
          _cookie = '${cookies.first.name}=${cookies.first.value}';
        }
      }
      return result;
    } on NexoApiException {
      rethrow;
    } on TimeoutException {
      request?.abort();
      throw const NexoApiException('连接超时，请检查网络后重试。');
    } on HandshakeException {
      throw const NexoApiException('无法验证管理服务的安全证书。');
    } on SocketException {
      throw const NexoApiException('无法连接管理服务，请检查网络。');
    } on HttpException {
      throw const NexoApiException('管理服务连接中断，请重试。');
    }
  }

  void dispose() {
    clearSession();
    _http.close(force: true);
  }
}
