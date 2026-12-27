"""Independent v1 file identities matching the selected nwbuild kit's inventory.
No acceptance is inferred from hashes. Runtime/build outputs are distinct.
"""
from __future__ import annotations
import hashlib
import pathlib
import stat

ANY_DIR = {'.git', 'node_modules', '__pycache__'}
ROOT_DIR = {'dist','build','.artifacts','.nwbuild','test-results','playwright-report'}
ROOT_FILE = {'BUILD-MANIFEST.json','DELIVERY-REPORT.json','DELIVERY-INVENTORY.json','ACCEPTANCE-EVIDENCE.json'}

def sha(path: pathlib.Path) -> str:
    h=hashlib.sha256()
    with path.open('rb') as f:
        for block in iter(lambda:f.read(1024*1024),b''): h.update(block)
    return h.hexdigest()

def inventory(root: pathlib.Path, source: bool = True) -> list[dict]:
    rows=[]
    for path in sorted(root.rglob('*')):
        relative=path.relative_to(root)
        if source and (any(part in ANY_DIR for part in relative.parts) or relative.parts[0] in ROOT_DIR or len(relative.parts)==1 and relative.name in ROOT_FILE): continue
        if path.is_symlink(): raise ValueError(f'Symlink refused: {relative}')
        if path.is_dir(): continue
        mode=path.stat().st_mode
        if not stat.S_ISREG(mode): raise ValueError(f'Nonregular file refused: {relative}')
        rows.append({'path':relative.as_posix(),'bytes':path.stat().st_size,'executable':bool(mode & 0o111),'sha256':sha(path)})
    return sorted(rows,key=lambda r:r['path'])

def digest(rows: list[dict]) -> str:
    value=''.join(f"{r['path']}\0{r['bytes']}\0{1 if r['executable'] else 0}\0{r['sha256']}\n" for r in rows)
    return hashlib.sha256(value.encode('utf-8')).hexdigest()
