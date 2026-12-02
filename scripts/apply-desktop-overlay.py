"""Apply the small, reviewable NexoDesk delta to the pinned upstream source.

The upstream source remains reproducible from scripts/fetch-rustdesk-source.py.
Only fixed, expected snippets are changed; unexpected versions fail closed.
"""
import argparse
import json
from pathlib import Path
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent
COMMIT='95cca3f661f635b3cc85c04935fe8d96d8f432ef'

def replace_once(root, relative, old, new):
    target=root/relative
    text=target.read_text(encoding='utf-8')
    if new in text:
        return
    if text.count(old)!=1:
        raise RuntimeError(f'Unexpected upstream context: {relative}')
    target.write_text(text.replace(old,new,1),encoding='utf-8')

def replace_exact_count(root, relative, old, new, count):
    target=root/relative
    text=target.read_text(encoding='utf-8')
    if old not in text and text.count(new)==count:
        return
    if text.count(old)!=count or new in text:
        raise RuntimeError(f'Unexpected upstream context: {relative}')
    target.write_text(text.replace(old,new),encoding='utf-8')

def apply_macos_identity(source):
    # Build identity only. Keep upstream copyright, FFI/library names and the
    # private in-process Flutter method channel intact.
    prefix='flutter/macos/'
    config=prefix+'Runner/Configs/AppInfo.xcconfig'
    replace_once(source,config,'PRODUCT_NAME = RustDesk','PRODUCT_NAME = NexoDesk')
    replace_once(source,config,'PRODUCT_BUNDLE_IDENTIFIER = com.carriez.flutterHbb','PRODUCT_BUNDLE_IDENTIFIER = site.mclary.nexodesk')
    info=prefix+'Runner/Info.plist'
    replace_once(source,info,'<string>com.carriez.rustdesk</string>','<string>site.mclary.nexodesk</string>')
    replace_once(source,info,'<string>rustdesk</string>','<string>nexodesk</string>')
    project=prefix+'Runner.xcodeproj/project.pbxproj'
    replace_exact_count(source,project,'RustDesk.app','NexoDesk.app',4)
    replace_exact_count(source,project,'PRODUCT_BUNDLE_IDENTIFIER = com.carriez.rustdesk;','PRODUCT_BUNDLE_IDENTIFIER = site.mclary.nexodesk;',3)
    # Each distributor must configure its own signing team on macOS.
    replace_exact_count(source,project,'DEVELOPMENT_TEAM = HZF9JMC8YN;','DEVELOPMENT_TEAM = "";',3)
    replace_exact_count(source,prefix+'Runner.xcodeproj/xcshareddata/xcschemes/Runner.xcscheme','BuildableName = "RustDesk.app"','BuildableName = "NexoDesk.app"',4)
    # Swift's default module follows PRODUCT_NAME; XIB class lookup must follow.
    replace_exact_count(source,prefix+'Runner/Base.lproj/MainMenu.xib','customModule="RustDesk"','customModule="NexoDesk"',2)

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument('--source',default=str(ROOT/'.tools/rustdesk-src/rustdesk-1.5.3'))
    parser.add_argument('--macos-only',action='store_true',help='Apply only macOS build identity, without rewriting other overlays')
    args=parser.parse_args()
    source=Path(args.source).resolve()
    metadata=json.loads((source/'NEXODESK_UPSTREAM.json').read_text(encoding='utf-8'))
    if metadata['commit']!=COMMIT:
        raise RuntimeError('Only the verified upstream commit is supported')
    if args.macos_only:
        apply_macos_identity(source)
        print('Applied NexoDesk macOS identity; build and permission verification require macOS')
        return
    overlay=ROOT/'desktop/overlays'
    for file in overlay.rglob('*'):
        if file.is_file() and file.relative_to(overlay).parts[0] in ('src', 'flutter'):
            destination=source/file.relative_to(overlay)
            destination.parent.mkdir(parents=True,exist_ok=True)
            shutil.copyfile(file,destination)
    replace_once(source,'src/lib.rs','mod keyboard;','mod keyboard;\nmod nexodesk;')
    replace_once(source,'src/core_main.rs','pub fn core_main() -> Option<CoreMainAction> {','pub fn core_main() -> Option<CoreMainAction> {\n    crate::nexodesk::configure();')
    replace_once(source,'src/flutter_ffi.rs','fn initialize(app_dir: &str, custom_client_config: &str) {','fn initialize(app_dir: &str, custom_client_config: &str) {\n    crate::nexodesk::configure();')
    for signature in ['pub fn load_custom_client() {', 'pub fn read_custom_client(config: &str) {']:
        replace_once(source,'src/common.rs',signature,signature+'\n    if crate::nexodesk::owns_configuration() {\n        crate::nexodesk::configure();\n        return;\n    }')
    replace_once(source,'src/common.rs','pub fn get_api_server(api: String, custom: String) -> String {','pub fn get_api_server(api: String, custom: String) -> String {\n    if crate::nexodesk::owns_configuration() {\n        return String::new();\n    }')
    replace_once(source,'src/hbbs_http/sync.rs','    std::thread::spawn(move || start_hbbs_sync_async());','    if !crate::nexodesk::owns_configuration() {\n        std::thread::spawn(move || start_hbbs_sync_async());\n    }')
    replace_once(source,'src/privacy_mode/win_topmost_window.rs','"RuntimeBroker_rustdesk.exe"','"RuntimeBroker_nexodesk.exe"')
    replace_once(source,'flutter/lib/main.dart',"import 'common.dart';","import 'common.dart';\nimport 'nexodesk/engine.dart';")
    replace_once(source,'flutter/lib/main.dart','void runMainApp(bool startService) async {\n  // register uni links\n  await initEnv(kAppTypeMain);\n  checkUpdate();','void runMainApp(bool startService) async {\n  // register uni links\n  await initEnv(kAppTypeMain);\n  await configureNexoDeskEngine();')
    replace_once(source,'flutter/windows/CMakeLists.txt','project(rustdesk LANGUAGES CXX)','project(nexodesk LANGUAGES CXX)')
    replace_once(source,'flutter/windows/CMakeLists.txt','set(BINARY_NAME "rustdesk")','set(BINARY_NAME "NexoDesk")')
    replace_once(source,'flutter/windows/runner/win32_window.cpp','L"FLUTTER_RUNNER_WIN32_WINDOW"','L"NEXODESK_RUNNER_WIN32_WINDOW"')
    replace_once(source,'flutter/windows/runner/main.cpp','std::wstring app_name = L"RustDesk";','std::wstring app_name = L"NexoDesk";')
    for old,new in [
        ('"Purslane Tech Pte. Ltd."','"NexoDesk"'),
        ('"RustDesk Remote Desktop"','"NexoDesk 私有远程控制"'),
        ('"InternalName", "rustdesk"','"InternalName", "NexoDesk"'),
        ('"OriginalFilename", "rustdesk.exe"','"OriginalFilename", "NexoDesk.exe"'),
        ('"ProductName", "RustDesk"','"ProductName", "NexoDesk"'),
    ]:
        replace_once(source,'flutter/windows/runner/Runner.rc',old,new)
    apply_macos_identity(source)
    subprocess.run([sys.executable, str(ROOT/'scripts/apply-remote-experience.py'), str(source)], check=True)
    print('Applied NexoDesk source profile, private initialization and desktop UI')

if __name__=='__main__':
    main()
