(function (globalScope) {
  const DEVICE_TILE_ORDER_STORAGE_KEY = "ldq_device_tile_order";
  const DEFAULT_HOLD_DELAY_MS = 300;
  const MOVE_CANCEL_THRESHOLD_PX = 6;
  const AUTO_SCROLL_EDGE_PX = 40;
  const AUTO_SCROLL_MAX_STEP_PX = 10;
  const CLICK_SUPPRESS_WINDOW_MS = 250;
  const PAGE_SCROLL_MIN_DURATION_MS = 220;
  const PAGE_SCROLL_MAX_DURATION_MS = 360;

  function easeOutCubic(t) {
    const clamped = Math.min(1, Math.max(0, Number(t) || 0));
    return 1 - Math.pow(1 - clamped, 3);
  }

  function computePageScrollDurationMs(distancePx) {
    const dist = Math.abs(Number(distancePx) || 0);
    return Math.min(
      PAGE_SCROLL_MAX_DURATION_MS,
      Math.max(PAGE_SCROLL_MIN_DURATION_MS, Math.round(dist * 0.9))
    );
  }

  function mergeTileOrder(savedOrder, defaultOrder) {
    const defaults = Array.isArray(defaultOrder)
      ? defaultOrder.map((k) => String(k || "").trim()).filter(Boolean)
      : [];
    const allowed = new Set(defaults);
    const merged = [];
    const seen = new Set();

    if (Array.isArray(savedOrder)) {
      for (const raw of savedOrder) {
        const key = String(raw || "").trim();
        if (!key || !allowed.has(key) || seen.has(key)) continue;
        seen.add(key);
        merged.push(key);
      }
    }
    for (const key of defaults) {
      if (seen.has(key)) continue;
      seen.add(key);
      merged.push(key);
    }
    return merged;
  }

  function loadDeviceTileOrder(storage = globalScope.localStorage) {
    if (!storage || typeof storage.getItem !== "function") return [];
    try {
      const raw = storage.getItem(DEVICE_TILE_ORDER_STORAGE_KEY);
      if (!raw) return [];
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? parsed.filter((item) => typeof item === "string" && item.trim()) : [];
    } catch (_) {
      return [];
    }
  }

  function saveDeviceTileOrder(order, storage = globalScope.localStorage) {
    if (!storage || typeof storage.setItem !== "function" || !Array.isArray(order)) return false;
    try {
      storage.setItem(DEVICE_TILE_ORDER_STORAGE_KEY, JSON.stringify(order));
      return true;
    } catch (_) {
      return false;
    }
  }

  function getTileElements(row) {
    return Array.from(row?.children || []).filter((el) => el?.classList?.contains("dd-tile"));
  }

  function getVisibleTileElements(row) {
    return getTileElements(row).filter((el) => !el.classList.contains("hidden"));
  }

  function getTileOrder(row) {
    return getTileElements(row)
      .map((el) => String(el.dataset?.tile || "").trim())
      .filter(Boolean);
  }

  function applyTileOrder(row, savedOrder) {
    const tiles = getTileElements(row);
    if (tiles.length === 0) return [];
    const byKey = new Map();
    const defaultOrder = [];
    for (const tile of tiles) {
      const key = String(tile.dataset?.tile || "").trim();
      if (!key || byKey.has(key)) continue;
      byKey.set(key, tile);
      defaultOrder.push(key);
    }
    const merged = mergeTileOrder(savedOrder, defaultOrder);
    for (const key of merged) {
      const el = byKey.get(key);
      if (el) row.appendChild(el);
    }
    return merged;
  }

  function getVisibleTileWidth(row) {
    const visible = getVisibleTileElements(row);
    for (const tile of visible) {
      const width = Number(tile.offsetWidth) || 0;
      if (width > 0) return width;
    }
    return 0;
  }

  function computeHorizontalSwapStep(rects, currentIndex, pointerX) {
    if (!Array.isArray(rects) || currentIndex < 0 || currentIndex >= rects.length) return null;
    if (!Number.isFinite(pointerX)) return null;

    let targetBefore = -1;
    for (let i = currentIndex - 1; i >= 0; i -= 1) {
      const r = rects[i];
      if (!r || !Number.isFinite(r.left) || !Number.isFinite(r.width)) break;
      if (pointerX < r.left + r.width * 0.5) {
        targetBefore = i;
      } else {
        break;
      }
    }
    if (targetBefore >= 0) {
      return { targetIndex: targetBefore, position: "before" };
    }

    let targetAfter = -1;
    for (let i = currentIndex + 1; i < rects.length; i += 1) {
      const r = rects[i];
      if (!r || !Number.isFinite(r.left) || !Number.isFinite(r.width)) break;
      if (pointerX > r.left + r.width * 0.5) {
        targetAfter = i;
      } else {
        break;
      }
    }
    if (targetAfter >= 0) {
      return { targetIndex: targetAfter, position: "after" };
    }

    return null;
  }

  function computeAutoScrollDelta(pointerX, rowLeft, rowRight) {
    if (!Number.isFinite(pointerX) || !Number.isFinite(rowLeft) || !Number.isFinite(rowRight)) return 0;
    if (rowRight <= rowLeft) return 0;
    if (pointerX < rowLeft + AUTO_SCROLL_EDGE_PX) {
      const ratio = Math.min(1, Math.max(0, (rowLeft + AUTO_SCROLL_EDGE_PX - pointerX) / AUTO_SCROLL_EDGE_PX));
      return -Math.max(2, Math.round(ratio * AUTO_SCROLL_MAX_STEP_PX));
    }
    if (pointerX > rowRight - AUTO_SCROLL_EDGE_PX) {
      const ratio = Math.min(1, Math.max(0, (pointerX - (rowRight - AUTO_SCROLL_EDGE_PX)) / AUTO_SCROLL_EDGE_PX));
      return Math.max(2, Math.round(ratio * AUTO_SCROLL_MAX_STEP_PX));
    }
    return 0;
  }

  function wireDeviceTileScroll(row, options = {}) {
    if (!row) return;
    const storage = options.storage !== undefined ? options.storage : globalScope.localStorage;
    const holdDelayMs = Number.isFinite(options.holdDelayMs) ? options.holdDelayMs : DEFAULT_HOLD_DELAY_MS;
    const canReorder = typeof options.canReorder === "function" ? options.canReorder : () => true;
    const nowFn = typeof options.now === "function" ? options.now : () => Date.now();
    const requestFrame = typeof options.requestAnimationFrame === "function"
      ? options.requestAnimationFrame
      : (cb) => (typeof globalScope.requestAnimationFrame === "function"
        ? globalScope.requestAnimationFrame(cb)
        : setTimeout(cb, 16));
    const cancelFrame = typeof options.cancelAnimationFrame === "function"
      ? options.cancelAnimationFrame
      : (id) => (typeof globalScope.cancelAnimationFrame === "function"
        ? globalScope.cancelAnimationFrame(id)
        : clearTimeout(id));

    const savedOrder = loadDeviceTileOrder(storage);
    if (savedOrder.length > 0) {
      applyTileOrder(row, savedOrder);
    }

    const doc = row.ownerDocument || globalScope.document;
    const strip = doc.createElement("div");
    strip.className = "dd-tiles-strip";
    row.before(strip);
    strip.appendChild(row);

    let scrollAnim = null;

    function cancelScrollAnimation() {
      if (!scrollAnim) return;
      if (scrollAnim.rafId !== null) {
        cancelFrame(scrollAnim.rafId);
        scrollAnim.rafId = null;
      }
      scrollAnim = null;
    }

    function animateScrollTo(targetScrollLeft) {
      const maxScroll = Math.max(0, row.scrollWidth - row.clientWidth);
      const clampedTarget = Math.max(0, Math.min(maxScroll, targetScrollLeft));
      const startScrollLeft = Number(row.scrollLeft) || 0;
      const distance = clampedTarget - startScrollLeft;
      cancelScrollAnimation();
      if (Math.abs(distance) <= 0.5) {
        row.scrollLeft = clampedTarget;
        syncArrows();
        return;
      }

      const durationMs = computePageScrollDurationMs(distance);
      const state = {
        startScrollLeft,
        targetScrollLeft: clampedTarget,
        lastAppliedScrollLeft: startScrollLeft,
        startTime: nowFn(),
        durationMs,
        rafId: null,
      };
      scrollAnim = state;

      const step = () => {
        if (scrollAnim !== state) return;
        state.rafId = null;
        // Abort cleanly if external code (e.g. reopening modal scrollTo(0, 0)) moved scrollLeft.
        if (Math.abs((Number(row.scrollLeft) || 0) - state.lastAppliedScrollLeft) > 2) {
          scrollAnim = null;
          syncArrows();
          return;
        }
        const elapsed = Math.max(0, nowFn() - state.startTime);
        const progress = state.durationMs > 0 ? Math.min(1, elapsed / state.durationMs) : 1;
        const nextScrollLeft = progress >= 1
          ? state.targetScrollLeft
          : state.startScrollLeft + distance * easeOutCubic(progress);
        row.scrollLeft = nextScrollLeft;
        state.lastAppliedScrollLeft = Number(row.scrollLeft) || nextScrollLeft;
        syncArrows();
        if (progress >= 1) {
          scrollAnim = null;
          return;
        }
        state.rafId = requestFrame(step);
      };
      state.rafId = requestFrame(step);
    }

    function makeArrow(direction, label) {
      const btn = doc.createElement("button");
      btn.type = "button";
      btn.className = "dd-tiles-arrow hidden";
      btn.title = label;
      btn.setAttribute("aria-label", label);
      btn.setAttribute("aria-controls", row.id);
      btn.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="9 18 15 12 9 6"></polyline></svg>';
      btn.addEventListener("click", () => {
        // Overlap one visible tile so a partially visible action isn't skipped on narrow screens
        // or when headless hosts hide the leading DISPLAY/INPUT tiles.
        const tileWidth = getVisibleTileWidth(row);
        const page = Math.max(1, row.clientWidth - 2 * btn.offsetWidth - tileWidth);
        const baseScroll = scrollAnim ? scrollAnim.targetScrollLeft : (Number(row.scrollLeft) || 0);
        animateScrollTo(baseScroll + direction * page);
      });
      return btn;
    }

    const prev = makeArrow(-1, "向左查看更多操作");
    const next = makeArrow(1, "向右查看更多操作");
    strip.prepend(prev);
    strip.appendChild(next);

    function syncArrows() {
      // Fractional display scaling can leave a one-pixel difference at the edge.
      const atStart = row.scrollLeft <= 1;
      const atEnd = row.scrollWidth - row.clientWidth - row.scrollLeft <= 1;
      const focused = doc.activeElement;
      prev.classList.toggle("hidden", atStart);
      next.classList.toggle("hidden", atEnd);
      if (focused === next && atEnd && !atStart) prev.focus({ preventScroll: true });
      if (focused === prev && atStart && !atEnd) next.focus({ preventScroll: true });
    }

    let dragState = null;
    let suppressClickUntil = 0;

    function applyDragTransform(state) {
      const dx = state.lastClientX - state.anchorX;
      state.tile.style.transform = `translateX(${dx}px) scale(1.03)`;
    }

    function maybeSwap(state) {
      const visible = getVisibleTileElements(row);
      const myIdx = visible.indexOf(state.tile);
      if (myIdx < 0 || visible.length <= 1) return;
      const rects = visible.map((el) => {
        const r = el.getBoundingClientRect();
        return { left: r.left, width: r.width };
      });
      const step = computeHorizontalSwapStep(rects, myIdx, state.lastClientX);
      if (!step) return;
      const refTile = visible[step.targetIndex];
      if (!refTile) return;
      const oldLeft = state.tile.getBoundingClientRect().left;
      if (step.position === "before") {
        row.insertBefore(state.tile, refTile);
      } else {
        row.insertBefore(state.tile, refTile.nextSibling);
      }
      const newLeft = state.tile.getBoundingClientRect().left;
      state.anchorX += newLeft - oldLeft;
      applyDragTransform(state);
    }

    function stopAutoScroll(state) {
      if (state && state.autoScrollRafId !== null) {
        cancelFrame(state.autoScrollRafId);
        state.autoScrollRafId = null;
      }
    }

    function scheduleAutoScroll(state) {
      if (state.autoScrollRafId !== null || !state.dragging) return;
      const tick = () => {
        if (dragState !== state || !state.dragging) return;
        state.autoScrollRafId = null;
        if (row.scrollWidth > row.clientWidth) {
          const rowRect = row.getBoundingClientRect();
          const delta = computeAutoScrollDelta(state.lastClientX, rowRect.left, rowRect.right);
          if (delta !== 0) {
            const maxScroll = Math.max(0, row.scrollWidth - row.clientWidth);
            const nextScroll = Math.max(0, Math.min(maxScroll, row.scrollLeft + delta));
            if (nextScroll !== row.scrollLeft) {
              const oldLeft = state.tile.getBoundingClientRect().left;
              row.scrollLeft = nextScroll;
              const newLeft = state.tile.getBoundingClientRect().left;
              state.anchorX += newLeft - oldLeft;
              applyDragTransform(state);
              maybeSwap(state);
            }
          }
        }
        if (dragState === state && state.dragging) {
          scheduleAutoScroll(state);
        }
      };
      state.autoScrollRafId = requestFrame(tick);
    }

    function startDragging(state) {
      if (dragState !== state || state.dragging) return;
      if (!canReorder() || getVisibleTileElements(row).length <= 1) {
        endDrag(false);
        return;
      }
      cancelScrollAnimation();
      state.dragging = true;
      state.holdTimer = null;
      state.anchorX = state.lastClientX;
      state.tile.classList.add("is-dragging");
      strip.classList.add("is-reordering");
      row.classList.add("is-reordering");
      doc.body?.classList?.add("is-reordering-dd-tiles");
      try { globalScope.getSelection?.()?.removeAllRanges?.(); } catch (_) {}
      try { state.tile.setPointerCapture?.(state.pointerId); } catch (_) {}
      applyDragTransform(state);
      scheduleAutoScroll(state);
    }

    function restoreInitialOrder(state) {
      if (!Array.isArray(state.initialNodes)) return;
      for (const node of state.initialNodes) {
        if (node && node.parentNode === row) {
          row.appendChild(node);
        }
      }
    }

    function endDrag(restoreOrder) {
      const state = dragState;
      if (!state) return;
      dragState = null;

      if (state.holdTimer !== null) {
        clearTimeout(state.holdTimer);
        state.holdTimer = null;
      }
      stopAutoScroll(state);

      globalScope.removeEventListener?.("pointermove", state.onMove);
      globalScope.removeEventListener?.("pointerup", state.onUp);
      globalScope.removeEventListener?.("pointercancel", state.onCancel);
      globalScope.removeEventListener?.("blur", state.onWindowBlur);
      doc.removeEventListener?.("keydown", state.onKeyDown, true);
      doc.removeEventListener?.("selectstart", state.onSelectStart);
      doc.removeEventListener?.("contextmenu", state.onContextMenu, true);

      if (!state.dragging) return;

      suppressClickUntil = nowFn() + CLICK_SUPPRESS_WINDOW_MS;
      state.tile.classList.remove("is-dragging");
      state.tile.style.transform = "";
      strip.classList.remove("is-reordering");
      row.classList.remove("is-reordering");
      doc.body?.classList?.remove("is-reordering-dd-tiles");
      try { state.tile.releasePointerCapture?.(state.pointerId); } catch (_) {}

      if (restoreOrder) {
        restoreInitialOrder(state);
        syncArrows();
        return;
      }

      const nextOrder = getTileOrder(row);
      const changed =
        nextOrder.length === state.initialOrder.length &&
        nextOrder.some((key, idx) => key !== state.initialOrder[idx]);
      if (changed) {
        saveDeviceTileOrder(nextOrder, storage);
      }
      syncArrows();
    }

    row.addEventListener(
      "click",
      (ev) => {
        if (suppressClickUntil > nowFn()) {
          suppressClickUntil = 0;
          ev.preventDefault();
          ev.stopPropagation();
        }
      },
      true
    );

    row.addEventListener("pointerdown", (ev) => {
      cancelScrollAnimation();
      if (ev.button !== 0 || dragState || !canReorder()) return;
      const tile = ev.target?.closest?.(".dd-tile");
      if (!tile || tile.parentNode !== row || tile.classList.contains("hidden") || tile.disabled) return;
      if (getVisibleTileElements(row).length <= 1) return;

      const state = {
        tile,
        pointerId: ev.pointerId,
        startX: ev.clientX,
        startY: ev.clientY,
        lastClientX: ev.clientX,
        anchorX: ev.clientX,
        dragging: false,
        holdTimer: null,
        autoScrollRafId: null,
        initialOrder: getTileOrder(row),
        initialNodes: getTileElements(row),
        onMove: null,
        onUp: null,
        onCancel: null,
        onWindowBlur: null,
        onKeyDown: null,
        onSelectStart: null,
        onContextMenu: null,
      };

      state.onMove = (mev) => {
        if (dragState !== state || mev.pointerId !== state.pointerId) return;
        state.lastClientX = mev.clientX;
        if (!state.dragging) {
          const dist = Math.hypot(mev.clientX - state.startX, mev.clientY - state.startY);
          if (dist > MOVE_CANCEL_THRESHOLD_PX) {
            endDrag(false);
          }
          return;
        }
        mev.preventDefault();
        applyDragTransform(state);
        maybeSwap(state);
      };

      state.onUp = (uev) => {
        if (dragState !== state || uev.pointerId !== state.pointerId) return;
        endDrag(false);
      };

      state.onCancel = (cev) => {
        if (dragState !== state || cev.pointerId !== state.pointerId) return;
        endDrag(true);
      };

      state.onWindowBlur = () => {
        if (dragState === state) endDrag(true);
      };

      state.onKeyDown = (kev) => {
        if (dragState !== state) return;
        if (kev.key === "Escape") {
          kev.preventDefault();
          kev.stopPropagation();
          endDrag(true);
        }
      };

      state.onSelectStart = (sev) => {
        if (dragState === state && state.dragging) {
          sev.preventDefault();
        }
      };

      state.onContextMenu = (mev) => {
        if (dragState === state && state.dragging) {
          mev.preventDefault();
        }
      };

      dragState = state;
      globalScope.addEventListener?.("pointermove", state.onMove, { passive: false });
      globalScope.addEventListener?.("pointerup", state.onUp);
      globalScope.addEventListener?.("pointercancel", state.onCancel);
      globalScope.addEventListener?.("blur", state.onWindowBlur);
      doc.addEventListener?.("keydown", state.onKeyDown, true);
      doc.addEventListener?.("selectstart", state.onSelectStart);
      doc.addEventListener?.("contextmenu", state.onContextMenu, true);

      state.holdTimer = setTimeout(() => {
        startDragging(state);
      }, holdDelayMs);
    });

    row.addEventListener("scroll", syncArrows, { passive: true });
    row.addEventListener("focusin", (ev) => {
      if (dragState?.dragging) return;
      if (ev.target?.matches?.(".dd-tile:focus-visible")) {
        ev.target.scrollIntoView({ block: "nearest", inline: "nearest" });
      }
    });

    if (typeof globalScope.ResizeObserver === "function") {
      const observer = new globalScope.ResizeObserver(syncArrows);
      observer.observe(row);
      for (const tile of row.children) observer.observe(tile);
    }

    strip.addEventListener(
      "wheel",
      (ev) => {
        if (dragState?.dragging) return;
        if (row.scrollWidth <= row.clientWidth) return;
        const delta = Math.abs(ev.deltaY) >= Math.abs(ev.deltaX) ? ev.deltaY : ev.deltaX;
        if (delta !== 0) {
          cancelScrollAnimation();
          ev.preventDefault();
          row.scrollLeft += delta;
        }
      },
      { passive: false }
    );

    syncArrows();
  }

  const exported = {
    DEVICE_TILE_ORDER_STORAGE_KEY,
    DEFAULT_HOLD_DELAY_MS,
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
  };

  globalScope.LdqDeviceTiles = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
