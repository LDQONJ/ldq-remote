import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const {
  DEVICE_TILE_ORDER_STORAGE_KEY,
  mergeTileOrder,
  loadDeviceTileOrder,
  saveDeviceTileOrder,
  applyTileOrder,
  getTileOrder,
  getVisibleTileWidth,
  computeHorizontalSwapStep,
  computeAutoScrollDelta,
  easeOutCubic,
  computePageScrollDurationMs,
  wireDeviceTileScroll,
} = require("./device_tiles.js");

function createMemoryStorage(initial = {}) {
  const map = new Map(Object.entries(initial));
  return {
    getItem(k) {
      return map.has(k) ? map.get(k) : null;
    },
    setItem(k, v) {
      map.set(k, String(v));
    },
    removeItem(k) {
      map.delete(k);
    },
    raw(k) {
      return map.get(k);
    },
  };
}

function createFakeClassList() {
  const set = new Set();
  return {
    add(...tokens) {
      tokens.forEach((t) => set.add(t));
    },
    remove(...tokens) {
      tokens.forEach((t) => set.delete(t));
    },
    toggle(token, force) {
      if (force === undefined) {
        if (set.has(token)) {
          set.delete(token);
          return false;
        }
        set.add(token);
        return true;
      }
      if (force) {
        set.add(token);
        return true;
      }
      set.delete(token);
      return false;
    },
    contains(token) {
      return set.has(token);
    },
    toArray() {
      return Array.from(set);
    },
  };
}

function createEventTarget() {
  const listeners = new Map();
  return {
    addEventListener(type, fn, opts) {
      const capture = typeof opts === "boolean" ? opts : Boolean(opts?.capture);
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push({ fn, capture });
    },
    removeEventListener(type, fn, opts) {
      const capture = typeof opts === "boolean" ? opts : Boolean(opts?.capture);
      const list = listeners.get(type);
      if (!list) return;
      const idx = list.findIndex((item) => item.fn === fn && item.capture === capture);
      if (idx >= 0) list.splice(idx, 1);
    },
    dispatchEvent(ev) {
      const list = [...(listeners.get(ev.type) || [])];
      let stopped = false;
      const event = {
        ...ev,
        target: ev.target || this,
        defaultPrevented: false,
        preventDefault() {
          this.defaultPrevented = true;
        },
        stopPropagation() {
          stopped = true;
        },
      };
      for (const item of list.filter((l) => l.capture)) {
        item.fn(event);
        if (stopped) return event;
      }
      for (const item of list.filter((l) => !l.capture)) {
        item.fn(event);
        if (stopped) return event;
      }
      return event;
    },
    _hasListener(type) {
      return (listeners.get(type) || []).length > 0;
    },
  };
}

function createFakeElement(tagName, doc, init = {}) {
  const et = createEventTarget();
  const classList = createFakeClassList();
  const attrs = new Map();
  const node = {
    tagName: tagName.toUpperCase(),
    ownerDocument: doc,
    parentNode: null,
    children: [],
    id: init.id || "",
    dataset: { ...(init.dataset || {}) },
    style: {},
    disabled: Boolean(init.disabled),
    title: "",
    type: "",
    innerHTML: "",
    clientWidth: init.clientWidth ?? 0,
    scrollWidth: init.scrollWidth ?? 0,
    scrollLeft: init.scrollLeft ?? 0,
    offsetWidth: init.offsetWidth ?? 0,
    classList,
    get className() {
      return classList.toArray().join(" ");
    },
    set className(val) {
      for (const c of classList.toArray()) classList.remove(c);
      for (const token of String(val || "").split(/\s+/).filter(Boolean)) classList.add(token);
    },
    get firstElementChild() {
      return this.children[0] || null;
    },
    get nextSibling() {
      if (!this.parentNode) return null;
      const idx = this.parentNode.children.indexOf(this);
      return idx >= 0 ? this.parentNode.children[idx + 1] || null : null;
    },
    setAttribute(k, v) {
      attrs.set(k, String(v));
    },
    getAttribute(k) {
      return attrs.get(k);
    },
    before(other) {
      if (!this.parentNode) return;
      this.parentNode.insertBefore(other, this);
    },
    prepend(child) {
      return this.insertBefore(child, this.children[0] || null);
    },
    appendChild(child) {
      return this.insertBefore(child, null);
    },
    removeChild(child) {
      const idx = this.children.indexOf(child);
      if (idx >= 0) {
        this.children.splice(idx, 1);
        child.parentNode = null;
      }
      return child;
    },
    insertBefore(child, ref) {
      if (child.parentNode) child.parentNode.removeChild(child);
      child.parentNode = this;
      if (!ref) {
        this.children.push(child);
      } else {
        const idx = this.children.indexOf(ref);
        if (idx < 0) this.children.push(child);
        else this.children.splice(idx, 0, child);
      }
      return child;
    },
    closest(selector) {
      if (selector === ".dd-tile") {
        let cur = this;
        while (cur) {
          if (cur.classList?.contains("dd-tile")) return cur;
          cur = cur.parentNode;
        }
      }
      return null;
    },
    getBoundingClientRect() {
      if (typeof init.getRect === "function") return init.getRect(node);
      if (!this.parentNode) return { left: 0, right: this.clientWidth, top: 0, width: this.clientWidth, height: 72 };
      let x = 0;
      const gap = 8;
      for (const sib of this.parentNode.children) {
        if (sib.classList.contains("hidden")) continue;
        if (sib === this) {
          const w = sib.offsetWidth || 72;
          return { left: x, right: x + w, top: 0, width: w, height: 72 };
        }
        x += (sib.offsetWidth || 72) + gap;
      }
      return { left: 0, right: 0, top: 0, width: 0, height: 72 };
    },
    scrollBy(opts) {
      this._lastScrollBy = opts;
      const maxScroll = Math.max(0, this.scrollWidth - this.clientWidth);
      this.scrollLeft = Math.max(0, Math.min(maxScroll, this.scrollLeft + (opts?.left || 0)));
    },
    focus() {},
    setPointerCapture(id) {
      this._capturedPointerId = id;
    },
    releasePointerCapture(id) {
      if (this._capturedPointerId === id) this._capturedPointerId = null;
    },
    ...et,
  };
  return node;
}

function createFakeDom(tileSpecs, rowOpts = {}) {
  const docEt = createEventTarget();
  const doc = {
    body: { classList: createFakeClassList() },
    activeElement: null,
    createElement(tag) {
      return createFakeElement(tag, doc, tag === "button" ? { offsetWidth: 40 } : {});
    },
    ...docEt,
  };
  const container = createFakeElement("div", doc);
  const row = createFakeElement("div", doc, {
    id: "ddTilesRow",
    clientWidth: rowOpts.clientWidth ?? 300,
    scrollWidth: rowOpts.scrollWidth ?? 560,
    scrollLeft: rowOpts.scrollLeft ?? 0,
  });
  row.className = "dd-tiles-row";
  container.appendChild(row);

  for (const spec of tileSpecs) {
    const btn = createFakeElement("button", doc, {
      dataset: { tile: spec.key },
      offsetWidth: spec.hidden ? 0 : (spec.width ?? 72),
      disabled: Boolean(spec.disabled),
    });
    btn.className = spec.hidden ? "dd-tile hidden" : "dd-tile";
    row.appendChild(btn);
  }
  return { doc, container, row };
}

test("mergeTileOrder keeps saved order, drops stale/duplicate entries, and appends new tiles", () => {
  const defaults = ["DISPLAY", "INPUT", "SECURITY", "NETWORK", "TERMINAL", "MORE"];
  const merged = mergeTileOrder(["TERMINAL", "UNKNOWN", "TERMINAL", "SECURITY", ""], defaults);
  assert.deepEqual(merged, ["TERMINAL", "SECURITY", "DISPLAY", "INPUT", "NETWORK", "MORE"]);
  assert.deepEqual(mergeTileOrder(null, defaults), defaults);
  assert.deepEqual(mergeTileOrder("broken", defaults), defaults);
});

test("storage helpers persist cleanly and tolerate malformed or throwing storage", () => {
  const mem = createMemoryStorage();
  assert.equal(saveDeviceTileOrder(["TERMINAL", "DISPLAY"], mem), true);
  assert.deepEqual(loadDeviceTileOrder(mem), ["TERMINAL", "DISPLAY"]);
  assert.equal(mem.raw(DEVICE_TILE_ORDER_STORAGE_KEY), '["TERMINAL","DISPLAY"]');

  const bad = createMemoryStorage({ [DEVICE_TILE_ORDER_STORAGE_KEY]: "{not-json" });
  assert.deepEqual(loadDeviceTileOrder(bad), []);

  const throwing = {
    getItem() {
      throw new Error("blocked");
    },
    setItem() {
      throw new Error("quota");
    },
  };
  assert.deepEqual(loadDeviceTileOrder(throwing), []);
  assert.equal(saveDeviceTileOrder(["DISPLAY"], throwing), false);
});

test("getVisibleTileWidth skips hidden headless tiles and handles empty lists", () => {
  const { row } = createFakeDom([
    { key: "DISPLAY", hidden: true },
    { key: "INPUT", hidden: true },
    { key: "SECURITY", width: 64 },
    { key: "NETWORK", width: 72 },
  ]);
  assert.equal(getVisibleTileWidth(row), 64);

  const { row: allHidden } = createFakeDom([{ key: "DISPLAY", hidden: true }]);
  assert.equal(getVisibleTileWidth(allHidden), 0);
});

test("computeHorizontalSwapStep handles single/multi tile drags and ignores center jitter", () => {
  const rects = [
    { left: 0, width: 72 },
    { left: 80, width: 72 },
    { left: 160, width: 72 },
    { left: 240, width: 72 },
  ];
  assert.equal(computeHorizontalSwapStep(rects, 1, 100), null);
  assert.deepEqual(computeHorizontalSwapStep(rects, 1, 30), { targetIndex: 0, position: "before" });
  assert.deepEqual(computeHorizontalSwapStep(rects, 0, 200), { targetIndex: 2, position: "after" });
  assert.deepEqual(computeHorizontalSwapStep(rects, 3, 20), { targetIndex: 0, position: "before" });
});

test("computeAutoScrollDelta only scrolls near edges", () => {
  assert.equal(computeAutoScrollDelta(150, 0, 300), 0);
  assert.ok(computeAutoScrollDelta(10, 0, 300) < 0);
  assert.ok(computeAutoScrollDelta(295, 0, 300) > 0);
});

test("applyTileOrder reorders DOM children according to saved order", () => {
  const { row } = createFakeDom([
    { key: "DISPLAY" },
    { key: "INPUT" },
    { key: "SECURITY" },
    { key: "TERMINAL" },
  ]);
  applyTileOrder(row, ["TERMINAL", "SECURITY"]);
  assert.deepEqual(getTileOrder(row), ["TERMINAL", "SECURITY", "DISPLAY", "INPUT"]);
});

test("wireDeviceTileScroll arrow paging animates smoothly using first visible tile width even under reduced motion", () => {
  const prevMatchMedia = globalThis.matchMedia;
  globalThis.matchMedia = () => ({ matches: true });
  let nowVal = 0;
  let nextId = 1;
  const rafQueue = new Map();
  const flushFrame = (dtMs) => {
    nowVal += dtMs;
    const entries = Array.from(rafQueue.entries());
    rafQueue.clear();
    for (const [, cb] of entries) cb();
  };

  try {
    const { container, row } = createFakeDom(
      [
        { key: "DISPLAY", hidden: true },
        { key: "INPUT", hidden: true },
        { key: "SECURITY", width: 64 },
        { key: "NETWORK", width: 64 },
        { key: "TERMINAL", width: 64 },
        { key: "FILE_TRANSFER", width: 64 },
        { key: "PORT_FORWARD", width: 64 },
      ],
      { clientWidth: 260, scrollWidth: 500, scrollLeft: 0 }
    );
    wireDeviceTileScroll(row, {
      storage: createMemoryStorage(),
      now: () => nowVal,
      requestAnimationFrame: (cb) => {
        const id = nextId++;
        rafQueue.set(id, cb);
        return id;
      },
      cancelAnimationFrame: (id) => {
        rafQueue.delete(id);
      },
    });

    const strip = container.children[0];
    const nextArrow = strip.children[2];
    nextArrow.offsetWidth = 40;
    nextArrow.dispatchEvent({ type: "click" });

    // Target is 260 - 2 * 40 - 64 = 116 (NOT 180 from hidden DISPLAY tile width 0)
    assert.equal(row.scrollLeft, 0);
    assert.equal(rafQueue.size, 1);

    const expectedDuration = computePageScrollDurationMs(116);
    flushFrame(Math.round(expectedDuration * 0.5));
    assert.ok(row.scrollLeft > 0 && row.scrollLeft < 116, `expected mid-animation scrollLeft, got ${row.scrollLeft}`);
    assert.ok(Math.abs(row.scrollLeft - 116 * easeOutCubic(0.5)) < 2);

    // Second click before finish extends from previous target (116 + 116 = 232).
    nextArrow.dispatchEvent({ type: "click" });
    flushFrame(16);
    const midSecond = row.scrollLeft;
    assert.ok(midSecond > 100 && midSecond < 232);

    flushFrame(400);
    assert.equal(row.scrollLeft, 232);
    assert.equal(rafQueue.size, 0);

    // Wheel input cancels an active arrow scroll animation cleanly.
    const prevArrow = strip.children[0];
    prevArrow.offsetWidth = 40;
    prevArrow.dispatchEvent({ type: "click" });
    flushFrame(50);
    assert.equal(rafQueue.size, 1);
    strip.dispatchEvent({ type: "wheel", deltaY: 20, deltaX: 0 });
    assert.equal(rafQueue.size, 0);
  } finally {
    globalThis.matchMedia = prevMatchMedia;
  }
});

test("long-press drag reorders tiles, preserves hidden tiles, persists order, and suppresses trailing click", async () => {
  const storage = createMemoryStorage();
  const prevListeners = {
    addEventListener: globalThis.addEventListener,
    removeEventListener: globalThis.removeEventListener,
  };
  const winEt = createEventTarget();
  globalThis.addEventListener = winEt.addEventListener.bind(winEt);
  globalThis.removeEventListener = winEt.removeEventListener.bind(winEt);
  let nowVal = 1000;

  try {
    const { doc, container, row } = createFakeDom([
      { key: "DISPLAY", hidden: true },
      { key: "INPUT", hidden: true },
      { key: "SECURITY", width: 72 },
      { key: "NETWORK", width: 72 },
      { key: "TERMINAL", width: 72 },
    ]);
    wireDeviceTileScroll(row, {
      storage,
      holdDelayMs: 20,
      now: () => nowVal,
      requestAnimationFrame: () => 1,
      cancelAnimationFrame: () => {},
    });

    const terminalTile = row.children[4];
    let tileClickCount = 0;
    terminalTile.addEventListener("click", () => {
      tileClickCount += 1;
    });

    // Quick movement before hold delay cancels reorder.
    row.dispatchEvent({ type: "pointerdown", button: 0, pointerId: 1, clientX: 190, clientY: 20, target: terminalTile });
    winEt.dispatchEvent({ type: "pointermove", pointerId: 1, clientX: 170, clientY: 20 });
    await new Promise((r) => setTimeout(r, 35));
    winEt.dispatchEvent({ type: "pointerup", pointerId: 1, clientX: 170, clientY: 20 });
    assert.equal(terminalTile.classList.contains("is-dragging"), false);
    assert.deepEqual(getTileOrder(row), ["DISPLAY", "INPUT", "SECURITY", "NETWORK", "TERMINAL"]);

    // Hold then drag TERMINAL left past SECURITY (center 36).
    row.dispatchEvent({ type: "pointerdown", button: 0, pointerId: 2, clientX: 196, clientY: 20, target: terminalTile });
    await new Promise((r) => setTimeout(r, 35));
    assert.equal(terminalTile.classList.contains("is-dragging"), true);
    assert.equal(doc.body.classList.contains("is-reordering-dd-tiles"), true);
    assert.equal(container.children[0].classList.contains("is-reordering"), true);

    winEt.dispatchEvent({ type: "pointermove", pointerId: 2, clientX: 20, clientY: 20 });
    winEt.dispatchEvent({ type: "pointerup", pointerId: 2, clientX: 20, clientY: 20 });

    assert.equal(doc.body.classList.contains("is-reordering-dd-tiles"), false);
    assert.equal(container.children[0].classList.contains("is-reordering"), false);
    assert.deepEqual(getTileOrder(row), ["DISPLAY", "INPUT", "TERMINAL", "SECURITY", "NETWORK"]);
    assert.deepEqual(loadDeviceTileOrder(storage), ["DISPLAY", "INPUT", "TERMINAL", "SECURITY", "NETWORK"]);

    // Trailing click immediately after pointerup is suppressed by capture listener on row.
    const suppressed = row.dispatchEvent({ type: "click", target: terminalTile });
    assert.equal(suppressed.defaultPrevented, true);
    assert.equal(tileClickCount, 0);

    // Later normal click works again.
    nowVal += 400;
    const normal = row.dispatchEvent({ type: "click", target: terminalTile });
    assert.equal(normal.defaultPrevented, false);

    // Dragging then pressing Escape restores pre-drag order without overwriting saved order.
    row.dispatchEvent({ type: "pointerdown", button: 0, pointerId: 3, clientX: 36, clientY: 20, target: terminalTile });
    await new Promise((r) => setTimeout(r, 35));
    winEt.dispatchEvent({ type: "pointermove", pointerId: 3, clientX: 220, clientY: 20 });
    assert.deepEqual(getTileOrder(row), ["DISPLAY", "INPUT", "SECURITY", "NETWORK", "TERMINAL"]);
    doc.dispatchEvent({ type: "keydown", key: "Escape" });
    assert.deepEqual(getTileOrder(row), ["DISPLAY", "INPUT", "TERMINAL", "SECURITY", "NETWORK"]);
    assert.deepEqual(loadDeviceTileOrder(storage), ["DISPLAY", "INPUT", "TERMINAL", "SECURITY", "NETWORK"]);
  } finally {
    globalThis.addEventListener = prevListeners.addEventListener;
    globalThis.removeEventListener = prevListeners.removeEventListener;
  }
});
