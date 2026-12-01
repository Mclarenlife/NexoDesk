"""Validate, sign and package the locally built Apple Silicon app on macOS."""
import argparse
import hashlib
import json
import os
import platform
import plistlib
import re
import shutil
import subprocess
import tempfile
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
MACHO_MAGICS = {bytes.fromhex(s) for s in ('feedface', 'cefaedfe', 'feedfacf', 'cffaedfe', 'cafebabe', 'bebafeca', 'cafebabf', 'bfbafeca')}


def run(*args):
    return subprocess.check_output([str(arg) for arg in args], text=True, stderr=subprocess.STDOUT).strip()


def digest(path):
    hasher = hashlib.sha256()
    with path.open('rb') as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b''):
            hasher.update(chunk)
    return hasher.hexdigest()


def machos(app):
    result = []
    for path in app.rglob('*'):
        if path.is_symlink():
            if not path.resolve().is_relative_to(app):
                raise RuntimeError(f'App symlink escapes bundle: {path}')
            if not path.exists():
                raise RuntimeError(f'Broken app symlink: {path}')
        elif path.is_file():
            with path.open('rb') as stream:
                if stream.read(4) in MACHO_MAGICS:
                    result.append(path)
    return result


def load_commands(path):
    output = run('otool', '-l', path)
    rpaths = re.findall(r'cmd LC_RPATH\s+cmdsize \d+\s+path (.+?) \(offset', output)
    minimum = re.search(r'cmd LC_BUILD_VERSION\s+cmdsize \d+\s+platform (?:\d+|MACOS)\s+minos ([\d.]+)', output)
    if minimum is None:
        minimum = re.search(r'cmd LC_VERSION_MIN_MACOSX\s+cmdsize \d+\s+version ([\d.]+)', output)
    return rpaths, minimum.group(1) if minimum else None


def dependencies(path):
    return [line.strip().split(' (compatibility version', 1)[0]
            for line in run('otool', '-L', path).splitlines()[1:] if line.strip()]


def verify_links(app, main, binaries):
    main_rpaths, _ = load_commands(main)
    records = []
    for binary in binaries:
        if run('lipo', '-archs', binary) != 'arm64':
            raise RuntimeError(f'Expected arm64-only Mach-O: {binary}')
        local_rpaths, minimum = load_commands(binary)
        if minimum is None:
            raise RuntimeError(f'Cannot determine minimum macOS version: {binary}')
        version = tuple((list(map(int, minimum.split('.'))) + [0, 0])[:3])
        if version > (12, 3, 0):
            raise RuntimeError(f'{binary} requires macOS {minimum}, newer than advertised 12.3')
        def expand(value, loader):
            return Path(value.replace('@loader_path', str(loader.parent))
                        .replace('@executable_path', str(main.parent)))
        search_paths = [expand(value, binary) for value in local_rpaths]
        search_paths += [expand(value, main) for value in main_rpaths]
        search_paths.append(app / 'Contents/Frameworks')
        links = dependencies(binary)
        for link in links:
            if link.startswith(('/System/Library/', '/usr/lib/')):
                continue
            if link.startswith('@rpath/'):
                candidates = [folder / link[len('@rpath/'):] for folder in search_paths]
            elif link.startswith(('@loader_path/', '@executable_path/')):
                candidates = [expand(link, binary)]
            else:
                raise RuntimeError(f'Nonrelocatable dependency in {binary}: {link}')
            if not any(candidate.is_file() and candidate.resolve().is_relative_to(app) for candidate in candidates):
                raise RuntimeError(f'Unresolved bundled dependency in {binary}: {link}')
        records.append({'path': binary.relative_to(app).as_posix(), 'architecture': 'arm64',
                        'minimum_macos': minimum, 'dependencies': links})
    return records


def sign(app, binaries, identity, entitlements):
    # No --deep signing: code is sealed before the containing bundles.
    flags = ['--force', '--sign', identity]
    flags += ['--timestamp=none'] if identity == '-' else ['--timestamp', '--options', 'runtime']
    bundles = [path for path in app.rglob('*') if path.is_dir() and not path.is_symlink()
               and path.suffix in {'.framework', '.app', '.xpc', '.appex', '.bundle'}]
    # A resource-only CocoaPods .bundle is a resource, not standalone code.
    bundles = [path for path in bundles if any(binary.is_relative_to(path) for binary in binaries)]
    items = sorted(set(binaries + bundles), key=lambda path: len(path.parts), reverse=True)
    for item in items:
        run('codesign', *flags, item)
    run('codesign', *flags, '--entitlements', entitlements, app)
    run('codesign', '--verify', '--deep', '--strict', '--verbose=2', app)
    details = run('codesign', '--display', '--verbose=4', app)
    if identity == '-' and re.search(r'flags=.*runtime', details):
        raise RuntimeError('Personal ad-hoc app unexpectedly has hardened runtime enabled')
    return details


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('source', 'app', 'core', 'service', 'helper', 'output-dir'):
        parser.add_argument('--' + name, type=Path, required=True)
    parser.add_argument('--version', default='0.2.0-preview')
    parser.add_argument('--signing-identity', default='-')
    args = parser.parse_args()
    if platform.system() != 'Darwin' or platform.machine() != 'arm64':
        raise RuntimeError('Packaging requires a native Apple Silicon Mac')
    if not re.fullmatch(r'[A-Za-z0-9.-]+', args.version):
        raise RuntimeError('Invalid version')
    source, built_app, output = args.source.resolve(), args.app.resolve(), args.output_dir.resolve()
    for path in [args.core, args.service, args.helper, source / 'LICENCE',
                 built_app / 'Contents/Info.plist', built_app / 'Contents/Frameworks/liblibrustdesk.dylib',
                 built_app / 'Contents/Frameworks/App.framework/Resources/flutter_assets/AssetManifest.bin']:
        if not path.is_file():
            raise RuntimeError(f'Incomplete native build: {path}')
    if digest(args.core) != digest(built_app / 'Contents/Frameworks/liblibrustdesk.dylib'):
        raise RuntimeError('App core differs from the locally compiled fork; rebuild without Xcode automatic signing')
    basename = f'NexoDesk-{args.version}-macos-arm64'
    output.mkdir(parents=True, exist_ok=True)
    stage = output / basename
    if stage.exists() or any((output / (basename + suffix)).exists() for suffix in ('.zip', '.dmg')):
        raise RuntimeError('Output already exists; choose a fresh output directory or version')
    stage.mkdir()
    app = stage / 'NexoDesk.app'
    run('ditto', built_app, app)
    shutil.copy2(args.helper, app / 'Contents/MacOS/nexodesk-helper')
    shutil.copy2(args.service, app / 'Contents/MacOS/service')
    for name in ('nexodesk-helper', 'service'):
        (app / 'Contents/MacOS' / name).chmod(0o755)
    with (app / 'Contents/Info.plist').open('rb') as stream:
        info = plistlib.load(stream)
    if info.get('CFBundleIdentifier') != 'site.mclary.nexodesk':
        raise RuntimeError('Unexpected app bundle identity')
    info['CFBundleShortVersionString'] = args.version.split('-', 1)[0]
    info['CFBundleVersion'] = args.version.split('-', 1)[0]
    info['LSMinimumSystemVersion'] = '12.3'
    with (app / 'Contents/Info.plist').open('wb') as stream:
        plistlib.dump(info, stream)
    executable = app / 'Contents/MacOS' / info['CFBundleExecutable']
    if not executable.is_file():
        raise RuntimeError('Main executable is missing')
    resources = app / 'Contents/Resources'
    shutil.copy2(source / 'LICENCE', resources / 'LICENCE-RustDesk-AGPL-3.0.txt')
    shutil.copy2(ROOT / 'desktop/UPSTREAM.md', resources / '源码与许可.md')
    binaries = machos(app)
    if not binaries:
        raise RuntimeError('No Mach-O binaries found')
    # Flutter's engine can be universal; ship only the requested native slice.
    for binary in binaries:
        architectures = run('lipo', '-archs', binary).split()
        if 'arm64' not in architectures:
            raise RuntimeError(f'No arm64 slice: {binary}: {architectures}')
        if architectures != ['arm64']:
            thin = binary.with_name(binary.name + '.arm64-tmp')
            run('lipo', binary, '-thin', 'arm64', '-output', thin)
            thin.chmod(binary.stat().st_mode)
            thin.replace(binary)
    records = verify_links(app, executable, binaries)
    essential = ['NEXODESK_UPSTREAM.json', 'Cargo.toml', 'Cargo.lock', 'src/nexodesk.rs', 'src/lib.rs',
                 'src/core_main.rs', 'src/flutter_ffi.rs', 'src/common.rs', 'src/bridge_generated.rs',
                 'src/bridge_generated.io.rs', 'flutter/pubspec.yaml', 'flutter/pubspec.lock',
                 'flutter/lib/generated_bridge.dart', 'flutter/lib/generated_bridge.freezed.dart']
    record = {'product': 'NexoDesk', 'version': args.version, 'architecture': 'arm64',
              'minimum_macos': '12.3', 'created_utc': datetime.now(timezone.utc).isoformat(),
              'features': ['flutter', 'screencapturekit'], 'hardware_codec': False,
              'release_profile': {'lto': os.environ.get('CARGO_PROFILE_RELEASE_LTO', 'true'),
                                  'codegen_units': os.environ.get('CARGO_PROFILE_RELEASE_CODEGEN_UNITS', '1'),
                                  'jobs': os.environ.get('CARGO_BUILD_JOBS')},
              'signing': 'ad-hoc' if args.signing_identity == '-' else 'certificate', 'notarized': False,
              'source_sha256': {name: digest(source / name) for name in essential},
              'input_sha256': {name: digest(getattr(args, name)) for name in ('core', 'service', 'helper')},
              'toolchain': {name: run(*command) for name, command in {
                  'rust': ['rustc', '--version'], 'go': ['go', 'version'],
                  'flutter': ['flutter', '--version'], 'xcode': ['xcodebuild', '-version']}.items()},
              'mach_o': records}
    build_json = resources / 'NEXODESK-BUILD.json'
    build_json.write_text(json.dumps(record, indent=2, ensure_ascii=False) + '\n', encoding='utf-8')
    signature = sign(app, binaries, args.signing_identity, source / 'flutter/macos/Runner/Release.entitlements')
    # The report outside the signed app contains final hashes/signature details.
    record['codesign'] = signature
    record['signed_mach_o_sha256'] = {path.relative_to(app).as_posix(): digest(path) for path in binaries}
    report_path = output / (basename + '-build.json')
    report_path.write_text(json.dumps(record, indent=2, ensure_ascii=False) + '\n', encoding='utf-8')
    instructions = ROOT / 'docs/Mac测试说明.md'
    if instructions.exists():
        shutil.copy2(instructions, stage / 'Mac测试说明.md')
    zip_path, dmg_path = (output / (basename + suffix) for suffix in ('.zip', '.dmg'))
    run('ditto', '-c', '-k', '--sequesterRsrc', '--keepParent', stage, zip_path)
    with tempfile.TemporaryDirectory(prefix='nexodesk-dmg-', dir=output) as temporary:
        dmg_stage = Path(temporary)
        run('ditto', app, dmg_stage / 'NexoDesk.app')
        os.symlink('/Applications', dmg_stage / 'Applications')
        if instructions.exists():
            shutil.copy2(instructions, dmg_stage / 'Mac测试说明.md')
        run('hdiutil', 'create', '-volname', 'NexoDesk', '-srcfolder', dmg_stage, '-ov', '-format', 'UDZO', dmg_path)
    # The corresponding-source packager appends its archive to this manifest.
    (output / 'SHA256SUMS.txt').write_text(''.join(f'{digest(path)}  {path.name}\n' for path in (zip_path, dmg_path, report_path)), encoding='utf-8')
    print(f'Verified and packaged {len(binaries)} arm64 Mach-O files: {zip_path}')
    print('Ad-hoc signing is integrity verification, not Developer ID signing or Apple notarization.' if args.signing_identity == '-' else 'Certificate signed; not notarized by this script.')


if __name__ == '__main__':
    main()
