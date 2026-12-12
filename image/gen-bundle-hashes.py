#!/usr/bin/env python3
"""把 apps/*/manifest.json 的 files 段刷新为 bundle 内文件的 SHA256。

install 时 netd 逐文件校验（internal/apps.verifyBundle）。改了任何
Manager 脚本/图标后必须重跑本脚本，否则安装会因哈希不符被拒——
这是故意的（防镜像里夹带与源码不一致的 bundle）。
用法: image/gen-bundle-hashes.py [--check]
"""
import hashlib, json, os, sys

BASE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "apps")
check = "--check" in sys.argv
bad = 0
for app in sorted(os.listdir(BASE)):
    d = os.path.join(BASE, app)
    mp = os.path.join(d, "manifest.json")
    if not os.path.isfile(mp):
        continue
    man = json.load(open(mp, encoding="utf-8"))
    files = {}
    for name in sorted(os.listdir(d)):
        if name == "manifest.json":
            continue
        p = os.path.join(d, name)
        if os.path.isfile(p) and not os.path.islink(p):
            files[name] = hashlib.sha256(open(p, "rb").read()).hexdigest()
    if man.get("files") == files:
        print(f"{app}: ok ({len(files)} files)")
        continue
    if check:
        print(f"{app}: STALE manifest files != bundle contents; run image/gen-bundle-hashes.py")
        bad += 1
        continue
    man["files"] = files
    with open(mp, "w", encoding="utf-8") as f:
        json.dump(man, f, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
        f.write("\n")
    print(f"{app}: files updated ({len(files)} files)")
sys.exit(1 if bad else 0)
