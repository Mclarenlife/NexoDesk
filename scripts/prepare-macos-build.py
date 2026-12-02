"""Apply the pinned upstream arm64 Flutter changes to an isolated Mac tree."""
import argparse
import json
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
COMMIT = '95cca3f661f635b3cc85c04935fe8d96d8f432ef'


def replace(text, old, new, count, name):
    if text.count(new) == count and old not in text.replace(new, ''):
        return text
    if text.count(old) != count or new in text:
        raise RuntimeError(f'Unexpected or partially patched {name}: {old}')
    return text.replace(old, new)


def prepare(source, flutter_root=None):
    if source == (ROOT / '.tools/rustdesk-src/rustdesk-1.5.3').resolve():
        raise RuntimeError('Use an isolated Mac source tree; the Windows tree must remain unchanged')
    metadata = json.loads((source / 'NEXODESK_UPSTREAM.json').read_text(encoding='utf-8'))
    if metadata['commit'] != COMMIT or not (source / 'src/nexodesk.rs').is_file():
        raise RuntimeError('Prepare the pinned upstream source and apply the NexoDesk overlay first')
    common_path = source / 'flutter/lib/common.dart'
    common = common_path.read_text(encoding='utf-8')
    common = replace(common, 'dialogTheme: DialogTheme(', 'dialogTheme: DialogThemeData(', 2, 'common.dart')
    common = replace(common, 'tabBarTheme: const TabBarTheme(', 'tabBarTheme: const TabBarThemeData(', 2, 'common.dart')
    light, dark = common.split('static ThemeData darkTheme = ThemeData(', 1)
    for name, segment, color in [('light', light, 'Colors.white'), ('dark', dark, 'Color(0xFF18191E)')]:
        patched = replace(segment, 'dialogTheme: DialogThemeData(\n',
                          f'dialogTheme: DialogThemeData(\n      backgroundColor: {color},\n', 1, name)
        if name == 'light':
            light = patched
        else:
            dark = patched
    common_path.write_text(light + 'static ThemeData darkTheme = ThemeData(' + dark, encoding='utf-8')
    pubspec_path = source / 'flutter/pubspec.yaml'
    pubspec = pubspec_path.read_text(encoding='utf-8')
    pubspec = replace(pubspec, 'extended_text: 14.0.0', 'extended_text: 15.0.2', 1, 'pubspec')
    pubspec = replace(pubspec, 'google_fonts: ^6.2.1', 'google_fonts: ^8.1.0', 1, 'pubspec')
    pubspec_path.write_text(pubspec, encoding='utf-8')
    for relative, old, new in [
        ('flutter/macos/Podfile', "platform :osx, '10.14'", "platform :osx, '12.3'"),
        ('Cargo.toml', 'osx_minimum_system_version = "10.14"', 'osx_minimum_system_version = "12.3"'),
    ]:
        path = source / relative
        path.write_text(replace(path.read_text(encoding='utf-8'), old, new, 1, relative), encoding='utf-8')
    project_path = source / 'flutter/macos/Runner.xcodeproj/project.pbxproj'
    project = project_path.read_text(encoding='utf-8')
    versions = re.findall(r'MACOSX_DEPLOYMENT_TARGET = ([\d.]+);', project)
    if not versions or set(versions) - {'10.14', '12.3'}:
        raise RuntimeError('Unexpected Xcode deployment targets')
    project = project.replace('MACOSX_DEPLOYMENT_TARGET = 10.14;', 'MACOSX_DEPLOYMENT_TARGET = 12.3;')
    # The pinned tree refers to a header that is absent; the generated FFI header
    # is the actual bridging header in all three configurations.
    project = project.replace('SWIFT_OBJC_BRIDGING_HEADER = "Runner/Runner-Bridging-Header.h";',
                              'SWIFT_OBJC_BRIDGING_HEADER = Runner/bridge_generated.h;')
    project_path.write_text(project, encoding='utf-8')
    if flutter_root:
        binding_path = flutter_root / 'packages/flutter/lib/src/scheduler/binding.dart'
        binding = binding_path.read_text(encoding='utf-8')
        old = '_setFramesEnabledState(false);'
        new = '//_setFramesEnabledState(false);'
        # Same workaround as the pinned upstream CI. SDK must be a dedicated
        # checkout, never the shared SDK used for a Windows build.
        binding = replace(binding, old, new, 1, 'Flutter scheduler workaround')
        binding_path.write_text(binding, encoding='utf-8')
    print('Prepared isolated Mac source: Flutter 3.44.9, engine deployment target macOS 12.3')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', required=True, type=Path)
    parser.add_argument('--flutter-root', type=Path)
    args = parser.parse_args()
    prepare(args.source.resolve(), args.flutter_root.resolve() if args.flutter_root else None)
