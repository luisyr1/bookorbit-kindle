# BookOrbit for Kindle

A lightweight, native-feeling **BookOrbit** client and e-ink reader for jailbroken Amazon Kindles (`armhf` / firmware 5.16.3+, tested on Kindle Oasis 3 running 5.18.2).

Designed as a clean, cover-first alternative to KOReader — inspired by BookOrbit's mobile app and built specifically for 300 PPI e-ink screens with **zero slow scrolling**, **two-way reading progress sync**, and **offline EPUB & PDF reading**.

---

## Screenshots

| Home (*Seguir leyendo*) | Library (Agile List View) |
| :---: | :---: |
| ![Home](docs/screenshots/01-home.png) | ![Library List](docs/screenshots/02-library-list.png) |

| Book Detail Sheet (*Mark as Read*) | Paginated EPUB Reader |
| :---: | :---: |
| ![Book Detail](docs/screenshots/03-book-detail.png) | ![EPUB Reader](docs/screenshots/04-reader-epub.png) |

---

## Features

- **BookOrbit Mobile-Inspired E-Ink UI:**
  - Launches directly from the native Kindle library with its own cover icon (no KUAL detour required).
  - **Zero-scroll paginated browsing** across Home, Libraries, Collections, and Offline downloads — turn pages via buttons, horizontal swipe, or **Kindle Oasis physical page-turn buttons**.
  - Toggle between a **3-column Cover Grid** and an **Agile List View** for fast navigation through huge libraries.
  - **Continue Reading / Quick Resume:** Hero card on Home with multi-book switcher (`‹ 1/N ›`) plus a **Resume** button in the top bar while browsing.
  - **Mark as Read / Unread** directly from Home or the book detail sheet without opening the book.
  - **Kindle Lockscreen Book Cover:** Optionally display the full-screen cover of your current BookOrbit book on the Kindle sleep/lock screen (non-destructive, powered by bundled `fbink` — zero root filesystem modifications).
- **Native Offline EPUB & PDF Reading:**
  - **EPUB:** Clean horizontal multi-column pagination, chapter Table of Contents, customizable typography (Serif/Sans, font size, line height, margins), and real EPUB CFI generation.
  - **PDF:** Crisp grayscale rendering via an isolated ARMv7 **MuPDF (`mutool`)** bundle, automatic white-margin cropping, background next-page prefetching, page jump, and PDF outline TOC.
- **Two-Way Sync with BookOrbit:**
  - Syncs reading progress (`GET`/`PUT /api/v1/reading-progress`) with timestamp conflict resolution (`editedAt`) across BookOrbit Web, mobile apps, Kobo, and KOReader.
  - Supports **offline reading** with automatic sync queue flushing when Wi-Fi reconnects.
  - Supports both **Username / Password** (native JWT + automatic refresh token rotation) and **BookOrbit API Keys (`bok_...`)**.
- **Self-Contained & Resilient:**
  - Static ARMv7 Go daemon (`bookorbitd`) with embedded Mozilla root CA certificates (works with modern TLS / Cloudflare / Let's Encrypt regardless of Kindle firmware CA age).

---

## Requirements

- A **jailbroken Kindle** running **firmware 5.16.3 or newer (`armhf` hardfloat)** with scriptlet & Mesquite support (e.g. WinterBreak / AdBreak + Hotfix).
- A self-hosted **[BookOrbit](https://github.com/bookorbit/bookorbit)** server reachable from your Kindle over Wi-Fi.
- To build from source: `podman` or `docker`, plus `python3`.

---

## Installation

### Option 1: Prebuilt Binary (Recommended — No Build Needed)

1. Download **`bookorbit-kindle-v1.1.0-armhf.zip`** (or the latest release) from the [Releases page](https://github.com/luisyr1/bookorbit-kindle/releases/latest).
2. Connect your Kindle to your computer via USB.
3. Extract the ZIP **directly into the root folder of your Kindle** so that:
   - `documents/BookOrbit.sh` goes inside your Kindle's existing `documents/` folder
   - `bookorbit/` is created at the root of your Kindle storage
4. Safely eject your Kindle and tap **BookOrbit** in your Kindle library.
5. On first launch, enter your **BookOrbit server URL** (e.g. `https://bookorbit.example.com`) and sign in with either:
   - **Username & Password**, or
   - **API Key (`bok_...`)** generated from BookOrbit *Settings → API Keys*.

> **Upgrading:** Simply extract a newer release ZIP over the root of your Kindle and overwrite files — your `bookorbit/config.json`, downloaded books, and reading progress are never overwritten.

*(Tip: You can also pre-fill `/mnt/us/bookorbit/config.json` over USB before ejecting to avoid typing long URLs or API keys on the Kindle keyboard.)*

```json
{
  "serverUrl": "https://bookorbit.example.com",
  "authMode": "apikey",
  "apiKey": "bok_your_api_key_here"
}
```

**Existing downloads after the sync upgrade:** Previously downloaded books and reading positions remain available in **Downloads** and stay local until you choose to link them. Open the book detail from Downloads and select **Vincular progreso**. With Wi-Fi on, the Kindle compares the complete local file against the authenticated copy in BookOrbit without saving a duplicate. If they match and that account has no existing local conflict, the saved position is copied to that account's sync queue and the original local position is retained. The next sync can then send it. Different editions and unverified accounts are not linked.

### Option 2: Build from Source

```bash
git clone https://github.com/luisyr1/bookorbit-kindle.git
cd bookorbit-kindle
./build.sh
./kindle/install_to_kindle.sh /path/to/Kindle
```

`build.sh` automatically cross-compiles `bookorbitd` as a static ARMv7 Go binary (with embedded CA certs), extracts an isolated ARMv7 `mutool` bundle for PDF rendering, packages the Mesquite UI, and generates `dist/BookOrbit.sh`. *(On Linux and macOS, you can omit `/path/to/Kindle` — `install_to_kindle.sh` auto-detects common mount points.)*

---

## Guía rápida en español

1. Necesitas un **Kindle con jailbreak** en firmware **5.16.3 o superior (`armhf`)** con soporte de *scriptlets* y Mesquite (por ejemplo AdBreak / WinterBreak + Hotfix).
2. Descarga **`bookorbit-kindle-v1.1.0-armhf.zip`** (o la última versión) desde [Releases](https://github.com/luisyr1/bookorbit-kindle/releases/latest).
3. Conecta tu Kindle por USB y **descomprime el ZIP directamente en la raíz del Kindle** (para que queden `documents/BookOrbit.sh` y la carpeta `bookorbit/` en la raíz).
4. Expulsa el Kindle de forma segura y abre **BookOrbit** directamente desde tu biblioteca. En el primer arranque introduce la URL de tu servidor BookOrbit e inicia sesión con tu usuario/contraseña o con una API Key (`bok_...`).

*(Para actualizar en el futuro, basta con volver a descomprimir el nuevo ZIP encima: tu `config.json`, libros descargados y progreso no se sobrescriben).*

---

## Testing Locally on Desktop

You can run and test the entire UI + backend locally in your desktop browser without a Kindle:

```bash
./dist/bookorbitd-host \
  -addr 127.0.0.1:4242 \
  -data /tmp/bo-test-data \
  -cache /tmp/bo-test-cache \
  -ui ./ui
```

Then open `http://127.0.0.1:4242` in your browser (at `1264×1540` device emulation for Kindle Oasis 3 preview).

To run the ARMv7 end-to-end test suite under `qemu-arm-static`:

```bash
python3 test_e2e.py
```

---

## Architecture

```
Kindle Library (documents/BookOrbit.sh)
  ├── Starts /var/local/bookorbit/bookorbitd (Go static ARMv7 daemon on 127.0.0.1:4242)
  │     ├── BookOrbit REST API client (TLS + embedded CAs, JWT auto-refresh, API keys)
  │     ├── EPUB parser (OPF / NCX / Nav TOC, chapter HTML cleaner, EPUB CFI)
  │     ├── PDF renderer (isolated ARMv7 mutool + grayscale PNG auto-margin crop)
  │     ├── E-ink grayscale cover optimizer & local disk cache
  │     └── Local state + offline progress sync queue (/mnt/us/bookorbit/)
  └── Launches Mesquite WebApp (app.bookorbit.kindle)
        └── Zero-flexbox, strict ES5 e-ink UI scaled natively for 300 PPI Kindles
```

## License

MIT — see [LICENSE](LICENSE).
