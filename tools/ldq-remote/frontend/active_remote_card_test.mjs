import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { createActiveRemoteCardRenderer } = require("./active_remote_card.js");

function createFakeElement(tagName, doc) {
  const classSet = new Set();
  let innerHtmlValue = "";
  const node = {
    tagName: tagName.toUpperCase(),
    ownerDocument: doc,
    parentNode: null,
    children: [],
    dataset: {},
    style: {},
    textContent: "",
    disabled: false,
    title: "",
    type: "",
    _scrollTop: 0,
    get scrollTop() {
      return this._scrollTop;
    },
    set scrollTop(val) {
      this._scrollTop = Number(val) || 0;
    },
    get className() {
      return Array.from(classSet).join(" ");
    },
    set className(val) {
      classSet.clear();
      for (const token of String(val || "").split(/\s+/).filter(Boolean)) {
        classSet.add(token);
      }
    },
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
    get innerHTML() {
      return innerHtmlValue;
    },
    set innerHTML(val) {
      innerHtmlValue = String(val || "");
      if (innerHtmlValue === "") {
        for (const child of Array.from(this.children)) {
          this.removeChild(child);
        }
      }
    },
    appendChild(child) {
      return this.insertBefore(child, null);
    },
    insertBefore(child, refNode) {
      if (child.parentNode) {
        child.parentNode.removeChild(child);
      }
      child.parentNode = this;
      if (!refNode) {
        this.children.push(child);
      } else {
        const idx = this.children.indexOf(refNode);
        if (idx === -1) {
          this.children.push(child);
        } else {
          this.children.splice(idx, 0, child);
        }
      }
      return child;
    },
    removeChild(child) {
      const idx = this.children.indexOf(child);
      if (idx !== -1) {
        this.children.splice(idx, 1);
        child.parentNode = null;
        // Simulate browser resetting scrollTop on detached subtrees.
        resetSubtreeScrollTop(child);
      }
      return child;
    },
    querySelector(selector) {
      if (!selector.startsWith(".")) return null;
      const cls = selector.slice(1);
      for (const child of this.children) {
        if (child.classList.contains(cls)) return child;
        const nested = child.querySelector(selector);
        if (nested) return nested;
      }
      return null;
    },
  };
  return node;
}

function resetSubtreeScrollTop(node) {
  node._scrollTop = 0;
  for (const child of node.children) {
    resetSubtreeScrollTop(child);
  }
}

function createHarness() {
  const byId = new Map();
  const doc = {
    createElement(tag) {
      return createFakeElement(tag, doc);
    },
    getElementById(id) {
      return byId.get(id) || null;
    },
  };

  for (const id of [
    "activeRemoteCard",
    "activeRemoteIcon",
    "activeRemoteSessionList",
    "activeRemoteCountTitle",
    "activeRemoteCountTag",
    "disconnectAllRemoteBtn",
  ]) {
    const el = createFakeElement("div", doc);
    el.id = id;
    byId.set(id, el);
  }

  const expandedActiveRemoteIds = new Set(["host-1"]);
  const switchedCalls = [];
  const toasts = [];
  let latestSessions = [];

  const renderer = createActiveRemoteCardRenderer({
    getDocument: () => doc,
    expandedActiveRemoteIds,
    appApi: () => ({
      FocusRemoteHost: async () => true,
      SwitchRemoteRouteForHost: async (profileId, kind, addr) => {
        switchedCalls.push({ profileId, kind, addr });
        return { sessions: latestSessions };
      },
    }),
    onSnapUpdated: (snap) => {
      renderer.renderActiveRemoteCard(snap.sessions);
    },
    showToast: (msg, isErr = false) => {
      toasts.push({ msg, isErr });
    },
    transportModeLabel: (m) => m || "P2P",
    protocolBadgeLabel: (p) => (p === "DIRECT_STREAM" ? "串流" : "RDP"),
    formatBytesHuman: (b) => `${Number(b || 0)} B`,
    sortRouteCandidatesForDisplay: (cands) => cands.slice(),
    formatRouteAddrForDisplay: (addr) => addr || "",
    controlledStatusSvgIcon: () => "<svg/>",
    onToggleDetails: () => {
      renderer.renderActiveRemoteCard(latestSessions);
    },
  });

  return {
    doc,
    byId,
    expandedActiveRemoteIds,
    switchedCalls,
    toasts,
    render(sessions) {
      latestSessions = sessions;
      renderer.renderActiveRemoteCard(sessions);
    },
  };
}

function makeSession(overrides = {}) {
  return {
    profileId: "host-1",
    profileName: "ldq-arm",
    active: true,
    sessionProtocol: "DIRECT_STREAM",
    transportMode: "AUTO",
    modeLabel: "vLAN v4",
    rttMs: 53.0,
    jitterMs: 0.6,
    lossPercent: 0.0,
    localStreamPort: 49009,
    bytesReceived: 1024,
    bytesSent: 512,
    activeRoute: "overlay",
    activeAddr: "10.1.0.101",
    candidateStats: [
      { kind: "overlay", label: "vLAN v4", addr: "10.1.0.101", reachable: false, rttMs: 0, lossPct: 100 },
      { kind: "overlay", label: "vLAN v4", addr: "10.11.0.101", reachable: true, rttMs: 223, lossPct: 0 },
      { kind: "overlay", label: "vLAN v4", addr: "10.2.0.101", reachable: true, rttMs: 64, lossPct: 0 },
      { kind: "relay", label: "Relay", addr: "1.2.3.4:443", nodeName: "Relay-HK", reachable: true, rttMs: 42, lossPct: 0.5 },
    ],
    ...overrides,
  };
}

test("preserves route-list DOM element, scrollTop, and switch button across polling updates", () => {
  const h = createHarness();
  h.render([makeSession()]);

  const listEl = h.byId.get("activeRemoteSessionList");
  const routeListBefore = listEl.querySelector(".route-list");
  assert.ok(routeListBefore);
  assert.equal(routeListBefore.children.length, 4);

  // User scrolls down the route list.
  routeListBefore.scrollTop = 140;
  const switchBtnBefore = routeListBefore.children[2].children[1].children[1];
  assert.equal(switchBtnBefore.textContent, "切换");

  // Simulate polling refresh 3 seconds later with updated RTT, traffic, and candidate metrics.
  h.render([
    makeSession({
      rttMs: 58.4,
      bytesReceived: 4096,
      candidateStats: [
        { kind: "overlay", label: "vLAN v4", addr: "10.1.0.101", reachable: false, rttMs: 0, lossPct: 100 },
        { kind: "overlay", label: "vLAN v4", addr: "10.11.0.101", reachable: true, rttMs: 210, lossPct: 0 },
        { kind: "overlay", label: "vLAN v4", addr: "10.2.0.101", reachable: true, rttMs: 61, lossPct: 0 },
        { kind: "relay", label: "Relay", addr: "1.2.3.4:443", nodeName: "Relay-HK", reachable: true, rttMs: 39, lossPct: 0.2 },
      ],
    }),
  ]);

  const routeListAfter = listEl.querySelector(".route-list");
  assert.equal(routeListAfter, routeListBefore);
  assert.equal(routeListAfter.scrollTop, 140);
  assert.equal(routeListAfter.children[2].children[1].children[1], switchBtnBefore);
  assert.equal(routeListAfter.children[2].children[1].children[0].textContent, "61ms · 0.0%");
});

test("preserves route-list scrollTop even when session order shifts", () => {
  const h = createHarness();
  h.render([makeSession()]);

  const listEl = h.byId.get("activeRemoteSessionList");
  const routeList = listEl.querySelector(".route-list");
  routeList.scrollTop = 96;

  // Another active session is prepended above host-1, forcing host-1 item to shift index.
  h.render([
    makeSession({ profileId: "host-0", profileName: "other-pc" }),
    makeSession(),
  ]);

  assert.equal(listEl.children.length, 2);
  const host1Item = listEl.children[1];
  const host1RouteList = host1Item.querySelector(".route-list");
  assert.equal(host1RouteList, routeList);
  assert.equal(host1RouteList.scrollTop, 96);
});

test("updates action slot when current route changes and triggers switch with latest candidate", async () => {
  const h = createHarness();
  h.render([makeSession()]);

  const listEl = h.byId.get("activeRemoteSessionList");
  const routeList = listEl.querySelector(".route-list");
  routeList.scrollTop = 88;

  const relayRow = routeList.children[3];
  const swBtn = relayRow.children[1].children[1];
  assert.equal(swBtn.textContent, "切换");

  await swBtn.onclick();
  assert.deepEqual(h.switchedCalls, [
    { profileId: "host-1", kind: "relay", addr: "1.2.3.4:443" },
  ]);
  assert.equal(h.toasts[0].msg, "已切换至 Relay (Relay-HK)");

  // Backend snapshot now marks Relay-HK as activeRoute/activeAddr.
  h.render([
    makeSession({
      activeRoute: "relay",
      activeAddr: "1.2.3.4:443",
    }),
  ]);

  assert.equal(routeList.scrollTop, 88);
  assert.equal(relayRow.children[1].children[1].textContent, "当前");
});

test("collapsing details removes details pane and re-expanding starts fresh", () => {
  const h = createHarness();
  h.render([makeSession()]);

  const listEl = h.byId.get("activeRemoteSessionList");
  const item = listEl.children[0];
  const routeList = item.querySelector(".route-list");
  routeList.scrollTop = 120;

  // Click collapse button.
  const detailsBtn = item.children[0].children[1].children[0];
  assert.equal(detailsBtn.textContent, "收起 ▴");
  detailsBtn.onclick();
  assert.equal(item.querySelector(".route-list"), null);

  // Expand again.
  assert.equal(detailsBtn.textContent, "详情 ▾");
  detailsBtn.onclick();
  const newRouteList = item.querySelector(".route-list");
  assert.ok(newRouteList);
  assert.equal(newRouteList.scrollTop, 0);
});

test("shows disconnectAllRemoteBtn for a single active session and hides it when empty", () => {
  const h = createHarness();
  const btn = h.byId.get("disconnectAllRemoteBtn");
  h.render([makeSession()]);
  assert.equal(btn.classList.contains("hidden"), false);

  h.render([]);
  assert.equal(btn.classList.contains("hidden"), true);
});
