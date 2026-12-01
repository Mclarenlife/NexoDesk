// NexoDesk integration for the RustDesk 1.5.3 Flutter application.
// Keep the upstream project and license notices in distributed source bundles.
import 'package:flutter_hbb/models/platform_model.dart';

import 'config.dart';

/// Call after initEnv(kAppTypeMain), before starting the local remote engine.
/// The NexoDesk management API is independent from RustDesk's Pro API.
Future<void> configureNexoDeskEngine() async {
  const options = <String, String>{
    'custom-rendezvous-server': nexoRendezvousHost,
    'relay-server': nexoRendezvousHost,
    'key': nexoServerPublicKey,
    'api-server': '',
  };
  for (final option in options.entries) {
    final previous = await bind.mainGetOption(key: option.key);
    if (previous != option.value) {
      await bind.mainSetOption(key: option.key, value: option.value);
    }
  }
}
