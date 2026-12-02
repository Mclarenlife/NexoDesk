/// A retry re-enters the validated sendFiles path with the original endpoints.
/// It does not attempt to resume a failed native job that has already been removed.
class NexoTransferRetryActions {
  final _actions = <int, Future<void> Function()>{};
  final _running = <int>{};
  void remember(int id, Future<void> Function() action) =>
      _actions[id] = action;
  bool contains(int id) => _actions.containsKey(id);
  void forget(int id) => _actions.remove(id);
  void clear() => _actions.clear();
  Future<bool> retry(int id) async {
    final action = _actions[id];
    if (action == null || !_running.add(id)) return false;
    try {
      await action();
      _actions.remove(id);
      return true;
    } finally {
      _running.remove(id);
    }
  }
}
