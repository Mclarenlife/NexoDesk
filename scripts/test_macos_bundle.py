"""Regression checks for bundle validation; no macOS tools required."""
import importlib.util
from pathlib import Path
import struct
import tempfile
import unittest
from unittest.mock import patch

SPEC = importlib.util.spec_from_file_location('macos_bundle', Path(__file__).with_name('macos-bundle.py'))
bundle = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(bundle)


class DependencyValidationTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix='nexodesk-dyld-test-')
        self.addCleanup(self.temporary.cleanup)
        self.app = (Path(self.temporary.name) / 'NexoDesk.app').resolve()
        self.commands = {}
        self.main = self.image('Contents/MacOS/NexoDesk', executable=True)
        self.tool = patch.object(bundle, 'run', side_effect=self.run_tool)
        self.tool.start()
        self.addCleanup(self.tool.stop)

    def run_tool(self, tool, *args):
        if tool == 'lipo':
            return 'arm64'
        if tool == 'otool' and args[0] == '-l':
            return self.commands[Path(args[1]).resolve()]
        self.fail(f'Unexpected tool: {tool} {args}')

    def image(self, relative, executable=False, rpaths=(), loads=(), identity=None):
        path = self.app / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(struct.pack('<IIII', 0xfeedfacf, 0x100000c, 0, 2 if executable else 6))
        self.configure(path, rpaths, loads, identity)
        return path

    def configure(self, path, rpaths=(), loads=(), identity=None):
        commands = ['cmd LC_BUILD_VERSION\ncmdsize 32\nplatform MACOS\nminos 12.3.0\nsdk 15.0']
        for value in rpaths:
            commands.append(f'cmd LC_RPATH\ncmdsize 64\npath {value} (offset 12)')
        for value in loads:
            commands.append(f'cmd LC_LOAD_DYLIB\ncmdsize 64\nname {value} (offset 24)')
        if identity:
            commands.append(f'cmd LC_ID_DYLIB\ncmdsize 64\nname {identity} (offset 24)')
        self.commands[path.resolve()] = '\n'.join(commands)

    def verify(self):
        return bundle.verify_links(self.app, self.main, list(self.commands))

    def test_framework_directory_does_not_replace_missing_runpath(self):
        self.image('Contents/Frameworks/libcore.dylib')
        self.configure(self.main, loads=['@rpath/libcore.dylib'])
        with self.assertRaisesRegex(RuntimeError, 'Unresolved bundled'):
            self.verify()

    def test_helper_cannot_borrow_main_executable_runpaths(self):
        self.image('Contents/Frameworks/libcore.dylib')
        self.configure(self.main, rpaths=['@executable_path/../Frameworks'],
                       loads=['@rpath/libcore.dylib'])
        self.image('Contents/MacOS/helper', executable=True, loads=['@rpath/libcore.dylib'])
        with self.assertRaisesRegex(RuntimeError, 'Unresolved bundled'):
            self.verify()

    def test_loader_chain_resolves_nested_library_and_ignores_library_id(self):
        self.configure(self.main, rpaths=['@executable_path/../Frameworks'],
                       loads=['@rpath/libcore.dylib'])
        self.image('Contents/Frameworks/libcore.dylib', rpaths=['@loader_path/Private'],
                   loads=['@rpath/libnested.dylib'], identity='/build-machine/libcore.dylib')
        self.image('Contents/Frameworks/Private/libnested.dylib',
                   loads=['@loader_path/../libcore.dylib'])
        records = self.verify()
        self.assertEqual(len(records), 3)
        self.assertFalse(any('/build-machine/libcore.dylib' in item['dependencies'] for item in records))

    def test_existing_non_macho_file_cannot_satisfy_dependency(self):
        self.configure(self.main, rpaths=['@executable_path/../Frameworks'],
                       loads=['@rpath/libcore.dylib'])
        fake_library = self.app / 'Contents/Frameworks/libcore.dylib'
        fake_library.parent.mkdir(parents=True)
        fake_library.write_text('not a dynamic library')
        with self.assertRaisesRegex(RuntimeError, 'Unresolved bundled'):
            self.verify()


class StartupValidationTests(unittest.TestCase):
    executable = Path('/NexoDesk.app/Contents/MacOS/NexoDesk')

    def test_engine_version_is_separate_from_bundle_version(self):
        completed = bundle.subprocess.CompletedProcess([], 0, '1.5.3\n', '')
        with patch.dict(bundle.os.environ, {'DYLD_LIBRARY_PATH': '/developer/libs'}):
            with patch.object(bundle.subprocess, 'run', return_value=completed) as execute:
                record = bundle.smoke_version(self.executable)
        self.assertEqual(record['engine_version'], '1.5.3')
        self.assertEqual(record['stdout'], '1.5.3\n')
        self.assertEqual(execute.call_args.args[0], [str(self.executable), '--version'])
        self.assertEqual(execute.call_args.kwargs['timeout'], 20)
        self.assertNotIn('DYLD_LIBRARY_PATH', execute.call_args.kwargs['env'])

    def test_dyld_failure_stops_packaging(self):
        completed = bundle.subprocess.CompletedProcess([], -6, '', 'dyld: Library not loaded')
        with patch.object(bundle.subprocess, 'run', return_value=completed):
            with self.assertRaisesRegex(RuntimeError, 'Library not loaded'):
                bundle.smoke_version(self.executable)

    def test_bundle_version_does_not_satisfy_engine_check(self):
        completed = bundle.subprocess.CompletedProcess([], 0, '0.2.0\n', '')
        with patch.object(bundle.subprocess, 'run', return_value=completed):
            with self.assertRaisesRegex(RuntimeError, 'expected 1.5.3'):
                bundle.smoke_version(self.executable)

    def test_startup_timeout_stops_packaging(self):
        timeout = bundle.subprocess.TimeoutExpired([str(self.executable), '--version'], 20)
        with patch.object(bundle.subprocess, 'run', side_effect=timeout):
            with self.assertRaisesRegex(RuntimeError, 'timed out after 20s'):
                bundle.smoke_version(self.executable)


if __name__ == '__main__':
    unittest.main()
