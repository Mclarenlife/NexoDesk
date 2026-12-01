# NexoDesk desktop upstream

This client is a source fork of [RustDesk](https://github.com/rustdesk/rustdesk), pinned to **1.5.3**, commit `95cca3f661f635b3cc85c04935fe8d96d8f432ef`.

The pinned `hbb_common` submodule is `fae47e024dd83cef6aaecde0aa7d11731df11649`. Upstream source is fetched into `.tools/rustdesk-src/rustdesk-1.5.3`; each file is checked against its upstream Git blob hash. The source tree is a build workspace, not the product's durable change record.

Our changes are kept in `desktop/overlays` and `scripts/apply-desktop-overlay.py`. The script checks the pinned commit and exact context, then applies the private server profile, client identity and integrated desktop home page. It does not bypass the upstream Pro generator's signed configuration format.

This distribution opts out of external `custom.txt` and inline Pro configuration loading. The original parser and signature checks remain intact but are not used by NexoDesk; no upstream Pro feature flag is enabled. This prevents a configuration file beside the executable from changing the private app identity or server profile.

RustDesk remains AGPL-3.0 software. Preserve its `LICENCE`, copyright notices and third-party notices alongside the application, and provide the exact corresponding upstream sources plus these modifications when redistributing the modified client. Branding changes do not remove upstream attribution.

The NexoDesk management password, device credentials and registration grants are never build inputs or compiled into the client. Only the public server address and public server key are included.
