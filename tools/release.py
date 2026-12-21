"""Fetch a Helios release and run its installer without a checkout."""
import argparse
import hashlib
import platform
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
from urllib.request import urlopen

RELEASES = "https://github.com/YegorMy/helios/releases"


def asset():
    os_name = platform.system().lower()
    machine = platform.machine().lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "arm64": "arm64", "aarch64": "arm64"}.get(machine)
    if os_name not in ("linux", "darwin") or not arch:
        raise ValueError(f"unsupported platform: {os_name}/{machine}")
    return f"helios-{os_name}-{arch}.tar.gz"


def fetch(args, version=None):
    name = asset()
    base = f"{RELEASES}/download/{version}" if version else f"{RELEASES}/latest/download"
    print("Downloading", base, name, flush=True)
    with urlopen(f"{base}/SHA256SUMS") as response:
        sums = {file: digest for digest, file in (line.split() for line in response.read().decode().splitlines())}
    with tempfile.TemporaryDirectory() as tmp:
        archive = Path(tmp) / name
        with urlopen(f"{base}/{name}") as response, archive.open("wb") as dest:
            shutil.copyfileobj(response, dest)
        with archive.open("rb") as src:
            if hashlib.file_digest(src, "sha256").hexdigest() != sums.get(name):
                raise ValueError(f"SHA-256 mismatch for {name}")
        with tarfile.open(archive) as bundle:
            for member in bundle:
                if member.isfile() and not member.name.startswith("/") and ".." not in Path(member.name).parts:
                    bundle.extract(member, tmp)
        subprocess.run([sys.executable, Path(tmp) / "tools/install.py", *args], check=True)


if __name__ == "__main__":
    if sys.version_info < (3, 11):
        sys.exit("Helios installer requires Python 3.11+")
    parser = argparse.ArgumentParser(add_help=False, allow_abbrev=False)
    parser.add_argument("--version", help="release tag, e.g. v0.1.2")
    opts, rest = parser.parse_known_args()
    try:
        fetch(rest, opts.version)
    except (OSError, ValueError, tarfile.TarError, subprocess.CalledProcessError) as exc:
        sys.exit(f"Helios: {exc}")
