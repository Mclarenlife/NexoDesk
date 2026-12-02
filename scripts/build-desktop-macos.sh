#!/usr/bin/env bash
# Build only Apple Silicon output. No prebuilt RustDesk client is downloaded.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SOURCE="$ROOT/.tools/rustdesk-macos/rustdesk-1.5.3"
FLUTTER_ROOT="${FLUTTER_ROOT:-$ROOT/.tools/macos/flutter}"
VCPKG_ROOT="${VCPKG_ROOT:-$ROOT/.tools/macos/vcpkg}"
OUTPUT="$ROOT/dist/macos"
JOBS=2
VERSION=0.3.0-preview
IDENTITY=-
CROSS_ARM64=0
VCPKG_COMMIT=9e593bb18ea69cc5095e012465dcd675a822ed0d
RUST_VERSION=1.98.1
while [[ $# -gt 0 ]]; do
  case "$1" in
    --source) SOURCE="$2"; shift 2;;
    --flutter-root) FLUTTER_ROOT="$2"; shift 2;;
    --vcpkg-root) VCPKG_ROOT="$2"; shift 2;;
    --output-dir) OUTPUT="$2"; shift 2;;
    --jobs) JOBS="$2"; shift 2;;
    --version) VERSION="$2"; shift 2;;
    --signing-identity) IDENTITY="$2"; shift 2;;
    --cross-arm64) CROSS_ARM64=1; shift;;
    --help) printf '%s\n' 'Usage: bash scripts/build-desktop-macos.sh [--source PATH] [--flutter-root PATH] [--vcpkg-root PATH] [--output-dir PATH] [--jobs N] [--version VERSION] [--signing-identity IDENTITY] [--cross-arm64]'; exit 0;;
    *) printf 'Unknown option: %s\n' "$1" >&2; exit 2;;
  esac
done
fail() { printf '%s\n' "$*" >&2; exit 1; }
stage() {
  printf '\n[NexoDesk Mac build] %s\n' "$1"
  if [[ "${GITHUB_ACTIONS:-}" == true ]]; then
    printf '::notice title=NexoDesk Mac build::%s\n' "$1"
  fi
}
[[ "$(uname -s)" == Darwin ]] || fail 'Run this script on macOS with full Xcode.'
HOST_ARCH="$(uname -m)"
HOST_TRIPLET=arm64-osx
GO_HOST_ARCH=arm64
if [[ "$CROSS_ARM64" == 1 ]]; then
  [[ "$HOST_ARCH" == x86_64 ]] || fail '--cross-arm64 is only for an Intel macOS build host; use the native path on Apple Silicon.'
  HOST_TRIPLET=x64-osx
  GO_HOST_ARCH=amd64
  printf '%s\n' 'Cross-building arm64 on Intel macOS: the final app cannot be executed on this build host.'
else
  [[ "$HOST_ARCH" == arm64 ]] || fail 'Use native Apple Silicon, or explicitly select --cross-arm64 on an Intel Mac.'
fi
[[ "$JOBS" =~ ^[1-9][0-9]*$ ]] || fail '--jobs must be positive'
[[ "$VERSION" =~ ^[0-9A-Za-z.-]+$ ]] || fail 'Invalid version'
for tool in xcrun xcodebuild codesign lipo otool install_name_tool hdiutil ditto git python3 cargo rustup go cmake pkg-config pod nasm; do
  command -v "$tool" >/dev/null || fail "Missing build tool: $tool"
done
[[ "$(nasm --version)" == 'NASM version 2.16.03 '* ]] || fail 'Install the pinned NASM 2.16.03 build dependency'
[[ -x "$FLUTTER_ROOT/bin/flutter" ]] || fail 'Provide an isolated Flutter 3.44.9 SDK with --flutter-root'
SOURCE="$(cd "$SOURCE" && pwd)"
FLUTTER_ROOT="$(cd "$FLUTTER_ROOT" && pwd)"
VCPKG_ROOT="$(python3 -c 'import pathlib,sys; print(pathlib.Path(sys.argv[1]).resolve())' "$VCPKG_ROOT")"
OUTPUT="$(python3 -c 'import pathlib,sys; print(pathlib.Path(sys.argv[1]).resolve())' "$OUTPUT")"
[[ "$SOURCE" != "$ROOT/.tools/rustdesk-src/rustdesk-1.5.3" ]] || fail 'The Windows source tree is not a Mac build directory'
export PATH="$FLUTTER_ROOT/bin:$PATH"
export MACOSX_DEPLOYMENT_TARGET=12.3
export SDKROOT="$(xcrun --sdk macosx --show-sdk-path)"
xcodebuild -version
[[ "$(rustc +"$RUST_VERSION" --version)" == "rustc $RUST_VERSION "* ]] || fail "Install Rust $RUST_VERSION with rustup"
rustup target add --toolchain "$RUST_VERSION" aarch64-apple-darwin
export RUSTUP_TOOLCHAIN="$RUST_VERSION"
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$ROOT/.tools/macos/target}"
export PUB_CACHE="${PUB_CACHE:-$ROOT/.tools/macos/pub-cache}"
export CARGO_TARGET_DIR="$(python3 -c 'import pathlib,sys; print(pathlib.Path(sys.argv[1]).resolve())' "$CARGO_TARGET_DIR")"
export PUB_CACHE="$(python3 -c 'import pathlib,sys; print(pathlib.Path(sys.argv[1]).resolve())' "$PUB_CACHE")"
export VCPKG_ROOT
export VCPKG_INSTALLED_ROOT="$VCPKG_ROOT/installed"
export CMAKE_BUILD_PARALLEL_LEVEL="$JOBS"
export VCPKG_MAX_CONCURRENCY="$JOBS"
export CARGO_BUILD_JOBS="$JOBS"
# The hosted arm64 runner has 7 GB RAM. Thin LTO avoids the large full-LTO
# link graph while retaining release optimization; keep upstream codegen-units=1.
export CARGO_PROFILE_RELEASE_LTO="${CARGO_PROFILE_RELEASE_LTO:-thin}"
mkdir -p "$ROOT/.tools/macos/bin" "$OUTPUT" "$CARGO_TARGET_DIR" "$PUB_CACHE"
export PATH="$ROOT/.tools/macos/bin:$PATH"
flutter --version --machine > "$ROOT/.tools/macos/flutter-version.json"
python3 - "$ROOT/.tools/macos/flutter-version.json" <<'PY'
import json, sys
version = json.load(open(sys.argv[1]))['frameworkVersion']
if version != '3.44.9':
    raise SystemExit(f'Expected Flutter 3.44.9, found {version}')
PY
[[ "$(go env GOHOSTARCH)" == "$GO_HOST_ARCH" ]] || fail "Use a native $GO_HOST_ARCH Go SDK for this build host"
if [[ -z "${LIBCLANG_PATH:-}" ]]; then
  command -v brew >/dev/null || fail 'Set LIBCLANG_PATH to the LLVM lib directory'
  export LIBCLANG_PATH="$(brew --prefix llvm)/lib"
fi
[[ -d "$LIBCLANG_PATH" ]] || fail 'LIBCLANG_PATH is missing'
python3 "$ROOT/scripts/prepare-macos-build.py" --source "$SOURCE" --flutter-root "$FLUTTER_ROOT"
xcrun swift "$ROOT/scripts/build-macos-icon.swift" "$SOURCE/flutter/macos/Runner/AppIcon.icns"
flutter config --no-enable-swift-package-manager --no-analytics

stage '1/9: Build arm64 native dependencies with vcpkg'
if [[ ! -e "$VCPKG_ROOT" ]]; then
  git clone --filter=blob:none https://github.com/microsoft/vcpkg.git "$VCPKG_ROOT"
  git -C "$VCPKG_ROOT" checkout --detach "$VCPKG_COMMIT"
fi
[[ "$(git -C "$VCPKG_ROOT" rev-parse HEAD)" == "$VCPKG_COMMIT" ]] || fail "Vcpkg must be pinned to $VCPKG_COMMIT"
if [[ ! -x "$VCPKG_ROOT/vcpkg" ]]; then
  bash "$VCPKG_ROOT/bootstrap-vcpkg.sh" -disableMetrics
fi
TRIPLETS="$ROOT/.tools/macos/triplets"
mkdir -p "$TRIPLETS"
cat > "$TRIPLETS/arm64-osx.cmake" <<'CMAKE'
set(VCPKG_TARGET_ARCHITECTURE arm64)
set(VCPKG_CRT_LINKAGE dynamic)
set(VCPKG_LIBRARY_LINKAGE static)
set(VCPKG_CMAKE_SYSTEM_NAME Darwin)
set(VCPKG_OSX_ARCHITECTURES arm64)
set(VCPKG_OSX_DEPLOYMENT_TARGET 12.3)
CMAKE
"$VCPKG_ROOT/vcpkg" install --classic --triplet arm64-osx --host-triplet "$HOST_TRIPLET" \
  --overlay-triplets="$TRIPLETS" --overlay-ports="$SOURCE/res/vcpkg" \
  aom libvpx libyuv opus libjpeg-turbo
export PKG_CONFIG_PATH="$VCPKG_INSTALLED_ROOT/arm64-osx/lib/pkgconfig${PKG_CONFIG_PATH:+:$PKG_CONFIG_PATH}"

# Generate a bridge for this exact Flutter/Dart dependency graph. Cached Windows
# generated files are deliberately not treated as a Mac build artifact.
TOOLS_ROOT="$ROOT/.tools/macos/bridge-tools"
stage '2/9: Install and verify Rust bridge generation tools'
if [[ ! -x "$TOOLS_ROOT/bin/cargo-expand" ]]; then
  cargo install --locked --root "$TOOLS_ROOT" cargo-expand --version 1.0.95
fi
if [[ ! -x "$TOOLS_ROOT/bin/flutter_rust_bridge_codegen" ]]; then
  cargo install --locked --root "$TOOLS_ROOT" flutter_rust_bridge_codegen --version 1.80.1 --features uuid
fi
export PATH="$TOOLS_ROOT/bin:$PATH"
[[ "$(cargo expand --version)" == 'cargo-expand 1.0.95' ]] || fail 'Unexpected cargo-expand version'
[[ "$(flutter_rust_bridge_codegen --version)" == *'1.80.1'* ]] || fail 'Unexpected flutter_rust_bridge_codegen version'
stage '3/9: Resolve Dart dependencies, generate FFI, and analyze Dart'
cd "$SOURCE/flutter"
flutter pub get
cd "$SOURCE"
flutter_rust_bridge_codegen --rust-input ./src/flutter_ffi.rs \
  --dart-output ./flutter/lib/generated_bridge.dart \
  --c-output ./flutter/macos/Runner/bridge_generated.h \
  --skip-add-mod-to-lib --no-build-runner --llvm-path "$(dirname "$LIBCLANG_PATH")"
cd "$SOURCE/flutter"
dart run build_runner build --delete-conflicting-outputs --build-filter lib/generated_bridge.freezed.dart
dart analyze lib/generated_bridge.dart lib/generated_bridge.freezed.dart lib/nexodesk
cd "$SOURCE"
# Serialize the two final links, sharing compiled dependencies and the same
# profile, so the core and service do not compete for the runner's memory.
stage '4/9: Compile and link the arm64 Rust remote-control core'
cargo build --locked --release --target aarch64-apple-darwin --lib --features flutter,screencapturekit --jobs "$JOBS"
stage '5/9: Compile and link the arm64 service'
cargo build --locked --release --target aarch64-apple-darwin --bin service --features flutter,screencapturekit --jobs "$JOBS"
stage '5b/9: Test file-transfer completion and fair limits'
if [[ "$CROSS_ARM64" == 1 ]]; then
  cargo test --locked --release --target aarch64-apple-darwin -p base --lib --no-run --jobs "$JOBS"
else
  cargo test --locked --release --target aarch64-apple-darwin -p base --lib --jobs "$JOBS" nexo_
fi
NATIVE="$CARGO_TARGET_DIR/aarch64-apple-darwin/release"
[[ -f "$NATIVE/liblibrustdesk.dylib" && -f "$NATIVE/service" ]] || fail 'Native build did not produce both required binaries'
[[ "$(lipo -archs "$NATIVE/liblibrustdesk.dylib")" == arm64 ]] || fail 'Core is not arm64-only'
# Xcode references this exact path. Give dyld a relocatable ID before linking.
mkdir -p "$SOURCE/target/release"
cp "$NATIVE/liblibrustdesk.dylib" "$SOURCE/target/release/liblibrustdesk.dylib"
install_name_tool -id '@rpath/liblibrustdesk.dylib' "$SOURCE/target/release/liblibrustdesk.dylib"
cp "$SOURCE/target/release/liblibrustdesk.dylib" "$SOURCE/target/release/librustdesk.dylib"
cd "$ROOT"
stage '6/9: Build the arm64 NexoDesk helper'
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '-s -w' \
  -o "$ROOT/.tools/macos/bin/nexodesk-helper" ./cmd/nexodesk-helper
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '-s -w' \
  -o "$ROOT/.tools/macos/bin/nexodesk-updater" ./cmd/nexodesk-updater
xcrun swiftc -O -target arm64-apple-macos13.0 "$ROOT/internal/desktopsettings/native-keychain.swift" \
  -o "$ROOT/.tools/macos/bin/nexodesk-keychain"
cd "$SOURCE/flutter"
# Final signing is performed inside-out after embedding helper/service. Personal
# ad-hoc builds deliberately have no hardened runtime/library validation flag.
export FLUTTER_XCODE_ARCHS=arm64
export FLUTTER_XCODE_ONLY_ACTIVE_ARCH=YES
if [[ "$CROSS_ARM64" == 1 ]]; then
  # Keep the requested arm64 slice on the generic release destination instead
  # of filtering it by the Intel build host's active architecture.
  export FLUTTER_XCODE_ONLY_ACTIVE_ARCH=NO
fi
export FLUTTER_XCODE_CODE_SIGNING_ALLOWED=NO
export FLUTTER_XCODE_CODE_SIGNING_REQUIRED=NO
export FLUTTER_XCODE_ENABLE_HARDENED_RUNTIME=NO
stage '7/9: Build the arm64 Flutter macOS interface'
flutter build macos --release --no-pub
cd "$ROOT"
BUNDLE_ARGS=(--source "$SOURCE" --app "$SOURCE/flutter/build/macos/Build/Products/Release/NexoDesk.app"
  --core "$SOURCE/target/release/liblibrustdesk.dylib" --service "$NATIVE/service"
  --helper "$ROOT/.tools/macos/bin/nexodesk-helper" --updater "$ROOT/.tools/macos/bin/nexodesk-updater"
  --keychain "$ROOT/.tools/macos/bin/nexodesk-keychain" --output-dir "$OUTPUT"
  --version "$VERSION" --signing-identity "$IDENTITY")
if [[ "$CROSS_ARM64" == 1 ]]; then
  BUNDLE_ARGS+=(--cross-arm64)
fi
stage '8/9: Verify, sign, and package the arm64 application'
python3 "$ROOT/scripts/macos-bundle.py" "${BUNDLE_ARGS[@]}"
stage '9/9: Package the exact corresponding source and checksums'
python3 "$ROOT/scripts/package-macos-source.py" --source "$SOURCE" --output-dir "$OUTPUT" --version "$VERSION"
printf 'Mac build complete: %s\n' "$OUTPUT"
