(function () {
  "use strict";

  var API_BASE = window.location.protocol === "file:" ? "http://127.0.0.1:4242" : "";
  var progressRequestSerial = 0;

  function progressSyncLabel(err, res, pushRemote) {
    if (err || !res || !res.savedLocal) return "No guardado";
    if (res.localOnly) return "Solo en Kindle";
    if (res.superseded) return "Progreso remoto más reciente";
    if (res.syncedRemote) return "Sincronizado";
    return pushRemote ? "Pendiente de sincronizar" : "Guardado en Kindle";
  }

  function progressReadLabel(res) {
    if (res.localOnly) return "Solo en Kindle";
    if (res.synced === "pending" || (res.progress && res.progress.dirty)) return "Pendiente de sincronizar";
    return res.online ? "Sincronizado" : "Sin conexión";
  }

  var LOCAL_SESSION = window.location.protocol === "file:" ? (window.BOOKORBIT_LOCAL_SESSION || "") : "";

  function imageURL(path) {
    return API_BASE + path + (LOCAL_SESSION ? (path.indexOf("?") < 0 ? "?" : "&") + "session=" + encodeURIComponent(LOCAL_SESSION) : "");
  }

  var appState = {
    tab: "home",
    health: null,
    config: null,
    online: true,
    viewMode: "grid", // "grid" (3x3=9/page) or "list" (8/page)
    libraries: [],
    heroList: [],
    heroIdx: 0,
    libQuery: "",
    libFormat: "",
    libSort: "addedAt",
    libDir: "desc",
    libPage: 0,
    libTotalPages: 1,
    libLibraryId: 0,
    libCollectionId: 0,
    libCollectionName: "",
    collAll: [],
    collPage: 0,
    dlAll: [],
    dlPage: 0,
    detailBook: null,
    dlTimer: null,
    readerMode: null, // "epub" | "pdf" | null
    toastTimer: null
  };

  var epubState = {
    book: null,
    meta: null,
    prefs: null,
    chapterIndex: 0,
    chapterData: null,
    page: 0,
    totalPages: 1,
    viewportW: 600,
    viewportH: 800,
    gap: 32,
    textAnchor: "",
    chapterRequest: 0,
    hudOpen: false,
    syncTimer: null,
    lastSyncLabel: ""
  };

  var pdfState = {
    book: null,
    meta: null,
    prefs: null,
    page: 1,
    totalPages: 1,
    hudOpen: false,
    syncTimer: null,
    lastSyncLabel: "",
    prefetchImg: null
  };

  // ===== Helpers =====

  function $(id) {
    return document.getElementById(id);
  }

  function esc(str) {
    if (str === null || str === undefined) return "";
    return String(str)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function formatBytes(n) {
    if (!n || n <= 0) return "";
    if (n < 1024 * 1024) return Math.round(n / 1024) + " KB";
    return (n / (1024 * 1024)).toFixed(1) + " MB";
  }

  function formatNumber(n) {
    if (!n) return "0";
    return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ".");
  }

  function roundPct(p) {
    if (!p || isNaN(p)) return 0;
    return Math.max(0, Math.min(100, Math.round(p)));
  }

  function showToast(msg, ms) {
    var el = $("toast");
    el.textContent = msg;
    el.className = "toast";
    if (appState.toastTimer) clearTimeout(appState.toastTimer);
    appState.toastTimer = setTimeout(function () {
      el.className = "toast hidden";
    }, ms || 2400);
  }

  function apiReq(method, path, body, cb) {
    var callback = cb;
    cb = function (err, data) {
      if (!callback) return;
      var once = callback;
      callback = null;
      once(err, data);
    };
    var xhr = new XMLHttpRequest();
    xhr.open(method, API_BASE + path, true);
    if (LOCAL_SESSION) xhr.setRequestHeader("X-BookOrbit-Session", LOCAL_SESSION);
    if (body !== null && body !== undefined) {
      xhr.setRequestHeader("Content-Type", "application/json");
    }
    xhr.onreadystatechange = function () {
      if (xhr.readyState !== 4) return;
      var data = null;
      try {
        data = xhr.responseText ? JSON.parse(xhr.responseText) : {};
      } catch (e) {
        data = { error: "Respuesta inválida del servidor local" };
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        cb(null, data);
      } else {
        var msg = (data && data.error) ? data.error : ("Error HTTP " + xhr.status);
        cb(msg, data);
      }
    };
    xhr.onerror = function () {
      cb("No se pudo conectar con bookorbitd local");
    };
    xhr.send(body !== null && body !== undefined ? JSON.stringify(body) : null);
    return xhr;
  }

  function coverHtml(book) {
    var title = esc(book.title || "Sin título");
    var author = esc((book.authors && book.authors.length) ? book.authors.join(", ") : "");
    var ph =
      '<div class="cover-placeholder">' +
      '<div class="cover-placeholder-title">' + title + "</div>" +
      '<div class="cover-placeholder-author">' + author + "</div>" +
      "</div>";
    if (!book.hasCover) return ph;
    var url = imageURL("/api/cover/" + book.id);
    return ph + '<img src="' + url + '" alt="" onerror="this.style.display=\'none\'">';
  }

  // ===== Kindle Mesquite Chrome Integration =====

  var chromeListeners = null;

  function handleKindleButton(event, button) {
    var id = button && (button.id || button.buttonId || button);
    // Outside a book the system handles X. Ignore any late duplicate events.
    if (id === "KPP_CLOSE" && appState.readerMode) closeReaderIfOpen();
  }

  function setupKindleChrome() {
    if (!window.kindle || !window.kindle.messaging) return;
    try {
      var bridge = window.kindle.messaging;
      if (chromeListeners !== bridge && typeof bridge.receiveMessage === "function") {
        bridge.receiveMessage("searchBarButtonSelected", handleKindleButton);
        bridge.receiveMessage("systemMenuItemSelected", handleKindleMenu);
        chromeListeners = bridge;
      }
      var systemMenu = {
        clientParams: {
          profile: {
            name: "default",
            items: [
              { id: "BO_SYNC", state: "enabled", handling: "notifyApp", label: "Sincronizar ahora", position: 0 },
              { id: "BO_SETTINGS", state: "enabled", handling: "notifyApp", label: "Ajustes de BookOrbit", position: 1 },
              { id: "BO_EXIT", state: "enabled", handling: "notifyApp", label: "Salir al Kindle", position: 2 }
            ],
            selectionMode: "none",
            closeOnUse: true
          }
        }
      };

      if (window.kindle.chrome && window.kindle.chrome.isDecanterChromeEnabled) {
        // Mesquite's native title is outside the HTML viewport. Use the
        // blank chrome template only while the reader controls are closed.
        // Older firmware may still reserve space for the system status bar.
        var readingWithoutHud = (appState.readerMode === "epub" && !epubState.hudOpen) ||
          (appState.readerMode === "pdf" && !pdfState.hudOpen);
        window.kindle.messaging.sendMessage("com.lab126.chromebar", "configureChrome", {
          appId: "app.bookorbit.kindle",
          topNavBar: readingWithoutHud ? { template: "blank" } : {
            template: "title",
            title: "BookOrbit",
            buttons: [
              { id: "KPP_MORE", state: "enabled", handling: "system" },
              { id: "KPP_CLOSE", state: "enabled", handling: appState.readerMode && chromeListeners === bridge ? "notifyApp" : "system" }
            ]
          },
          systemMenu: systemMenu
        });
      } else {
        window.kindle.messaging.sendMessage("com.lab126.pillow", "configureChrome", {
          appId: "app.bookorbit.kindle",
          searchBar: {
            clientParams: {
              profile: {
                name: "default",
                buttons: [{ id: "menu", state: "enabled", handling: "system" }]
              }
            }
          },
          systemMenu: systemMenu
        });
      }

    } catch (e) {}
  }

  function handleKindleMenu(evt, id) {
    if (id === "BO_SYNC") {
      flushPendingSync(true);
    } else if (id === "BO_SETTINGS") {
      closeReaderIfOpen();
      renderSettingsView();
    } else if (id === "BO_EXIT") {
      closeReaderIfOpen();
      apiReq("POST", "/api/system/exit", {}, function () {});
    }
  }

  function setReaderMode(mode) {
    if(!mode && $("ending"))$("ending").className="reader-drawer hidden";
    jumps=[]; toolsSerial++;
    if($("reader-tools"))$("reader-tools").className="reader-drawer hidden";
    stopNativePageButtons();
    appState.readerMode = mode;
    setupKindleChrome();
    startNativePageButtons();
  }

  if (window.kindle && window.kindle.appmgr) {
    window.kindle.appmgr.ongo = function () {
      setupKindleChrome();
      startNativePageButtons();
    };
  }

  // ===== Topbar & Bottom Nav =====

  function updateSyncBadge(count) {
    var badge = $("sync-badge");
    if (count && count > 0) {
      badge.textContent = String(count);
      badge.className = "badge";
    } else {
      badge.className = "badge hidden";
    }
  }

  var retryTimer = null, retryCount = 0;
  function reconnect() {
    clearTimeout(retryTimer);
    if (appState.readerMode) return;
    if (appState.tab === "library") loadLibrary();
    else if (appState.tab === "home") loadHome();
    else setActiveTab("home");
  }

  function setOfflineIndicator(online, error) {
    clearTimeout(retryTimer);
    var auth = /HTTP 401|sin sesión|sin credenciales/.test(error || "");
    $("offline-pill").textContent = auth ? "Sesión · Reintentar" : "Servidor · Reintentar";
    if (online) retryCount = 0;
    else if (!auth && retryCount < 3) {
      var tab = appState.tab;
      retryTimer = setTimeout(function () {
        if (appState.tab === tab && !appState.online) reconnect();
      }, [4000, 12000, 30000][retryCount++]);
    }
    appState.online = online;
    $("offline-pill").className = online ? "pill-offline hidden" : "pill-offline";
  }

  function updateViewModeButton() {
    var btn = $("btn-view-toggle");
    var showToggle = (appState.tab === "library" || appState.tab === "downloads");
    btn.className = showToggle ? "icon-btn" : "icon-btn hidden";
    var svg = $("icon-view-mode");
    if (appState.viewMode === "grid") {
      // Currently grid -> icon shows list to switch to list
      svg.innerHTML =
        '<line x1="8" y1="6" x2="21" y2="6"/><line x1="8" y1="12" x2="21" y2="12"/><line x1="8" y1="18" x2="21" y2="18"/>' +
        '<line x1="3" y1="6" x2="3.01" y2="6"/><line x1="3" y1="12" x2="3.01" y2="12"/><line x1="3" y1="18" x2="3.01" y2="18"/>';
    } else {
      // Currently list -> icon shows grid to switch to grid
      svg.innerHTML =
        '<rect x="3" y="3" width="7" height="7"/><rect x="14" y="3" width="7" height="7"/>' +
        '<rect x="3" y="14" width="7" height="7"/><rect x="14" y="14" width="7" height="7"/>';
    }
  }

  function toggleViewMode() {
    appState.viewMode = (appState.viewMode === "grid") ? "list" : "grid";
    updateViewModeButton();
    // Save preference quietly
    apiReq("GET", "/api/config", null, function (err, cfg) {
      if (!err && cfg && cfg.reader) {
        cfg.reader.viewMode = appState.viewMode;
        apiReq("POST", "/api/reader-prefs", cfg.reader, function () {});
      }
    });
    if (appState.tab === "library") {
      appState.libPage = 0;
      fetchLibraryPage();
    } else if (appState.tab === "downloads") {
      appState.dlPage = 0;
      renderDownloadsPage();
    }
  }

  function updateResumeButton() {
    var rbtn = $("btn-resume-top");
    if (!rbtn) return;
    var hasLast = appState.heroList && appState.heroList.length > 0;
    var show = hasLast && appState.tab !== "home" && appState.tab !== "settings";
    rbtn.className = show ? "btn btn-primary btn-sm" : "btn btn-primary btn-sm hidden";
  }

  function toggleBookReadStatus(book, cb) {
    var nextStatus = (book.readStatus === "read") ? "unread" : "read";
    apiReq("POST", "/api/book/" + book.id + "/status", { status: nextStatus }, function (err) {
      if (err) {
        showToast("Error actualizando estado: " + err, 3000);
        if (cb) cb(err);
        return;
      }
      book.readStatus = nextStatus;
      showToast(nextStatus === "read" ? "Marcado como leído ✓" : "Desmarcado como leído");
      if (cb) cb(null, nextStatus);
    });
  }

  function setActiveTab(tab) {
    sheetID++; pageTurn=null;
    appState.tab = tab;
    $("content").scrollTop = 0;
    $("content").className = "content";
    var titles = { requests:"Peticiones", home: "BookOrbit", library: "Biblioteca", collections: "Colecciones", downloads: "En tu Kindle" };
    $("topbar-title").textContent = titles[tab] || "BookOrbit";
    updateViewModeButton();
    updateResumeButton();

    var tabs = $("main-tabs").getElementsByClassName("nav-item");
    for (var i = 0; i < tabs.length; i++) {
      var t = tabs[i].getAttribute("data-tab");
      tabs[i].className = (t === tab) ? "nav-item active" : "nav-item";
    }
    if (tab === "home") loadHome();
    else if (tab === "library") loadLibrary();
    else if (tab === "collections") loadCollections();
    else if (tab === "downloads") loadDownloads();
    else if (tab === "requests") petitions();
    else if (tab === "explore") explore();
    else if (tab === "activity") activity();
  }

  function flushPendingSync(notify) {
    apiReq("POST", "/api/sync/flush", {}, function (err, res) {
      if (err) {
        syncTrouble=true;
        if (notify) showToast("Sin conexión para sincronizar");
        return;
      }
      syncTrouble=!!res.pendingSync;
      updateSyncBadge(res.pendingSync || 0);
      if (notify) {
        if (res.pendingSync > 0) showToast(res.pendingSync === 1 ? "1 avance pendiente" : res.pendingSync + " pendientes de sincronizar");
        else if (res.syncedCount > 0) showToast("Sincronizados " + res.syncedCount + " avances");
        else showToast("Todo sincronizado con BookOrbit");
        if (appState.tab === "home") loadHome();
      }
    });
  }

  // ===== Book Grid & Agile List Renderers =====

  function renderBookCollection(books, container, forceGrid) {
    if (!books || books.length === 0) {
      container.innerHTML =
        '<div class="state-box"><h3>No hay libros aquí</h3><p>Prueba otro filtro o cambia de biblioteca.</p></div>';
      return;
    }
    var mode = forceGrid ? "grid" : appState.viewMode;

    if (mode === "list") {
      var lhtml = '<div class="book-list">';
      for (var i = 0; i < books.length; i++) {
        var b = books[i];
        var pct = roundPct(b.progress);
        var author = (b.authors && b.authors.length) ? b.authors.join(", ") : "";
        var sub = author + (b.seriesName ? (author ? " · " : "") + b.seriesName + (b.seriesIndex ? " #" + b.seriesIndex : "") : "");
        lhtml +=
          '<div class="book-row" data-idx="' + i + '">' +
          '<div class="row-thumb-cell"><div class="row-thumb">' + coverHtml(b) + "</div></div>" +
          '<div class="row-info">' +
          '<div class="row-title">' + esc(b.title) + "</div>" +
          '<div class="row-sub">' + esc(sub) + "</div>" +
          "</div>" +
          '<div class="row-right">' +
          "<div>" +
          (b.readStatus === "read" ? '<span class="row-pill row-pill-dl">Leído</span> ' : "") +
          (b.format ? '<span class="row-pill">' + esc(b.format) + "</span>" : "") +
          (b.downloaded ? '<span class="row-pill row-pill-dl">✓</span>' : "") +
          "</div>" +
          (pct > 0 ? '<div class="row-pct">' + pct + "%</div>" : "") +
          "</div>" +
          "</div>";
      }
      lhtml += "</div>";
      container.innerHTML = lhtml;
      var rows = container.getElementsByClassName("book-row");
      for (var r = 0; r < rows.length; r++) {
        (function (idx) {
          rows[idx].onclick = function () { openBookModal(books[idx]); };
        })(r);
      }
      return;
    }

    // 3-column mobile-style cover grid
    var html = '<div class="book-grid">';
    for (var j = 0; j < books.length; j++) {
      var bk = books[j];
      var bpct = roundPct(bk.progress);
      var bauthor = (bk.authors && bk.authors.length) ? bk.authors.join(", ") : "";
      html +=
        '<div class="book-tile" data-idx="' + j + '">' +
        '<div class="tile-cover-box">' +
        coverHtml(bk) +
        (bk.format ? '<span class="tile-badge-fmt">' + esc(bk.format) + "</span>" : "") +
        (bk.downloaded ? '<span class="tile-badge-dl">✓</span>' : "") +
        (bk.readStatus === "read" ? '<span class="tile-badge-read">Leído</span>' : "") +
        (bpct > 0 ? '<div class="tile-cover-progress"><div class="tile-cover-progress-fill" style="width:' + bpct + '%"></div></div>' : "") +
        "</div>" +
        '<div class="tile-title">' + esc(bk.title) + "</div>" +
        '<div class="tile-author">' + esc(bauthor) + "</div>" +
        "</div>";
    }
    html += "</div>";
    container.innerHTML = html;

    var tiles = container.getElementsByClassName("book-tile");
    for (var k = 0; k < tiles.length; k++) {
      (function (idx) {
        tiles[idx].onclick = function () { openBookModal(books[idx]); };
      })(k);
    }
  }

  // ===== HOME VIEW (Mobile Dashboard — Fits 1 Screen, Zero Lag!) =====

  function renderHeroCard() {
    var slot = $("hero-slot");
    if (!slot || !appState.heroList.length) return;
    var hero = appState.heroList[appState.heroIdx] || appState.heroList[0];
    var pct = roundPct(hero.progress);
    var author = (hero.authors && hero.authors.length) ? hero.authors.join(", ") : "";
    var multi = appState.heroList.length > 1;

    slot.innerHTML =
      '<div class="hero-card">' +
      '<div class="hero-top-bar">' +
      '<span class="hero-eyebrow">Seguir leyendo · ' + esc((hero.format || "").toUpperCase()) + "</span>" +
      (multi
        ? '<div class="hero-switcher">' +
          '<button id="hero-prev" class="mini-arrow">‹</button>' +
          '<span class="hero-switch-idx">' + (appState.heroIdx + 1) + "/" + appState.heroList.length + "</span>" +
          '<button id="hero-next" class="mini-arrow">›</button>' +
          "</div>"
        : "") +
      "</div>" +
      '<div class="hero-main">' +
      '<div class="hero-cover-cell"><div class="hero-cover">' + coverHtml(hero) + "</div></div>" +
      '<div class="hero-body">' +
      '<div class="hero-title">' + esc(hero.title) + "</div>" +
      '<div class="hero-author">' + esc(author) + "</div>" +
      '<div class="progress-row"><span class="progress-row-left">Progreso</span><span class="progress-row-right">' + pct + "%" + (hero.dirtySync ? " · Pendiente" : "") + "</span></div>" +
      '<div class="progress-bar"><div class="progress-fill" style="width:' + pct + '%"></div></div>' +
      '<div class="hero-actions">' +
      '<button id="hero-open-btn" class="btn btn-primary btn-sm">' + (hero.downloaded ? "Continuar" : "Descargar y leer") + "</button>" +
      '<button id="hero-read-btn" class="btn btn-outline btn-sm">' + (hero.readStatus === "read" ? "✓ Leído" : "✓ Marcar leído") + "</button>" +
      '<button id="hero-info-btn" class="btn btn-outline btn-sm">Ficha</button>' +
      "</div>" +
      "</div>" +
      "</div>" +
      "</div>";

    $("hero-open-btn").onclick = function () {
      if (hero.downloaded) openReader(hero);
      else openBookModal(hero, true);
    };
    $("hero-read-btn").onclick = function () {
      var btn = this;
      btn.disabled = true;
      toggleBookReadStatus(hero, function (err) {
        btn.disabled = false;
        if (!err) loadHome();
      });
    };
    $("hero-info-btn").onclick = function () { openBookModal(hero); };
    if (multi) {
      $("hero-prev").onclick = function () {
        appState.heroIdx = (appState.heroIdx - 1 + appState.heroList.length) % appState.heroList.length;
        renderHeroCard();
      };
      $("hero-next").onclick = function () {
        appState.heroIdx = (appState.heroIdx + 1) % appState.heroList.length;
        renderHeroCard();
      };
    }
  }

  var catalogSerial = 0;
  function loadHome() {
    var serial = ++catalogSerial;
    var content = $("content");
    content.innerHTML = '<div class="state-box"><p>Cargando tu BookOrbit...</p></div>';

    apiReq("GET", "/api/home", null, function (err, data) {
      if (appState.tab !== "home" || serial !== catalogSerial || appState.readerMode) return;
      if (err) {
        content.innerHTML =
          '<div class="state-box"><h3>Error de conexión</h3><p>' + esc(err) + "</p>" +
          '<button class="btn btn-primary" id="btn-go-settings">Abrir Ajustes</button></div>';
        $("btn-go-settings").onclick = renderSettingsView;
        return;
      }
      setOfflineIndicator(data.online !== false, data.error);
      updateSyncBadge(data.pendingSync || 0);

      var cont = data.continueReading || [];
      var recent = data.recent || [];
      if (data.libraries && data.libraries.length) {
        appState.libraries = data.libraries;
      }

      if (cont.length === 0 && recent.length === 0) {
        content.innerHTML =
          '<div class="state-box"><h3>Sin libros disponibles</h3>' +
          "<p>" + (data.error ? esc(data.error) : "Inicia sesión con tu servidor BookOrbit en Ajustes.") + "</p>" +
          '<button class="btn btn-primary" id="btn-empty-settings">Configurar cuenta</button></div>';
        $("btn-empty-settings").onclick = renderSettingsView;
        return;
      }

      appState.heroList = cont;
      appState.heroIdx = 0;
      updateResumeButton();

      // Show 3 covers when hero is present (so entire Home fits cleanly on 1 Kindle screen without scrolling!), or 6 if no hero
      var maxRecent = cont.length > 0 ? 3 : 6;
      var shownRecent = recent.slice(0, maxRecent);

      var html = "";
      if (cont.length > 0) {
        html += '<div id="hero-slot"></div>';
      }

      // Compact BookOrbit libraries quick jump strip
      if (appState.libraries.length > 0) {
        html += '<div class="lib-strip" id="home-lib-strip">';
        html += '<button class="lib-pill active" data-libid="0">Todas (' + formatNumber(data.totalBooks || recent.length) + ")</button>";
        for (var i = 0; i < Math.min(5, appState.libraries.length); i++) {
          var lib = appState.libraries[i];
          html += '<button class="lib-pill" data-libid="' + lib.id + '">' + esc(lib.name) + "</button>";
        }
        html += "</div>";
      } else {
        html +=
          '<div class="stats-bar">' +
          "<span>" + formatNumber(data.totalBooks || recent.length) + " libros en servidor</span>" +
          "<span>" + (data.downloadsCount || 0) + " descargados offline</span>" +
          "</div>";
      }

      html +=
        '<div class="section-head">' +
        '<div class="section-title">' + (data.online ? "Actividad reciente" : "En tu Kindle") + "</div>" +
        '<div class="section-right"><button id="home-see-all" class="link-btn">Descubrir</button></div>' +
        "</div>" +
        '<div class="grid-stage' + (cont.length === 0 ? " home-compact" : " home-row-1") + '" id="home-grid"></div>';

      content.innerHTML = html;

      if (cont.length > 0) renderHeroCard();
      renderBookCollection(shownRecent, $("home-grid"), true);

      $("home-see-all").onclick = explore;
      var strip = $("home-lib-strip");
      if (strip) {
        var pills = strip.getElementsByClassName("lib-pill");
        for (var p = 0; p < pills.length; p++) {
          pills[p].onclick = function () {
            appState.libLibraryId = parseInt(this.getAttribute("data-libid"), 10) || 0;
            appState.libCollectionId = 0;
            appState.libCollectionName = "";
            appState.libPage = 0;
            setActiveTab("library");
          };
        }
      }
    });
  }

  // ===== LIBRARY VIEW (Zero-Scroll Paginated 3x3 Grid OR Agile 8-Row List!) =====

  function loadLibrary() {
    var content = $("content");

    var scopeHtml = "";
    if (appState.libCollectionId > 0) {
      scopeHtml =
        '<div class="section-head">' +
        '<div class="section-title">' + esc(appState.libCollectionName) + "</div>" +
        '<div class="section-right"><button id="lib-clear-coll" class="btn btn-outline btn-sm">× Quitar colección</button></div>' +
        "</div>";
    } else if (appState.libraries.length > 0) {
      scopeHtml = '<div class="lib-strip" id="lib-pills">';
      scopeHtml += '<button class="lib-pill' + (appState.libLibraryId === 0 ? " active" : "") + '" data-libid="0">Todas</button>';
      for (var i = 0; i < Math.min(5, appState.libraries.length); i++) {
        var lb = appState.libraries[i];
        scopeHtml += '<button class="lib-pill' + (appState.libLibraryId === lb.id ? " active" : "") + '" data-libid="' + lb.id + '">' + esc(lb.name) + "</button>";
      }
      scopeHtml += "</div>";
    }

    content.innerHTML =
      scopeHtml +
      '<div class="toolbar">' +
      '<div class="search-row">' +
      '<div class="search-btn-cell"><button id="batch-download" class="btn btn-outline btn-block" disabled>Descargar página</button></div>' +
      '<div class="search-input-cell"><input id="lib-search-input" class="input" type="text" placeholder="Buscar título, autor, serie..." value="' + esc(appState.libQuery) + '"></div>' +
      '<div class="search-btn-cell"><button id="lib-search-btn" class="btn btn-primary btn-block">Buscar</button></div>' +
      "</div>" +
      '<div class="filter-row">' +
      '<div class="chip-group">' +
      '<button class="chip' + (appState.libFormat === "" ? " active" : "") + '" data-fmt="">Todos</button>' +
      '<button class="chip' + (appState.libFormat === "epub" ? " active" : "") + '" data-fmt="epub">EPUB</button>' +
      '<button class="chip' + (appState.libFormat === "pdf" ? " active" : "") + '" data-fmt="pdf">PDF</button>' +
      "</div>" +
      '<div class="sort-cell">' +
      '<select id="lib-sort-select" class="select">' +
      '<option value="addedAt:desc"' + (appState.libSort === "addedAt" ? " selected" : "") + ">Recientes</option>" +
      '<option value="lastReadAt:desc"' + (appState.libSort === "lastReadAt" ? " selected" : "") + ">Leídos</option>" +
      '<option value="title:asc"' + (appState.libSort === "title" ? " selected" : "") + ">Título A–Z</option>" +
      '<option value="author:asc"' + (appState.libSort === "author" ? " selected" : "") + ">Autor A–Z</option>" +
      "</select>" +
      "</div>" +
      "</div>" +
      "</div>" +
      '<div id="lib-results" class="grid-stage"><div class="state-box"><p>Cargando...</p></div></div>' +
      '<div id="lib-pager" class="pager hidden"></div>';

    var clrColl = $("lib-clear-coll");
    if (clrColl) {
      clrColl.onclick = function () {
        appState.libCollectionId = 0;
        appState.libCollectionName = "";
        appState.libPage = 0;
        loadLibrary();
      };
    }

    var libPills = $("lib-pills");
    if (libPills) {
      var lp = libPills.getElementsByClassName("lib-pill");
      for (var p = 0; p < lp.length; p++) {
        lp[p].onclick = function () {
          appState.libLibraryId = parseInt(this.getAttribute("data-libid"), 10) || 0;
          appState.libPage = 0;
          loadLibrary();
        };
      }
    }

    $("lib-search-btn").onclick = function () {
      appState.libQuery = $("lib-search-input").value;
      appState.libPage = 0;
      fetchLibraryPage();
    };
    $("lib-search-input").onkeydown = function (e) {
      if (e.keyCode === 13) {
        appState.libQuery = $("lib-search-input").value;
        appState.libPage = 0;
        fetchLibraryPage();
      }
    };

    var chips = content.getElementsByClassName("chip");
    for (var c = 0; c < chips.length; c++) {
      chips[c].onclick = function () {
        appState.libFormat = this.getAttribute("data-fmt");
        appState.libPage = 0;
        loadLibrary();
      };
    }

    $("lib-sort-select").onchange = function () {
      var parts = this.value.split(":");
      appState.libSort = parts[0];
      appState.libDir = parts[1] || "desc";
      appState.libPage = 0;
      fetchLibraryPage();
    };

    // Fetch libraries list if not loaded yet
    if (appState.libraries.length === 0) {
      apiReq("GET", "/api/libraries", null, function (err, res) {
        if (!err && res && res.items && res.items.length) {
          appState.libraries = res.items;
          if (appState.tab === "library" && appState.libCollectionId === 0) {
            loadLibrary();
          }
        }
      });
    }

    fetchLibraryPage();
  }

  function fetchLibraryPage() {
    var serial = ++catalogSerial;
    var pageSize = appState.viewMode === "list" ? 7 : 6;
    var qs =
      "?q=" + encodeURIComponent(appState.libQuery) +
      "&sort=" + encodeURIComponent(appState.libSort) +
      "&dir=" + encodeURIComponent(appState.libDir) +
      "&format=" + encodeURIComponent(appState.libFormat) +
      "&page=" + appState.libPage +
      "&size=" + pageSize +
      (appState.libLibraryId > 0 ? "&libraryId=" + appState.libLibraryId : "") +
      (appState.libCollectionId > 0 ? "&collectionId=" + appState.libCollectionId : "");

    apiReq("GET", "/api/library" + qs, null, function (err, data) {
      if (serial !== catalogSerial || appState.tab !== "library") return;
      var box = $("lib-results");
      if (!box) return;
      if (err) {
        box.innerHTML = '<div class="state-box"><h3>Error</h3><p>' + esc(err) + "</p></div>";
        return;
      }
      setOfflineIndicator(data.online !== false, data.error);
      renderBookCollection(data.items || [], box, false);
      var download = $("batch-download");
      download.disabled = !data.online || !!batch;
      download.onclick = function () { runBatch(data.items || []); download.disabled = !!batch; };

      var pager = $("lib-pager");
      var total = data.total || 0;
      var size = data.size || pageSize;
      var totalPages = Math.max(1, Math.ceil(total / size));
      appState.libTotalPages = totalPages;

      pager.className = "pager";
      pager.innerHTML =
        '<div class="pager-left"><button id="lib-prev" class="btn btn-outline btn-sm"' + (appState.libPage <= 0 ? " disabled" : "") + ">‹ Anterior</button></div>" +
        '<div class="pager-center">Pág. ' + (appState.libPage + 1) + " / " + formatNumber(totalPages) + " · " + formatNumber(total) + "</div>" +
        '<div class="pager-right"><button id="lib-next" class="btn btn-outline btn-sm"' + (appState.libPage + 1 >= totalPages ? " disabled" : "") + ">Siguiente ›</button></div>";

      $("lib-prev").onclick = function () { libraryPrevPage(); };
      $("lib-next").onclick = function () { libraryNextPage(); };
    });
  }

  function libraryNextPage() {
    if (appState.libPage + 1 < appState.libTotalPages) {
      appState.libPage++;
      fetchLibraryPage();
    }
  }

  function libraryPrevPage() {
    if (appState.libPage > 0) {
      appState.libPage--;
      fetchLibraryPage();
    }
  }

  // ===== COLLECTIONS VIEW (Paginated!) =====

  function loadCollections() {
    var content = $("content");
    content.innerHTML = '<div class="state-box"><p>Cargando colecciones...</p></div>';
    apiReq("GET", "/api/collections", null, function (err, data) {
      if(appState.tab!=="collections"||pageTurn)return;
      if (err) {
        content.innerHTML = '<div class="state-box"><h3>Sin conexión</h3><p>' + esc(err) + "</p></div>";
        return;
      }
      appState.collAll = data.items || [];
      appState.collPage = 0;
      renderCollectionsPage();
    });
  }

  function renderCollectionsPage() {
    var content = $("content");
    var items = appState.collAll;
    if (items.length === 0) {
      content.innerHTML = '<div class="state-box"><h3>Sin colecciones</h3><p>No tienes colecciones creadas en BookOrbit todavía.</p></div>';
      return;
    }
    var perPage = 7;
    var totalPages = Math.max(1, Math.ceil(items.length / perPage));
    if (appState.collPage >= totalPages) appState.collPage = totalPages - 1;
    var slice = items.slice(appState.collPage * perPage, (appState.collPage + 1) * perPage);

    var html = '<div class="grid-stage">';
    for (var i = 0; i < slice.length; i++) {
      var c = slice[i];
      html +=
        '<div class="list-card" data-cidx="' + i + '">' +
        '<div class="list-card-body">' +
        '<div class="list-card-title">' + esc(c.name) + "</div>" +
        (c.description ? '<div class="list-card-sub">' + esc(c.description) + "</div>" : "") +
        "</div>" +
        '<div class="list-card-count-cell"><span class="list-card-count">' + (c.bookCount || 0) + "</span></div>" +
        "</div>";
    }
    html += "</div>";
    if (totalPages > 1) {
      html +=
        '<div class="pager">' +
        '<div class="pager-left"><button id="coll-prev" class="btn btn-outline btn-sm"' + (appState.collPage <= 0 ? " disabled" : "") + ">‹ Anterior</button></div>" +
        '<div class="pager-center">Pág. ' + (appState.collPage + 1) + " / " + totalPages + "</div>" +
        '<div class="pager-right"><button id="coll-next" class="btn btn-outline btn-sm"' + (appState.collPage + 1 >= totalPages ? " disabled" : "") + ">Siguiente ›</button></div>" +
        "</div>";
    }
    content.innerHTML = html;

    var cards = content.getElementsByClassName("list-card");
    for (var j = 0; j < cards.length; j++) {
      (function (idx) {
        cards[idx].onclick = function () {
          appState.libCollectionId = slice[idx].id;
          appState.libCollectionName = slice[idx].name;
          appState.libLibraryId = 0;
          appState.libPage = 0;
          appState.libQuery = "";
          setActiveTab("library");
        };
      })(j);
    }
    if (totalPages > 1) {
      $("coll-prev").onclick = function () { if (appState.collPage > 0) { appState.collPage--; renderCollectionsPage(); } };
      $("coll-next").onclick = function () { if (appState.collPage + 1 < totalPages) { appState.collPage++; renderCollectionsPage(); } };
    }
  }

  // ===== DOWNLOADS / OFFLINE VIEW (Paginated!) =====

  function loadDownloads() {
    var content = $("content");
    content.innerHTML = '<div class="state-box"><p>Cargando descargas...</p></div>';
    apiReq("GET", "/api/downloads", null, function (err, data) {
      if(appState.tab!=="downloads")return;
      if (err) {
        content.innerHTML = '<div class="state-box"><h3>Error</h3><p>' + esc(err) + "</p></div>";
        return;
      }
      appState.dlAll = data.items || [];
      appState.dlPage = 0;
      renderDownloadsPage();
    });
  }

  function renderDownloadsPage() {
    var content = $("content");
    var items = appState.dlAll;
    if (items.length === 0) {
      content.innerHTML = '<div class="state-box"><h3>Sin libros descargados</h3><p>Descarga cualquier EPUB o PDF desde tu biblioteca para leerlo sin Wi-Fi.</p></div>';
      return;
    }
    var perPage = appState.viewMode === "list" ? 7 : 6;
    var totalPages = Math.max(1, Math.ceil(items.length / perPage));
    if (appState.dlPage >= totalPages) appState.dlPage = totalPages - 1;
    var slice = items.slice(appState.dlPage * perPage, (appState.dlPage + 1) * perPage);

    content.innerHTML =
      '<div class="grid-stage" id="dl-grid"></div>' +
      (totalPages > 1
        ? '<div class="pager">' +
          '<div class="pager-left"><button id="dl-prev" class="btn btn-outline btn-sm"' + (appState.dlPage <= 0 ? " disabled" : "") + ">‹ Anterior</button></div>" +
          '<div class="pager-center">Pág. ' + (appState.dlPage + 1) + " / " + totalPages + " · " + items.length + " offline</div>" +
          '<div class="pager-right"><button id="dl-next" class="btn btn-outline btn-sm"' + (appState.dlPage + 1 >= totalPages ? " disabled" : "") + ">Siguiente ›</button></div>" +
          "</div>"
        : "");

    renderBookCollection(slice, $("dl-grid"), false);
    if (totalPages > 1) {
      $("dl-prev").onclick = function () { if (appState.dlPage > 0) { appState.dlPage--; renderDownloadsPage(); } };
      $("dl-next").onclick = function () { if (appState.dlPage + 1 < totalPages) { appState.dlPage++; renderDownloadsPage(); } };
    }
  }

  // ===== SETTINGS & AUTH VIEW =====

  var settingsRequest = 0;
  function renderSettingsView() {
    var request = ++settingsRequest;
    sheetID++; pageTurn=null;
    appState.tab = "settings";
    $("topbar-title").textContent = "Ajustes";
    updateViewModeButton();
    updateResumeButton();
    var tabs = $("main-tabs").getElementsByClassName("nav-item");
    for (var i = 0; i < tabs.length; i++) tabs[i].className = "nav-item";

    var content = $("content");
    content.className = "content scrollable";
    content.innerHTML = '<div class="state-box"><p>Cargando configuración...</p></div>';

    apiReq("GET", "/api/config", null, function (err, cfg) {
      if (request !== settingsRequest || appState.tab !== "settings") return;
      if (err) {
        content.innerHTML = '<div class="state-box"><h3>Error</h3><p>' + esc(err) + "</p></div>";
        return;
      }
      appState.config = cfg;
      var mode = cfg.authMode || "password";
      var connected = cfg.hasApiKey || cfg.hasToken;
      var connText = connected
        ? ("✓ Sesión guardada en " + esc(cfg.serverUrl) + (cfg.username ? " (@" + esc(cfg.username) + ")" : ""))
        : "Sin sesión iniciada. Introduce tu servidor y credenciales de BookOrbit.";

      content.innerHTML =
        (connected ? '<div id="settings-menu" class="paper">'+
          row("open-reading","Mi lectura y avisos","Actividad, objetivos y automatizaciones")+
          row("open-system","Sistema y actualizaciones","BookOrbit "+(cfg.version||"")+" · Sincronizar y actualizar")+
          row("open-server","Cuenta y conexión",cfg.username||cfg.serverUrl)+
          row("open-cover","Pantalla de bloqueo",cfg.lockscreen&&cfg.lockscreen.enabled?"Portada activada":"Portada desactivada")+
          '<p id="reading-stats"></p></div><div id="settings-back" class="paper hidden">'+key("return-settings","Todos los ajustes")+'</div>':"") +
        '<div id="server-card" class="settings-card'+(connected?' hidden':'')+'">' +
        "<h2>Servidor BookOrbit</h2>" +
        '<div class="status-line" id="cfg-status">' + connText + "</div>" +
        (connected ? '<button id="cfg-account-toggle" class="btn btn-outline btn-sm" aria-controls="cfg-account" aria-expanded="false">Editar conexión</button>' : "") +
        '<div id="cfg-account" class="' + (connected ? "hidden" : "") + '">' +
        '<div class="field"><label>URL del servidor</label><input id="cfg-url" class="input" type="url" value="' + esc(cfg.serverUrl || "") + '" placeholder="https://bookorbit.example.com"></div>' +
        '<div class="auth-tabs">' +
        '<div class="auth-tab-cell"><button id="mode-pass-btn" class="btn btn-sm btn-block ' + (mode === "password" ? "btn-primary" : "btn-outline") + '">Usuario y contraseña</button></div>' +
        '<div class="auth-tab-cell"><button id="mode-key-btn" class="btn btn-sm btn-block ' + (mode === "apikey" ? "btn-primary" : "btn-outline") + '">API Key (bok_...)</button></div>' +
        "</div>" +
        '<div id="box-pass" class="' + (mode === "password" ? "" : "hidden") + '">' +
        '<div class="field"><label>Usuario</label><input id="cfg-user" class="input" type="text" value="' + esc(cfg.username || "") + '" placeholder="tu usuario"></div>' +
        '<div class="field"><label>Contraseña' + (connected ? " (solo si cambias de cuenta)" : "") + '</label><input id="cfg-pass" class="input" type="password" placeholder="••••••••"></div>' +
        '<button id="btn-do-login" class="btn btn-primary btn-block">' + (connected ? "Renovar / cambiar sesión" : "Iniciar sesión y guardar") + "</button>" +
        "</div>" +
        '<div id="box-key" class="' + (mode === "apikey" ? "" : "hidden") + '">' +
        '<div class="field"><label>API Key de BookOrbit</label><input id="cfg-key" class="input" type="text" placeholder="bok_..."></div>' +
        '<button id="btn-save-key" class="btn btn-primary btn-block">Guardar API Key y probar</button>' +
        "</div>" +
        "</div></div>" +

        '<div id="cover-card" class="settings-card'+(connected?' hidden':'')+'">' +
        "<h2>Portada en pantalla de bloqueo</h2>" +
        '<div class="status-line" id="lock-status">' +
          ((cfg.lockscreen && cfg.lockscreen.enabled)
            ? ("✓ Activada" + (cfg.lockscreen.currentBook ? " · Portada actual: " + esc(cfg.lockscreen.currentBook) : " · Se actualizará al abrir un libro"))
            : "Desactivada (el Kindle usa su salvapantallas normal)") +
        "</div>" +
        '<div class="btn-row">' +
        '<button id="btn-cfg-lock-toggle" class="btn ' + ((cfg.lockscreen && cfg.lockscreen.enabled) ? "btn-primary" : "btn-outline") + ' btn-sm">' +
          ((cfg.lockscreen && cfg.lockscreen.enabled) ? "Desactivar portada de bloqueo" : "Activar portada de bloqueo") +
        "</button>" +
        "</div>" +
        "</div>" +

        '<div id="system-card" class="settings-card'+(connected?' hidden':'')+'">' +
        "<h2>Sincronización y sistema</h2>" +
        '<div class="update-row">' +
          '<div id="update-status" role="status" aria-live="polite">BookOrbit ' + esc(cfg.version || "") + '</div>' +
          '<div class="update-action"><button id="check-update" class="btn btn-outline btn-sm">Buscar actualización</button></div>' +
        '</div>' +
        '<div class="system-actions">' +
        (window.kindle && LOCAL_SESSION ? '<div><button id="btn-native-page-buttons" class="btn btn-outline btn-sm btn-block">' + nativePageButtonLabel() + '</button><p>Modo experimental si los botones laterales no responden.</p></div>' : "") +
        '<div><button id="btn-cfg-sync" class="btn btn-outline btn-sm btn-block">Sincronizar avances</button></div>' +
        '<div><button id="btn-cfg-cache" class="btn btn-outline btn-sm btn-block">Limpiar caché</button></div>' +
        '<div><button id="btn-cfg-logout" class="btn btn-outline btn-sm btn-block">Cerrar sesión</button></div>' +
        '<div><button id="btn-cfg-exit" class="btn btn-primary btn-sm btn-block">Salir al Kindle</button></div>' +
        "</div>" +
        "</div>";

      if(connected){
        var section = function (name) {
          $("settings-menu").className=name?"paper hidden":"paper";
          $("settings-back").className=name?"paper":"paper hidden";
          ["system","cover","server"].forEach(function(k){
            $(k+"-card").className=k===name?"settings-card":"settings-card hidden";
          });
          content.scrollTop=0;
        };
        $("open-reading").onclick=activity;
        $("open-system").onclick=function(){section("system");};
        $("open-server").onclick=function(){section("server");};
        $("open-cover").onclick=function(){section("cover");};
        $("return-settings").onclick=function(){section("");};
      }
      settingsTools();
      if (window.kindle && LOCAL_SESSION && $("btn-native-page-buttons")) {
        $("btn-native-page-buttons").onclick = function () {
          nativeButtonsEnabled = !nativeButtonsEnabled;
          try { window.localStorage.setItem("bookorbit.nativePageButtons", nativeButtonsEnabled ? "1" : "0"); } catch (ignored) {}
          this.textContent = nativePageButtonLabel();
        };
      }
      if (connected) $("cfg-account-toggle").onclick = function () {
        var form = $("cfg-account");
        var expand = form.className === "hidden";
        form.className = expand ? "" : "hidden";
        this.setAttribute("aria-expanded", expand ? "true" : "false");
        this.textContent = expand ? "Ocultar datos de conexión" : "Editar conexión";
      };
      $("mode-pass-btn").onclick = function () {
        $("mode-pass-btn").className = "btn btn-sm btn-block btn-primary";
        $("mode-key-btn").className = "btn btn-sm btn-block btn-outline";
        $("box-pass").className = "";
        $("box-key").className = "hidden";
      };
      $("mode-key-btn").onclick = function () {
        $("mode-key-btn").className = "btn btn-sm btn-block btn-primary";
        $("mode-pass-btn").className = "btn btn-sm btn-block btn-outline";
        $("box-key").className = "";
        $("box-pass").className = "hidden";
      };

      $("btn-do-login").onclick = function () {
        if (batch) batch.active = false;
        appState.libraries = [];
        var btn = this;
        btn.disabled = true;
        btn.textContent = "Conectando...";
        apiReq("POST", "/api/login", {
          serverUrl: $("cfg-url").value,
          username: $("cfg-user").value,
          password: $("cfg-pass").value
        }, function (lerr, res) {
          btn.disabled = false;
          btn.textContent = "Iniciar sesión y guardar";
          if (lerr) {
            $("cfg-status").textContent = "Error: " + lerr;
            return;
          }
          showToast("Sesión guardada (@" + (res.user && res.user.username ? res.user.username : "usuario") + ")");
          setActiveTab("home");
        });
      };

      $("btn-save-key").onclick = function () {
        if (batch) batch.active = false;
        appState.libraries = [];
        var btn = this;
        btn.disabled = true;
        btn.textContent = "Probando...";
        apiReq("POST", "/api/config", {
          serverUrl: $("cfg-url").value,
          authMode: "apikey",
          apiKey: $("cfg-key").value,
          testAuth: true
        }, function (kerr, res) {
          btn.disabled = false;
          btn.textContent = "Guardar API Key y probar";
          if (kerr) {
            $("cfg-status").textContent = "Error: " + kerr;
            return;
          }
          showToast("Conectado como @" + (res.user && res.user.username ? res.user.username : "usuario"));
          setActiveTab("home");
        });
      };

      $("btn-cfg-lock-toggle").onclick = function () {
        var next = !(cfg.lockscreen && cfg.lockscreen.enabled);
        var button = this;
        button.disabled = true;
        apiReq("POST", "/api/lockscreen", { enabled: next }, function (lerr) {
          if (request !== settingsRequest || appState.tab !== "settings") return;
          button.disabled = false;
          if (lerr) {
            showToast("Error: " + lerr);
            return;
          }
          showToast(next ? "Portada de bloqueo activada ✓" : "Portada de bloqueo desactivada");
          cfg.lockscreen = cfg.lockscreen || {};
          cfg.lockscreen.enabled = next;
          button.className = "btn btn-sm " + (next ? "btn-primary" : "btn-outline");
          button.textContent = next ? "Desactivar portada de bloqueo" : "Activar portada de bloqueo";
          $("lock-status").textContent = next ? "✓ Activada" + (cfg.lockscreen.currentBook ?
            " · Portada actual: " + cfg.lockscreen.currentBook : " · Se actualizará al abrir un libro") :
            "Desactivada (el Kindle usa su salvapantallas normal)";
        });
      };
      $("btn-cfg-sync").onclick = function () { if (!appState.online) reconnect(); else flushPendingSync(true); };
      $("btn-cfg-cache").onclick = function () {
        apiReq("POST", "/api/cache/clear", {}, function () {
          showToast("Caché temporal limpiada");
        });
      };
      $("btn-cfg-logout").onclick = function () {
        if (batch) batch.active = false;
        appState.libraries = [];
        apiReq("POST", "/api/logout", {}, function () {
          showToast("Sesión cerrada");
          renderSettingsView();
        });
      };
      $("btn-cfg-exit").onclick = function () {
        apiReq("POST", "/api/system/exit", {}, function () {});
      };
    });
  }

  // ===== BOOK DETAIL BOTTOM SHEET & DOWNLOAD =====

  function openBookModal(book, autoDownload) {
    appState.detailBook = book;
    $("book-links").onclick=function(){moreBook(book);};
    if (appState.dlTimer) {
      clearInterval(appState.dlTimer);
      appState.dlTimer = null;
    }

    $("detail-cover").innerHTML = coverHtml(book);
    $("detail-series").textContent = book.seriesName ? (book.seriesName + (book.seriesIndex ? " #" + book.seriesIndex : "")) : "";
    $("detail-title").textContent = book.title || "Sin título";
    $("detail-author").textContent = (book.authors && book.authors.length) ? book.authors.join(", ") : "";
    $("detail-meta").textContent = ((book.format || "").toUpperCase()) + (book.sizeBytes ? " · " + formatBytes(book.sizeBytes) : "");
    $("detail-desc").textContent = book.description || "";
    $("detail-dl-box").className = "dl-box hidden";

    var pct = roundPct(book.progress);
    if (pct > 0) {
      $("detail-progress-wrap").className = "detail-progress-wrap";
      $("detail-progress-fill").style.width = pct + "%";
      $("detail-progress-text").textContent = pct + "% leído" + (book.page ? " (pág. " + book.page + ")" : "");
    } else {
      $("detail-progress-wrap").className = "detail-progress-wrap hidden";
    }

    var primaryBtn = $("detail-primary-btn");
    var readBtn = $("detail-read-btn");
    var lockBtn = $("detail-lock-btn");
    var deleteBtn = $("detail-delete-btn");
    primaryBtn.disabled = false;
    readBtn.disabled = false;
    lockBtn.disabled = false;

    if (book.hasCover && !book.localOnly) {
      lockBtn.className = "btn btn-outline btn-sm";
      lockBtn.textContent = "Portada bloqueo";
      lockBtn.onclick = function () {
        lockBtn.disabled = true;
        lockBtn.textContent = "Guardando...";
        apiReq("POST", "/api/lockscreen", { bookId: appState.detailBook.id, title: appState.detailBook.title || "" }, function (err) {
          lockBtn.disabled = false;
          if (err) {
            lockBtn.textContent = "Portada bloqueo";
            showToast("Error: " + err, 3000);
            return;
          }
          lockBtn.textContent = "✓ Portada fijada";
          showToast("Portada fijada en pantalla de bloqueo ✓");
        });
      };
    } else {
      lockBtn.className = "btn btn-outline btn-sm hidden";
    }

    var isRead = book.readStatus === "read";
    readBtn.textContent = isRead ? "✓ Leído (desmarcar)" : "✓ Marcar leído";
    readBtn.className = book.localOnly ? "btn btn-outline btn-sm hidden" : (isRead ? "btn btn-primary btn-sm" : "btn btn-outline btn-sm");
    readBtn.onclick = function () {
      readBtn.disabled = true;
      toggleBookReadStatus(appState.detailBook, function (err, newStatus) {
        readBtn.disabled = false;
        if (err) return;
        var nowRead = newStatus === "read";
        readBtn.textContent = nowRead ? "✓ Leído (desmarcar)" : "✓ Marcar leído";
        readBtn.className = nowRead ? "btn btn-primary btn-sm" : "btn btn-outline btn-sm";
        // Refresh current view quietly so badges & hero update
        if (appState.tab === "home") loadHome();
        else if (appState.tab === "library") fetchLibraryPage();
        else if (appState.tab === "downloads") renderDownloadsPage();
      });
    };

    var adoptBtn = $("detail-adopt-btn");
    adoptBtn.className = book.canAdoptProgress ? "btn btn-outline btn-sm" : "btn btn-outline btn-sm hidden";
    adoptBtn.textContent = "Vincular progreso";
    adoptBtn.disabled = false;
    adoptBtn.onclick = function () {
      adoptBtn.disabled = true;
      adoptBtn.textContent = "Comprobando archivo…";
      apiReq("POST", "/api/local/" + book.fileId + "/adopt-progress", {}, function (err) {
        if (appState.detailBook !== book) return;
        adoptBtn.disabled = false;
        adoptBtn.textContent = "Vincular progreso";
        if (err) { showToast(err, 4200); return; }
        showToast("Vinculado a esta cuenta de BookOrbit");
        closeBookModal();
        setActiveTab(appState.tab);
      });
    };

    if (book.downloaded) {
      primaryBtn.textContent = pct > 0 ? "Continuar leyendo" : "Leer ahora";
      deleteBtn.className = "btn btn-outline btn-sm";
    } else {
      primaryBtn.textContent = "Descargar y leer";
      deleteBtn.className = "btn btn-outline btn-sm hidden";
    }

    primaryBtn.onclick = function () {
      if (appState.detailBook.downloaded) {
        closeBookModal();
        openReader(appState.detailBook);
      } else {
        startDownloadAndOpen(appState.detailBook);
      }
    };

    deleteBtn.onclick = function () {
      apiReq("DELETE", "/api/local/" + appState.detailBook.fileId, null, function (err) {
        if (err) {
          showToast("Error: " + err);
          return;
        }
        appState.detailBook.downloaded = false;
        showToast("Descarga eliminada del Kindle");
        closeBookModal();
        setActiveTab(appState.tab);
      });
    };

    $("detail-modal").className = "modal";
    $("detail-sheet").scrollTop = $("detail-desc").scrollTop = 0;

    if (!book.description && appState.online) {
      apiReq("GET", "/api/book/" + book.id, null, function (err, res) {
        if (!err && res && res.book && appState.detailBook && appState.detailBook.id === book.id) {
          if (res.book.description) {
            $("detail-desc").textContent = res.book.description;
          }
        }
      });
    }

    if (autoDownload && !book.downloaded) {
      startDownloadAndOpen(book);
    }
  }

  function closeBookModal() {
    if (appState.dlTimer) {
      clearInterval(appState.dlTimer);
      appState.dlTimer = null;
    }
    $("detail-modal").className = "modal hidden";
  }

  function startDownloadAndOpen(book) {
    var primaryBtn = $("detail-primary-btn");
    primaryBtn.disabled = true;
    primaryBtn.textContent = "Descargando...";
    $("detail-dl-box").className = "dl-box";
    $("detail-dl-fill").style.width = "5%";
    $("detail-dl-text").textContent = "Conectando con BookOrbit...";

    apiReq("POST", "/api/download", downloadPayload(book), function (err, res) {
      if (err) {
        primaryBtn.disabled = false;
        primaryBtn.textContent = "Reintentar descarga";
        $("detail-dl-text").textContent = "Error: " + err;
        return;
      }
      if (res.alreadyDownloaded) {
        book.downloaded = true;
        closeBookModal();
        openReader(book);
        return;
      }

      appState.dlTimer = setInterval(function () {
        apiReq("GET", "/api/download/" + book.fileId + "/status", null, function (serr, st) {
          if (serr || !st) return;
          if (st.error) {
            clearInterval(appState.dlTimer);
            appState.dlTimer = null;
            primaryBtn.disabled = false;
            primaryBtn.textContent = "Reintentar descarga";
            $("detail-dl-text").textContent = "Error: " + st.error;
            return;
          }
          var pct = st.percent || 0;
          $("detail-dl-fill").style.width = Math.max(5, pct) + "%";
          $("detail-dl-text").textContent = "Descargando... " + pct + "%" + (st.total ? " (" + formatBytes(st.downloaded) + " / " + formatBytes(st.total) + ")" : "");
          if (st.done) {
            clearInterval(appState.dlTimer);
            appState.dlTimer = null;
            book.downloaded = true;
            closeBookModal();
            openReader(book);
          }
        });
      }, 400);
    });
  }

  function downloadPayload(book) {
    return {
      bookId: book.id,
      fileId: book.fileId,
      format: book.format,
      title: book.title,
      authors: book.authors || [],
      seriesName: book.seriesName || "",
      seriesIndex: book.seriesIndex || null,
      hasCover: !!book.hasCover
    };
  }

  // Reading tools. Use paragraph ranges so no native text-selection menu is needed.
  var reading = null;
  var batch = null;

  function beginReading(book) {
    reading = { book: book, marks: [], started: 0, seconds: 0, turns: 0, serial: 0 };
    requestMarks(null, false);
  }

  function recordReading(turn) {
    if (!reading) return;
    var now = Date.now();
    var seconds = Math.round((now - reading.started) / 1000);
    reading.started = now;
    if (seconds < 1 || seconds > 300) return;
    if (turn) { reading.seconds += seconds; reading.turns++; }
    apiReq("POST", "/api/stats", { seconds: seconds, pages: turn ? 1 : 0 }, function () {});
  }

  function endReading() {
    recordReading(false);
    reading = null;
    $("marks-panel").className = "reader-drawer hidden";
  }

  function estimate(pages, percent) {
    if (!reading || reading.turns < 2) return "";
    var minutes = reading.seconds / reading.turns / 60;
    if (percent === null) return " · " + Math.ceil(pages * minutes) + " min restantes";
    var ch = epubState.chapterData;
    var span = ch.endPct - ch.startPct;
    var bookPages = span > 0 ? (100 - percent) * epubState.totalPages / span : 0;
    return " · Cap. " + Math.ceil(pages * minutes) + " min" +
      (span > 0 ? " · Libro " + Math.ceil(bookPages * minutes) + " min" : "");
  }

  function paragraphMark(p) {
    var walker = document.createTreeWalker(p, 4, null, false);
    var first, last, node;
    while ((node = walker.nextNode())) {
      if (!/\S/.test(node.nodeValue)) continue;
      if (!first) first = node;
      last = node;
    }
    if (!first) return null;
    var root = $("epub-columns");
    var start = epubTextPath(root, first, 0).split("/");
    var end = epubTextPath(root, last, last.nodeValue.length).split("/");
    var base = "";
    while (start.length > 1 && start[0] === end[0]) {
      var part = start.shift();
      end.shift();
      if (part) base += "/" + part;
    }
    return { text: p.textContent.trim(), cfi: "epubcfi(/6/" + ((epubState.chapterIndex + 1) * 2) +
      "!/4" + base + ",/" + start.join("/") + ",/" + end.join("/") + ")" };
  }

  function paintMarks() {
    if (!reading || appState.readerMode !== "epub") return;
    var set = {}, any = false;
    for (var i = 0; i < reading.marks.length; i++) {
      var mark = reading.marks[i];
      if (mark.text) { set[mark.cfi] = true; any = true; }
    }
    var ps = $("epub-columns").getElementsByTagName("p");
    for (var j = 0; j < ps.length; j++) {
      var candidate = any && paragraphMark(ps[j]);
      ps[j].style.textDecoration = candidate && set[candidate.cfi] ? "underline" : "";
    }
  }

  function requestMarks(mark, sync) {
    if (!reading) return;
    var owner = reading, serial = ++owner.serial;
    var url = "/api/marks?fileId=" + owner.book.fileId;
    if (sync) url += "&sync=1" + (mark ? "" : "&onlySync=1");
    apiReq(mark || sync ? "POST" : "GET", url, mark, function (err, data) {
      if (reading !== owner || serial !== owner.serial) return;
      if (err) { if (sync || mark) showToast(err); return; }
      owner.marks = data.items || [];
      paintMarks();
      if ($("marks-panel").className.indexOf("hidden") < 0) showMarks(false);
      if (sync || mark) showToast(data.synced ? "Marcas sincronizadas" :
        (data.localOnly ? "Solo en Kindle · Vincula el libro en Descargas" : "Guardado en Kindle · Sincronización pendiente"));
    });
  }

  function jumpToMark(m) {
    $("marks-panel").className = "reader-drawer hidden";
    if (appState.readerMode === "pdf") {
      togglePdfHud(false);
      loadPdfPage(m.pageIndex + 1);
      schedulePdfSave(true);
      return;
    }
    var point = (m.cfi || "").replace(/,([^,]+),[^,]+\)$/, "$1[;s=a])");
    var match = /^epubcfi\(\/6\/(\d+)/.exec(point);
    var index = match ? Number(match[1]) / 2 - 1 : -1;
    if (index < 0 || index >= epubState.meta.spine.length || !epubPathForCFI(point, index)) {
      showToast("Esta posición no es compatible con el lector");
      return;
    }
    toggleEpubHud(false);
    loadEpubChapter(index, 0, function () { scheduleEpubSave(true); }, point);
  }

  function showMarks(choose) {
    if (!reading) return;
    var pdf = appState.readerMode === "pdf";
    if (pdf ? !pdfState.meta : !epubState.chapterData) return;
    $("marks-panel").className = "reader-drawer";
    $("mark-highlight").className = pdf ? "hidden" : "btn btn-outline btn-sm";
    $("mark-highlight").textContent = choose ? "Ver marcas" : "Subrayar párrafo";
    $("mark-highlight").onclick = function () { showMarks(!choose); };
    var items = reading.marks;
    if (choose) {
      items = [];
      var ps = $("epub-columns").getElementsByTagName("p");
      var vp = $("epub-viewport").getBoundingClientRect();
      for (var i = 0; i < ps.length; i++) {
        if (!epubRectsOnPage(ps[i].getClientRects(), vp)) continue;
        var item = paragraphMark(ps[i]);
        if (item) items.push(item);
      }
    }
    var list = $("mark-items");
    list.innerHTML = choose ? "<p>Elige un párrafo visible para subrayarlo.</p>" :
      (items.length ? "" : "<p>Sin marcas. Añade una o sincroniza con BookOrbit.</p>");
    items.forEach(function (item) {
      var btn = document.createElement("button");
      btn.className = "toc-item";
      btn.textContent = (!choose && !item.id ? "Local · " : "") + (item.text || item.title).slice(0, 180);
      btn.onclick = function () {
        if (choose) requestMarks(item, true);
        else jumpToMark(item);
      };
      list.appendChild(btn);
    });
  }

  function toggleNight() {
    var mode = appState.readerMode;
    var prefs = mode === "pdf" ? pdfState.prefs : epubState.prefs;
    if (!prefs) return;
    prefs.night = !prefs.night;
    applyNight(mode, prefs);
    prefs.viewMode = appState.viewMode;
    apiReq("POST", "/api/reader-prefs", prefs, function (err) { if (err) showToast(err); });
  }

  function applyNight(mode, prefs) {
    $(mode + "-view").className = "reader-shell" + (prefs.night ? " night" : "");
    $(mode + "-night").textContent = prefs.night ? "Día" : "Noche";
  }

  function runBatch(books,complete,scope) {
    if (batch) return;
    var queue = books.filter(function (b) { return b.fileId && !b.downloaded && b.supported; });
    if (!queue.length) { showToast("Esta página ya está descargada"); return; }
    var done = 0, failed = 0;
    batch = { active: true };
    function next() {
      if (!batch.active) { batch = null; if(complete)complete(false); return; }
      if (!queue.length) {
        batch = null;
        if(complete)complete(!failed);
        showToast(done + (done === 1 ? " descargado" : " descargados") + (failed ? " · " + failed + (failed === 1 ? " error" : " errores") : ""));
        if (appState.tab === "library" && !appState.readerMode) fetchLibraryPage();
        return;
      }
      var b = queue.shift();
      var attempts = 0;
      function finish(ok) { if (ok) { b.downloaded = true; done++; } else failed++; next(); }
      function poll() {
        apiReq("GET", "/api/download/" + b.fileId + "/status", null, function (err, st) {
          if (err || !st || st.error || ++attempts > 630) finish(false);
          else if (st.done) finish(true);
          else setTimeout(poll, 1000);
        });
      }
      showToast("Descargando " + b.title);
      var payload=downloadPayload(b); if(scope)payload.scope=scope;
      apiReq("POST", "/api/download", payload, function (err, result) {
        if (err) finish(false);
        else if (result.alreadyDownloaded) finish(true);
        else poll();
      });
    }
    next();
  }

  function settingsTools() {
    apiReq("GET", "/api/stats", null, function (err, data) {
      if (!$("reading-stats") || err) return;
      function summary(day) { return Math.round(day.seconds / 60) + " min · " + day.pages + " páginas"; }
      $("reading-stats").textContent = "Hoy " + summary(data.today) + "   /   Últimos 7 días " + summary(data.week)+(data.free?" · "+formatBytes(data.free)+" libres":"");
    });
    var button = $("check-update"), status = $("update-status"), version = "";
    button.onclick = function () {
      if (button.disabled) return;
      var installing = !!version;
      button.disabled = true;
      status.textContent = installing ? "Instalando " + version + "…" : "Consultando GitHub…";
      apiReq(installing ? "POST" : "GET", "/api/update" + (installing ? "?version=" + version : ""), installing ? {} : null, function (err, data) {
        button.disabled = false;
        button.textContent = "Buscar actualización";
        if (err) {
          status.textContent = err;
          version = "";
          button.textContent = "Reintentar";
        } else if (data.installed) {
          status.textContent = version + " instalada. Sal y vuelve a abrir BookOrbit.";
          button.className = "hidden";
          button.disabled = true;
        } else if (data.available) {
          version = data.latest;
          status.textContent = "Disponible " + version + " · " + formatBytes(data.size);
          button.textContent = "Instalar " + version;
        } else {
          status.textContent = data.latest === data.current ? "Al día · " + data.current :
            "Instalada " + data.current + " · Publicada " + data.latest;
        }
      });
    };
  }

  // ===== READER LAUNCHER =====

  // Only request fullscreen during a user action. Some Mesquite versions
  // have no fullscreen API or keep their system bar outside the web view.
  function readerFullscreen(enter) {
    var root = document.documentElement;
    if (!root) return;
    var active = document.fullscreenElement || document.webkitFullscreenElement ||
      document.webkitCurrentFullScreenElement;
    if (enter ? !!active : active !== root) return;
    var fn = enter ? (root.requestFullscreen || root.webkitRequestFullscreen || root.webkitRequestFullScreen) :
      (document.exitFullscreen || document.webkitExitFullscreen || document.webkitCancelFullScreen);
    if (!fn) return;
    try {
      var pending = fn.call(enter ? root : document);
      if (pending && pending.catch) pending.catch(function () {});
    } catch (ignored) {}
  }

  function openReader(book) {
    readerFullscreen(true);
    beginReading(book);
    if (book.format === "pdf") openPdfReader(book);
    else openEpubReader(book);
  }

  function closeReaderIfOpen() {
    if (appState.readerMode === "epub") closeEpubReader();
    else if (appState.readerMode === "pdf") closePdfReader();
  }

  // =========================================================================
  // EPUB READER
  // =========================================================================

  function openEpubReader(book) {
    var openingRevision = ++progressRequestSerial;
    epubState.hudOpen = false;
    setReaderMode("epub");
    epubState.book = book;
    epubState.chapterData = null;
    epubState.meta = null;
    epubState.textAnchor = "";
    var opening = ++epubState.chapterRequest;
    epubState.lastSyncLabel = "";
    $("shell-view").className = "shell hidden";
    $("epub-view").className = "reader-shell";
    $("epub-hud-top").className = "reader-hud-top hidden";
    $("epub-hud-bottom").className = "reader-hud-bottom hidden";
    $("epub-aa-panel").className = "reader-panel hidden";
    $("epub-toc-panel").className = "reader-drawer hidden";
    $("epub-hud-title").textContent = book.title || "";
    $("epub-columns").innerHTML = "<p style='padding:24px;'>Abriendo libro...</p>";

    apiReq("GET", "/api/local/" + book.fileId + "/epub/meta", null, function (err, data) {
      if (opening !== epubState.chapterRequest || appState.readerMode !== "epub") return;
      if (err) {
        showToast("Error abriendo EPUB: " + err, 3500);
        closeEpubReader();
        return;
      }
      epubState.meta = data.meta;
      epubState.prefs = data.reader || { fontFamily: "serif", fontSize: 40, lineHeight: 1.58, marginX: 56, marginY: 40 };
      if (!epubState.prefs.fontSize || epubState.prefs.fontSize < 24) epubState.prefs.fontSize = 40;
      if (!epubState.prefs.marginX || epubState.prefs.marginX < 24) epubState.prefs.marginX = 56;
      applyNight("epub", epubState.prefs);
      applyEpubPrefsDOM();
      buildEpubTOC();

      var initCh = 0;
      var initFrac = 0;
      if (data.progress) {
        initCh = data.progress.chapterIndex || 0;
        initFrac = data.progress.chapterFrac || 0;
      }

      loadEpubChapter(initCh, initFrac, function () {
        var request = epubState.chapterRequest;
        var page = epubState.page;
        apiReq("GET", "/api/sync/book/" + book.fileId, null, function (serr, sres) {
          if (request !== epubState.chapterRequest || page !== epubState.page ||
              openingRevision !== progressRequestSerial || appState.readerMode !== "epub" || serr || !sres) return;
          if (sres.online) {
            epubState.lastSyncLabel = progressReadLabel(sres);
            if (sres.remoteNewer && sres.progress) {
              var rp = sres.progress;
              showToast("Sincronizado al " + roundPct(rp.percentage) + "% desde BookOrbit");
              loadEpubChapter(rp.chapterIndex || 0, rp.chapterFrac || 0, null, rp.cfi);
            } else {
              updateEpubFooter();
            }
          } else {
            epubState.lastSyncLabel = progressReadLabel(sres);
            updateEpubFooter();
          }
        });
      }, data.progress ? data.progress.cfi : "");
    });
  }

  function closeEpubReader(afterSave) {
    endReading();
    if (epubState.syncTimer) {
      clearTimeout(epubState.syncTimer);
      epubState.syncTimer = null;
    }
    if (epubState.book && epubState.meta) saveEpubProgress(true,false,afterSave);
    epubState.chapterRequest++;
    setReaderMode(null);
    readerFullscreen(false);
    $("epub-view").className = "reader-shell hidden";
    $("shell-view").className = "shell";
    setActiveTab(appState.tab === "settings" ? "home" : appState.tab);
  }

  function applyEpubPrefsDOM() {
    var p = epubState.prefs;
    var vp = $("epub-viewport");
    var cols = $("epub-columns");
    vp.style.left = (p.marginX || 56) + "px";
    vp.style.right = (p.marginX || 56) + "px";
    vp.style.top = (p.marginY || 40) + "px";
    cols.className = "epub-columns" + (p.fontFamily === "sans" ? " font-sans" : "");
    cols.style.textAlign=p.ragged?"left":"justify";
    cols.style.webkitHyphens=cols.style.hyphens=p.noHyphens?"none":"auto";
    loadFont(p.fontFamily||"serif",cols);
    cols.style.fontSize = (p.fontSize || 40) + "px";
    cols.style.lineHeight = String(p.lineHeight || 1.58);

    $("aa-size-val").textContent = String(p.fontSize || 40);
    var btns = $("epub-aa-panel").getElementsByClassName("seg-btn");
    for (var i = 0; i < btns.length; i++) {
      var f = btns[i].getAttribute("data-font");
      var lh = btns[i].getAttribute("data-lh");
      var mx = btns[i].getAttribute("data-mx");
      if (f) btns[i].className = "seg-btn" + (f === p.fontFamily ? " active" : "");
      if (lh) btns[i].className = "seg-btn" + (Math.abs(parseFloat(lh) - p.lineHeight) < 0.05 ? " active" : "");
      if (mx) btns[i].className = "seg-btn" + (parseInt(mx, 10) === p.marginX ? " active" : "");
    }
  }

  // EPUB CFI text offsets use UTF-16 code units, as DOM Range does.
  function epubCharRect(node, offset) {
    var length = node.nodeValue.length;
    if (!document.createRange || !length) return null;
    offset = Math.max(0, Math.min(offset, length - 1));
    var code = node.nodeValue.charCodeAt(offset);
    if (code >= 0xDC00 && code <= 0xDFFF && offset > 0) offset--;
    code = node.nodeValue.charCodeAt(offset);
    var range = document.createRange();
    range.setStart(node, offset);
    range.setEnd(node, Math.min(length, offset + (code >= 0xD800 && code <= 0xDBFF ? 2 : 1)));
    if (!range.getClientRects) return null;
    var rects = range.getClientRects();
    for (var i = 0; i < rects.length; i++) {
      if (rects[i].width > 0 && rects[i].height > 0) return rects[i];
    }
    return null;
  }

  function epubTextPath(root, node, offset) {
    var steps = [];
    while (node && node !== root) {
      var elementCount = 0;
      var precedingText = 0;
      var prev = node.previousSibling;
      while (prev) {
        if (prev.nodeType === 1) elementCount++;
        else if (!elementCount && prev.nodeType === 3) precedingText += prev.nodeValue.length;
        prev = prev.previousSibling;
      }
      if (node.nodeType === 3) {
        steps.unshift("/" + (elementCount * 2 + 1) + ":" + (precedingText + offset));
      } else {
        steps.unshift("/" + ((elementCount + 1) * 2));
      }
      node = node.parentNode;
    }
    return node === root && steps.length ? steps.join("") : "";
  }

  function epubRectsOnPage(rects, vp) {
    for (var i = 0; i < rects.length; i++) {
      if (rects[i].right > vp.left && rects[i].left < vp.right && rects[i].width > 0) return true;
    }
    return false;
  }

  function epubAnchorAtPage() {
    var root = $("epub-columns");
    if (!document.createTreeWalker || !document.createRange) return "";
    var vp = $("epub-viewport").getBoundingClientRect();
    var walker = document.createTreeWalker(root, 4, null, false);
    var node;
    while ((node = walker.nextNode())) {
      if (!/\S/.test(node.nodeValue)) continue;
      var range = document.createRange();
      if (!range.getClientRects) return "";
      range.selectNodeContents(node);
      if (!epubRectsOnPage(range.getClientRects(), vp)) continue;
      // The visible intersection of an expanding prefix is monotonic even for
      // mixed-direction text; individual glyph coordinates need not be.
      var lo = 1;
      var hi = node.nodeValue.length;
      while (lo < hi) {
        var mid = Math.floor((lo + hi) / 2);
        range.setEnd(node, mid);
        if (epubRectsOnPage(range.getClientRects(), vp)) hi = mid;
        else lo = mid + 1;
      }
      for (var n = lo - 1; n < node.nodeValue.length; n++) {
        var candidate = epubCharRect(node, n);
        if (candidate && candidate.left >= vp.right) break;
        if (/\S/.test(node.nodeValue.charAt(n)) && candidate && candidate.right > vp.left && candidate.left < vp.right) {
          var offset = n;
          var code = node.nodeValue.charCodeAt(offset);
          if (code >= 0xDC00 && code <= 0xDFFF && offset > 0) offset--;
          return epubTextPath(root, node, offset);
        }
      }
    }
    return "";
  }

  function epubPathForCFI(cfi, chapterIndex) {
    // Resolve only the point-CFI subset supported by this reader. Range and
    // text-assertion CFIs continue to work via the existing percentage fallback.
    var match = /^epubcfi\(\/6\/(\d+)(?:\[[^\[\]^]*\])?!\/4((?:\/\d+(?:\[[^\[\]^]*\])?)+:\d+)(\[;s=[ab]\])?\)$/.exec(cfi || "");
    if (!match || Number(match[1]) !== (chapterIndex + 1) * 2) return "";
    // The old generated marker had this exact shape and was not a text position.
    if (!match[3] && /^\/\d+\/1:0$/.test(match[2])) return "";
    return match[2];
  }

  function epubAnchorRect(path) {
    var node = $("epub-columns");
    var steps = path.split("/").slice(1);
    for (var i = 0; i < steps.length; i++) {
      var m = /^(\d+)(?:\[([^\]^]*)\])?(?::(\d+))?$/.exec(steps[i]);
      if (!m) return null;
      var ordinal = Number(m[1]);
      var pos = 0;
      var child = node.firstChild;
      if (ordinal % 2) {
        if (i !== steps.length - 1 || m[3] === undefined) return null;
        var offset = Number(m[3]);
        while (child) {
          if (child.nodeType === 1) pos++;
          else if (child.nodeType === 3 && pos * 2 + 1 === ordinal) {
            if (offset < child.nodeValue.length) return epubCharRect(child, offset);
            offset -= child.nodeValue.length;
          }
          if (pos * 2 + 1 > ordinal) break;
          child = child.nextSibling;
        }
        return null;
      }
      while (child) {
        if (child.nodeType === 1 && ++pos * 2 === ordinal) break;
        child = child.nextSibling;
      }
      if (!child) return null;
      var id = child.getAttribute("id");
      if (m[2] && id !== m[2] && id !== "epub-anchor-" + m[2]) return null;
      node = child;
    }
    return null;
  }

  function epubFragmentRect(fragment) {
    if (!fragment) return null;
    var target = fragment;
    try { target = decodeURIComponent(fragment); } catch (e) {}
    var nodes = $("epub-columns").getElementsByTagName("*");
    for (var i = 0; i < nodes.length; i++) {
      var id = nodes[i].getAttribute("id") || nodes[i].getAttribute("name");
      if (id === target || id === fragment || id === "epub-anchor-" + target || id === "epub-anchor-" + fragment) {
        if (nodes[i].getClientRects) {
          var rects = nodes[i].getClientRects();
          if (rects.length) return rects[0];
        }
        return nodes[i].getBoundingClientRect ? nodes[i].getBoundingClientRect() : null;
      }
    }
    return null;
  }

  function layoutEpubColumns(targetFrac, goToLastPage, textAnchor, fragment) {
    var vp = $("epub-viewport");
    var cols = $("epub-columns");
    var w = vp.clientWidth || (window.innerWidth - 72);
    var h = vp.clientHeight || (window.innerHeight - 60);
    // Leave room for descenders and round line boxes in older WebKit.
    var prefs = epubState.prefs || {};
    var line = Math.round((prefs.fontSize || 40) * (prefs.lineHeight || 1.6));
    if (h >= 2 * line) h = Math.floor((h - 8) / line) * line;
    cols.style.lineHeight = line + "px";
    var gap = 36;
    epubState.viewportW = w;
    epubState.viewportH = h;
    epubState.gap = gap;

    cols.style.width = w + "px";
    cols.style.height = h + "px";
    cols.style.webkitColumnWidth = w + "px";
    cols.style.columnWidth = w + "px";
    cols.style.webkitColumnGap = gap + "px";
    cols.style.columnGap = gap + "px";
    cols.style.webkitColumnFill = "auto";
    cols.style.columnFill = "auto";
    cols.style.webkitTransform = "translate3d(0,0,0)";
    cols.style.transform = "translate3d(0,0,0)";

    var sw = cols.scrollWidth;
    var step = w + gap;
    var pages = Math.max(1, Math.round((sw + gap) / step));
    epubState.totalPages = pages;

    var exactRect = epubFragmentRect(fragment) || (textAnchor ? epubAnchorRect(textAnchor) : null);
    epubState.textAnchor = exactRect && !fragment ? textAnchor : "";
    if (exactRect && !goToLastPage) {
      var origin = vp.getBoundingClientRect().left;
      epubState.page = Math.max(0, Math.min(pages - 1, Math.floor((exactRect.left - origin + 0.5) / step)));
    } else if (goToLastPage) {
      epubState.page = pages - 1;
    } else if (typeof targetFrac === "number" && targetFrac > 0) {
      epubState.page = Math.max(0, Math.min(pages - 1, Math.floor(targetFrac * pages)));
    } else {
      epubState.page = 0;
    }
    renderEpubPageOffset();
  }

  function renderEpubPageOffset() {
    var cols = $("epub-columns");
    var step = epubState.viewportW + epubState.gap;
    var x = -epubState.page * step;
    cols.style.webkitTransform = "translate3d(" + x + "px, 0, 0)";
    cols.style.transform = "translate3d(" + x + "px, 0, 0)";
    updateEpubFooter();
  }

  function loadEpubChapter(index, targetFracOrLast, cb, cfi, fragment, query) {
    if (!epubState.meta || !epubState.meta.spine || epubState.meta.spine.length === 0) return;
    if (index < 0) index = 0;
    if (index >= epubState.meta.spine.length) index = epubState.meta.spine.length - 1;

    var request = ++epubState.chapterRequest;
    apiReq("GET", "/api/local/" + epubState.book.fileId + "/epub/chapter/" + index, null, function (err, ch) {
      if (request !== epubState.chapterRequest || appState.readerMode !== "epub") return;
      if (err) {
        showToast("Error cargando capítulo: " + err);
        return;
      }
      epubState.chapterIndex = index;
      epubState.chapterData = ch;
      var cols = $("epub-columns");
      cols.innerHTML = ch.html || "<p></p>";
      paintMarks();
      if (reading) reading.started = Date.now();

      var links = cols.getElementsByTagName("a");
      for (var i = 0; i < links.length; i++) {
        var spAttr = links[i].getAttribute("data-epub-spine");
        if (spAttr !== null) {
          (function (sp, target) {
            links[i].onclick = function (e) {
              e.preventDefault();
              if (sp === epubState.chapterIndex && target) {
                layoutEpubColumns(0, false, "", target);
                scheduleEpubSave(true);
              } else {
                loadEpubChapter(sp, 0, function () { scheduleEpubSave(true); }, null, target);
              }
            };
          })(parseInt(spAttr, 10), links[i].getAttribute("data-epub-frag"));
        }
      }

      var goLast = (targetFracOrLast === "last");
      var frac = (typeof targetFracOrLast === "number") ? targetFracOrLast : 0;

      var anchor = query?findAnchor(cols,query):epubPathForCFI(cfi, index);
      layoutEpubColumns(frac, goLast, anchor, fragment);
      var shownPage = epubState.page;
      setTimeout(function () {
        if (request !== epubState.chapterRequest || appState.readerMode !== "epub") return;
        // Images may have settled. Do not jump back after the user turns a page.
        if (epubState.page === shownPage) layoutEpubColumns(frac, goLast, anchor, fragment);
        if (cb) cb();
      }, 120);
    });
  }

  function computeEpubPercent() {
    var ch = epubState.chapterData;
    if (!ch) return 0;
    var span = (ch.endPct || 0) - (ch.startPct || 0);
    if(epubState.meta && epubState.meta.spine && epubState.chapterIndex===epubState.meta.spine.length-1 && epubState.page===epubState.totalPages-1)return 100;
    var frac = epubState.totalPages > 1 ? (epubState.page / (epubState.totalPages - 1)) : 0;
    return Math.max(0, Math.min(100, (ch.startPct || 0) + frac * span));
  }

  function buildEpubCFI() {
    var spineStep = (epubState.chapterIndex + 1) * 2;
    var anchor = epubState.textAnchor || epubAnchorAtPage();
    return anchor ? "epubcfi(/6/" + spineStep + "!/4" + anchor + "[;s=a])" : "";
  }

  function updateEpubFooter() {
    var ch = epubState.chapterData;
    var pct = roundPct(computeEpubPercent());
    var remaining = ch ? estimate(epubState.totalPages - epubState.page - 1, computeEpubPercent()) : "";
    $("epub-footer-chapter").textContent = remaining ? remaining.slice(3) : (ch ? ch.title : "");
    $("epub-footer-pos").textContent =
      (epubState.page + 1) + "/" + epubState.totalPages + " · " + pct + "%" +
      (epubState.lastSyncLabel ? " · " + epubState.lastSyncLabel : "");
    footer("epub",pct,epubState.page+1,epubState.totalPages,remaining.slice(3));
    $("epub-hud-pos").textContent = "Cap. " + (epubState.chapterIndex + 1) + "/" + (ch ? ch.spineCount : 1) + " · " + pct + "%";
    $("epub-hud-bar").style.width = pct + "%";
  }

  function scheduleEpubSave(immediate) {
    if (epubState.syncTimer) clearTimeout(epubState.syncTimer);
    if (immediate) {
      saveEpubProgress(true);
      return;
    }
    saveEpubProgress(false);
    epubState.syncTimer = setTimeout(function () {
      saveEpubProgress(true);
    }, 3500);
  }

  function saveEpubProgress(pushRemote, notify, afterSave) {
    if (!epubState.book || !epubState.chapterData) return;
    var requestSerial = ++progressRequestSerial;
    var pct = computeEpubPercent();
    var frac = epubState.totalPages > 0 ? (epubState.page / epubState.totalPages) : 0;
    apiReq("POST", "/api/sync/progress?sync=" + (pushRemote ? "1" : "0"), {
      bookId: epubState.book.id,
      fileId: epubState.book.fileId,
      format: "epub",
      percentage: Math.round(pct * 100) / 100,
      cfi: buildEpubCFI(),
      chapterIndex: epubState.chapterIndex,
      chapterFrac: frac
    }, function (err, res) {
      if(typeof afterSave==="function")afterSave(err,res);
      if (appState.readerMode !== "epub" || requestSerial !== progressRequestSerial) return;
      var label = progressSyncLabel(err, res, pushRemote);
      epubState.lastSyncLabel = label;
      updateEpubFooter();
      if (notify) showToast(label);
    });
  }

  function epubNextPage() {
    if (epubState.hudOpen) { toggleEpubHud(false); return; }
    if (epubState.page + 1 < epubState.totalPages) {
      recordReading(true);
      epubState.page++;
      epubState.textAnchor = "";
      renderEpubPageOffset();
      scheduleEpubSave(false);
    } else if (epubState.meta && epubState.chapterIndex + 1 < epubState.meta.spine.length) {
      recordReading(true);
      loadEpubChapter(epubState.chapterIndex + 1, 0, function () { scheduleEpubSave(true); });
    } else {
      endOffer(epubState.book);
      scheduleEpubSave(true);
    }
  }

  function epubPrevPage() {
    if (epubState.hudOpen) { toggleEpubHud(false); return; }
    if (epubState.page > 0) {
      epubState.page--;
      epubState.textAnchor = "";
      renderEpubPageOffset();
      scheduleEpubSave(false);
    } else if (epubState.chapterIndex > 0) {
      loadEpubChapter(epubState.chapterIndex - 1, "last", function () { scheduleEpubSave(true); });
    }
  }

  function toggleEpubHud(force) {
    var open = (typeof force === "boolean") ? force : !epubState.hudOpen;
    var changed = epubState.hudOpen !== open;
    // Capture the visible character before the native bar resizes the view.
    if (changed && appState.readerMode === "epub" && epubState.chapterData && !epubState.textAnchor) {
      epubState.textAnchor = epubAnchorAtPage();
    }
    epubState.hudOpen = open;
    $("epub-hud-top").className = open ? "reader-hud-top" : "reader-hud-top hidden";
    $("epub-hud-bottom").className = open ? "reader-hud-bottom" : "reader-hud-bottom hidden";
    if (!open) {
      $("epub-aa-panel").className = "reader-panel hidden";
      $("epub-toc-panel").className = "reader-drawer hidden";
    }
    if (changed && appState.readerMode === "epub") setupKindleChrome();
  }

  function buildEpubTOC() {
    var list = $("epub-toc-list");
    var toc = (epubState.meta && epubState.meta.toc) ? epubState.meta.toc : [];
    var html = "";
    for (var i = 0; i < toc.length; i++) {
      var lvl = Math.min(2, toc[i].level || 0);
      html += '<button class="toc-item lvl-' + lvl + '" data-sp="' + toc[i].spineIndex +
        '" data-frag="' + esc(toc[i].fragment || "") + '">' + esc(toc[i].title) + "</button>";
    }
    list.innerHTML = html || '<div class="state-box"><p>Sin índice disponible</p></div>';
    var btns = list.getElementsByClassName("toc-item");
    for (var j = 0; j < btns.length; j++) {
      btns[j].onclick = function () {
        var sp = parseInt(this.getAttribute("data-sp"), 10);
        rememberJump();
        var fragment = this.getAttribute("data-frag");
        toggleEpubHud(false);
        loadEpubChapter(sp, 0, function () { scheduleEpubSave(true); }, null, fragment);
      };
    }
  }

  function saveEpubPrefsAndReflow() {
    var curFrac = epubState.totalPages > 0 ? (epubState.page / epubState.totalPages) : 0;
    var anchor = epubState.textAnchor || epubAnchorAtPage();
    applyEpubPrefsDOM();
    layoutEpubColumns(curFrac, false, anchor);
    epubState.prefs.viewMode = appState.viewMode;
    apiReq("POST", "/api/reader-prefs", epubState.prefs, function () {});
  }

  // =========================================================================
  // PDF READER
  // =========================================================================

  function openPdfReader(book) {
    var openingRevision = ++progressRequestSerial;
    pdfState.hudOpen = false;
    setReaderMode("pdf");
    pdfState.book = book;
    pdfState.meta = null;
    pdfState.page = 1;
    pdfState.totalPages = 1;
    $("pdf-img").onload = $("pdf-img").onerror = null;
    $("pdf-img").removeAttribute("src");
    pdfState.lastSyncLabel = "";
    $("shell-view").className = "shell hidden";
    $("pdf-view").className = "reader-shell";
    $("pdf-hud-top").className = "reader-hud-top hidden";
    $("pdf-hud-bottom").className = "reader-hud-bottom hidden";
    $("pdf-opt-panel").className = "reader-panel hidden";
    $("pdf-toc-panel").className = "reader-drawer hidden";
    $("pdf-hud-title").textContent = book.title || "";
    $("pdf-footer-title").textContent = book.title || "";
    $("pdf-loading").className = "pdf-loading";

    apiReq("GET", "/api/local/" + book.fileId + "/pdf/meta", null, function (err, data) {
      if (appState.readerMode !== "pdf" || openingRevision !== progressRequestSerial) return;
      if (err) {
        showToast("Error abriendo PDF: " + err, 3500);
        closePdfReader();
        return;
      }
      pdfState.meta = data.meta;
      pdfState.totalPages = data.meta.pageCount || 1;
      pdfState.prefs = data.reader || { pdfCrop: true, pdfDpi: 170 };
      applyNight("pdf", pdfState.prefs);
      if (reading) reading.started = Date.now();
      $("pdf-page-total").textContent = "/ " + pdfState.totalPages;
      updatePdfOptsDOM();
      buildPdfTOC();

      var initPage = 1;
      if (data.progress && data.progress.page > 0) {
        initPage = Math.min(pdfState.totalPages, data.progress.page);
      }
      loadPdfPage(initPage);

      apiReq("GET", "/api/sync/book/" + book.fileId, null, function (serr, sres) {
        if (serr || !sres || appState.readerMode !== "pdf" || openingRevision !== progressRequestSerial) return;
        if (sres.online) {
          pdfState.lastSyncLabel = progressReadLabel(sres);
          if (sres.remoteNewer && sres.progress && sres.progress.page > 0) {
            showToast("Sincronizado a pág. " + sres.progress.page + " desde BookOrbit");
            loadPdfPage(sres.progress.page);
          } else {
            updatePdfFooter();
          }
        } else {
          pdfState.lastSyncLabel = progressReadLabel(sres);
          updatePdfFooter();
        }
      });
    });
  }

  function closePdfReader(afterSave) {
    endReading();
    if (pdfState.syncTimer) {
      clearTimeout(pdfState.syncTimer);
      pdfState.syncTimer = null;
    }
    if (pdfState.book && pdfState.meta) savePdfProgress(true,false,afterSave);
    setReaderMode(null);
    readerFullscreen(false);
    $("pdf-view").className = "reader-shell hidden";
    $("shell-view").className = "shell";
    setActiveTab(appState.tab === "settings" ? "home" : appState.tab);
  }

  function pdfPageUrl(page) {
    var p = pdfState.prefs || { pdfCrop: true, pdfDpi: 170 };
    return imageURL(
      "/api/local/" + pdfState.book.fileId + "/pdf/page/" + page +
      "?dpi=" + (p.pdfDpi || 170) +
      "&crop=" + (p.pdfCrop ? "1" : "0")
    );
  }

  function loadPdfPage(page) {
    if (page < 1) page = 1;
    if (page > pdfState.totalPages) page = pdfState.totalPages;
    pdfState.page = page;
    updatePdfFooter();

    var img = $("pdf-img");
    var loader = $("pdf-loading");
    loader.className = "pdf-loading";
    img.onload = function () {
      loader.className = "pdf-loading hidden";
      if (pdfState.page + 1 <= pdfState.totalPages) {
        pdfState.prefetchImg = new Image();
        pdfState.prefetchImg.src = pdfPageUrl(pdfState.page + 1);
      }
    };
    img.onerror = function () {
      loader.className = "pdf-loading hidden";
      showToast("Error renderizando página " + page);
    };
    img.src = pdfPageUrl(page);
  }

  function updatePdfFooter() {
    var pct = roundPct((pdfState.page / pdfState.totalPages) * 100);
    $("pdf-footer-title").textContent = estimate(pdfState.totalPages - pdfState.page, null).slice(3) || pdfState.book.title || "";
    $("pdf-footer-pos").textContent =
      "Pág. " + pdfState.page + "/" + pdfState.totalPages + " · " + pct + "%" +
      (pdfState.lastSyncLabel ? " · " + pdfState.lastSyncLabel : "");
    footer("pdf",pct,pdfState.page,pdfState.totalPages,estimate(pdfState.totalPages-pdfState.page,null).slice(3));
    $("pdf-page-input").value = String(pdfState.page);
    $("pdf-hud-bar").style.width = pct + "%";
  }

  function schedulePdfSave(immediate) {
    if (pdfState.syncTimer) clearTimeout(pdfState.syncTimer);
    if (immediate) { savePdfProgress(true); return; }
    savePdfProgress(false);
    pdfState.syncTimer = setTimeout(function () { savePdfProgress(true); }, 3000);
  }

  function savePdfProgress(pushRemote, notify, afterSave) {
    if (!pdfState.book || !pdfState.meta) return;
    var requestSerial = ++progressRequestSerial;
    var pct = Math.round(((pdfState.page / pdfState.totalPages) * 100) * 100) / 100;
    apiReq("POST", "/api/sync/progress?sync=" + (pushRemote ? "1" : "0"), {
      bookId: pdfState.book.id,
      fileId: pdfState.book.fileId,
      format: "pdf",
      percentage: pct,
      page: pdfState.page,
      totalPages: pdfState.totalPages
    }, function (err, res) {
      if(typeof afterSave==="function")afterSave(err,res);
      if (appState.readerMode !== "pdf" || requestSerial !== progressRequestSerial) return;
      var label = progressSyncLabel(err, res, pushRemote);
      pdfState.lastSyncLabel = label;
      updatePdfFooter();
      if (notify) showToast(label);
    });
  }

  function pdfNextPage() {
    if (pdfState.hudOpen) { togglePdfHud(false); return; }
    if (pdfState.page < pdfState.totalPages) {
      recordReading(true);
      loadPdfPage(pdfState.page + 1);
      schedulePdfSave(false);
    } else {
      endOffer(pdfState.book);
      schedulePdfSave(true);
    }
  }

  function pdfPrevPage() {
    if (pdfState.hudOpen) { togglePdfHud(false); return; }
    if (pdfState.page > 1) {
      loadPdfPage(pdfState.page - 1);
      schedulePdfSave(false);
    }
  }

  function togglePdfHud(force) {
    var open = (typeof force === "boolean") ? force : !pdfState.hudOpen;
    var changed = pdfState.hudOpen !== open;
    pdfState.hudOpen = open;
    $("pdf-hud-top").className = open ? "reader-hud-top" : "reader-hud-top hidden";
    $("pdf-hud-bottom").className = open ? "reader-hud-bottom" : "reader-hud-bottom hidden";
    if (!open) {
      $("pdf-opt-panel").className = "reader-panel hidden";
      $("pdf-toc-panel").className = "reader-drawer hidden";
    }
    if (changed && appState.readerMode === "pdf") setupKindleChrome();
  }

  function updatePdfOptsDOM() {
    var p = pdfState.prefs;
    $("pdf-crop-toggle").textContent = p.pdfCrop ? "Activado" : "Desactivado";
    $("pdf-crop-toggle").className = p.pdfCrop ? "btn btn-primary btn-sm" : "btn btn-outline btn-sm";
    var btns = $("pdf-opt-panel").getElementsByClassName("seg-btn");
    for (var i = 0; i < btns.length; i++) {
      var dpi = parseInt(btns[i].getAttribute("data-dpi"), 10);
      btns[i].className = "seg-btn" + (dpi === p.pdfDpi ? " active" : "");
    }
  }

  function buildPdfTOC() {
    var toc = (pdfState.meta && pdfState.meta.toc) ? pdfState.meta.toc : [];
    var btn = $("pdf-toc-btn");
    if (toc.length === 0) {
      btn.className = "btn btn-outline btn-sm hidden";
      return;
    }
    btn.className = "btn btn-outline btn-sm";
    var list = $("pdf-toc-list");
    var html = "";
    for (var i = 0; i < toc.length; i++) {
      var lvl = Math.min(2, toc[i].level || 0);
      html += '<button class="toc-item lvl-' + lvl + '" data-pg="' + toc[i].page + '">' + esc(toc[i].title) + " (pág. " + toc[i].page + ")</button>";
    }
    list.innerHTML = html;
    var items = list.getElementsByClassName("toc-item");
    for (var j = 0; j < items.length; j++) {
      items[j].onclick = function () {
        rememberJump();
        var pg = parseInt(this.getAttribute("data-pg"), 10);
        togglePdfHud(false);
        loadPdfPage(pg);
        schedulePdfSave(true);
      };
    }
  }

  // ===== PAGE-TURN DISPATCH (Physical Oasis Buttons & Swipes Work Everywhere!) =====

  // Mesquite may not forward GPIO page buttons as browser events. The
  // optional native path watches just the dedicated button device through
  // the authenticated local daemon, and only during an active reading view.
  var nativeButtonsEnabled = false;
  try { nativeButtonsEnabled = window.localStorage.getItem("bookorbit.nativePageButtons") === "1"; } catch (ignored) {}
  var nativeButtonsRun = 0, nativeButtonsXHR = null, nativeButtonsTimer = null, nativeButtonsActive = false;

  function nativePageButtonLabel() {
    return "Botones físicos nativos: " + (nativeButtonsEnabled ? "activados" : "desactivados");
  }

  function nativeButtonsWanted() {
    return !!(nativeButtonsEnabled && window.kindle && LOCAL_SESSION && appState.readerMode &&
      !document.hidden && !document.webkitHidden);
  }

  function stopNativePageButtons() {
    nativeButtonsRun++;
    nativeButtonsActive = false;
    if (nativeButtonsTimer !== null) clearTimeout(nativeButtonsTimer);
    nativeButtonsTimer = null;
    var xhr = nativeButtonsXHR;
    nativeButtonsXHR = null;
    if (xhr && xhr.abort) xhr.abort();
  }

  function editingInput() {
    var el = document.activeElement;
    return !!(el && (/^(INPUT|SELECT|TEXTAREA)$/.test(el.tagName) || el.isContentEditable));
  }

  function startNativePageButtons() {
    if (!nativeButtonsWanted() || nativeButtonsActive) return;
    var run = ++nativeButtonsRun, pauses = 0;
    nativeButtonsActive = true;
    function poll() {
      nativeButtonsTimer = null;
      if (run !== nativeButtonsRun || !nativeButtonsWanted()) {
        if (run === nativeButtonsRun) stopNativePageButtons();
        return;
      }
      nativeButtonsXHR = apiReq("GET", "/api/page-buttons", null, function (err, result) {
        if (run !== nativeButtonsRun) return;
        nativeButtonsXHR = null;
        if (!nativeButtonsWanted()) { stopNativePageButtons(); return; }
        pauses = result && result.paused ? pauses + 1 : 0;
        if (err || !result || !result.supported || pauses >= 3) {
          stopNativePageButtons();
          showToast("Botones nativos no disponibles. Se mantiene el control de pantalla.");
          return;
        }
        var ready = appState.readerMode === "epub" ? epubState.chapterData : pdfState.meta;
        if (ready && !editingInput()) {
          if (result.direction === 1) handlePageForward();
          else if (result.direction === -1) handlePageBack();
        }
        nativeButtonsTimer = setTimeout(poll, result.paused ? 1500 : 0);
      });
    }
    poll();
  }


  function scrollPanel() {
    function visible(id) {
      var panel = $(id);
      return panel && panel.className.indexOf("hidden") < 0 ? panel : null;
    }
    if (appState.readerMode) return visible("reader-tools") || visible("marks-panel") || visible(appState.readerMode + "-toc-panel");
    if (visible("detail-modal")) return $("detail-sheet");
    return !pageTurn && $("content").className.indexOf("scrollable")>=0 ? $("content") : null;
  }

  function scrollByPage(direction) {
    var panel = scrollPanel();
    if (!panel) return false;
    if (panel.id === "detail-sheet" && panel.scrollHeight <= panel.clientHeight) panel = $("detail-desc");
    var limit = Math.max(0, panel.scrollHeight - panel.clientHeight);
    var step = Math.round(panel.clientHeight * 0.82);
    panel.scrollTop = Math.max(0, Math.min(limit, panel.scrollTop + direction * step));
    return true;
  }

  function handlePageForward() {
    if ($("ending") && $("ending").className === "reader-drawer") return;
    if (scrollByPage(1)) return;
    if (appState.readerMode === "epub") { epubNextPage(); return; }
    if (appState.readerMode === "pdf") { pdfNextPage(); return; }
    if ($("detail-modal").className.indexOf("hidden") === -1) return;
    if (pageTurn) {pageTurn(1);return;}
    if (appState.tab === "library") libraryNextPage();
    else if (appState.tab === "collections") {
      if ((appState.collPage + 1) * 7 < appState.collAll.length) { appState.collPage++; renderCollectionsPage(); }
    } else if (appState.tab === "downloads") {
      var per = appState.viewMode === "list" ? 7 : 6;
      if ((appState.dlPage + 1) * per < appState.dlAll.length) { appState.dlPage++; renderDownloadsPage(); }
    }
  }

  function handlePageBack() {
    if ($("ending") && $("ending").className === "reader-drawer") return;
    if (scrollByPage(-1)) return;
    if (appState.readerMode === "epub") { epubPrevPage(); return; }
    if (appState.readerMode === "pdf") { pdfPrevPage(); return; }
    if ($("detail-modal").className.indexOf("hidden") === -1) return;
    if (pageTurn) {pageTurn(-1);return;}
    if (appState.tab === "library") libraryPrevPage();
    else if (appState.tab === "collections") {
      if (appState.collPage > 0) { appState.collPage--; renderCollectionsPage(); }
    } else if (appState.tab === "downloads") {
      if (appState.dlPage > 0) { appState.dlPage--; renderDownloadsPage(); }
    }
  }

  // ===== GLOBAL EVENT WIRING =====

  function wireEvents() {
    function touchControls() {
      document.documentElement.classList.add("touch-controls");
    }
    document.addEventListener("touchstart", touchControls, true);
    document.addEventListener("mousedown", touchControls, true);
    document.addEventListener("keydown", function () {
      document.documentElement.classList.remove("touch-controls");
    }, true);
    document.addEventListener("click", function (event) {
      if (!document.documentElement.classList.contains("touch-controls")) return;
      var button = event.target;
      while (button && button.tagName !== "BUTTON") button = button.parentNode;
      if (button && button.blur) button.blur();
    }, true);
    $("epub-night").onclick = $("pdf-night").onclick = toggleNight;
    $("epub-marks").onclick = $("pdf-marks").onclick = function () { showMarks(false); };
    $("marks-close").onclick = function () { $("marks-panel").className = "reader-drawer hidden"; };
    $("marks-sync").onclick = function () { requestMarks(null, true); };
    $("mark-add").onclick = function () {
      var pdf = appState.readerMode === "pdf";
      var mark = pdf ? { pageIndex: pdfState.page - 1, title: "Página " + pdfState.page } :
        { cfi: buildEpubCFI(), title: ((epubState.chapterData.title || "Capítulo") + " · " + roundPct(computeEpubPercent()) + "%").slice(0, 120) };
      if (!pdf && !mark.cfi) { showToast("Busca una página con texto"); return; }
      requestMarks(mark, true);
    };
    $("offline-pill").onclick = function () { retryCount = 0; reconnect(); };
    window.addEventListener("online", function () {
      catchUp();checkJobs();
      if (!appState.online && /^(home|library)$/.test(appState.tab)) reconnect();
    });
    $("btn-resume-top").onclick = function () {
      if (!appState.heroList || !appState.heroList.length) return;
      var last = appState.heroList[0];
      if (last.downloaded) openReader(last);
      else openBookModal(last, true);
    };
    $("btn-view-toggle").onclick = toggleViewMode;
    $("btn-sync-top").onclick = function () { if (!appState.online) reconnect(); else flushPendingSync(true); };
    $("btn-settings-top").onclick = renderSettingsView;

    var tabs = $("main-tabs").getElementsByClassName("nav-item");
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].onclick = function () { setActiveTab(this.getAttribute("data-tab")); };
    }

    $("detail-backdrop").onclick = closeBookModal;
    $("detail-close-btn").onclick = closeBookModal;

    // EPUB controls
    $("epub-tap-right").onclick = epubNextPage;
    $("epub-tap-left").onclick = epubPrevPage;
    $("epub-tap-center").onclick = function () {
      toggleEpubHud();
      if (!epubState.hudOpen) readerFullscreen(true);
    };
    $("epub-back-btn").onclick = closeReaderIfOpen;
    $("epub-sync-btn").onclick = toolMenu;
    $("epub-prev-ch").onclick = function () {
      if (epubState.chapterIndex > 0) loadEpubChapter(epubState.chapterIndex - 1, 0, function () { scheduleEpubSave(true); });
    };
    $("epub-next-ch").onclick = function () {
      if (epubState.meta && epubState.chapterIndex + 1 < epubState.meta.spine.length) {
        loadEpubChapter(epubState.chapterIndex + 1, 0, function () { scheduleEpubSave(true); });
      }
    };
    holdWord();
    $("design-open").onclick=readerDesign;
    $("epub-aa-btn").onclick = function () { $("epub-aa-panel").className = "reader-panel"; };
    $("epub-aa-close").onclick = function () { toggleEpubHud(false); readerFullscreen(true); };
    $("epub-toc-btn").onclick = function () { $("epub-toc-panel").className = "reader-drawer"; };
    $("epub-toc-close").onclick = function () { $("epub-toc-panel").className = "reader-drawer hidden"; };

    $("aa-size-dec").onclick = function () {
      epubState.prefs.fontSize = Math.max(24, (epubState.prefs.fontSize || 40) - 4);
      saveEpubPrefsAndReflow();
    };
    $("aa-size-inc").onclick = function () {
      epubState.prefs.fontSize = Math.min(72, (epubState.prefs.fontSize || 40) + 4);
      saveEpubPrefsAndReflow();
    };
    var aaBtns = $("epub-aa-panel").getElementsByClassName("seg-btn");
    for (var j = 0; j < aaBtns.length; j++) {
      if (aaBtns[j].id === "aa-size-inc" || aaBtns[j].id === "aa-size-dec") continue;
      aaBtns[j].onclick = function () {
        var f = this.getAttribute("data-font");
        var lh = this.getAttribute("data-lh");
        var mx = this.getAttribute("data-mx");
        if (f) epubState.prefs.fontFamily = f;
        if (lh) epubState.prefs.lineHeight = parseFloat(lh);
        if (mx) epubState.prefs.marginX = parseInt(mx, 10);
        if (f || lh || mx) saveEpubPrefsAndReflow();
      };
    }

    // PDF controls
    $("pdf-tap-right").onclick = pdfNextPage;
    $("pdf-tap-left").onclick = pdfPrevPage;
    $("pdf-tap-center").onclick = function () {
      togglePdfHud();
      if (!pdfState.hudOpen) readerFullscreen(true);
    };
    $("pdf-back-btn").onclick = closeReaderIfOpen;
    $("pdf-sync-btn").onclick = toolMenu;
    $("pdf-prev-1").onclick = function () { loadPdfPage(pdfState.page - 1); schedulePdfSave(false); };
    $("pdf-next-1").onclick = function () { if (pdfState.page < pdfState.totalPages) recordReading(true); loadPdfPage(pdfState.page + 1); schedulePdfSave(false); };
    $("pdf-prev-10").onclick = function () { loadPdfPage(pdfState.page - 10); schedulePdfSave(true); };
    $("pdf-next-10").onclick = function () { loadPdfPage(pdfState.page + 10); schedulePdfSave(true); };
    $("pdf-page-go").onclick = function () {
      var v = parseInt($("pdf-page-input").value, 10);
      if (!isNaN(v)) { loadPdfPage(v); schedulePdfSave(true); }
    };
    $("pdf-opt-btn").onclick = function () { $("pdf-opt-panel").className = "reader-panel"; };
    $("pdf-opt-close").onclick = function () { togglePdfHud(false); readerFullscreen(true); };
    $("pdf-toc-btn").onclick = function () { $("pdf-toc-panel").className = "reader-drawer"; };
    $("pdf-toc-close").onclick = function () { $("pdf-toc-panel").className = "reader-drawer hidden"; };

    $("pdf-crop-toggle").onclick = function () {
      pdfState.prefs.pdfCrop = !pdfState.prefs.pdfCrop;
      updatePdfOptsDOM();
      apiReq("POST", "/api/reader-prefs", pdfState.prefs, function () {});
      loadPdfPage(pdfState.page);
    };
    var dpiBtns = $("pdf-opt-panel").getElementsByClassName("seg-btn");
    for (var k = 0; k < dpiBtns.length; k++) {
      dpiBtns[k].onclick = function () {
        var dpi = parseInt(this.getAttribute("data-dpi"), 10);
        if (dpi) {
          pdfState.prefs.pdfDpi = dpi;
          updatePdfOptsDOM();
          apiReq("POST", "/api/reader-prefs", pdfState.prefs, function () {});
          loadPdfPage(pdfState.page);
        }
      };
    }

    // Physical Oasis page-turn buttons (mousewheel)
    window.addEventListener("mousewheel", function (e) {
      var delta = e.wheelDeltaY || e.wheelDelta;
      if (!delta || editingInput()) return;
      e.preventDefault();
      if (nativeButtonsActive) return;
      if (delta < 0) handlePageForward();
      else handlePageBack();
    });

    // Keyboard navigation
    window.addEventListener("keydown", function (e) {
      if (editingInput()) return;
      if (e.keyCode === 39 || e.keyCode === 34 || e.key === "PageDown" || e.key === "ArrowRight") {
        e.preventDefault();
        if (!nativeButtonsActive) handlePageForward();
      }
      else if (e.keyCode === 37 || e.keyCode === 33 || e.key === "PageUp" || e.key === "ArrowLeft") {
        e.preventDefault();
        if (!nativeButtonsActive) handlePageBack();
      }
      else if (e.keyCode === 27) {
        if ($("reader-tools").className.indexOf("hidden") < 0) closeTool();
        else if ($("marks-panel").className.indexOf("hidden") < 0) $("marks-close").onclick();
        else if (appState.readerMode === "epub") toggleEpubHud();
        else if (appState.readerMode === "pdf") togglePdfHud();
        else closeBookModal();
      }
    });

    function nativeButtonsVisibility() {
      if (document.hidden || document.webkitHidden) stopNativePageButtons();
      else startNativePageButtons();
    }
    document.addEventListener("visibilitychange", nativeButtonsVisibility);
    document.addEventListener("webkitvisibilitychange", nativeButtonsVisibility);

    // Keep dragging native. For a quick flick on slow e-ink WebKit, top
    // up the distance once on release instead of repainting every touchmove.
    var gesture = null;
    document.addEventListener("touchstart", function (e) {
      gesture = null;
      if (!e.touches || e.touches.length !== 1) return;
      var panel = scrollPanel();
      var node = e.target;
      while (node && node !== panel) {
        if (node.id === "detail-desc" && node.scrollHeight > node.clientHeight) {
          panel = node;
          break;
        }
        node = node.parentNode;
      }
      var touch = e.touches[0];
      gesture = { x: touch.clientX, y: touch.clientY, time: Date.now(),
        panel: panel, top: panel ? panel.scrollTop : 0, inside: !!node };
    });
    document.addEventListener("touchcancel", function () { gesture = null; });
    document.addEventListener("touchend", function (e) {
      var start = gesture;
      gesture = null;
      if (!start || !e.changedTouches || e.changedTouches.length !== 1) return;
      var dx = e.changedTouches[0].clientX - start.x;
      var dy = e.changedTouches[0].clientY - start.y;
      var panel = start.panel;
      if (panel) {
        if (!start.inside || Math.abs(dy) < 44 || Math.abs(dy) <= Math.abs(dx)) return;
        var active = scrollPanel();
        if (panel !== active && !(panel.id === "detail-desc" && active === $("detail-sheet"))) return;
        var elapsed = Math.max(1, Date.now() - start.time);
        var speed = Math.abs(dy) / elapsed;
        if (speed < 0.4) return;
        var distance = Math.min(panel.clientHeight * 0.88, Math.abs(dy) * (1 + Math.min(2, speed)));
        var target = start.top + (dy < 0 ? distance : -distance);
        var limit = Math.max(0, panel.scrollHeight - panel.clientHeight);
        target = Math.round(Math.max(0, Math.min(limit, target)));
        if (dy < 0 ? target > panel.scrollTop : target < panel.scrollTop) panel.scrollTop = target;
        return;
      }
      if (!scrollPanel() && Math.abs(dx) > 60 && Math.abs(dx) > Math.abs(dy) * 1.6) {
        if (dx < 0) handlePageForward();
        else handlePageBack();
      }
    });

    window.addEventListener("resize", function () {
      if (appState.readerMode === "epub" && epubState.chapterData) {
        var frac = epubState.totalPages > 0 ? (epubState.page / epubState.totalPages) : 0;
        layoutEpubColumns(frac, false, epubState.textAnchor || epubAnchorAtPage());
      }
    });
  }

  // Short, paged screens. Every asynchronous response belongs to a single screen.
  var sheetID = 0, pageTurn = null, desk = null;
  function command(op, args, cb) {
    args.op = op;
    if (!args.scope && desk) args.scope = desk.scope;
    apiReq("POST", "/api/desk", args, cb);
  }
  function sheet(html, actions, turn) {
    sheetID++;
    pageTurn = turn;
    var el = $("content");
    el.className = "content scrollable";
    el.innerHTML = '<div class="paper">' + html + '</div>';
    el.scrollTop = 0;
    Object.keys(actions).forEach(function (id) {
      if ($(id)) $(id).onclick = actions[id];
    });
  }
  function key(id, label, strong) {
    return '<button class="btn ' + (strong ? 'btn-primary' : 'btn-outline') + '" id="' + id + '">' + esc(label) + '</button>';
  }
  function row(id, title, caption) {
    return '<button class="paper-row" id="' + id + '"><b>' + esc(title) + '</b><span>' + esc(caption) + '</span></button>';
  }
  function pages(html, actions, page, total, go, size) {
    var count = Math.max(1, Math.ceil(total / size));
    function move(n) { if (page+n>0 && page+n<=count) go(page+n); }
    actions.older = function () { move(-1); };
    actions.newer = function () { move(1); };
    sheet(html + (count>1 ? '<div class="paper-foot">' + (page>1?key("older","Anterior"):"") + ' ' + page + ' / ' + count + ' ' + (page<count?key("newer","Siguiente"):"") + '</div>' : ""), actions, move);
  }
  function ask(op, args, success, back) {
    sheet('<p>Un momento…</p>' + key("back","Volver"), {back:back});
    var id = sheetID;
    command(op,args,function(err,result) {
      if (id!==sheetID) return;
      if (err) sheet('<p>'+esc(err)+'</p>'+key("back","Volver"),{back:back});
      else success(result);
    });
  }
  function withDesk(next) {
    ask("desk",{},function(data){ desk=data; next(); },function(){ setActiveTab("home"); });
  }
  function saveDesk(k,v,next) {
    ask("save",{key:k,value:v},function(data){ desk=data; next(); },function(){setActiveTab(appState.tab);});
  }
  function bookByID(id) {
    var token=sheetID;
    apiReq("GET","/api/book/"+Number(id),null,function(err,data){
      if(token!==sheetID)return;
      if(err)showToast(err);else openBookModal(data.book);
    });
  }
  var requestLabels={pending:"Pendiente",approved:"Aprobada",rejected:"Rechazada",cancelled:"Cancelada",searching:"Buscando",grabbed:"En cola",downloading:"Descargando",importing:"Importando",needs_review:"En revisión",available:"Disponible",failed:"Error"};
  function petitions() { withDesk(function(){ inbox(false,1); }); }
  function inbox(admin,p) {
    function again(n){inbox(admin,n);}
    var size=window.innerHeight<1000?3:5;
    ask(admin?"queue":"mine",{page:p,limit:size},function(data){
      var html=key("fresh","Pedir libro",true)+key("mine","Mis peticiones",!admin)+key("queue","Revisar",admin);
      var actions={fresh:function(){findWork("");},mine:petitions,queue:function(){inbox(true,1);}};
      if(!data.total)html+='<p>'+(admin?"Nada pendiente de revisión.":"Aquí verás el estado de tus peticiones.")+'</p>';
      data.items.forEach(function(b,i){
        html+=row("req"+i,b.title,(requestLabels[b.status]||b.status)+" · "+(admin?b.requesterUsername:(b.authors||[]).join(", ")));
        actions["req"+i]=function(){requestInfo(b,admin,function(){again(p);});};
      });
      pages(html,actions,p,data.total,again,size);
    },admin?petitions:function(){findWork("");});
  }
  function requestInfo(b,admin,back){
    var jobs=desk.data.jobs||[], auto=jobs.indexOf(b.id)>=0;
    var html=key("back","Volver")+'<h3>'+esc(b.title)+'</h3><p>'+esc((b.authors||[]).join(", "))+' · '+esc(b.language||"")+' '+esc((b.preferredFormats||[]).join(", "))+'</p><p>'+esc(requestLabels[b.status]||b.status)+' '+esc(b.decisionNote||b.note)+'</p>';
    var actions={back:back};
    function decision(op,label){
      html+=key(op,label);
      actions[op]=function(){
        sheet('<h3>¿'+label+'?</h3><p>'+esc(b.title)+'</p>'+key("no","Volver")+key("yes",label,true),{
          no:function(){requestInfo(b,admin,back);},yes:function(){ask(op,{id:b.id},function(){inbox(admin,1);},back);}
        });
      };
    }
    if(admin){ decision("approve","Aprobar");decision("reject","Rechazar"); }
    else {
      if(b.status==="pending" && b.userId===desk.user)decision("cancel","Cancelar petición");
      if(b.matchedBookId){html+=key("readIt","Ver libro",true);actions.readIt=function(){bookByID(b.matchedBookId);};}
      if(!/^(rejected|cancelled|failed)$/.test(b.status)){
        html+=key("auto",auto?"Desactivar descarga automática":"Descargar al estar disponible")+'<p>Con BookOrbit abierto y conexión Wi-Fi.</p>';
        actions.auto=function(){ toggleJob(b.id,!auto,back); };
      }
    }
    sheet(html,actions);
  }
  function findWork(q){
    sheet(key("back","Mis peticiones")+'<h3>Buscar fuera de tu biblioteca</h3><input class="input" type="search" id="query" placeholder="Título, autor o ISBN" value="'+esc(q)+'"><p>Solo se envía la búsqueda a Open Library.</p>'+key("search","Buscar",true)+key("manual","Pedir a mano"),{
      back:petitions,search:function(){var v=$("query").value.trim();if(v)workResults(v,1);else showToast("Escribe tu búsqueda");},
      manual:function(){workForm({title:$("query").value},function(){findWork(q);});}
    });
    $("query").onkeydown=function(e){if(e.keyCode===13)$("search").onclick();};
  }
  function workResults(q,p) {
    function back(){findWork(q);}
    function go(n){workResults(q,n);}
    ask("search",{query:q,page:p},function(data){
      var html=key("back","Cambiar búsqueda")+key("manual","Pedir a mano"),actions={back:back,manual:function(){workForm({title:q},back);}};
      if(!data.docs.length)html+="<p>Sin resultados. Puedes pedirlo a mano.</p>";
      data.docs.forEach(function(doc,i){
        var authors=(doc.author_name||[]).slice(0,3);
        html+=row("hit"+i,doc.title,authors.join(", ")+" · "+(doc.first_publish_year||""));
        actions["hit"+i]=function(){workForm({title:doc.title,authors:authors,isbn13:/^\d{13}$/.test(q)?q:""},function(){go(p);});};
      });
      pages(html,actions,p,data.numFound||data.num_found||0,go,5);
    },back);
  }
  function workForm(work,back){
    var html=key("back","Volver")+'<label>Título<input class="input" id="workTitle" value="'+esc(work.title)+'"></label><label>Autor<input class="input" id="workAuthor" value="'+esc((work.authors||[]).join("; "))+'"></label><label>Idioma<select id="lang"><option value="es">Español</option><option value="en">Inglés</option><option value="ca">Catalán</option><option value="fr">Francés</option><option value="">Cualquiera</option></select></label><label>Formato<select id="fmt"><option value="epub">EPUB</option><option value="pdf">PDF</option></select></label>'+key("check","Comprobar disponibilidad",true);
    function current(){ return {title:$("workTitle").value.trim(),authors:$("workAuthor").value.split(/; */).filter(Boolean),isbn13:$("workTitle").value===work.title?work.isbn13:"",language:$("lang").value,preferredFormats:[$("fmt").value]}; }
    var actions={back:back,check:function(){
      var w=current();
      if(!w.title)return showToast("Falta el título");
      function edit(){workForm(w,back);}
      ask("check",{work:w},function(list){
        var a=list[0];
        if(!a)return edit();
        var msg=a.ownedBookId?"Ya está en tu biblioteca":a.alreadySubscribed?"Ya sigues esta petición":a.existingRequestId?"Otra persona ya lo ha pedido":"Listo para pedir";
        var h=key("back","Volver")+"<h3>"+esc(w.title)+"</h3><p>"+esc(w.authors.join(", "))+" · "+esc(w.language)+" · "+esc(w.preferredFormats[0])+"</p><p>"+msg+"</p>";
        var buttons={back:edit};
        if(a.ownedBookId){h+=key("owned","Ver libro",true);buttons.owned=function(){bookByID(a.ownedBookId);};}
        else if(a.alreadySubscribed){h+=key("mine","Mis peticiones");buttons.mine=petitions;}
        else {
          h+='<label><input id="onReady" type="checkbox"> Descargar cuando esté disponible</label>'+key("send",a.existingRequestId?"Seguir petición":"Confirmar petición",true);
          buttons.send=function(){
            var auto=$("onReady").checked;
            ask("submit",{work:w},function(res){
              showToast(res.subscribed?"Ya sigues la petición":"Petición registrada");
              if(auto&&res.request)toggleJob(res.request.id,true,petitions);else petitions();
            },petitions);
          };
        }
        sheet(h,buttons);
      },edit);
    }};
    actions.wish=function(){
      var b=current();
      if(!b.title)return showToast("Falta el título");
      wishChange(b,false,back);
    };
    sheet(html+key("wish","Guardar en deseos"),actions);
    if(work.language!==undefined)$("lang").value=work.language;
    if(work.preferredFormats)$("fmt").value=work.preferredFormats[0];
  }
  function toggleJob(id,on,next){
    var jobs=(desk.data.jobs||[]).filter(function(n){return n!==id;});
    if(on)jobs.push(id);
    saveDesk("jobs",jobs,function(){next();if(on)checkJobs();});
  }
  var checkingJobs=false;
  function checkJobs(){
    if(checkingJobs||batch)return;
    checkingJobs=true;
    function end(){checkingJobs=false;}
    command("desk",{},function(err,state){
      if(err||!state.data.jobs||!state.data.jobs.length)return end();
      function scan(p){
        command("mine",{scope:state.scope,page:p,limit:100},function(error,list){
          if(error)return end();
          var ready=list.items.filter(function(b){return state.data.jobs.indexOf(b.id)>=0&&b.status==="available"&&b.matchedBookId;});
          if(!ready.length){if(p*100<list.total)scan(p+1);else end();return;}
          function take(){
            if(batch)return end();
            if(!ready.length){if(p*100<list.total)scan(p+1);else end();return;}
            var b=ready.shift();
            apiReq("GET","/api/book/"+b.matchedBookId,null,function(e,res){
              if(e||!res.online||!res.book.supported)return take();
              function done(ok){
                if(!ok)return take();
                command("finishedJob",{id:b.id,scope:state.scope},function(fail,newState){
                  if(!fail&&desk&&desk.scope===state.scope)desk.data.jobs=newState.data.jobs;
                  take();
                });
              }
              if(res.book.downloaded)done(true);
              else runBatch([res.book],done,state.scope);
            });
          }
          take();
        });
      }
      scan(1);
    });
  }

  function explore(){
    catalogSerial++;
    sheetID++; pageTurn=null;
    appState.tab="explore";
    $("topbar-title").textContent="Descubrir";
    updateViewModeButton();
    withDesk(exploreMenu);
  }
  function exploreMenu(){
    var items=desk.data.wishes||[], fav=desk.data.genres||[];
    sheet(key("activity","Mi lectura y avisos")+row("news","Novedades","Últimos libros de la biblioteca")+
      row("forYou","Para ti","Según tus lecturas y géneros favoritos")+
      row("wish","Lista de deseos",items.length+" guardados en este Kindle")+
      row("genres","Géneros favoritos",fav.join(", ")||"Elige tus preferencias")+
      row("external","Buscar y pedir","Por título, autor o ISBN"),{
      activity:activity,news:function(){catalogList("Novedades","","",1,exploreMenu);},
      forYou:recommend, wish:function(){wishList(1);},external:function(){findWork("");},
      genres:function(){
        sheet(key("back","Volver")+'<label>Géneros separados por comas<input id="fav" class="input" value="'+esc(fav.join(", "))+'"></label>'+key("save","Guardar",true),{
          back:exploreMenu,save:function(){saveDesk("genres",$("fav").value.split(",").map(function(x){return x.trim();}).filter(Boolean),exploreMenu);}
        });
      }
    });
  }
  function wishKey(b){return [b.title,(b.authors||[])[0]||""].join("|").toLowerCase().trim();}
  function wishChange(b,remove,back){
    var items=desk.data.wishes||[], remaining=items.filter(function(w){return wishKey(w)!==wishKey(b);});
    if(!remove)remaining.unshift({title:b.title,id:b.localOnly?0:b.id,authors:b.authors,isbn13:b.isbn13,language:b.language,preferredFormats:b.preferredFormats});
    saveDesk("wishes",remaining,function(){showToast(remove?"Quitado de deseos":"Guardado en deseos");back();});
  }
  function wishList(p){
    var list=desk.data.wishes||[];
    var html=key("back","Descubrir")+key("add","Añadir",true),actions={back:exploreMenu,add:function(){findWork("");}};
    if(!list.length)html+="<p>Guarda libros desde su ficha o desde una búsqueda.</p>";
    list.slice((p-1)*4,p*4).forEach(function(b,i){
      html+=row("w"+i,b.title,(b.authors||[]).join(", "));
      actions["w"+i]=function(){
        function back(){wishList(p);}
        sheet(key("back","Volver")+"<h3>"+esc(b.title)+"</h3><p>"+esc((b.authors||[]).join(", "))+"</p>"+key("open",b.id?"Ver libro":"Pedir libro",true)+key("drop","Quitar de deseos"),{
          back:back,open:function(){if(b.id)bookByID(b.id);else workForm(b,back);},drop:function(){wishChange(b,true,function(){wishList(1);});}
        });
      };
    });
    pages(html,actions,p,list.length,wishList,4);
  }
  function catalog(q,sort,page,size,cb){
    var token=sheetID;
    apiReq("GET","/api/library?sort="+sort+"&dir=desc&size="+size+"&page="+page+"&q="+encodeURIComponent(q),null,function(err,data){
      if(token===sheetID)cb(err,data);
    });
  }
  function catalogList(title,kind,q,p,back,book){
    sheet(key("back","Volver")+"<p>Buscando…</p>",{back:back});
    function render(items,total){
      var html=key("back","Volver"), actions={back:back};
      if(kind){
        html+=key("external","Buscar fuera");
        actions.external=function(){findWork(q);};
      }
      html+="<h3>"+esc(title)+"</h3>";
      if(!total)html+="<p>Sin coincidencias en la biblioteca.</p>";
      if(kind==="series"&&book&&book.seriesIndex!=null&&!nextVolume(items,book)){
        var wanted=Number(book.seriesIndex)+1;
        if(isFinite(wanted)){
          html+=key("next","Pedir tomo "+wanted,true);
          actions.next=function(){workForm({title:q+" "+wanted,authors:book.authors},back);};
        }
      }
      if(kind)items=items.slice((p-1)*4,p*4);
      items.forEach(function(b,i){
        html+=row("cat"+i,(kind==="series"&&b.seriesIndex!=null?b.seriesIndex+" · ":"")+b.title,(b.authors||[]).join(", ")+(b.downloaded?" · En el Kindle":""));
        actions["cat"+i]=function(){openBookModal(b);};
      });
      pages(html,actions,p,total,function(n){catalogList(title,kind,q,n,back,book);},4);
    }
    function failed(){sheet(key("back","Volver")+"<p>No se pudo consultar la biblioteca.</p>",{back:back});}
    if(!kind)catalog("","addedAt",p-1,4,function(e,data){if(e)failed();else render(data.items||[],data.total);});
    else related(kind,q,function(items){if(!items)failed();else render(items,items.length);});
  }
  function related(kind,q,cb){
    var matches=[],target=q.toLowerCase();
    function scan(n){
      catalog(q,"title",n,36,function(err,data){
        if(err||!data.online)return cb(null);
        (data.items||[]).forEach(function(b){
          var fields=kind==="series"?[b.seriesName]:(b.authors||[]);
          if(fields.some(function(f){return f&&f.toLowerCase()===target;}))matches.push(b);
        });
        if((n+1)*36<data.total)return scan(n+1);
        if(kind==="series")matches.sort(function(a,b){return Number(a.seriesIndex)-Number(b.seriesIndex);});
        cb(matches);
      });
    }
    scan(0);
  }
  function nextVolume(items,b){
    if(!b.seriesName||b.seriesIndex==null)return null;
    return items.filter(function(item){return item.seriesName&&item.seriesName.toLowerCase()===b.seriesName.toLowerCase()&&Number(item.seriesIndex)===Number(b.seriesIndex)+1;})[0]||null;
  }
  function rankBooks(read,books,fav){
    var weights={},seen={};
    function weight(name,n){var k=":"+name.toLowerCase();weights[k]=(weights[k]||0)+n;}
    fav.forEach(function(g){weight(g,5);});
    read.forEach(function(b){
      if(!b.progress&&b.readStatus!=="read")return;
      seen[b.id]=true;
      (b.genres||[]).forEach(function(g){weight(g,1);});
      (b.authors||[]).forEach(function(a){weight("@"+a,2);});
    });
    return books.filter(function(b){return !seen[b.id]&&!b.progress&&b.readStatus!=="read";}).map(function(b){
      var score=0,why=[];
      (b.genres||[]).concat((b.authors||[]).map(function(a){return "@"+a;})).forEach(function(k){
        var points=weights[":"+k.toLowerCase()];
        if(points){score+=points;why.push(k.replace(/^@/,""));}
      });
      return {book:b,score:score,why:why};
    }).filter(function(x){return x.score>0;}).sort(function(a,b){return b.score-a.score;});
  }
  function recommend(){
    sheet(key("back","Volver")+"<p>Comparando lecturas…</p>",{back:exploreMenu});
    catalog("","lastReadAt",0,36,function(e,history){
      if(e||!history.online){exploreMenu();showToast("Hace falta conexión");return;}
      catalog("","addedAt",0,36,function(err,recent){
        if(err){exploreMenu();showToast(err);return;}
        var picks=rankBooks(history.items||[],recent.items||[],desk.data.genres||[]);
        function draw(p){
          var html=key("back","Volver")+"<h3>Para ti · entre las últimas novedades</h3>",actions={back:exploreMenu};
          if(!picks.length)html+="<p>Aún no hay coincidencias. Añade géneros favoritos o consulta Novedades.</p>";
          picks.slice((p-1)*4,p*4).forEach(function(x,i){
            html+=row("pick"+i,x.book.title,"Por "+x.why.join(", "));actions["pick"+i]=function(){openBookModal(x.book);};
          });
          pages(html,actions,p,picks.length,draw,4);
        }
        draw(1);
      });
    });
  }
  function moreBook(b){
    closeBookModal();
    catalogSerial++;
    appState.tab="explore";
    withDesk(function(){
      var html=key("back","Volver")+"<h3>"+esc(b.title)+"</h3>",actions={back:function(){exploreMenu();openBookModal(b);}};
      if(b.seriesName){
        html+=row("saga","Ver saga",b.seriesName);
        actions.saga=function(){catalogList(b.seriesName,"series",b.seriesName,1,exploreMenu,b);};
      }
      (b.authors||[]).forEach(function(name,i){
        html+=row("author"+i,name,"Ver libros del autor");
        actions["author"+i]=function(){catalogList(name,"author",name,1,exploreMenu);};
      });
      var saved=(desk.data.wishes||[]).some(function(w){return wishKey(w)===wishKey(b);});
      actions.wish=function(){wishChange(b,saved,exploreMenu);};
      sheet(html+key("wish",saved?"Quitar de deseos":"Guardar en deseos"),actions);
    });
  }
  function endOffer(b){
    if(!b)return;
    var panel=$("ending");
    panel.className="reader-drawer";
    panel.innerHTML='<div class="paper"><h3>Fin del libro</h3>'+(b.localOnly?"":row("register","Terminar y valorar","Guardar en Mi lectura"))+(b.seriesName?row("continueSaga","Continuar saga",b.seriesName):"")+key("stay","Volver al libro")+'</div>';
    $("stay").onclick=function(){panel.className="reader-drawer hidden";};
    if(!b.localOnly)$("register").onclick=function(){recordEnd(b);};
    if(!b.seriesName)return;
    $("continueSaga").onclick=function(){
      panel.className="reader-drawer hidden";
      appState.tab="explore";
      closeReaderIfOpen();
      withDesk(function(){
        related("series",b.seriesName,function(items){
          var next=nextVolume(items||[],b);
          if(next){exploreMenu();openBookModal(next);}
          else catalogList(b.seriesName,"series",b.seriesName,1,exploreMenu,b);
        });
      });
    };
  }

  var jumps=[], toolsSerial=0, fontReady="",fontPending="";
  function toolPane(html,buttons){
    toolsSerial++;
    var node=$("reader-tools");
    node.className="reader-drawer";
    node.innerHTML='<div class="paper">'+key("exitTool","Volver al libro")+html+'</div>';
    node.scrollTop=0;
    $("exitTool").onclick=closeTool;
    Object.keys(buttons).forEach(function(id){if($(id))$(id).onclick=buttons[id];});
  }
  function closeTool(){
    toolsSerial++;
    $("reader-tools").className="reader-drawer hidden";
    if(appState.readerMode==="epub")toggleEpubHud(false);
    if(appState.readerMode==="pdf")togglePdfHud(false);
  }
  function rememberJump(){
    jumps.push(appState.readerMode==="pdf"?{page:pdfState.page}:{chapter:epubState.chapterIndex,cfi:buildEpubCFI(),fraction:epubState.page/epubState.totalPages});
    if(jumps.length>20)jumps.shift();
  }
  function jumpBack(){
    var pos=jumps.pop();
    if(!pos)return;
    closeTool();
    if(pos.page){loadPdfPage(pos.page);schedulePdfSave(true);}
    else loadEpubChapter(pos.chapter,pos.fraction,function(){scheduleEpubSave(true);},pos.cfi);
  }
  function toolMenu(){
    var epub=appState.readerMode==="epub";
    var html=(jumps.length?key("jump","Deshacer salto",true):"")+
      row("find","Buscar en el libro","Ir a una frase o palabra")+
      row("layout","Lectura",epub?"Perfiles, fuentes, alineación y progreso":"Progreso en pantalla")+
      row("dict","Diccionario","Wikcionario · requiere Wi-Fi")+
      row("syncNow","Sincronizar","Guardar la posición en BookOrbit");
    toolPane(html,{jump:jumpBack,layout:readerDesign,find:function(){searchBox("");},dict:function(){dictionary("");},
      syncNow:function(){closeTool();if(epub)saveEpubProgress(true,true);else savePdfProgress(true,true);}});
  }
  function searchBox(q){
    toolPane(key("menu","Más")+'<label>Buscar en este libro<input class="input" type="search" id="phrase" value="'+esc(q)+'"></label>'+key("look","Buscar",true),{
      menu:toolMenu,look:function(){var text=$("phrase").value.trim();if(text)searchText(text);}
    });
    $("phrase").onkeydown=function(e){if(e.keyCode===13)$("look").onclick();};
  }
  function searchText(q){
    var pdf=appState.readerMode==="pdf",file=(pdf?pdfState:epubState).book.fileId;
    var results=[],next=0,total=1;
    function back(){searchBox(q);}
    function draw(page){
      var html=key("edit","Otra búsqueda"),buttons={edit:back};
      if(page>0){html+=key("before","Anterior");buttons.before=function(){draw(page-1);};}
      if(results.length>(page+1)*4||next<total){html+=key("after","Más resultados");buttons.after=function(){scan(page+1);};}
      if(!results.length)html+="<p>Sin coincidencias"+(pdf?". Los PDF escaneados pueden no tener texto.":".")+"</p>";
      if(page>0&&page*4>=results.length)html+="<p>No hay más coincidencias.</p>";
      results.slice(page*4,page*4+4).forEach(function(hit,i){
        html+=row("result"+i,hit.label||"Capítulo "+(hit.index+1),hit.snippet);
        buttons["result"+i]=function(){
          rememberJump();closeTool();
          if(pdf){loadPdfPage(hit.index+1);schedulePdfSave(true);}
          else loadEpubChapter(hit.index,0,function(){scheduleEpubSave(true);},null,null,q);
        };
      });
      toolPane(html,buttons);
    }
    function scan(page){
      if(results.length>=(page+1)*4||next>=total)return draw(page);
      toolPane(key("stop","Cancelar")+"<p>Buscando «"+esc(q)+"»…</p>",{stop:back});
      var token=toolsSerial;
      function step(){
        if(token!==toolsSerial)return;
        apiReq("GET","/api/tools?op=find&file="+file+"&start="+next+"&q="+encodeURIComponent(q),null,function(err,data){
          if(token!==toolsSerial)return;
          if(err){back();showToast(err);return;}
          next=data.next;total=data.total;results=results.concat(data.hits);
          if(next>=total||results.length>=(page+1)*4)draw(page);
          else setTimeout(step,0);
        });
      }
      step();
    }
    scan(0);
  }
  function findAnchor(root,q){
    var walker=document.createTreeWalker(root,4,null,false),node,text="",spans=[];
    while((node=walker.nextNode())){
      if(spans.length&&spans[spans.length-1].node.parentNode!==node.parentNode&&/^(P|DIV|H[1-6]|LI)$/.test(node.parentNode.tagName)&&node.parentNode.firstChild===node)text+=" ";
      spans.push({node:node,start:text.length});
      text+=node.nodeValue;
    }
    var re=q.trim().split(/\s+/).map(function(word){return word.split("").map(function(c){return c.replace(/[.*+?^${}()|[\]\\]/g,"\\$&");}).join("\\u00ad*");}).join("\\s+");
    var match=new RegExp(re,"i").exec(text);
    if(match)for(var j=spans.length-1;j>=0;j--)if(match.index>=spans[j].start)return epubTextPath(root,spans[j].node,match.index-spans[j].start);
    return "";
  }
  function dictionary(word){
    toolPane('<label>Palabra<input class="input" id="term" value="'+esc(word)+'"></label><p>Se enviará solo esta palabra a Wikcionario.</p>'+key("lookup","Consultar",true)+'<div id="meaning"></div>',{
      lookup:function(){
        var v=$("term").value.trim(),serial=++toolsSerial;
        if(!v)return;
        $("meaning").textContent="Consultando…";
        apiReq("GET","/api/tools?op=dictionary&word="+encodeURIComponent(v),null,function(e,defs){
          if(serial!==toolsSerial)return;
          $("meaning").innerHTML=e?esc(e):defs.map(function(d){return "<p>"+esc(d)+"</p>";}).join("")||"Sin definición. Prueba el singular o infinitivo.";
          $("meaning").innerHTML+='<small>Wikcionario · '+esc(v)+' · CC BY-SA 4.0 · es.wiktionary.org/wiki/'+esc(encodeURIComponent(v))+'</small>';
        });
      }
    });
  }
  function wordAt(x,y){
    var zones=["left","center","right"].map(function(side){return $("epub-tap-"+side);});
    zones.forEach(function(el){el.style.pointerEvents="none";});
    var range;
    try{
      if(document.caretRangeFromPoint)range=document.caretRangeFromPoint(x,y);
      else if(document.caretPositionFromPoint){var p=document.caretPositionFromPoint(x,y);if(p)range={startContainer:p.offsetNode,startOffset:p.offset};}
    }finally{zones.forEach(function(el){el.style.pointerEvents="";});}
    if(!range||range.startContainer.nodeType!==3||!$("epub-columns").contains(range.startContainer))return "";
    var s=range.startContainer.nodeValue,i=range.startOffset;
    return (s.slice(0,i).match(/[A-Za-zÀ-ÿ]+$/)||[""])[0]+(s.slice(i).match(/^[A-Za-zÀ-ÿ]+/)||[""])[0];
  }
  function holdWord(){
    var timer=null;
    function cancel(){clearTimeout(timer);timer=null;}
    document.addEventListener("touchstart",function(e){
      cancel();
      if(appState.readerMode!=="epub"||epubState.hudOpen||!e.target||!/^epub-tap-/.test(e.target.id)||!e.touches||e.touches.length!==1)return;
      var x=e.touches[0].clientX,y=e.touches[0].clientY;
      timer=setTimeout(function(){if(appState.readerMode==="epub")dictionary(wordAt(x,y));},620);
    });
    ["touchmove","touchend","touchcancel"].forEach(function(name){document.addEventListener(name,cancel);});
  }
  function readerDesign(){
    var epub=appState.readerMode==="epub",prefs=(epub?epubState:pdfState).prefs;
    var html=key("menu","Más")+(epub?'<h3>Perfil</h3>'+key("day","Día")+key("dark","Noche")+key("easy","Cómodo")+
      '<h3>Texto</h3>'+key("type","Fuentes")+key("align",prefs.ragged?"A la izquierda":"Justificado")+key("split",prefs.noHyphens?"Sin guiones":"Guiones auto"):"")+'<h3>Progreso</h3>';
    function apply(refresh){
      if(epub){applyNight("epub",prefs);saveEpubPrefsAndReflow();}
      else {apiReq("POST","/api/reader-prefs",prefs,function(){});updatePdfFooter();}
      if(refresh)readerDesign();else closeTool();
    }
    function profile(night,size,line,margin){
      prefs.night=night;prefs.fontSize=size;prefs.marginX=margin;prefs.lineHeight=line;apply(false);
    }
    var actions={menu:toolMenu,day:function(){profile(false,40,1.5,46);},dark:function(){profile(true,42,1.6,48);},easy:function(){profile(false,48,1.75,60);},
      type:fontMenu,align:function(){prefs.ragged=!prefs.ragged;apply(true);},split:function(){prefs.noHyphens=!prefs.noHyphens;apply(true);}};
    ["Todo","Porcentaje","Páginas","Tiempo","Nada"].forEach(function(label,i){
      var value=["","percent","pages","time","none"][i];
      html+=key("footer"+i,label,(prefs.footer||"")===value);
      actions["footer"+i]=function(){prefs.footer=value;apply(false);};
    });
    toolPane(html,actions);
  }
  function footer(mode,pct,page,total,time){
    var value=((mode==="epub"?epubState:pdfState).prefs||{}).footer;
    $(mode+"-footer").style.display=value==="none"?"none":"";
    if(!value)return;
    $(mode+(mode==="epub"?"-footer-chapter":"-footer-title")).textContent="";
    $(mode+"-footer-pos").textContent=value==="percent"?pct+"%":value==="pages"?page+"/"+total:value==="time"?(time||"Calculando…"):"";
  }
  function fontMenu(){
    var token=toolsSerial;
    apiReq("GET","/api/tools?op=fonts",null,function(e,files){
      if(token!==toolsSerial)return;
      var choices=["serif","sans","system","mono"].concat((files||[]).map(function(name){return "file:"+name;}));
      function draw(page){
        var html=key("design","Lectura"),buttons={design:readerDesign};
        if(page>0){html+=key("prior","Anterior");buttons.prior=function(){draw(page-1);};}
        if(choices.length>(page+1)*5){html+=key("more","Siguiente");buttons.more=function(){draw(page+1);};}
        choices.slice(page*5,page*5+5).forEach(function(f,i){
          var label={serif:"Libre Baskerville",sans:"Inter",system:"Serif del Kindle",mono:"Monoespaciada"}[f]||f.slice(5);
          html+=row("font"+i,label,epubState.prefs.fontFamily===f?"Seleccionada":(f.indexOf("file:")===0?"Carpeta fonts":"Integrada"));
          buttons["font"+i]=function(){epubState.prefs.fontFamily=f;saveEpubPrefsAndReflow();closeTool();};
        });
        toolPane(html,buttons);
      }
      draw(0);
    });
  }
  function loadFont(f,cols){
    cols.style.fontFamily=f==="system"?"serif":f==="mono"?"monospace":"";
    if(f.indexOf("file:")!==0)return;
    if(fontReady===f){cols.style.fontFamily="UserBookFont, serif";return;}
    if(fontPending===f)return;
    fontPending=f;
    apiReq("GET","/api/tools?op=font&name="+encodeURIComponent(f.slice(5)),null,function(err,data){
      if(fontPending!==f)return;
      fontPending="";
      if(appState.readerMode!=="epub"||epubState.prefs.fontFamily!==f)return;
      if(err){showToast(err);return;}
      $("local-font").textContent="@font-face{font-family:UserBookFont;src:url(data:font/"+(/\.otf$/i.test(f)?"otf":"ttf")+";base64,"+data.bytes+")}";
      fontReady=f;
      cols.style.fontFamily="UserBookFont, serif";
      function settle(){
        if(appState.readerMode==="epub"&&epubState.prefs.fontFamily===f&&epubState.chapterData)layoutEpubColumns(epubState.page/epubState.totalPages,false,epubState.textAnchor||epubAnchorAtPage());
      }
      if(document.fonts&&document.fonts.load)document.fonts.load("40px UserBookFont").then(settle,function(){showToast("Fuente incompatible");});
      else setTimeout(settle,400);
    });
  }

  // Daily totals are per device. Titles, goals and ratings are per verified account.
  function dateKey(d){
    function pad(n){return (n<10?"0":"")+n;}
    return d.getFullYear()+"-"+pad(d.getMonth()+1)+"-"+pad(d.getDate());
  }
  function noon(iso){
    var a=iso.split("-");
    return new Date(+a[0],+a[1]-1,+a[2],12);
  }
  function metrics(data,finished){
    var today=noon(data.date),days=data.days,seconds=0,turns=0,streak=0;
    Object.keys(days).forEach(function(k){seconds+=days[k].seconds;turns+=days[k].pages;});
    if(!days[data.date]||!days[data.date].seconds)today.setDate(today.getDate()-1);
    while(days[dateKey(today)]&&days[dateKey(today)].seconds>0){streak++;today.setDate(today.getDate()-1);}
    function count(n){return finished.filter(function(b){return b.date.slice(0,n)===data.date.slice(0,n);}).length;}
    return {streak:streak,rate:seconds?Math.round(turns*3600/seconds):0,month:count(7),year:count(4)};
  }
  function activity(){
    appState.tab="activity";
    $("topbar-title").textContent="Mi lectura";
    withDesk(function(){
      var id=sheetID;
      apiReq("GET","/api/stats",null,function(err,data){
        if(id!==sheetID)return;
        if(err){renderSettingsView();showToast(err);return;}
        var list=desk.data.completed||[],goals=desk.data.goals||{},stats=metrics(data,list);
        function summary(n,total){return n+(total?" de "+total:"")+" libros";}
        sheet(key("back","Ajustes")+key("goals","Objetivos")+
          row("cal","Racha · "+stats.streak+" días","Calendario del Kindle · "+stats.rate+" pág./hora")+
          row("done","Terminados · "+list.length,"Mes · "+summary(stats.month,goals.month)+"   /   Año · "+summary(stats.year,goals.year))+
          row("auto","Automatizaciones","Descargas y espacio · "+formatBytes(data.free)+" libres")+
          row("alerts","Avisos","Peticiones, sincronización y actualizaciones"),{
            back:renderSettingsView,goals:editGoals,cal:function(){calendar(data,0);},done:function(){completedPage(1);},auto:automation,alerts:notifications
          });
      });
    });
  }
  function calendar(data,offset){
    var d=noon(data.date);d.setDate(1);d.setMonth(d.getMonth()+offset);
    var month=d.getMonth(), first=(d.getDay()+6)%7,mins=0,pagesRead=0;
    var html=key("back","Mi lectura")+key("prev","Anterior")+(offset<0?key("next","Siguiente"):"")+
      "<h3>"+["Enero","Febrero","Marzo","Abril","Mayo","Junio","Julio","Agosto","Septiembre","Octubre","Noviembre","Diciembre"][month]+" "+d.getFullYear()+"</h3>"+
      '<table class="month"><tr><th>L</th><th>M</th><th>X</th><th>J</th><th>V</th><th>S</th><th>D</th></tr><tr>';
    for(var i=0;i<first;i++)html+="<td></td>";
    while(d.getMonth()===month){
      var entry=data.days[dateKey(d)]||{seconds:0,pages:0};
      mins+=entry.seconds;pagesRead+=entry.pages;
      html+='<td class="'+(entry.seconds?"active":"")+'">'+d.getDate()+(entry.seconds?"<small>"+Math.max(1,Math.round(entry.seconds/60))+" min</small>":"")+"</td>";
      d.setDate(d.getDate()+1);
      if(++i%7===0&&d.getMonth()===month)html+="</tr><tr>";
    }
    function go(n){if(offset+n<=0)calendar(data,offset+n);}
    sheet(html+"</tr></table><p>"+Math.round(mins/60)+" min · "+pagesRead+" páginas</p>",{
      back:activity,prev:function(){go(-1);},next:function(){go(1);}
    },go);
  }
  function completedPage(p){
    var list=desk.data.completed||[],html=key("back","Mi lectura"),actions={back:activity};
    if(!list.length)html+="<p>Al llegar al final, pulsa «Terminar y valorar». Aquí aparecerán los libros que registres en este Kindle.</p>";
    list.slice((p-1)*4,p*4).forEach(function(b,i){
      html+=row("done"+i,b.title,b.date+(b.rating?" · "+b.rating+"/5":""));
      actions["done"+i]=function(){bookByID(b.id);};
    });
    pages(html,actions,p,list.length,completedPage,4);
  }
  function editGoals(){
    var goals=desk.data.goals||{};
    sheet(key("back","Mi lectura")+"<p>Libros terminados en este Kindle. Usa 0 para quitar un objetivo.</p>"+
      '<label>Al mes<input class="input" type="number" id="monthGoal" value="'+esc(goals.month||0)+'"></label>'+
      '<label>Al año<input class="input" type="number" id="yearGoal" value="'+esc(goals.year||0)+'"></label>'+key("save","Guardar",true),{
        back:activity,save:function(){
          var m=+$("monthGoal").value,y=+$("yearGoal").value;
          if(!(m>=0&&y>=0&&m%1===0&&y%1===0))return showToast("Usa números enteros positivos o cero");
          saveDesk("goals",{month:m,year:y},activity);
        }
      });
  }
  function automation(){
    var a=desk.data.auto||{},actions={back:activity},html=key("back","Mi lectura");
    function toggle(k,title,caption){
      html+=row(k,title,(a[k]?"Sí":"No")+" · "+caption);
      actions[k]=function(){
        function change(){var copy=JSON.parse(JSON.stringify(a));copy[k]=!a[k];saveDesk("auto",copy,automation);}
        if(k==="cleanup"&&!a.cleanup){
          sheet("<h3>¿Retirar la copia al terminar?</h3><p>Solo al registrar el final y confirmar la sincronización. Conservas las marcas y el libro en el servidor.</p>"+key("no","Volver")+key("yes","Activar"),{no:automation,yes:change});
        }else change();
      };
    }
    toggle("series","Descargar el siguiente tomo","Al registrar el final de una saga");
    toggle("cleanup","Retirar copia local","Solo después de sincronizar");
    sheet(html,actions);
  }
  var upgrade="",syncTrouble=false;
  function notifications(){
    var html=key("back","Mi lectura"),actions={back:activity},id=sheetID;
    apiReq("GET","/api/health",null,function(err,h){
      if(id!==sheetID)return;
      if(err||syncTrouble||h.pendingSync){
        html+=row("retry","Revisar sincronización",h&&h.pendingSync?h.pendingSync+" pendientes · Reintentar":"Reintentar");
        actions.retry=function(){flushPendingSync(true);};
      }
      if(upgrade){html+=row("update","Disponible "+upgrade,"Instalar desde Ajustes");actions.update=renderSettingsView;}
      command("available",{limit:4,page:1},function(e,res){
        if(id!==sheetID)return;
        if(e)html+="<p>No se pudieron consultar las peticiones.</p>";
        else if(res.total){
          html+=row("available","Peticiones disponibles · "+res.total,"Ver todas mis peticiones");
          actions.available=function(){setActiveTab("requests");};
          (res.items||[]).forEach(function(b,i){
            html+=row("ready"+i,b.title,"Disponible");
            actions["ready"+i]=function(){if(b.matchedBookId)bookByID(b.matchedBookId);else requestInfo(b,false,notifications);};
          });
        }else if(!upgrade&&!syncTrouble&&!err&&!h.pendingSync)html+="<p>Todo al día.</p>";
        sheet(html,actions);
      });
    });
  }
  function startupUpdate(){
    apiReq("GET","/api/update",null,function(err,res){
      if(err||!res.available)return;
      upgrade=res.latest;
      if(!appState.readerMode)showToast("Disponible "+upgrade+" en Ajustes",5000);
    });
  }
  var flushing=false;
  function catchUp(){
    if(flushing)return;
    flushing=true;
    apiReq("GET","/api/health",null,function(err,h){
      if(err||!h.hasAuth||!h.pendingSync){flushing=false;return;}
      apiReq("POST","/api/sync/flush",{},function(e,res){
        flushing=false;syncTrouble=!!e||!!res.pendingSync;
        if(!e)updateSyncBadge(res.pendingSync);
      });
    });
  }
  function recordEnd(b){
    var panel=$("ending"),selected=0;
    var html="<h3>"+esc(b.title)+"</h3><p>Valoración opcional en este Kindle</p>";
    for(var i=1;i<=5;i++)html+=key("rate"+i,String(i));
    panel.innerHTML='<div class="paper">'+html+'<p id="chosen">Sin valoración</p>'+key("stay","Volver")+key("finish","Guardar y cerrar",true)+'</div>';
    [1,2,3,4,5].forEach(function(n){$("rate"+n).onclick=function(){
      selected=selected===n?0:n;
      $("chosen").textContent=selected?selected+" de 5":"Sin valoración";
      for(var j=1;j<=5;j++)$("rate"+j).className="btn "+(j===selected?"btn-primary":"btn-outline");
    };});
    $("stay").onclick=function(){endOffer(b);};
    $("finish").onclick=function(){
      var button=$("finish");
      button.disabled=true;
      function fail(e){button.disabled=false;showToast(e);}
      command("desk",{},function(err,state){
        if(button!==$("finish")||!appState.readerMode)return;
        if(err)return fail(err);
        command("finish",{id:b.fileId,scope:state.scope,rating:selected},function(e,result){
          if(button!==$("finish")||!appState.readerMode)return;
          if(e)return fail(e);
          var a=result.data.auto||{};
          function saved(error,res){
            if(!a.cleanup||appState.readerMode)return;
            if(error||!res.syncedRemote||res.superseded||!res.progress){showToast("Copia conservada · sincronización pendiente");return;}
            command("retire",{scope:state.scope,id:b.fileId,revision:res.progress.revision},function(fail){
              showToast(fail||"Copia local retirada");
              if(!fail&&!appState.readerMode&&/^(downloads|home|library)$/.test(appState.tab))setActiveTab(appState.tab);
            });
          }
          if(appState.readerMode==="epub")closeEpubReader(saved);else closePdfReader(saved);
          showToast("Libro registrado");
          if(a.series&&b.seriesName&&b.seriesIndex!=null){
            related("series",b.seriesName,function(items){
              var next=nextVolume(items||[],b);
              if(next&&next.supported&&!next.downloaded&&!batch)runBatch([next],null,state.scope);
            });
          }
        });
      });
    };
  }

  // ===== BOOTSTRAP =====

  function boot() {
    wireEvents();
    setupKindleChrome();

    var retries = 0;
    function waitBackend() {
      apiReq("GET", "/api/health", null, function (err, health) {
        if (err) {
          if (retries < 12) {
            retries++;
            $("content").innerHTML = '<div class="state-box"><p>Iniciando BookOrbit...</p></div>';
            setTimeout(waitBackend, 400);
            return;
          }
          $("content").innerHTML =
            '<div class="state-box"><h3>No responde el servicio local</h3><p>' + esc(err) + "</p>" +
            '<button class="btn btn-primary" onclick="window.location.reload()">Reintentar</button></div>';
          return;
        }
        setTimeout(startupUpdate,3500);setInterval(catchUp,120000);
        setTimeout(checkJobs,6000); setInterval(checkJobs,300000);
        appState.health = health;
        appState.viewMode = (health.viewMode === "list") ? "list" : "grid";
        updateSyncBadge(health.pendingSync || 0);
        if (!health.hasAuth && (!health.downloads || health.downloads === 0)) {
          renderSettingsView();
        } else {
          setActiveTab("home");
        }
      });
    }
    waitBackend();
  }

  document.addEventListener("DOMContentLoaded", boot);
})();
