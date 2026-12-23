"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const source = fs.readFileSync(__dirname + "/ui/app.js", "utf8");
const init = '  document.addEventListener("DOMContentLoaded", boot);';
const requests = [], notices = [];
const context = {
  window: {location: {protocol: "file:"}},
  document: {getElementById() {return {removeAttribute() {}};}},
  requests, notices
};
vm.runInNewContext(source.replace(init, `
  apiReq = function(method, url, data, reply) { requests.push({url, data, reply}); };
  showToast = function(msg) { notices.push(msg); };
  setActiveTab = updateSyncBadge = function() {};
  appState.tab = "downloads";
  globalThis.reader = {setupKindleChrome,appState,epubState,openEpubReader,openPdfReader, closePdfReader, pdfState, flushPendingSync, toggleEpubHud, togglePdfHud};
`), context);
const reader = context.reader;
reader.pdfState.meta = {pageCount: 90};
reader.pdfState.page = 65;
reader.openPdfReader({fileId: 2});
const delayed = requests.shift();
reader.closePdfReader();
assert.equal(requests.length, 0, "Closing during load saved the previous PDF's page");
reader.openPdfReader({fileId: 3});
const current = requests.shift();
delayed.reply("old error");
assert.equal(notices.length, 0, "A stale error closed a different book");
current.reply("current error");
assert.equal(notices.length, 1);
assert.equal(requests.length, 0, "Failed PDF open wrote progress");
reader.flushPendingSync(true);
requests.shift().reply(null, {pendingSync: 2, syncedCount: 0});
assert.match(notices.pop(), /2 pendientes/);
reader.flushPendingSync(true);
requests.shift().reply(null, {pendingSync: 0, syncedCount: 0});
assert.match(notices.pop(), /Todo sincronizado/);
console.log("PDF open/close, delayed responses and sync notices OK");

const listeners = {};
let closeHandling, lastChrome, nativeMessages = 0;
context.window.kindle = {
  chrome: {isDecanterChromeEnabled: true},
  messaging: {
    receiveMessage(name, callback) {
      assert.ok(!listeners[name], "only register each Kindle handler once");
      listeners[name] = callback;
    },
    sendMessage(target, event, config) {
      assert.equal(target, "com.lab126.chromebar");
      assert.equal(event, "configureChrome");
      nativeMessages++;
      lastChrome = config.topNavBar;
      closeHandling = (lastChrome.buttons || []).find(b => b.id === "KPP_CLOSE")?.handling;
    }
  }
};
reader.setupKindleChrome();
assert.equal(closeHandling, "system");
const press = listeners.searchBarButtonSelected;
for (const mode of ["epub", "pdf"]) {
  const state = mode === "epub" ? reader.epubState : reader.pdfState;
  const open = mode === "epub" ? reader.openEpubReader : reader.openPdfReader;
  open({id: 5, fileId: 7});
  const meta = requests.shift();
  const toggle = mode === "epub" ? reader.toggleEpubHud : reader.togglePdfHud;
  assert.equal(lastChrome.template, "blank", "reader starts with native title hidden");
  assert.equal(closeHandling, undefined);
  reader.setupKindleChrome(); // simulate returning to the app
  assert.equal(lastChrome.template, "blank");
  toggle(true);
  assert.equal(lastChrome.template, "title");
  assert.equal(closeHandling, "notifyApp");
  const messagesBefore = nativeMessages;
  toggle(true);
  assert.equal(nativeMessages, messagesBefore, "no redundant chrome update");
  toggle(false);
  assert.equal(lastChrome.template, "blank");
  toggle(true);
  assert.equal(lastChrome.template, "title");
  assert.equal(closeHandling, "notifyApp");
  press("searchBarButtonSelected", "KPP_MORE");
  assert.equal(reader.appState.readerMode, mode);
  state.meta = {};
  if (mode === "epub") state.chapterData = {startPct:0, endPct:20};
  else { state.page = 17; state.totalPages = 50; }
  press("searchBarButtonSelected", mode === "pdf" ? {id:"KPP_CLOSE"} : "KPP_CLOSE");
  const save = requests.shift();
  assert.equal(save.url, "/api/sync/progress?sync=1");
  assert.equal(save.data.fileId, 7);
  assert.equal(save.data.format, mode);
  if (mode === "pdf") assert.equal(save.data.page,17);
  assert.equal(reader.appState.readerMode,null);
  assert.equal(reader.appState.tab,"downloads");
  assert.equal(lastChrome.template,"title");
  assert.equal(closeHandling,"system");
  press("searchBarButtonSelected","KPP_CLOSE");
  meta.reply("late response");
  assert.equal(requests.length,0);
}
console.log("Kindle X returns to BookOrbit with progress saved, then restores system close");

// The older Pillow path keeps its native menu untouched.
const legacyMessages = [];
context.window.kindle = { messaging: { receiveMessage() {}, sendMessage(target, event, data) { legacyMessages.push({target,event,data}); } } };
reader.setupKindleChrome();
reader.openPdfReader({fileId: 8});
const legacyMeta = requests.shift();
reader.togglePdfHud(true);
reader.togglePdfHud(false);
reader.closePdfReader();
legacyMeta.reply("late response");
assert.equal(requests.length, 0);
assert.ok(legacyMessages.length >= 4);
for (const message of legacyMessages) {
  assert.equal(message.target, "com.lab126.pillow");
  assert.equal(message.event, "configureChrome");
  assert.equal(message.data.searchBar.clientParams.profile.buttons[0].id, "menu");
}
console.log("Native title requests on EPUB/PDF HUD transitions, restore on exit and legacy fallback OK");
