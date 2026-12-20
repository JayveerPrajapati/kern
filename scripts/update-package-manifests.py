#!/usr/bin/env python3
"""Stamp release version + Windows SHA256 into packaged manifests.

Reads the committed templates under packaging/ (which carry
__KERN_VERSION__ / __KERN_SHA256__ placeholders), substitutes the real tag and
the SHA256 of dist/kern-windows-amd64.zip, and writes ready-to-publish copies
under --out. The release workflow uploads these next to the archives so Scoop
and WinGet manifests always match the shipped binary; the same script can be
run locally to regenerate them before opening a packaging PR.
"""

import argparse
import hashlib
import re
import sys
from pathlib import Path

PLACEHOLDERS = {
    "packaging/scoop/kern.json": [
        "packaging/scoop/kern.json",
        "kern-scoop.json",
    ],
    "packaging/winget/JayveerPrajapati.kern.yaml": [
        "packaging/winget/JayveerPrajapati.kern.yaml",
        "JayveerPrajapati.kern.yaml",
    ],
}


def sha256(path):
    h = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--root", default=".")
    parser.add_argument("--tag", required=True, help="release tag, e.g. v0.9.15")
    parser.add_argument("--dist", required=True, help="directory with release archives")
    parser.add_argument("--out", required=True, help="output directory for stamped manifests")
    args = parser.parse_args()

    root = Path(args.root).resolve()
    dist = Path(args.dist)
    out = Path(args.out)
    tag = args.tag
    version = tag[1:] if tag.startswith("v") else tag

    archive = dist / "kern-windows-amd64.zip"
    if not archive.is_file():
        print(f"update-package-manifests: FAIL: missing {archive}", file=sys.stderr)
        return 1
    win_sha = sha256(archive)
    if not re.fullmatch(r"[0-9a-f]{64}", win_sha):
        print("update-package-manifests: FAIL: invalid sha256", file=sys.stderr)
        return 1

    for src_rel, dst_rels in PLACEHOLDERS.items():
        src = root / src_rel
        text = src.read_text(encoding="utf-8")
        if "__KERN_VERSION__" not in text or "__KERN_SHA256__" not in text:
            print(
                f"update-package-manifests: FAIL: {src_rel} lacks expected placeholders",
                file=sys.stderr,
            )
            return 1
        stamped = text.replace("__KERN_VERSION__", version).replace(
            "__KERN_SHA256__", win_sha
        )
        if "REPLACE_WITH_SHA256" in stamped or "__KERN_" in stamped:
            print(
                f"update-package-manifests: FAIL: unstamped placeholder remains in {src_rel}",
                file=sys.stderr,
            )
            return 1
        for dst_rel in dst_rels:
            dst = out / dst_rel
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_text(stamped, encoding="utf-8")
            print(f"update-package-manifests: wrote {dst}")
    print(f"update-package-manifests: PASS: {tag} windows-amd64 sha256={win_sha}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
