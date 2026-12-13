# Building and distributing the Kindle ZIP

BookOrbit for Kindle's source is MIT. A ZIP can include separately licensed tools and fonts. Do not treat the ZIP as MIT-only or publish a new package solely from passing CI.

| Component | Origin and release checklist |
| --- | --- |
| FBInk CLI | [FBInk](https://github.com/NiLuJe/FBInk/tree/f562bc15a606524694a6d885bed5d83d03c7eb23), GPLv3 or later. Preserve its license notices and provide corresponding source for the pinned revision, selected submodules and build scripts. |
| MuPDF `mutool` | [MuPDF](https://mupdf.com/releases), AGPL or commercial licensing. The build uses Alpine ARMv7 [`mupdf-tools` 1.24.10-r0](https://pkgs.alpinelinux.org/package/v3.21/community/armv7/mupdf-tools), whose [package recipe is pinned here](https://gitlab.alpinelinux.org/alpine/aports/-/tree/01dc2ddb4b3253b27bdee8f51f0804f896994c31/community/mupdf). Preserve its notices and provide corresponding source, including the Alpine recipe and patches for the installed package version, and check bundled shared libraries separately. |
| Inter and Libre Baskerville | The bundled fonts and their OFL 1.1 texts are in `ui/assets` and copied with the UI. Inter 4.001 identifies revision `66647c0bb`. Libre Baskerville 1.051 names the Libre Baskerville Project Authors. Keep both license files with the fonts. |

`build.sh` records the FBInk source revision and the Alpine package versions beside the binaries. The UI version is derived from its files so rebuilding identical UI does not force a Mesquite restart. Container tags, Alpine package repository snapshots and the compiler's environment are not all immutable, so the build is not yet a bit-for-bit reproducible release.

Before sharing a ZIP, verify the full manifest and corresponding-source availability, publish the applicable notices and source alongside it, and publish its SHA-256. Run `python3 test_e2e.py` with the ARMv7 bundle and then validate launch, offline reading, suspend/resume and sync on the Oasis. GitHub CI only tests the daemon, cross-compilation, and the script and JavaScript syntax. A green check is not a hardware test or a release authorization.
