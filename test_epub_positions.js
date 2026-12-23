// Run: node test_epub_positions.js
"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

function element(id, children) {
  const e = { nodeType: 1, children: children, style: {}, getAttribute(k) {
    return k === "id" ? id : null;
  } };
  e.getElementsByTagName = () => children.flatMap(n =>
    n.nodeType === 1 ? [n, ...n.getElementsByTagName()] : []);
  e.firstChild = children[0] || null;
  children.forEach((n, i) => {
    n.previousSibling = children[i - 1] || null;
    n.nextSibling = children[i + 1] || null;
    n.parentNode = e;
  });
  return e;
}

const text = { nodeType: 3, nodeValue: "abcdefghijklmnopqrstuvwxyz0123456789ABCD" };
const heading = element("heading", []);
const footnote = element("epub-anchor-nota-é", [text]);
const root = element("epub-columns", [heading, footnote]);
const viewport = element("epub-viewport", []);
const elements = { "epub-columns": root, "epub-viewport": viewport };
const step = 136;
let charsPerPage = 10;
const scrollWidth = () => Math.ceil(text.nodeValue.length / charsPerPage) * step - 36;
Object.defineProperty(root, "scrollWidth", { get: scrollWidth });
viewport.clientWidth = 100;
viewport.clientHeight = 100;
viewport.getBoundingClientRect = () => ({ left: 0, right: 100 });

function charRects(start, end) {
  let offset = Number((root.style.transform || "").match(/translate3d\((-?\d+)px/)?.[1] || 0);
  return Array.from({ length: end - start }, (_, i) => {
    const n = start + i;
    const left = Math.floor(n / charsPerPage) * step + (n % charsPerPage) * 4 + offset;
    return { left, right: left + 4, width: 4, height: 8 };
  });
}
footnote.getClientRects = () => charRects(21, 22);
heading.getClientRects = () => charRects(0, 1);

const ctx = {
  window: { location: { protocol: "file:" } },
  document: {
    addEventListener() {},
    getElementById(id) { return elements[id] || (elements[id] = { style: {} }); },
    createTreeWalker() {
      let visited = false;
      return { nextNode() { if (visited) return null; visited = true; return text; } };
    },
    createRange() {
      let start = 0, end = 0;
      return {
        setStart(_, n) { start = n; },
        setEnd(_, n) { end = n; },
        selectNodeContents(n) { start = 0; end = n.nodeValue.length; },
        getClientRects() { return charRects(start, end); }
      };
    }
  }
};
const source = fs.readFileSync(path.join(__dirname, "ui", "app.js"), "utf8");
const init = '  document.addEventListener("DOMContentLoaded", boot);';
assert.ok(source.includes(init));
vm.runInNewContext(source.replace(init, [
  'globalThis.reader = { findAnchor, state: epubState, layout: layoutEpubColumns,',
  'pathForCFI: epubPathForCFI, buildCFI: buildEpubCFI,',
  'capture: epubAnchorAtPage, fragment: epubFragmentRect, appState, toggleEpubHud };'
].join("\n")), ctx, { filename: "ui/app.js" });

const reader = ctx.reader;
reader.state.chapterIndex = 2;
reader.layout(0.5, false);
assert.equal(reader.state.page, 2);
assert.equal(reader.capture(), "/4/1:20");
const cfi = reader.buildCFI();
assert.equal(cfi, "epubcfi(/6/6!/4/4/1:20[;s=a])");
assert.equal(reader.pathForCFI(cfi, 2), "/4/1:20");
assert.equal(reader.pathForCFI(cfi, 0), "");
assert.equal(reader.pathForCFI("epubcfi(/6/6!/4/4/1:0)", 2), "");
assert.equal(reader.pathForCFI("epubcfi(/6/6[ch3]!/4/4[nota-é]/1:21)", 2), "/4[nota-é]/1:21");

charsPerPage = 6;
reader.layout(0.1, false, reader.pathForCFI(cfi, 2));
assert.equal(reader.state.page, 3, "location survives changed column count");
assert.equal(reader.buildCFI(), cfi, "repeated layout retains the original character");
reader.layout(0, false, "", "nota-%C3%A9");
assert.equal(reader.state.page, 3, "encoded fragment resolves within the chapter");
reader.layout(0, false, "", "missing");
assert.equal(reader.state.page, 0, "missing fragment falls back safely");
console.log("EPUB: exact location, reflow, legacy fallback and encoded fragments OK");
assert.equal(reader.findAnchor(root,"KlMn"),"/4/1:10");
assert.equal(reader.findAnchor(root,".*"),"");
console.log("Search resolves a literal query to a text position OK");

// Simulate Mesquite reducing and expanding the viewport on HUD changes.
reader.appState.readerMode = "epub";
reader.state.chapterData = {startPct: 0, endPct: 20};
const chromeTemplates = [];
ctx.window.kindle = {
  chrome: {isDecanterChromeEnabled: true},
  messaging: { receiveMessage() {}, sendMessage(target, event, config) {
    chromeTemplates.push(config.topNavBar.template);
  }}
};
charsPerPage = 10;
reader.layout(0.5, false);
assert.equal(reader.capture(), "/4/1:20");
reader.toggleEpubHud(true);
assert.equal(reader.state.textAnchor, "/4/1:20");
charsPerPage = 6;
reader.layout(0.5, false, reader.state.textAnchor);
assert.equal(reader.buildCFI(), cfi);
reader.toggleEpubHud(false);
charsPerPage = 10;
reader.layout(0.5, false, reader.state.textAnchor);
assert.equal(reader.buildCFI(), cfi);
assert.deepEqual(chromeTemplates, ["title", "blank"]);
console.log("Native chrome transitions preserve the EPUB character across viewport changes");
