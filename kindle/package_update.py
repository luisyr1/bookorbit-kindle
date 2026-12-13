"""Pack only BookOrbit-owned code and UI for existing ARMv7 installations."""
import hashlib
from pathlib import Path
import re
import zipfile

root = Path(__file__).resolve().parents[1]
dist = root / "dist"
version = re.search(r'const kindleVersion = "(v[0-9.]+)"', (root / "backend/update.go").read_text())[1]
target = dist / f"bookorbit-kindle-{version}-update-armhf.zip"
daemon = dist / "bookorbit/bin/bookorbitd"
with daemon.open("rb") as stream:
    header = stream.read(20)
if header[:5] != b"\x7fELF\x01" or header[18:20] != b"\x28\x00":
    raise ValueError("Expected 32-bit ARM ELF")
with zipfile.ZipFile(target, "w", zipfile.ZIP_DEFLATED) as out:
    out.write(dist / "BookOrbit.sh", "documents/BookOrbit.sh")
    out.write(daemon, daemon.relative_to(dist))
    for file in sorted((dist / "bookorbit/ui").rglob("*")):
        if file.is_file():
            out.write(file, file.relative_to(dist))
print(hashlib.sha256(target.read_bytes()).hexdigest(), target.name)
