import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { bindBackdropDismiss, bindOutsideClickDismiss } = require("./modal_backdrop.js");

function createEventTarget(extra = {}) {
  const listeners = new Map();
  return {
    ...extra,
    addEventListener(type, fn, capture = false) {
      const key = `${type}:${Boolean(capture)}`;
      if (!listeners.has(key)) listeners.set(key, new Set());
      listeners.get(key).add(fn);
    },
    removeEventListener(type, fn, capture = false) {
      const key = `${type}:${Boolean(capture)}`;
      listeners.get(key)?.delete(fn);
    },
    dispatch(type, ev = {}, capture = false) {
      const key = `${type}:${Boolean(capture)}`;
      for (const fn of listeners.get(key) || []) {
        fn(ev);
      }
    },
  };
}

test("bindBackdropDismiss ignores drag-out from modal input/card onto backdrop", () => {
  const win = createEventTarget();
  const modal = createEventTarget({ ownerDocument: { defaultView: win } });
  const input = { tagName: "INPUT" };
  let closeCount = 0;

  bindBackdropDismiss(modal, () => {
    closeCount += 1;
  });

  // User presses inside input, drags onto backdrop, and releases on backdrop:
  // browser fires click on the lowest common ancestor (modal), which must NOT close.
  modal.dispatch("pointerdown", { button: 0, target: input }, true);
  modal.dispatch("mousedown", { button: 0, target: input }, true);
  modal.dispatch("pointerup", { button: 0, target: modal }, true);
  modal.dispatch("mouseup", { button: 0, target: modal }, true);
  modal.dispatch("click", { button: 0, target: modal }, false);

  assert.equal(closeCount, 0);
});

test("bindBackdropDismiss closes only when both press and release are primary clicks on backdrop", () => {
  const win = createEventTarget();
  const modal = createEventTarget({ ownerDocument: { defaultView: win } });
  const card = { tagName: "DIV" };
  let closeCount = 0;

  bindBackdropDismiss(modal, () => {
    closeCount += 1;
  });

  // Right-click on backdrop does not close.
  modal.dispatch("pointerdown", { button: 2, target: modal }, true);
  modal.dispatch("pointerup", { button: 2, target: modal }, true);
  modal.dispatch("click", { button: 2, target: modal }, false);
  assert.equal(closeCount, 0);

  // Press on backdrop, drag into card, release inside card does not close.
  modal.dispatch("pointerdown", { button: 0, target: modal }, true);
  modal.dispatch("pointerup", { button: 0, target: card }, true);
  modal.dispatch("click", { button: 0, target: modal }, false);
  assert.equal(closeCount, 0);

  // Press on backdrop and release on backdrop closes once.
  modal.dispatch("pointerdown", { button: 0, target: modal }, true);
  modal.dispatch("mousedown", { button: 0, target: modal }, true);
  modal.dispatch("pointerup", { button: 0, target: modal }, true);
  modal.dispatch("mouseup", { button: 0, target: modal }, true);
  modal.dispatch("click", { button: 0, target: modal }, false);
  assert.equal(closeCount, 1);
});

test("bindOutsideClickDismiss ignores drags starting inside popover", () => {
  const win = createEventTarget();
  const doc = createEventTarget({ defaultView: win });
  const insideNode = { id: "inside" };
  const outsideNode = { id: "outside" };
  let open = true;
  let closeCount = 0;

  bindOutsideClickDismiss({
    doc,
    isOpen: () => open,
    isInside: (target) => target === insideNode,
    onClose: () => {
      closeCount += 1;
      open = false;
    },
  });

  // Dragging from inside popover to outside does not close.
  doc.dispatch("pointerdown", { button: 0, target: insideNode }, true);
  doc.dispatch("pointerup", { button: 0, target: outsideNode }, true);
  doc.dispatch("click", { button: 0, target: outsideNode }, false);
  assert.equal(closeCount, 0);
  assert.equal(open, true);

  // Full outside click closes popover.
  doc.dispatch("pointerdown", { button: 0, target: outsideNode }, true);
  doc.dispatch("pointerup", { button: 0, target: outsideNode }, true);
  doc.dispatch("click", { button: 0, target: outsideNode }, false);
  assert.equal(closeCount, 1);
  assert.equal(open, false);
});
