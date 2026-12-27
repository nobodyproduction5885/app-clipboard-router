#!/usr/bin/env python3
"""Read-only byte check of an extracted portable delivery. Does not launch code."""
from __future__ import annotations
import argparse,hashlib,json,pathlib,sys

def verify(root:pathlib.Path)->dict:
    index=json.loads((root/'PORTABLE-INVENTORY.json').read_text(encoding='utf-8'))
    expected={r['path']:r for r in index['files']}
    observed={p.relative_to(root).as_posix() for p in root.rglob('*') if p.is_file() and p.name!='PORTABLE-INVENTORY.json'}
    if observed!=set(expected):raise ValueError('Extracted file membership differs from the delivered inventory')
    for name,row in expected.items():
        relative=pathlib.PurePosixPath(name)
        if relative.is_absolute() or '..' in relative.parts or '\\' in name:raise ValueError('Unsafe inventory path')
        file=root.joinpath(*relative.parts)
        if file.is_symlink() or file.stat().st_size!=row['bytes']:raise ValueError('File type/size mismatch: '+name)
        h=hashlib.sha256()
        with file.open('rb') as f:
            for chunk in iter(lambda:f.read(1024*1024),b''):h.update(chunk)
        if h.hexdigest()!=row['sha256']:raise ValueError('File digest mismatch: '+name)
    return {'integrity':'PASS','files':len(expected),'execution':'NOT_RUN','authenticity':'Requires the external expected ZIP hash; inventory alone is not publisher authentication.'}
if __name__=='__main__':
    parser=argparse.ArgumentParser();parser.add_argument('root',type=pathlib.Path);args=parser.parse_args()
    try:print(json.dumps(verify(args.root),indent=2))
    except Exception as error:print(str(error),file=sys.stderr);sys.exit(1)
