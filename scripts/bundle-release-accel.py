#!/usr/bin/env python3
"""Bundle the optional Rust kern-accel sidecar into release archives.

The Go binaries are cross-compiled in the `build` job; kern-accel is built
natively per target in the `build-accel` job and downloaded next to the
archives by the `release` job. This script copies each matching
`kern-accel-<os>-<arch>[.exe]` sidecar into every matching archive
(`kern-<os>-<arch>[-full].tar.gz|zip`) at the archive root so users get the
accelerator in the same download without a second installer step. Archives
without a native accel build (e.g. windows/arm64, cross-only legs) are left
untouched — kern falls back to pure Go automatically.
"""

import argparse
import os
import re
import shutil
import sys
import tarfile
import tempfile
import zipfile
from pathlib import Path

ARCHIVE_RE = re.compile(
    r"^kern-(linux|darwin|windows)-(amd64|arm64)(-full)?\.(tar\.gz|zip)$"
)


def bundle_one(archive: Path, os_name: str, accel: Path) -> bool:
    binary_name = "kern-accel.exe" if os_name == "windows" else "kern-accel"
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp) / "root"
        root.mkdir()
        if archive.name.endswith(".zip"):
            with zipfile.ZipFile(archive) as zf:
                zf.extractall(root)
        else:
            with tarfile.open(archive, "r:gz") as tf:
                tf.extractall(root)
        target = root / binary_name
        shutil.copy2(accel, target)
        os.chmod(target, 0o755)
        if archive.name.endswith(".zip"):
            tmp_zip = archive.with_suffix(".zip.tmp")
            with zipfile.ZipFile(tmp_zip, "w", zipfile.ZIP_DEFLATED) as zf:
                for path in sorted(root.rglob("*")):
                    if path.is_file():
                        zf.write(path, path.relative_to(root).as_posix())
            tmp_zip.replace(archive)
        else:
            members = sorted(p for p in root.rglob("*") if p.is_file())
            tmp_tar = archive.with_name(archive.name + ".tmp")
            with tarfile.open(tmp_tar, "w:gz") as tf:
                for path in members:
                    arcname = path.relative_to(root).as_posix()
                    info = tf.gettarinfo(str(path), arcname=arcname)
                    info.mtime = 0
                    info.uid = 0
                    info.gid = 0
                    info.uname = ""
                    info.gname = ""
                    with path.open("rb") as fh:
                        tf.addfile(info, fh)
            tmp_tar.replace(archive)
    return True


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--dist", default="dist")
    parser.add_argument(
        "--require",
        default="",
        help="comma-separated os/arch targets that MUST bundle an accel binary",
    )
    args = parser.parse_args()
    dist = Path(args.dist)
    if not dist.is_dir():
        print(f"bundle-release-accel: FAIL: {dist} is not a directory", file=sys.stderr)
        return 1

    accel_files = {}
    for p in dist.iterdir():
        m = re.fullmatch(
            r"kern-accel-(linux|darwin|windows)-(amd64|arm64)(\.exe)?", p.name
        )
        if m and p.is_file():
            accel_files[(m.group(1), m.group(2))] = p

    bundled = set()
    archives = sorted(p for p in dist.iterdir() if ARCHIVE_RE.match(p.name))
    for archive in archives:
        m = ARCHIVE_RE.match(archive.name)
        os_name, arch = m.group(1), m.group(2)
        accel = accel_files.get((os_name, arch))
        if accel is None:
            continue
        if bundle_one(archive, os_name, accel):
            bundled.add((os_name, arch))
            print(f"bundle-release-accel: bundled {accel.name} into {archive.name}")

    required = [t for t in args.require.split(",") if t]
    if required:
        missing = [t for t in required if tuple(t.split("/")) not in bundled]
        if missing:
            print(
                "bundle-release-accel: FAIL: required accel bundling missing: "
                + ", ".join(missing),
                file=sys.stderr,
            )
            return 1

    # Standalone sidecar files were inputs only; keep the asset list clean.
    for p in accel_files.values():
        p.unlink(missing_ok=True)
    print(
        f"bundle-release-accel: PASS: bundled {len(bundled)} platform(s), "
        f"scanned {len(archives)} archive(s)"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
