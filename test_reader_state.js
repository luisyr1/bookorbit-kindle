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
  globalThis.reader = {openPdfReader, closePdfReader, pdfState, flushPendingSync};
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
