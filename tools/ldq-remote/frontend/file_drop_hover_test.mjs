import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const {
  resolveHoveredDropFolderRow,
  syncZoneDropHover,
} = require("./file_drop_hover.js");

function makeNode({ classes = [], dataset = {}, parent = null } = {}) {
  const classSet = new Set(classes);
  const node = {
    dataset,
    parentElement: parent,
    children: [],
    classList: {
      add(...tokens) {
        tokens.forEach((t) => classSet.add(t));
      },
      remove(...tokens) {
        tokens.forEach((t) => classSet.delete(t));
      },
      toggle(token, force) {
        if (force === undefined) {
          if (classSet.has(token)) {
            classSet.delete(token);
            return false;
          }
          classSet.add(token);
          return true;
        }
        if (force) {
          classSet.add(token);
          return true;
        }
        classSet.delete(token);
        return false;
      },
      contains(token) {
        return classSet.has(token);
      },
    },
    matchesSelector(sel) {
      if (sel.includes(".file-entry-row")) {
        if (!classSet.has("file-entry-row")) return false;
        if (sel.includes(".row-drop-target") && !classSet.has("row-drop-target")) return false;
        const sideMatch = sel.match(/\[data-side="([^"]+)"\]/);
        if (sideMatch && node.dataset.side !== sideMatch[1]) return false;
        if (sel.includes('[data-is-dir="true"]') && node.dataset.isDir !== "true") return false;
        return true;
      }
      return false;
    },
    closest(sel) {
      let cur = node;
      while (cur) {
        if (cur.matchesSelector(sel)) return cur;
        cur = cur.parentElement;
      }
      return null;
    },
    querySelectorAll(sel) {
      const out = [];
      const visit = (cur) => {
        for (const ch of cur.children || []) {
          if (ch.matchesSelector(sel)) out.push(ch);
          visit(ch);
        }
      };
      visit(node);
      return out;
    },
  };
  return node;
}

test("syncZoneDropHover switches folder highlight smoothly between folders and clears on file or leave", () => {
  const zone = makeNode({ classes: ["file-list-wrap"] });
  const rowFolderA = makeNode({
    classes: ["file-entry-row"],
    dataset: { side: "remote", isDir: "true", filePath: "/Users/me/Desktop" },
    parent: zone,
  });
  const spanA = makeNode({ parent: rowFolderA });
  rowFolderA.children.push(spanA);

  const rowFolderB = makeNode({
    classes: ["file-entry-row"],
    dataset: { side: "remote", isDir: "true", filePath: "/Users/me/Downloads" },
    parent: zone,
  });
  const textNodeInsideB = { parentElement: rowFolderB };

  const rowFile = makeNode({
    classes: ["file-entry-row"],
    dataset: { side: "remote", isDir: "false", filePath: "/Users/me/note.txt" },
    parent: zone,
  });

  zone.children.push(rowFolderA, rowFolderB, rowFile);

  // Hover child span inside folder A.
  const hitA = syncZoneDropHover(zone, "remote", spanA, true);
  assert.equal(hitA, rowFolderA);
  assert.equal(zone.classList.contains("drop-active"), true);
  assert.equal(zone.classList.contains("has-row-drop-target"), true);
  assert.equal(rowFolderA.classList.contains("row-drop-target"), true);
  assert.equal(rowFolderB.classList.contains("row-drop-target"), false);

  // Move vertically to a text node inside folder B: A clears, B highlights.
  const hitB = syncZoneDropHover(zone, "remote", textNodeInsideB, true);
  assert.equal(hitB, rowFolderB);
  assert.equal(rowFolderA.classList.contains("row-drop-target"), false);
  assert.equal(rowFolderB.classList.contains("row-drop-target"), true);
  assert.equal(zone.classList.contains("has-row-drop-target"), true);

  // Move onto a regular file row: drop-active stays, folder highlight clears.
  const hitFile = syncZoneDropHover(zone, "remote", rowFile, true);
  assert.equal(hitFile, null);
  assert.equal(zone.classList.contains("drop-active"), true);
  assert.equal(zone.classList.contains("has-row-drop-target"), false);
  assert.equal(rowFolderB.classList.contains("row-drop-target"), false);

  // Leave zone: everything clears.
  syncZoneDropHover(zone, "remote", null, false);
  assert.equal(zone.classList.contains("drop-active"), false);
  assert.equal(zone.classList.contains("has-row-drop-target"), false);
  assert.equal(resolveHoveredDropFolderRow("remote", spanA), rowFolderA);
});
