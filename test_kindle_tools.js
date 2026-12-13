"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const source = fs.readFileSync(__dirname + "/ui/app.js", "utf8");
const init = '  document.addEventListener("DOMContentLoaded", boot);';
const elements = {}, requests = [], timers = [], notices = [];
function element(id) {
  return elements[id] || (elements[id] = {
    id, style: {}, className: "hidden", clientHeight: 1403, clientWidth: 1152, scrollWidth: 1152,
    getAttribute() { return null; }, getElementsByTagName() { return []; },
    getElementsByClassName() {
      return id === "epub-aa-panel" ? [element("aa-size-inc"), element("aa-size-dec")] : [];
    }
  });
}
const context = {
  window: {location: {protocol: "file:"}, addEventListener() {}},
  document: {getElementById: element, addEventListener() {}},
  setTimeout(fn) { timers.push(fn); }, clearTimeout() {},
  requests, notices
};
vm.runInNewContext(source.replace(init, `
  apiReq = function(method, url, data, reply) { requests.push({method,url,data,reply}); };
  showToast = function(msg) { notices.push(msg); };
  wireEvents();
  globalThis.reader = {appState,epubState,runBatch,settingsTools,beginReading,estimate,
    setOfflineIndicator,paragraphMark,recordReading,getReading: function(){return reading;}};
`), context);
const r = context.reader;
r.appState.readerMode = "epub";
const state = r.epubState;
state.prefs = {fontSize:40, lineHeight:1.6};
state.chapterData = {title:"Test",startPct:0,endPct:10};
for (const size of [44,48,44,40,36]) {
  element(size > state.prefs.fontSize ? "aa-size-inc" : "aa-size-dec").onclick();
  const saved = requests.shift();
  assert.equal(saved.data.fontSize, size);
  const style = element("epub-columns").style;
  assert.equal(style.fontSize, size + "px");
  assert.equal(parseInt(style.height) % parseInt(style.lineHeight), 0);
  assert.ok(parseInt(style.height) <= 1395);
}
element("epub-night").onclick();
assert.equal(requests.shift().data.night, true);
assert.match(element("epub-view").className, /night/);
r.beginReading({fileId:8});
requests.shift().reply(null, {items:[]});
for (let i=0;i<2;i++) {
  r.getReading().started = Date.now()-30000;
  r.recordReading(true);
  assert.equal(requests.shift().data.pages, 1);
}
assert.match(r.estimate(4,5), /Cap. 2 min · Libro/);
r.getReading().started = Date.now()-600000;
r.recordReading(true);
assert.equal(requests.length,0);
const p = {nodeType:1, textContent:"Prueba", parentNode:element("epub-columns")};
const t = {nodeType:3,nodeValue:p.textContent,parentNode:p};
context.document.createTreeWalker = function() {
  let first = t;
  return {nextNode(){const n=first;first=null;return n;}};
};
assert.equal(r.paragraphMark(p).cfi,"epubcfi(/6/2!/4/2,/1:0,/1:6)");
r.appState.readerMode = null;
r.appState.tab = "settings";
r.runBatch([{fileId:1,supported:true},{fileId:2,supported:true,downloaded:true},{fileId:3,supported:true}]);
let first = requests.shift();
assert.equal(first.data.fileId,1);
assert.equal(requests.length,0);
first.reply(null,{});
requests.shift().reply(null,{done:true});
const next = requests.shift();
assert.equal(next.data.fileId,3);
next.reply("failed");
assert.match(notices.pop(), /1 descargado · 1 error/);
r.settingsTools();
requests.shift().reply(null,{today:{seconds:60,pages:3},week:{seconds:300,pages:10}});
assert.match(element("reading-stats").textContent,/5 min · 10 páginas/);
element("check-update").onclick();
requests.shift().reply(null,{available:true,latest:"v1.3.0",size:5000});
assert.equal(requests.length,0);
element("check-update").onclick();
assert.equal(requests.shift().url,"/api/update?version=v1.3.0");
r.setOfflineIndicator(false,"HTTP 401: refused");
assert.match(element("offline-pill").textContent,/Sesión/);
assert.equal(timers.length,0);
r.setOfflineIndicator(false,"network");
assert.equal(timers.length,1);
console.log("Typography, night mode, reading stats, highlights, batch, OTA and retry OK");
