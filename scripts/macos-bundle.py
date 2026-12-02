"""Validate, sign and package the locally built Apple Silicon app on macOS."""
import argparse
import hashlib
import json
import os
import platform
import plistlib
import posixpath
import re
import shutil
import subprocess
import tempfile
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ENGINE_VERSION = '1.5.3'
MINIMUM_MACOS = (13, 0, 0)
MINIMUM_MACOS_TEXT = '.'.join(map(str, MINIMUM_MACOS[:2] if MINIMUM_MACOS[2] == 0 else MINIMUM_MACOS))
MACHO_MAGICS = {bytes.fromhex(s) for s in ('feedface', 'cefaedfe', 'feedfacf', 'cffaedfe', 'cafebabe', 'bebafeca', 'cafebabf', 'bfbafeca')}
FAT_MAGICS = {bytes.fromhex(s) for s in ('cafebabe', 'bebafeca', 'cafebabf', 'bfbafeca')}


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
    # `otool -L` also lists LC_ID_DYLIB, which describes the library itself.
    # Only actual load commands impose a dependency on another image.
    return re.findall(
        r'cmd LC_(?:LOAD_DYLIB|LOAD_WEAK_DYLIB|REEXPORT_DYLIB|LOAD_UPWARD_DYLIB|LAZY_LOAD_DYLIB)'
        r'\s+cmdsize \d+\s+name (.+?) \(offset', run('otool', '-l', path))


def is_executable(path):
    with path.open('rb') as stream:
        header = stream.read(16)
    if (len(header) != 16 or header[:4] != bytes.fromhex('cffaedfe')
            or int.from_bytes(header[4:8], 'little') != 0x0100000C):  # CPU_TYPE_ARM64
        raise RuntimeError(f'Expected a thinned arm64 Mach-O header: {path}')
    return int.from_bytes(header[12:16], 'little') == 2  # MH_EXECUTE


def normalize_arm64(binary):
    architectures = run('lipo', '-archs', binary).split()
    if 'arm64' not in architectures:
        raise RuntimeError(f'No arm64 slice: {binary}: {architectures}')
    with binary.open('rb') as stream:
        magic = stream.read(4)
    # Flutter can wrap even a single arm64 slice in a FAT container. `lipo
    # -archs` reports only arm64 in that case, but the file is not yet thin.
    if magic in FAT_MAGICS or architectures != ['arm64']:
        thin = binary.with_name(binary.name + '.arm64-tmp')
        run('lipo', binary, '-thin', 'arm64', '-output', thin)
        thin.chmod(binary.stat().st_mode)
        is_executable(thin)  # Validate actual magic and CPU before replacing.
        thin.replace(binary)
    is_executable(binary)


def is_system_path(value):
    normalized = posixpath.normpath(value)
    return any(normalized == root or normalized.startswith(root + '/')
               for root in ('/usr/lib', '/System/Library'))


def remove_build_host_rpaths(binary):
    rpaths, _ = load_commands(binary)
    removed = list(dict.fromkeys(value for value in rpaths
                                if value.startswith('/') and not is_system_path(value)))
    for value in removed:
        # Remove only search directories. Actual load commands stay intact and
        # must still resolve through system paths or the self-contained bundle.
        run('install_name_tool', '-delete_rpath', value, binary)
    return removed


def print_macho_diagnostics(binaries, removed_rpaths):
    for binary in sorted(binaries):
        rpaths, minimum = load_commands(binary)
        print('Mach-O ' + json.dumps({
            'path': str(binary), 'architectures': run('lipo', '-archs', binary).split(),
            'minimum_macos': minimum, 'rpaths': rpaths, 'dependencies': dependencies(binary),
            'removed_build_host_rpaths': removed_rpaths.get(str(binary), []),
        }, ensure_ascii=False), flush=True)


def verify_links(app, main, binaries):
    records = []
    images = {}
    for binary in binaries:
        if run('lipo', '-archs', binary) != 'arm64':
            raise RuntimeError(f'Expected arm64-only Mach-O: {binary}')
        local_rpaths, minimum = load_commands(binary)
        if minimum is None:
            raise RuntimeError(f'Cannot determine minimum macOS version: {binary}')
        version = tuple((list(map(int, minimum.split('.'))) + [0, 0])[:3])
        if version > MINIMUM_MACOS:
            raise RuntimeError(f'{binary} requires macOS {minimum}, newer than advertised {MINIMUM_MACOS_TEXT}')
        links = dependencies(binary)
        images[binary.resolve()] = (local_rpaths, links, is_executable(binary))
        records.append({'path': binary.relative_to(app).as_posix(), 'architecture': 'arm64',
                        'minimum_macos': minimum, 'rpaths': local_rpaths, 'dependencies': links})

    def expand(value, loader, executable):
        if value == '@loader_path' or value.startswith('@loader_path/'):
            return loader.parent / value[len('@loader_path'):].lstrip('/')
        if value == '@executable_path' or value.startswith('@executable_path/'):
            return executable.parent / value[len('@executable_path'):].lstrip('/')
        if is_system_path(value):
            return Path(value)
        # Absolute build-machine rpaths are not needed by this self-contained
        # bundle, and must not accidentally make a CI-only dependency resolve.
        raise RuntimeError(f'Nonrelocatable load path in {loader}: {value}')

    visited = set()
    loaded = set()

    def visit(binary, executable, inherited_rpaths=(), ancestors=frozenset()):
        binary = binary.resolve()
        if binary in ancestors:
            return  # A dylib dependency cycle already on this load chain.
        local_rpaths, links, _ = images[binary]
        # dyld searches LC_RPATH entries along the chain of loading images.
        # Frameworks is not an automatic @rpath fallback. A helper executable
        # starts a separate chain and cannot borrow the GUI's runpaths.
        paths = [expand(value, binary, executable).resolve() for value in local_rpaths]
        paths = tuple(dict.fromkeys(paths + list(inherited_rpaths)))
        context = (binary, executable, paths)
        if context in visited:
            return
        visited.add(context)
        loaded.add(binary)
        for link in links:
            if link.startswith(('/System/Library/', '/usr/lib/')) and is_system_path(link):
                continue  # System images can reside only in the dyld cache.
            if link.startswith('@rpath/'):
                candidates = [folder / link[len('@rpath/'):] for folder in paths]
            elif link.startswith(('@loader_path/', '@executable_path/')):
                candidates = [expand(link, binary, executable)]
            else:
                raise RuntimeError(f'Nonrelocatable dependency in {binary}: {link}')
            target = next((path.resolve() for path in candidates if path.is_file()), None)
            if target is None or not target.is_relative_to(app) or target not in images:
                raise RuntimeError(f'Unresolved bundled Mach-O dependency in {binary}: {link}')
            visit(target, executable, paths, ancestors | {binary})

    main = main.resolve()
    if main not in images or not images[main][2]:
        raise RuntimeError('The main bundle executable is not an MH_EXECUTE image')
    for binary, (_, _, executable_image) in images.items():
        if executable_image:
            visit(binary, binary)
    # Some plugins/native assets are dlopen'd by the GUI rather than statically
    # linked. Check their dependencies in that explicit host context as well.
    main_rpaths = tuple(expand(value, main, main).resolve() for value in images[main][0])
    for binary in images.keys() - loaded:
        visit(binary, main, main_rpaths)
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


def smoke_version(executable):
    # This pinned core handles --version before server/GUI startup. Execute the
    # signed app itself to exercise dyld and the real native entry point.
    environment = {key: value for key, value in os.environ.items()
                   if not key.startswith('DYLD_') and key != 'LD_PRELOAD'}
    timeout_seconds = 20
    with tempfile.TemporaryDirectory(prefix='nexodesk-version-') as temporary:
        environment['HOME'] = temporary
        try:
            result = subprocess.run(
                [str(executable), '--version'], cwd=temporary, env=environment,
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                text=True, errors='replace', timeout=timeout_seconds, check=False)
        except subprocess.TimeoutExpired as error:
            # subprocess.run kills and waits for the timed-out direct child.
            raise RuntimeError(f'Signed app --version timed out after {timeout_seconds}s') from error
    reported = result.stdout.strip()
    if result.returncode != 0:
        raise RuntimeError(f'Signed app --version exited {result.returncode}: '
                           f'{result.stdout[-2000:]}\n{result.stderr[-4000:]}')
    if reported != ENGINE_VERSION:
        raise RuntimeError(f'Signed app reported engine version {reported!r}, expected {ENGINE_VERSION}')
    print(f'Signed app startup check passed: engine {reported}')
    return {'status': 'passed', 'command': f'Contents/MacOS/{executable.name} --version',
            'timeout_seconds': timeout_seconds, 'returncode': result.returncode,
            'stdout': result.stdout, 'stderr': result.stderr, 'engine_version': reported}


def validate_build_host(cross_arm64):
    if platform.system() != 'Darwin':
        raise RuntimeError('Packaging requires macOS with Xcode tools')
    architecture = platform.machine()
    expected = 'x86_64' if cross_arm64 else 'arm64'
    if architecture != expected:
        raise RuntimeError('--cross-arm64 requires an Intel macOS host; native packaging requires Apple Silicon')
    return {'system': 'Darwin', 'architecture': architecture, 'cross_compiled': cross_arm64}


def check_signed_startup(executable, cross_arm64):
    # Validate again at this boundary so a caller cannot skip the native check
    # by passing the cross flag on a host that can execute the arm64 app.
    validate_build_host(cross_arm64)
    if not cross_arm64:
        return smoke_version(executable)
    print('Signed arm64 app startup check not run: Intel build host cannot execute arm64 code.')
    return {'status': 'not_run', 'command': f'Contents/MacOS/{executable.name} --version',
            'returncode': None, 'reason': 'cross_compiled_on_x86_64_host_cannot_execute_arm64',
            'stdout': None, 'stderr': None}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('source', 'app', 'core', 'service', 'helper', 'keychain', 'updater', 'output-dir'):
        parser.add_argument('--' + name, type=Path, required=True)
    parser.add_argument('--version', default='0.3.0-preview')
    parser.add_argument('--signing-identity', default='-')
    parser.add_argument('--cross-arm64', action='store_true',
                        help='Explicit Intel macOS host fallback; output remains arm64 and its execution is not tested')
    args = parser.parse_args()
    build_host = validate_build_host(args.cross_arm64)
    if not re.fullmatch(r'[A-Za-z0-9.-]+', args.version):
        raise RuntimeError('Invalid version')
    source, built_app, output = args.source.resolve(), args.app.resolve(), args.output_dir.resolve()
    for path in [args.core, args.service, args.helper, args.keychain, args.updater, source / 'LICENCE',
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
    shutil.copy2(args.keychain, app / 'Contents/MacOS/nexodesk-keychain')
    shutil.copy2(args.updater, app / 'Contents/MacOS/nexodesk-updater')
    shutil.copy2(args.service, app / 'Contents/MacOS/service')
    for name in ('nexodesk-helper', 'service', 'nexodesk-keychain', 'nexodesk-updater'):
        (app / 'Contents/MacOS' / name).chmod(0o755)
    with (app / 'Contents/Info.plist').open('rb') as stream:
        info = plistlib.load(stream)
    if info.get('CFBundleIdentifier') != 'site.mclary.nexodesk':
        raise RuntimeError('Unexpected app bundle identity')
    info['CFBundleShortVersionString'] = args.version.split('-', 1)[0]
    info['CFBundleVersion'] = args.version.split('-', 1)[0]
    info['LSMinimumSystemVersion'] = MINIMUM_MACOS_TEXT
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
        normalize_arm64(binary)
    removed_rpaths = {str(binary): remove_build_host_rpaths(binary) for binary in binaries}
    # Emit every image's data before strict validation so one bad path does not
    # hide other dependency problems until another full CI run.
    print_macho_diagnostics(binaries, removed_rpaths)
    records = verify_links(app, executable, binaries)
    essential = ['NEXODESK_UPSTREAM.json', 'Cargo.toml', 'Cargo.lock', 'src/nexodesk.rs', 'src/lib.rs',
                 'src/core_main.rs', 'src/flutter_ffi.rs', 'src/common.rs', 'src/bridge_generated.rs',
                 'src/bridge_generated.io.rs', 'flutter/pubspec.yaml', 'flutter/pubspec.lock',
                 'flutter/lib/generated_bridge.dart', 'flutter/lib/generated_bridge.freezed.dart',
                 'libs/base/src/fs.rs', 'libs/base/src/fs/nexo_rate_budget.rs',
                 'src/ui_interface.rs', 'src/ui_cm_interface.rs']
    record = {'product': 'NexoDesk', 'version': args.version, 'platform': 'macos-arm64', 'architecture': 'arm64',
              'build_host': build_host,
              'removed_build_host_rpaths': {
                  Path(path).relative_to(app).as_posix(): values
                  for path, values in removed_rpaths.items() if values},
              'expected_engine_version': ENGINE_VERSION,
              'minimum_macos': MINIMUM_MACOS_TEXT, 'created_utc': datetime.now(timezone.utc).isoformat(),
              'features': ['flutter', 'screencapturekit'], 'hardware_codec': False,
              'release_profile': {'lto': os.environ.get('CARGO_PROFILE_RELEASE_LTO', 'true'),
                                  'codegen_units': os.environ.get('CARGO_PROFILE_RELEASE_CODEGEN_UNITS', '1'),
                                  'jobs': os.environ.get('CARGO_BUILD_JOBS')},
              'signing': 'ad-hoc' if args.signing_identity == '-' else 'certificate', 'notarized': False,
              'source_sha256': {name: digest(source / name) for name in essential},
              'input_sha256': {name: digest(getattr(args, name)) for name in ('core', 'service', 'helper', 'keychain', 'updater')},
              'toolchain': {name: run(*command) for name, command in {
                  'rust': ['rustc', '--version'], 'go': ['go', 'version'],
                  'flutter': ['flutter', '--version'], 'xcode': ['xcodebuild', '-version']}.items()},
              'mach_o': records}
    build_json = resources / 'NEXODESK-BUILD.json'
    build_json.write_text(json.dumps(record, indent=2, ensure_ascii=False) + '\n', encoding='utf-8')
    signature = sign(app, binaries, args.signing_identity, source / 'flutter/macos/Runner/Release.entitlements')
    smoke = check_signed_startup(executable, args.cross_arm64)
    # Keep the post-signing report outside the sealed app; do not invalidate its
    # resource signature by adding the result to the in-app build record.
    record['smoke_check'] = smoke
    if smoke['status'] == 'passed':
        record['engine_version'] = smoke['engine_version']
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
