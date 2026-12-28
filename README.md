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

1. Download **`bookorbit-kindle-v1.1.0-armhf.zip`** from the [full installation release](https://github.com/luisyr1/bookorbit-kindle/releases/tag/v1.1.0). For a clean installation, apply the latest update ZIP over this base before launching. The update ZIP alone does not include MuPDF or FBInk.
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
2. Descarga **`bookorbit-kindle-v1.1.0-armhf.zip`** desde la [versión completa](https://github.com/luisyr1/bookorbit-kindle/releases/tag/v1.1.0). Para una instalación nueva, extrae primero la versión completa y luego el [ZIP de actualización](https://github.com/luisyr1/bookorbit-kindle/releases/latest) en la misma raíz. El segundo ZIP requiere los componentes PDF y FBInk del primero.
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

## Lectura y actualizaciones desde la versión 1.2

- **Aa** permite ajustar el tamaño y los márgenes de los EPUB. El lector conserva la posición del texto y deja espacio al pie de las columnas.
- **Noche** cambia el contraste del lector. **Marcas** añade marcadores en EPUB y PDF. En EPUB, pulsa **Subrayar párrafo** y elige uno de los párrafos visibles. Las marcas se guardan en el dispositivo y se intenta sincronizarlas con la cuenta del libro. Usa **Marcas → Sincronizar** para importar marcas compatibles o reintentar después de recuperar el Wi-Fi. Las descargas antiguas deben vincularse antes de crear marcas que quieras sincronizar.
- Tras dos avances, el pie muestra una estimación del tiempo restante al ritmo actual. **Ajustes** muestra los minutos y avances de hoy y los últimos siete días en este Kindle. Los intervalos de más de cinco minutos sin pasar página se descartan.
- **Biblioteca → Descargar página** descarga los títulos pendientes de la vista actual, de uno en uno. Mantén BookOrbit abierto hasta que aparezca el resumen.
- Si no se puede cargar la biblioteca, toca **Reintentar**. El lector renueva las credenciales de sesión antes de caducar cuando es posible. Una sesión revocada o caducada en el servidor requiere volver a iniciar sesión.
- **Ajustes → Sistema y actualizaciones → Buscar actualización** (hasta la 1.5, directamente en Ajustes) consulta la última versión estable de GitHub. Pulsa **Instalar** para confirmar y espera a que termine. Sal y vuelve a abrir BookOrbit. El primer salto desde la versión 1.1 requiere USB. No desconectes la alimentación durante la instalación.

### Paquete para actualizar por Wi-Fi

Al preparar una versión, actualiza la constante kindleVersion de backend/update.go y ejecuta el build. El script kindle/package_update.py genera un ZIP adicional en dist con el sufijo -update-armhf.zip. Adjunta ese archivo a la publicación estable con la misma etiqueta de versión, junto al paquete completo. El actualizador requiere el SHA-256 que devuelve GitHub y solo instala el cliente ARM, la interfaz y el lanzador. Conserva los componentes PDF y FBInk existentes. Si cambian las dependencias nativas, utiliza el paquete completo por USB. Las copias anteriores quedan en bookorbit/.previous-*.

Para probar el paquete en un directorio temporal, ejecuta desde backend el test TestUpdate con BOOKORBIT_TEST_UPDATE apuntando al ZIP. BOOKORBIT_TEST_EPUB permite pasar una ruta local al test TestLocalEPUBSample sin incluir el libro en el repositorio.

## Uso de las versiones 1.3 a 1.6

La última versión estable incluye las anteriores. Desde la 1.2.0 se puede instalar directamente por Wi-Fi.

- **Peticiones → Pedir libro** permite escribir los datos a mano o buscar por título, autor o ISBN. Buscar envía la consulta a Open Library. La comprobación de disponibilidad, las solicitudes, las suscripciones y la revisión requieren las funciones y permisos de peticiones del servidor BookOrbit. Confirma la descarga automática por título si la quieres. Se comprueba cada cinco minutos mientras la aplicación está abierta.
- **Inicio → Descubrir** reúne novedades, deseos y recomendaciones. Estas comparan hasta 36 lecturas recientes con las últimas 36 incorporaciones. Abre **Autor, saga y deseos** desde una ficha para ver otros títulos. Se necesita el nombre y la numeración de la saga para reconocer el siguiente volumen. Puedes editar el título antes de pedir un tomo ausente.
- **Centro de la página → Más** abre la búsqueda, los perfiles y el progreso. La búsqueda señala la primera coincidencia de cada capítulo EPUB o página PDF con texto. Usa **Deshacer salto** para volver después de usar el índice o una búsqueda. Las fuentes personales se leen de la carpeta fonts del Kindle (TTF y OTF hasta 8 MiB). La separación silábica automática depende del motor del dispositivo.
- Mantén pulsada una palabra de un EPUB o escríbela en **Más → Diccionario**. Solo al pulsar **Consultar** se envía la palabra a [Wikcionario](https://es.wiktionary.org/). Definiciones abreviadas de sus colaboradores, bajo [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/).
- Al avanzar desde la última página, pulsa **Terminar y valorar → Guardar y cerrar**. Es un registro local por cuenta. No cambia la valoración ni el estado de lectura en el servidor. La opción de continuar la saga también se puede usar por separado.
- **Ajustes → Mi lectura y avisos** muestra el calendario, la racha y la velocidad aproximada del dispositivo. Objetivos, terminados, valoraciones, deseos y automatizaciones se guardan en este Kindle por cuenta verificada. La racha sigue vigente hasta el final del día siguiente a la última lectura.
- **Automatizaciones** permite descargar el tomo siguiente de la biblioteca al registrar el final o retirar la copia local si se ha confirmado el progreso final. Ambas opciones se inician desactivadas. Con conexión, la aplicación reintenta los avances pendientes y al arrancar comprueba si hay una actualización en GitHub. La instalación requiere confirmación.

### Lectura inmersiva y botones físicos (experimental)

En firmware con Decanter Chrome se solicita ocultar el título nativo durante la lectura. Toca el centro para recuperar los controles y vuelve a tocarlo para ocultarlos. La franja del reloj y la batería depende del firmware. En firmware antiguo se conserva el menú habitual.

Si los botones del Oasis no llegan a Mesquite, activa **Ajustes → Sistema y actualizaciones → Botones físicos nativos**. Este modo experimental recibe únicamente los pulsos de avanzar/retroceder del dispositivo GPIO dedicado mientras BookOrbit está en primer plano y hay un libro abierto. No cambia la configuración global, no captura el teclado ni registra eventos. Está desactivado de inicio y se vuelve al manejo habitual si el dispositivo no admite esta vía. Comprueba primero con un libro de prueba.
