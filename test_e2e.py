#!/usr/bin/env python3
"""End-to-end test of the actual ARMv7 bookorbitd + ARMv7 mutool bundle via qemu-arm-static."""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.request
import zipfile

ROOT = os.path.dirname(os.path.abspath(__file__))
DIST = os.path.join(ROOT, "dist")


def make_sample_epub(path: str):
    with zipfile.ZipFile(path, "w") as z:
        z.writestr("mimetype", "application/epub+zip")
        z.writestr(
            "META-INF/container.xml",
            '<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">'
            '<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>',
        )
        z.writestr(
            "OEBPS/content.opf",
            '<?xml version="1.0" encoding="utf-8"?>'
            '<package xmlns="http://www.idpf.org/2007/opf" version="2.0">'
            '<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">'
            '<dc:title>Libro de Prueba</dc:title><dc:creator>Autor Prueba</dc:creator></metadata>'
            '<manifest>'
            '<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>'
            '<item id="c1" href="ch1.xhtml" media-type="application/xhtml+xml"/>'
            '<item id="c2" href="ch2.xhtml" media-type="application/xhtml+xml"/>'
            '</manifest>'
            '<spine toc="ncx"><itemref idref="c1"/><itemref idref="c2"/></spine>'
            '</package>',
        )
        z.writestr(
            "OEBPS/toc.ncx",
            '<?xml version="1.0" encoding="utf-8"?>'
            '<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">'
            '<navMap>'
            '<navPoint id="n1" playOrder="1"><navLabel><text>Capítulo 1</text></navLabel><content src="ch1.xhtml"/></navPoint>'
            '<navPoint id="n2" playOrder="2"><navLabel><text>Capítulo 2</text></navLabel><content src="ch2.xhtml"/></navPoint>'
            '</navMap></ncx>',
        )
        z.writestr(
            "OEBPS/ch1.xhtml",
            '<html><body><h1>Capítulo 1</h1><p>' + ("Texto de prueba para paginar en Kindle. " * 40) + '</p></body></html>',
        )
        z.writestr(
            "OEBPS/ch2.xhtml",
            '<html><body><h1>Capítulo 2</h1><p>' + ("Segundo capítulo con contenido sincronizado. " * 40) + '</p></body></html>',
        )


def make_sample_pdf(path: str):
    # Minimal valid 2-page PDF
    objects = []
    objects.append(b"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
    objects.append(b"2 0 obj\n<< /Type /Pages /Kids [3 0 R 5 0 R] /Count 2 >>\nendobj\n")
    objects.append(b"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 7 0 R >> >> >>\nendobj\n")
    stream1 = b"BT /F1 24 Tf 100 700 Td (BookOrbit Kindle PDF Page 1) Tj ET"
    objects.append(f"4 0 obj\n<< /Length {len(stream1)} >>\nstream\n".encode() + stream1 + b"\nendstream\nendobj\n")
    objects.append(b"5 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 6 0 R /Resources << /Font << /F1 7 0 R >> >> >>\nendobj\n")
    stream2 = b"BT /F1 24 Tf 100 700 Td (BookOrbit Kindle PDF Page 2) Tj ET"
    objects.append(f"6 0 obj\n<< /Length {len(stream2)} >>\nstream\n".encode() + stream2 + b"\nendstream\nendobj\n")
    objects.append(b"7 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n")

    out = bytearray(b"%PDF-1.4\n")
    offsets = [0]
    for obj in objects:
        offsets.append(len(out))
        out.extend(obj)
    xref_pos = len(out)
    out.extend(f"xref\n0 {len(offsets)}\n0000000000 65535 f \n".encode())
    for off in offsets[1:]:
        out.extend(f"{off:010d} 00000 n \n".encode())
    out.extend(f"trailer\n<< /Size {len(offsets)} /Root 1 0 R >>\nstartxref\n{xref_pos}\n%%EOF\n".encode())
    with open(path, "wb") as f:
        f.write(out)


def get_json(url: str):
    with urllib.request.urlopen(url, timeout=15) as r:
        return json.loads(r.read().decode("utf-8"))


def main():
    tmp = tempfile.mkdtemp(prefix="bo_e2e_")
    data_dir = os.path.join(tmp, "data")
    cache_dir = os.path.join(tmp, "cache")
    os.makedirs(os.path.join(data_dir, "books"), exist_ok=True)
    os.makedirs(cache_dir, exist_ok=True)

    epub_path = os.path.join(data_dir, "books", "10_101.epub")
    pdf_path = os.path.join(data_dir, "books", "20_202.pdf")
    make_sample_epub(epub_path)
    make_sample_pdf(pdf_path)

    # Seed state.json with both local books
    state = {
        "books": {
            "101": {
                "bookId": 10, "fileId": 101, "format": "epub", "title": "Libro de Prueba",
                "authors": ["Autor Prueba"], "filePath": epub_path, "sizeBytes": os.path.getsize(epub_path),
                "hasCover": False, "downloadedAt": "2026-12-07T18:00:00Z"
            },
            "202": {
                "bookId": 20, "fileId": 202, "format": "pdf", "title": "PDF de Prueba",
                "authors": ["Autor PDF"], "filePath": pdf_path, "sizeBytes": os.path.getsize(pdf_path),
                "hasCover": False, "downloadedAt": "2026-12-07T18:00:00Z"
            }
        },
        "progress": {}
    }
    with open(os.path.join(data_dir, "state.json"), "w") as f:
        json.dump(state, f)

    arm_bin = os.path.join(DIST, "bookorbit", "bin", "bookorbitd")
    mupdf_dir = os.path.join(DIST, "bookorbit", "bin", "mupdf")
    ui_dir = os.path.join(DIST, "bookorbit", "ui")

    # 1. Test ARMv7 binary directly under qemu-arm-static!
    cmd = [
        "qemu-arm-static", arm_bin,
        "-addr", "127.0.0.1:14242",
        "-data", data_dir,
        "-cache", cache_dir,
        "-mupdf", mupdf_dir,
        "-ui", ui_dir,
    ]
    proc = subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    try:
        base = "http://127.0.0.1:14242"
        for _ in range(30):
            try:
                h = get_json(base + "/api/health")
                if h.get("ok"):
                    break
            except Exception:
                time.sleep(0.2)
        else:
            raise RuntimeError("ARMv7 bookorbitd did not start in time")

        print("[PASS] ARMv7 bookorbitd /api/health:", h)

        # Verify default serverUrl is empty (no hardcoded personal server)
        cfg = get_json(base + "/api/config")
        assert cfg["serverUrl"] == "", cfg
        print("[PASS] Default config serverUrl is clean/empty")

        # Verify UI assets served
        with urllib.request.urlopen(base + "/index.html", timeout=5) as r:
            assert b"BookOrbit" in r.read()
        print("[PASS] Mesquite UI index.html served")

        # Verify EPUB meta & chapter parsing
        em = get_json(base + "/api/local/101/epub/meta")
        assert len(em["meta"]["spine"]) == 2, em
        assert len(em["meta"]["toc"]) == 2, em
        ch = get_json(base + "/api/local/101/epub/chapter/0")
        assert "Capítulo 1" in ch["html"], ch
        print("[PASS] ARMv7 EPUB parser:", em["meta"]["title"], "chapters=", len(em["meta"]["spine"]))

        found = get_json(base + "/api/tools?op=find&file=101&q=sincronizado")
        assert [x["index"] for x in found["hits"]] == [1], found
        found = get_json(base + "/api/tools?op=find&file=202&q=Kindle")
        assert [x["index"] for x in found["hits"]] == [0, 1], found
        print("[PASS] EPUB and PDF search")

        # Verify ARMv7 mutool PDF meta & grayscale PNG render + auto-crop!
        pm = get_json(base + "/api/local/202/pdf/meta")
        assert pm["meta"]["pageCount"] == 2, pm
        with urllib.request.urlopen(base + "/api/local/202/pdf/page/1?dpi=150&crop=1", timeout=20) as r:
            png = r.read()
            assert png[:8] == b"\x89PNG\r\n\x1a\n", "not a valid PNG"
        print(f"[PASS] ARMv7 mutool PDF render + auto-crop: {pm['meta']['pageCount']} pages, page 1 PNG = {len(png)} bytes")

        # Legacy fixture without verified ownership stays local.
        req = urllib.request.Request(
            base + "/api/sync/progress?sync=0",
            data=json.dumps({"bookId": 10, "fileId": 101, "format": "epub", "percentage": 42.5, "cfi": "epubcfi(/6/4!/4/2/1:0)", "chapterIndex": 1, "chapterFrac": 0.2}).encode(),
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=5) as r:
            sr = json.loads(r.read().decode())
            assert sr["savedLocal"] is True and sr["localOnly"] is True
        h2 = get_json(base + "/api/health")
        assert h2["pendingSync"] == 0, h2
        restored = get_json(base + "/api/local/101/epub/meta")["progress"]
        assert restored["cfi"] == "epubcfi(/6/4!/4/2/1:0)", restored
        with open(os.path.join(data_dir, "state.json")) as f:
            assert json.load(f)["progress"]["101"]["dirty"] is True
        print("[PASS] Legacy progress is saved locally, not added to an account queue")

        ls = get_json(base + "/api/lockscreen")
        assert "enabled" in ls and "supported" in ls, ls
        print("[PASS] Lockscreen status endpoint verified:", ls)

        print("\nALL ARMv7 END-TO-END CHECKS PASSED!")
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except Exception:
            proc.kill()
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
