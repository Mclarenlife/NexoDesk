// Standalone tests with an injected HTTP client: no network or native engine.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../overlays/flutter/lib/nexodesk/api.dart';

void expect(bool value, String message) {
  if (!value) throw StateError(message);
}

class Headers implements HttpHeaders {
  final values = <String, Object>{};
  @override
  void set(String name, Object value, {bool preserveHeaderCase = false}) {
    values[name] = value;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => null;
}

class Reply extends Stream<List<int>> implements HttpClientResponse {
  @override
  final int statusCode;
  @override
  final List<Cookie> cookies;
  final String text;
  Reply(this.statusCode,
      {Map<String, dynamic>? body, this.cookies = const [], String? raw})
      : text = raw ?? jsonEncode(body ?? {'ok': true});
  factory Reply.login(String suffix) => Reply(200, body: {
        'csrf_token': 'csrf-$suffix'
      }, cookies: [
        Cookie('__Host-nexodesk', 'session-$suffix')
          ..secure = true
          ..httpOnly = true
          ..path = '/'
      ]);
  @override
  bool get isRedirect => false;
  @override
  StreamSubscription<List<int>> listen(void Function(List<int>)? onData,
          {Function? onError, void Function()? onDone, bool? cancelOnError}) =>
      Stream<List<int>>.value(utf8.encode(text)).listen(onData,
          onError: onError, onDone: onDone, cancelOnError: cancelOnError);
  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class Request implements HttpClientRequest {
  @override
  final headers = Headers();
  final Future<Reply> Function(Request request) responder;
  final String path, method;
  String body = '';
  Request(this.method, this.path, this.responder);
  @override
  void write(Object? object) {
    body += object.toString();
  }

  @override
  Future<HttpClientResponse> close() async => responder(this);
  @override
  dynamic noSuchMethod(Invocation invocation) => null;
}

class Client implements HttpClient {
  final Future<Reply> Function(Request request) responder;
  final requests = <Request>[];
  Client(this.responder);
  @override
  Future<HttpClientRequest> openUrl(String method, Uri url) async {
    expect(url.scheme == 'https' && url.host == 'desk.mclary.site',
        'credentials left the pinned origin');
    final request = Request(method, url.path, responder);
    requests.add(request);
    return request;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => null;
}

Future<void> failure(Future<void> operation, int code) async {
  try {
    await operation;
  } on NexoApiException catch (error) {
    expect(error.statusCode == code, 'unexpected API failure code');
    return;
  }
  throw StateError('expected an API failure');
}

Future<void> main() async {
  var sessionValid = true;
  var expired = 0;
  final client = Client((request) async {
    if (request.path.endsWith('/login')) return Reply.login('password');
    if (request.path.endsWith('/session'))
      return Reply(sessionValid ? 200 : 401);
    if (request.path.endsWith('/password'))
      return Reply(401, body: {'error': 'Current password is incorrect'});
    if (request.path.endsWith('/devices')) return Reply(401, raw: 'not JSON');
    throw StateError('unexpected request');
  });
  final api = NexoApi(client: client)
    ..onSessionExpired = () {
      expired++;
    };
  await api.login('test-only-password');
  await failure(api.changePassword('wrong', 'test-new-password'), 401);
  expect(api.authenticated && expired == 0,
      'wrong confirmation password discarded a valid session');
  expect(client.requests.last.path.endsWith('/session'),
      'reauthentication did not distinguish an expired session');
  sessionValid = false;
  await failure(api.changePassword('wrong', 'test-new-password'), 401);
  expect(!api.authenticated && expired == 1,
      'expired reauthentication did not notify the UI exactly once');
  await api.login('test-only-password');
  await failure(api.devices().then((_) {}), 401);
  expect(!api.authenticated && expired == 2,
      'non-JSON unauthorized response left a stale UI session');
  api.dispose();

  final delayed = Completer<Reply>();
  final reached = Completer<void>();
  var logins = 0;
  final racing = NexoApi(client: Client((request) async {
    if (request.path.endsWith('/login')) return Reply.login('${++logins}');
    if (request.path.endsWith('/devices')) {
      reached.complete();
      return delayed.future;
    }
    return Reply(200);
  }));
  var lateExpiry = 0;
  racing.onSessionExpired = () {
    lateExpiry++;
  };
  await racing.login('test-old-password');
  final stale = failure(racing.devices().then((_) {}), 401);
  await reached.future;
  await racing.login('test-new-password');
  delayed.complete(Reply(401));
  await stale;
  expect(racing.authenticated && lateExpiry == 0,
      'a stale 401 logged out the newer session');
  racing.dispose();

  final changed = Completer<Reply>(), changeReached = Completer<void>();
  final overlapping = NexoApi(client: Client((request) async {
    if (request.path.endsWith('/login')) return Reply.login('fresh');
    if (request.path.endsWith('/password')) {
      changeReached.complete();
      return changed.future;
    }
    return Reply(200);
  }));
  await overlapping.login('test-old-password');
  final change =
      overlapping.changePassword('test-old-password', 'test-new-password');
  await changeReached.future;
  await overlapping.login('test-new-password');
  changed.complete(Reply(200));
  await change;
  expect(overlapping.authenticated,
      'delayed password-change response erased a newer successful login');
  await overlapping.revokeAllSessions('test-new-password');
  expect(!overlapping.authenticated,
      'successful revoke-all kept the local session');
  overlapping.dispose();
  print('API session tests passed (no network).');
}
