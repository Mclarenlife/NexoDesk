"""Fetch the pinned upstream tree; verify every file against its Git blob SHA-1.

This avoids Git/codeload stalls on constrained networks. It does not execute
upstream scripts. Git submodules are reported separately and are not invented.
"""
import argparse
import concurrent.futures
import hashlib
import json
import os
from pathlib import Path
import re
import time
import urllib.request

COMMIT = '95cca3f661f635b3cc85c04935fe8d96d8f432ef'
REPOSITORY = 'rustdesk/rustdesk'

def blob_hash(data):
    return hashlib.sha1(b'blob ' + str(len(data)).encode() + b'\0' + data).hexdigest()

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--tree', help='Optional previously saved GitHub recursive tree JSON')
    parser.add_argument('--destination', required=True)
    parser.add_argument('--workers', type=int, default=32)
    parser.add_argument('--repository', default=REPOSITORY)
    parser.add_argument('--commit', default=COMMIT)
    parser.add_argument('--tag', default='1.5.3')
    args = parser.parse_args()
    if not re.fullmatch(r'[0-9a-f]{40}', args.commit) or not re.fullmatch(r'[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+',args.repository):
        raise RuntimeError('Use an exact Git commit and owner/repository name')
    root = Path(args.destination).resolve()
    root.mkdir(parents=True, exist_ok=True)
    if args.tree:
        tree = json.loads(Path(args.tree).read_text(encoding='utf-8-sig'))
    else:
        request=urllib.request.Request(f'https://api.github.com/repos/{args.repository}/git/trees/{args.commit}?recursive=1',headers={'User-Agent':'NexoDesk-source-builder/0.2'})
        with urllib.request.urlopen(request,timeout=45) as response:
            tree=json.load(response)
    if tree.get('truncated'):
        raise RuntimeError('The upstream recursive tree is incomplete')
    entries = [entry for entry in tree['tree'] if entry['type'] == 'blob']
    # Windows UI is enough to start authoring while the remaining source arrives.
    entries.sort(key=lambda e: (not e['path'].startswith('flutter/'), e['size']))

    def fetch(entry):
        relative = Path(entry['path'])
        target = (root / relative).resolve()
        if not target.is_relative_to(root) or relative.is_absolute():
            raise RuntimeError('Unsafe upstream path')
        if entry['mode'] not in ('100644', '100755'):
            raise RuntimeError('Unsupported upstream file mode: ' + entry['path'])
        if target.is_file() and blob_hash(target.read_bytes()) == entry['sha']:
            if os.name != 'nt':
                target.chmod(int(entry['mode'], 8) & 0o777)
            return
        url = f'https://raw.githubusercontent.com/{args.repository}/{args.commit}/{entry["path"]}'
        for attempt in range(4):
            try:
                req = urllib.request.Request(url, headers={'User-Agent':'NexoDesk-source-builder/0.2'})
                with urllib.request.urlopen(req, timeout=45) as response:
                    data = response.read(entry['size'] + 1)
                if len(data) != entry['size'] or blob_hash(data) != entry['sha']:
                    raise RuntimeError('Upstream Git blob verification failed: '+entry['path'])
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(data)
                if os.name != 'nt':
                    target.chmod(int(entry['mode'], 8) & 0o777)
                return
            except Exception:
                if attempt == 3:
                    raise
                time.sleep(attempt + 1)

    failures=[]
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
        futures={pool.submit(fetch,entry):entry['path'] for entry in entries}
        for number, future in enumerate(concurrent.futures.as_completed(futures), 1):
            try:
                future.result()
            except Exception as error:
                failures.append(futures[future])
                print('Failed:',futures[future],type(error).__name__,flush=True)
            if number % 100 == 0 or number == len(entries):
                print(f'Verified {number}/{len(entries)} source files',flush=True)
    if failures:
        raise SystemExit(f'{len(failures)} files need retry; rerun resumes verified files')
    (root / 'NEXODESK_UPSTREAM.json').write_text(json.dumps({'repository':args.repository,'commit':args.commit,'tag':args.tag,'submodules':[e for e in tree['tree'] if e['type']=='commit']},indent=2),encoding='utf-8')
    (root / 'NEXODESK_TREE.json').write_text(json.dumps(tree,indent=2),encoding='utf-8')

if __name__=='__main__':
    main()
