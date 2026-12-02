"""Package only a verified native build and its corresponding project source.

Build caches, local credentials, device state and deployment keys are excluded
by allowlists. An incomplete Flutter build is never turned into a client zip.
"""
import argparse, hashlib, json, re, shutil, zipfile
from pathlib import Path

ROOT=Path(__file__).resolve().parent.parent

def main():
    parser=argparse.ArgumentParser()
    parser.add_argument('--source',default=str(ROOT/'.tools/rustdesk-src/rustdesk-1.5.3'))
    parser.add_argument('--version',default='0.3.0-preview')
    parser.add_argument('--vc-runtime-dir',required=True,help='Visual Studio x64 Microsoft.VC143.CRT redistributable directory')
    args=parser.parse_args()
    source=Path(args.source).resolve()
    if any(c not in 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-' for c in args.version):
        raise RuntimeError('Invalid version')
    release=source/'flutter/build/windows/x64/runner/Release'
    if not release.is_dir():
        release=source/'flutter/build/windows/runner/Release'
    required=['NexoDesk.exe','librustdesk.dll','flutter_windows.dll','data/app.so','data/icudtl.dat','data/flutter_assets/AssetManifest.bin']
    plugin_cmake=(source/'flutter/windows/flutter/generated_plugins.cmake').read_text()
    plugin_list=re.search(r'list\(APPEND FLUTTER_PLUGIN_LIST\s+(.*?)\)',plugin_cmake,re.S)
    if not plugin_list:raise RuntimeError('Native plugin manifest is missing')
    required.extend(name+'_plugin.dll' for name in plugin_list.group(1).split())
    for name in required:
        if not (release/name).is_file():
            raise RuntimeError('Native client build is incomplete: '+name)
    core=source/'target/release/librustdesk.dll'
    if not core.is_file() or hashlib.sha256(core.read_bytes()).digest()!=hashlib.sha256((release/'librustdesk.dll').read_bytes()).digest():
        raise RuntimeError('Packaged core must match the locally compiled fork')
    record_path=source/'target/release/nexodesk-core-build.json'
    record=json.loads(record_path.read_text(encoding='utf-8-sig'))
    if record.get('core_sha256','').lower()!=hashlib.sha256(core.read_bytes()).hexdigest():
        raise RuntimeError('Core DLL does not match the successful build record')
    essential=['src/nexodesk.rs','src/lib.rs','src/core_main.rs','src/flutter_ffi.rs','src/common.rs','src/bridge_generated.rs','src/bridge_generated.io.rs','Cargo.toml','Cargo.lock']
    source_hashes=record.get('source_sha256',{})
    if any(name not in source_hashes for name in essential):raise RuntimeError('Incomplete core source build record')
    for name,digest in source_hashes.items():
        path=(source/name).resolve()
        if not path.is_relative_to(source) or hashlib.sha256(path.read_bytes()).hexdigest()!=digest.lower():
            raise RuntimeError('Source changed since core compilation: '+name)
    helper=ROOT/'dist/nexodesk-helper.exe'
    updater=ROOT/'dist/nexodesk-updater.exe'
    virtual=source/'target/release/deps/dylib_virtual_display.dll'
    for file in [helper,updater,virtual,source/'LICENCE']:
        if not file.is_file(): raise RuntimeError('Required file missing: '+str(file))
    runtime=Path(args.vc_runtime_dir).resolve()
    for name in ['msvcp140.dll','vcruntime140.dll','vcruntime140_1.dll']:
        if not (runtime/name).is_file():raise RuntimeError('Missing redistributable VC runtime: '+name)
    stage=ROOT/'dist'/f'NexoDesk-{args.version}-windows-x64'
    if stage.exists(): raise RuntimeError('Use a new version or explicitly clean the previous staging directory')
    # The successful CMake install manifest is the runtime allowlist. An
    # accidental state file, log or private credential beside the EXE cannot
    # silently become part of the distribution.
    installed=set(required)
    manifest=release.parents[1]/'install_manifest.txt'
    for line in manifest.read_text().splitlines():
        file=Path(line).resolve()
        if not file.is_relative_to(release):raise RuntimeError('Unexpected install destination: '+str(file))
        installed.add(file.relative_to(release).as_posix())
    for name in sorted(installed):
        file=release/name
        if file.name in ('.env','agent.json','server.env') or file.suffix.lower() in ('.key','.pem','.token','.db','.log'):
            raise RuntimeError('Private runtime file in installation manifest: '+name)
        if not file.is_file():raise RuntimeError('Installed runtime file missing: '+name)
        destination=stage/name
        destination.parent.mkdir(parents=True,exist_ok=True)
        shutil.copy2(file,destination)
    shutil.copy2(helper,stage/helper.name)
    shutil.copy2(updater,stage/updater.name)
    shutil.copy2(virtual,stage/virtual.name)
    for file in runtime.glob('*.dll'):
        destination=stage/file.name
        if destination.exists():raise RuntimeError('VC runtime would overwrite an application file: '+file.name)
        shutil.copy2(file,destination)
    shutil.copy2(source/'LICENCE',stage/'LICENCE-RustDesk-AGPL-3.0.txt')
    shutil.copy2(ROOT/'desktop/UPSTREAM.md',stage/'源码与许可.md')
    shutil.copy2(ROOT/'docs/开始使用.md',stage/'开始使用.md')
    shutil.copy2(record_path,stage/'CORE-BUILD.json')
    (stage/'BUILD.json').write_text(json.dumps({'product':'NexoDesk','version':args.version,'platform':'windows-x64','upstream':json.loads((source/'NEXODESK_UPSTREAM.json').read_text()),'core_sha256':hashlib.sha256(core.read_bytes()).hexdigest(),'management_origin':'https://desk.mclary.site'},ensure_ascii=False,indent=2),encoding='utf-8')
    source_zip=ROOT/'dist'/f'NexoDesk-{args.version}-source.zip'
    files={}
    # Exact downloaded source manifest, plus generated bridge files and overlays.
    for tree_path,prefix in [(ROOT/'.tools/rustdesk-tree.json',Path()),(ROOT/'.tools/hbb-common-tree.json',Path('libs/hbb_common'))]:
        tree=json.loads(tree_path.read_text(encoding='utf-8-sig'))
        for item in tree['tree']:
            if item['type']=='blob':
                relative=prefix/item['path']
                files['rustdesk/'+relative.as_posix()]=source/relative
    for base in [ROOT/'desktop/overlays/src', ROOT/'desktop/overlays/flutter', ROOT/'desktop/overlays/libs']:
        for file in base.rglob('*'):
            if file.is_file():
                relative=file.relative_to(ROOT/'desktop/overlays')
                files['rustdesk/'+relative.as_posix()]=source/relative
    for pattern in ['src/bridge_generated*.rs','flutter/lib/generated_bridge*.dart','flutter/macos/Runner/bridge_generated.h']:
        for file in source.glob(pattern): files['rustdesk/'+file.relative_to(source).as_posix()]=file
    for directory in ['cmd','internal','scripts','desktop','deploy','docs']:
        for file in (ROOT/directory).rglob('*'):
            if file.is_file() and '.git' not in file.parts and 'rustdesk' not in file.relative_to(ROOT).parts[1:]:
                if file.suffix in ('.py','.ps1','.sh','.go','.dart','.rs','.swift','.md','.svg','.png','.ico','.css','.js','.html','.service','.timer','.conf','.example','.json','.toml','.yaml','.yml','.txt','.cmake','.patch','.diff','.xcconfig','.plist','.pbxproj','.xcscheme','.xib') or file.name in ('AGENTS.md','Caddyfile'):
                    files['nexodesk/'+file.relative_to(ROOT).as_posix()]=file
    for name in ['go.mod','go.sum','README.md','.gitignore']:
        files['nexodesk/'+name]=ROOT/name
    for name in ['rustdesk-tree.json','hbb-common-tree.json']:
        files['nexodesk/desktop/'+name]=ROOT/'.tools'/name
    files['rustdesk/NEXODESK_UPSTREAM.json']=source/'NEXODESK_UPSTREAM.json'
    files['rustdesk/libs/hbb_common/NEXODESK_UPSTREAM.json']=source/'libs/hbb_common/NEXODESK_UPSTREAM.json'
    with zipfile.ZipFile(source_zip,'w',zipfile.ZIP_DEFLATED,compresslevel=7) as archive:
        for arcname,file in sorted(files.items()):
            if not file.is_file(): raise RuntimeError('Corresponding source missing: '+arcname)
            archive.write(file,arcname)
    binary_zip=Path(str(stage)+'.zip')
    with zipfile.ZipFile(binary_zip,'w',zipfile.ZIP_DEFLATED,compresslevel=7) as archive:
        for file in stage.rglob('*'):
            if file.is_file():archive.write(file,stage.name+'/'+file.relative_to(stage).as_posix())
    checksums=ROOT/'dist'/f'NexoDesk-{args.version}-SHA256SUMS.txt'
    checksums.write_text('\n'.join(hashlib.sha256(file.read_bytes()).hexdigest()+'  '+file.name for file in [binary_zip,source_zip])+'\n',encoding='ascii')
    print('Packaged native client, corresponding source and SHA256 manifest')
    print(binary_zip)
    print(source_zip)

if __name__=='__main__':main()
