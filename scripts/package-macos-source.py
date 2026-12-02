"""Archive the exact modified Mac source, generated bindings and build tooling."""
import argparse
import hashlib
import json
from pathlib import Path, PurePosixPath
import subprocess
import zipfile

ROOT = Path(__file__).resolve().parent.parent
COMMIT = '95cca3f661f635b3cc85c04935fe8d96d8f432ef'
HBB_COMMIT = 'fae47e024dd83cef6aaecde0aa7d11731df11649'


def source_files(source):
    files = {}
    for prefix, expected in [(Path(), COMMIT), (Path('libs/hbb_common'), HBB_COMMIT)]:
        folder = source / prefix
        meta = json.loads((folder / 'NEXODESK_UPSTREAM.json').read_text())
        if meta['commit'] != expected:
            raise RuntimeError('Unexpected upstream commit: ' + str(prefix))
        tree = json.loads((folder / 'NEXODESK_TREE.json').read_text())
        if tree.get('truncated'):
            raise RuntimeError('Incomplete upstream tree')
        for entry in tree['tree']:
            if entry['type'] != 'blob':
                continue
            relative = prefix / entry['path']
            file = (source / relative).resolve()
            if not file.is_relative_to(source) or not file.is_file():
                raise RuntimeError('Corresponding source file missing: ' + str(relative))
            files['rustdesk/' + relative.as_posix()] = (file, int(entry['mode'], 8))
        for name in ['NEXODESK_UPSTREAM.json', 'NEXODESK_TREE.json']:
            files['rustdesk/' + (prefix / name).as_posix()] = (folder / name, 0o100644)
    # These are intentionally absent from upstream Git, but are required to
    # reproduce the compiled ABI and platform-specific dependency resolution.
    for pattern in [
        'src/bridge_generated*.rs', 'flutter/lib/generated_bridge*.dart',
        'flutter/macos/Runner/bridge_generated.h', 'flutter/ios/Runner/bridge_generated.h',
        'flutter/macos/Podfile.lock', 'flutter/pubspec_overrides.yaml',
        'NEXODESK_MACOS*.json',
    ]:
        for file in source.glob(pattern):
            if file.is_file():
                files['rustdesk/' + file.relative_to(source).as_posix()] = (file, 0o100644)
    for overlay in (ROOT / 'desktop/overlays').rglob('*'):
        relative = overlay.relative_to(ROOT / 'desktop/overlays')
        if overlay.is_file() and relative.parts[0] in ('src', 'flutter', 'libs'):
            file = source / relative
            if not file.is_file():
                raise RuntimeError('Applied overlay missing: ' + str(relative))
            files['rustdesk/' + relative.as_posix()] = (file, 0o100644)
    # New generated Mac icon resources may have filenames beyond upstream's
    # asset catalogue. Include those exact resources, without traversing Pods.
    for file in (source / 'flutter/macos/Runner/Assets.xcassets').rglob('*'):
        if file.is_file() and not file.is_symlink():
            files['rustdesk/' + file.relative_to(source).as_posix()] = (file, 0o100644)
    return files


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--source', required=True)
    parser.add_argument('--output-dir', required=True)
    parser.add_argument('--version', default='0.3.0-preview')
    args = parser.parse_args()
    if not args.version or any(c not in '0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.-' for c in args.version):
        raise RuntimeError('Invalid version')
    source = Path(args.source).resolve()
    output = Path(args.output_dir).resolve()
    output.mkdir(parents=True, exist_ok=True)
    files = source_files(source)
    tracked = subprocess.check_output(['git', '-C', str(ROOT), 'ls-files', '-z']).decode().split('\0')
    if not any(name.startswith('scripts/') for name in tracked):
        raise RuntimeError('Commit the project build tooling before producing corresponding source')
    for name in tracked:
        if not name:
            continue
        path = PurePosixPath(name)
        if any(part in ('.tools', '.run', '.git', 'dist', 'data', 'agent-data', '__pycache__') for part in path.parts):
            raise RuntimeError('Private/cache directory unexpectedly tracked: ' + name)
        if path.name == '.env' or path.suffix in ('.key', '.pem', '.token', '.db', '.log', '.pyc'):
            raise RuntimeError('Private runtime file unexpectedly tracked: ' + name)
        file = ROOT / name
        if file.is_symlink() or not file.is_file():
            raise RuntimeError('Unexpected tracked source type: ' + name)
        mode = 0o100755 if file.suffix in ('.sh', '.command') else 0o100644
        files['nexodesk/' + name] = (file, mode)
    archive_path = output / f'NexoDesk-{args.version}-macos-arm64-source.zip'
    inventory = {}
    with zipfile.ZipFile(archive_path, 'w', zipfile.ZIP_DEFLATED, compresslevel=7) as archive:
        for name, (file, mode) in sorted(files.items()):
            data = file.read_bytes()
            inventory[name] = hashlib.sha256(data).hexdigest()
            entry = zipfile.ZipInfo(name)
            entry.create_system = 3
            entry.external_attr = mode << 16
            entry.compress_type = zipfile.ZIP_DEFLATED
            archive.writestr(entry, data)
        archive.writestr('SOURCE-SHA256.json', json.dumps(inventory, indent=2))
    checksum_file = output / 'SHA256SUMS.txt'
    existing = checksum_file.read_text().splitlines() if checksum_file.exists() else []
    existing = [line for line in existing if not line.endswith('  ' + archive_path.name)]
    existing.append(hashlib.sha256(archive_path.read_bytes()).hexdigest() + '  ' + archive_path.name)
    checksum_file.write_text('\n'.join(existing) + '\n', encoding='ascii')
    print(str(archive_path))


if __name__ == '__main__':
    main()
