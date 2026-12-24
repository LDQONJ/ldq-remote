(function (globalScope) {
  const BUILTIN_LOGO_ID = "builtin-logo";
  const BUILTIN_CANVAS_W = 1920;
  const BUILTIN_CANVAS_H = 1080;

  // docs/logo.svg with the outer 2px black stroke removed.
  const PRIVACY_LOGO_SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100" aria-hidden="true">
  <path d="M50,0 C10,0 0,10 0,50 0,90 10,100 50,100 90,100 100,90 100,50 100,10 90,0 50,0 Z" fill="#FFFFFF" />
  <g transform="translate(50 50) scale(1.3889) translate(-54 -54)">
    <path fill="#0078FF" fill-rule="evenodd" d="M35.57,31.56H72.43A5.85,5.85 0,0 1,78.28 37.41V63.25A5.85,5.85 0,0 1,72.43 69.10H35.57A5.85,5.85 0,0 1,29.72 63.25V37.41A5.85,5.85 0,0 1,35.57 31.56ZM35.84,35.78A1.90,1.90 0,0 0,33.94 37.68V62.98A1.90,1.90 0,0 0,35.84 64.88H72.16A1.90,1.90 0,0 0,74.06 62.98V37.68A1.90,1.90 0,0 0,72.16 35.78Z" />
    <path fill="#0078FF" d="M48.56,68.96V69.84C48.56,71.88 46.86,72.90 44.82,72.90H43.87A1.77,1.77 0,0 0,43.87 76.44H64.13A1.77,1.77 0,0 0,64.13 72.90H63.18C61.14,72.90 59.44,71.88 59.44,69.84V68.96Z" />
    <path fill="#0078FF" d="M48.36,43.32A2.11,2.11 0,0 1,52.58 43.32V54.82A0.40,0.40 0,0 0,52.98 55.22H57.54A2.11,2.11 0,0 1,57.54 59.44H49.58A1.22,1.22 0,0 1,48.36 58.22Z" />
  </g>
</svg>`;

  const FIT_LABELS = {
    contain: "等比适应",
    cover: "放大铺满",
    center: "原始居中",
    stretch: "拉伸铺满",
  };

  function clampCoverOffset(val) {
    const n = Number(val);
    if (!Number.isFinite(n)) return 0.5;
    if (n < 0) return 0;
    if (n > 1) return 1;
    return n;
  }

  function findDisplayConfigEntry(displayConfigs, displayId) {
    if (!displayConfigs || typeof displayConfigs !== "object" || !displayId) return null;
    const target = String(displayId).trim().toLowerCase();
    if (!target) return null;
    for (const [k, v] of Object.entries(displayConfigs)) {
      if (String(k).trim().toLowerCase() === target && v && typeof v === "object") {
        return { key: k, value: v };
      }
    }
    return null;
  }

  function getDisplayFitConfig(view, displayId) {
    const found = findDisplayConfigEntry(view?.displayConfigs, displayId);
    const selectedId = String(found?.value?.selectedId || view?.selectedId || BUILTIN_LOGO_ID).trim() || BUILTIN_LOGO_ID;
    const fitMode = String(found?.value?.fitMode || view?.fitMode || "contain").toLowerCase();
    const coverOffsetX = clampCoverOffset(found?.value?.coverOffsetX);
    const coverOffsetY = clampCoverOffset(found?.value?.coverOffsetY);
    return { selectedId, fitMode, coverOffsetX, coverOffsetY };
  }

  function computeCoverOffsetAfterDrag(startOffsetX, startOffsetY, deltaX, deltaY, overflowX, overflowY) {
    const ox = Math.max(0, Number(overflowX) || 0);
    const oy = Math.max(0, Number(overflowY) || 0);
    const baseX = clampCoverOffset(startOffsetX);
    const baseY = clampCoverOffset(startOffsetY);
    return {
      coverOffsetX: ox > 0 ? clampCoverOffset(baseX - (Number(deltaX) || 0) / ox) : 0.5,
      coverOffsetY: oy > 0 ? clampCoverOffset(baseY - (Number(deltaY) || 0) / oy) : 0.5,
    };
  }

  function computeFitRect(dstW, dstH, srcW, srcH, fitMode, coverOffsetX = 0.5, coverOffsetY = 0.5) {
    const dw = Math.max(1, Number(dstW) || 1);
    const dh = Math.max(1, Number(dstH) || 1);
    const sw = Math.max(1, Number(srcW) || BUILTIN_CANVAS_W);
    const sh = Math.max(1, Number(srcH) || BUILTIN_CANVAS_H);
    const fit = String(fitMode || "contain").toLowerCase();

    if (fit === "stretch") {
      return { x: 0, y: 0, width: dw, height: dh };
    }
    if (fit === "center") {
      return { x: (dw - sw) / 2, y: (dh - sh) / 2, width: sw, height: sh };
    }
    const scale = fit === "cover"
      ? Math.max(dw / sw, dh / sh)
      : Math.min(dw / sw, dh / sh);
    const w = sw * scale;
    const h = sh * scale;
    if (fit === "cover") {
      const ox = Math.max(0, w - dw);
      const oy = Math.max(0, h - dh);
      const rx = clampCoverOffset(coverOffsetX);
      const ry = clampCoverOffset(coverOffsetY);
      return {
        x: ox > 0 && rx > 0 ? -ox * rx : 0,
        y: oy > 0 && ry > 0 ? -oy * ry : 0,
        width: w,
        height: h,
      };
    }
    return { x: (dw - w) / 2, y: (dh - h) / 2, width: w, height: h };
  }

  function computeBuiltinLogoLayout(dispW, dispH, scalePercent) {
    const dw = Math.max(1, Number(dispW) || 1920);
    const dh = Math.max(1, Number(dispH) || 1080);
    const rawScale = Number(scalePercent);
    const dpiScale = Math.min(4, Math.max(1, (Number.isFinite(rawScale) && rawScale > 0 ? rawScale : 100) / 100));
    const baseLogo = 120 * dpiScale;
    const maxLogo = Math.min(dw, dh) * 0.34;
    const logoSize = Math.max(32, Math.min(baseLogo, maxLogo));
    const ratio = logoSize / 120;
    const gap = 24 * ratio;
    const fontPx = 27 * ratio;
    const groupH = logoSize + gap + fontPx * 1.25;
    const topY = Math.max(0, (dh - groupH) * 0.48);
    return {
      logoSize,
      logoX: (dw - logoSize) / 2,
      logoY: topY,
      gap,
      fontPx,
      textY: topY + logoSize + gap,
    };
  }

  function getOffModeLabel(view) {
    return view?.supportsDisplayOff === false ? "黑屏遮罩" : "关闭物理屏";
  }

  function resolveImageName(view, selectedId) {
    if (selectedId && selectedId !== BUILTIN_LOGO_ID) {
      const found = (view?.customImages || []).find((i) => i.id === selectedId);
      if (found && found.name) {
        return found.name;
      }
    }
    return "黑屏 Logo";
  }

  function formatPrivacySummary(view) {
    if (!view) return "黑屏 Logo · 等比适应";
    if (view.mode === "off") {
      return getOffModeLabel(view);
    }
    const displays = Array.isArray(view.displays) ? view.displays : [];
    if (displays.length > 1) {
      const cfgs = displays.map((d) => getDisplayFitConfig(view, d.id));
      const selIds = new Set(cfgs.map((c) => c.selectedId));
      const modes = new Set(cfgs.map((c) => c.fitMode));
      if (selIds.size > 1) {
        return "按屏设置";
      }
      const itemName = resolveImageName(view, [...selIds][0]);
      if (modes.size > 1) {
        return `${itemName} · 按屏设置`;
      }
      return `${itemName} · ${FIT_LABELS[[...modes][0]] || "等比适应"}`;
    }
    const cfg = displays.length === 1
      ? getDisplayFitConfig(view, displays[0].id)
      : { selectedId: view.selectedId || BUILTIN_LOGO_ID, fitMode: view.fitMode || "contain" };
    return `${resolveImageName(view, cfg.selectedId)} · ${FIT_LABELS[cfg.fitMode] || "等比适应"}`;
  }

  function computePreviewFrameStyle(dispW, dispH, boxMaxW, boxMaxH) {
    const w = Math.max(1, Number(dispW) || 1920);
    const h = Math.max(1, Number(dispH) || 1080);
    const scale = Math.min(boxMaxW / w, boxMaxH / h);
    return {
      width: Math.max(48, Math.round(w * scale)),
      height: Math.max(48, Math.round(h * scale)),
    };
  }

  function buildBuiltinLogoMarkup(compact) {
    const cls = compact ? "priv-builtin-canvas is-compact" : "priv-builtin-canvas";
    return `<div class="${cls}">
      <div class="priv-builtin-logo">${PRIVACY_LOGO_SVG}</div>
      <div class="priv-builtin-label">LDQ远程接管中</div>
    </div>`;
  }

  function installPrivacySettingsController(deps) {
    const { appApi, showToast, modalBackdrop } = deps || {};
    let currentView = null;
    let selectedDisplayId = "";
    let loadedOnce = false;
    let busy = false;
    let naturalDimCache = new Map();
    let dragState = null;
    let pendingDeleteId = "";

    const modalEl = document.getElementById("privacyScreensaverModal");
    const deleteConfirmModalEl = document.getElementById("privacyDeleteConfirmModal");
    const deleteConfirmDescEl = document.getElementById("privacyDeleteConfirmDesc");
    const deleteCancelBtn = document.getElementById("privacyDeleteCancelBtn");
    const deleteConfirmBtn = document.getElementById("privacyDeleteConfirmBtn");
    const rowEl = document.getElementById("hostPrivacyRow");
    const modeSegEl = document.getElementById("privacyModeSegmented");
    const summaryEl = document.getElementById("privacyScreensaverSummary");
    const openBtn = document.getElementById("openPrivacyScreensaverBtn");
    const closeBtn = document.getElementById("privacyModalCloseBtn");
    const doneBtn = document.getElementById("privacyModalDoneBtn");
    const displayStripEl = document.getElementById("privacyDisplayStrip");
    const previewMonitorEl = document.getElementById("privacyPreviewMonitor");
    const previewScreenEl = document.getElementById("privacyPreviewScreen");
    const previewMetaEl = document.getElementById("privacyPreviewMeta");
    const fitSegEl = document.getElementById("privacyFitSegmented");
    const galleryEl = document.getElementById("privacyGalleryGrid");
    const modeBannerEl = document.getElementById("privacyModeNotice");
    const modeBannerBtn = document.getElementById("privacyEnableScreensaverBtn");

    function getSelectedDisplay() {
      const list = Array.isArray(currentView?.displays) ? currentView.displays : [];
      if (list.length === 0) {
        return { id: "fallback", name: "默认显示器", width: 1920, height: 1080, isPrimary: true, scalePercent: 100 };
      }
      const found = list.find((d) => d.id === selectedDisplayId);
      if (found) return found;
      const primary = list.find((d) => d.isPrimary) || list[0];
      selectedDisplayId = primary.id;
      return primary;
    }

    function getSelectedImageItem(selectedId) {
      const selId = selectedId || currentView?.selectedId || BUILTIN_LOGO_ID;
      if (selId === BUILTIN_LOGO_ID) return null;
      return (currentView?.customImages || []).find((i) => i.id === selId) || null;
    }

    function renderSettingsRow() {
      if (!currentView || !rowEl) return;
      if (modeSegEl) {
        modeSegEl.classList.remove("hidden");
        const offBtn = modeSegEl.querySelector('[data-privacy-mode="off"]');
        if (offBtn) offBtn.textContent = getOffModeLabel(currentView);
        modeSegEl.querySelectorAll("[data-privacy-mode]").forEach((btn) => {
          const active = btn.dataset.privacyMode === currentView.mode;
          btn.classList.toggle("active", active);
          btn.setAttribute("aria-checked", active ? "true" : "false");
        });
      }
      if (summaryEl) {
        summaryEl.textContent = formatPrivacySummary(currentView);
      }
    }

    function renderDisplayStrip() {
      if (!displayStripEl) return;
      const list = Array.isArray(currentView?.displays) ? currentView.displays : [];
      const activeDisp = getSelectedDisplay();
      displayStripEl.innerHTML = "";
      if (list.length === 0) {
        const empty = document.createElement("div");
        empty.className = "muted";
        empty.textContent = "未检测到活跃物理显示器（按 1920×1080 预览）";
        displayStripEl.appendChild(empty);
        return;
      }
      for (const d of list) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "priv-display-chip" + (d.id === activeDisp.id ? " active" : "");
        const title = document.createElement("span");
        title.className = "priv-display-chip-name";
        title.textContent = d.name || "显示器";
        const meta = document.createElement("span");
        meta.className = "priv-display-chip-meta mono-small";
        const tags = [`${d.width}×${d.height}`];
        if (d.scalePercent && d.scalePercent !== 100) tags.push(`${d.scalePercent}%`);
        if (d.isPrimary) tags.push("主屏");
        meta.textContent = tags.join(" · ");
        btn.appendChild(title);
        btn.appendChild(meta);
        btn.addEventListener("click", () => {
          selectedDisplayId = d.id;
          renderDisplayStrip();
          renderFitSegmented();
          renderGallery();
          renderPreview();
        });
        displayStripEl.appendChild(btn);
      }
    }

    function applyLocalDisplayConfig(displayId, patch) {
      if (!currentView || !displayId || displayId === "fallback") return;
      if (!currentView.displayConfigs || typeof currentView.displayConfigs !== "object") {
        currentView.displayConfigs = {};
      }
      const existing = findDisplayConfigEntry(currentView.displayConfigs, displayId);
      const key = existing?.key || displayId;
      const base = getDisplayFitConfig(currentView, displayId);
      currentView.displayConfigs[key] = {
        selectedId: patch.selectedId ?? base.selectedId,
        fitMode: patch.fitMode ?? base.fitMode,
        coverOffsetX: clampCoverOffset(patch.coverOffsetX ?? base.coverOffsetX),
        coverOffsetY: clampCoverOffset(patch.coverOffsetY ?? base.coverOffsetY),
      };
    }

    function renderPreview() {
      if (!previewScreenEl || !previewMonitorEl) return;
      const disp = getSelectedDisplay();
      const stageW = Math.min(440, Math.max(240, (previewMonitorEl.parentElement?.clientWidth || 500) - 48));
      const stageH = 180;
      const frame = computePreviewFrameStyle(disp.width, disp.height, stageW, stageH);
      previewScreenEl.style.width = `${frame.width}px`;
      previewScreenEl.style.height = `${frame.height}px`;
      previewScreenEl.innerHTML = "";
      previewScreenEl.classList.remove("is-draggable", "is-dragging");

      const dispCfg = getDisplayFitConfig(currentView, disp.id);
      const fit = dispCfg.fitMode;
      const custom = getSelectedImageItem(dispCfg.selectedId);
      let srcW = BUILTIN_CANVAS_W;
      let srcH = BUILTIN_CANVAS_H;
      if (custom) {
        const cached = naturalDimCache.get(custom.id);
        srcW = (cached?.w || custom.width || disp.width || 1920);
        srcH = (cached?.h || custom.height || disp.height || 1080);
      }
      let canPanCover = false;
      if (custom) {
        const rect = computeFitRect(disp.width, disp.height, srcW, srcH, fit, dispCfg.coverOffsetX, dispCfg.coverOffsetY);
        const frameRect = computeFitRect(frame.width, frame.height, srcW, srcH, fit, dispCfg.coverOffsetX, dispCfg.coverOffsetY);
        const overflowFrameX = Math.max(0, frameRect.width - frame.width);
        const overflowFrameY = Math.max(0, frameRect.height - frame.height);
        canPanCover = fit === "cover" && (overflowFrameX > 0.5 || overflowFrameY > 0.5);

        const inner = document.createElement("div");
        inner.className = "priv-preview-layer";
        inner.style.left = `${(rect.x / disp.width) * 100}%`;
        inner.style.top = `${(rect.y / disp.height) * 100}%`;
        inner.style.width = `${(rect.width / disp.width) * 100}%`;
        inner.style.height = `${(rect.height / disp.height) * 100}%`;

        const img = document.createElement("img");
        img.src = custom.previewUrl;
        img.alt = custom.name || "隐私屏保预览";
        img.draggable = false;
        img.style.width = "100%";
        img.style.height = "100%";
        img.style.display = "block";
        img.style.objectFit = "fill";
        img.addEventListener("load", () => {
          if (img.naturalWidth > 0 && img.naturalHeight > 0 && !naturalDimCache.has(custom.id)) {
            naturalDimCache.set(custom.id, { w: img.naturalWidth, h: img.naturalHeight });
            if (!dragState) {
              renderPreview();
            }
          }
        });
        inner.appendChild(img);
        previewScreenEl.appendChild(inner);

        if (canPanCover) {
          previewScreenEl.classList.add("is-draggable");
          previewScreenEl.title = "拖动调整位置，双击居中";
          const hint = document.createElement("div");
          hint.className = "priv-preview-drag-hint";
          hint.textContent = "拖动调整位置";
          previewScreenEl.appendChild(hint);

          inner.addEventListener("pointerdown", (ev) => {
            if (ev.button !== 0 || busy) return;
            ev.preventDefault();
            const startCfg = getDisplayFitConfig(currentView, disp.id);
            dragState = {
              pointerId: ev.pointerId,
              displayId: disp.id,
              layerEl: inner,
              frameW: frame.width,
              frameH: frame.height,
              srcW,
              srcH,
              overflowX: overflowFrameX,
              overflowY: overflowFrameY,
              startClientX: ev.clientX,
              startClientY: ev.clientY,
              startOffsetX: startCfg.coverOffsetX,
              startOffsetY: startCfg.coverOffsetY,
              curOffsetX: startCfg.coverOffsetX,
              curOffsetY: startCfg.coverOffsetY,
            };
            previewScreenEl.classList.add("is-dragging");
            try {
              inner.setPointerCapture(ev.pointerId);
            } catch {}
          });

          inner.addEventListener("pointermove", (ev) => {
            if (!dragState || dragState.pointerId !== ev.pointerId) return;
            const next = computeCoverOffsetAfterDrag(
              dragState.startOffsetX,
              dragState.startOffsetY,
              ev.clientX - dragState.startClientX,
              ev.clientY - dragState.startClientY,
              dragState.overflowX,
              dragState.overflowY
            );
            dragState.curOffsetX = next.coverOffsetX;
            dragState.curOffsetY = next.coverOffsetY;
            const movedRect = computeFitRect(
              disp.width,
              disp.height,
              dragState.srcW,
              dragState.srcH,
              "cover",
              next.coverOffsetX,
              next.coverOffsetY
            );
            dragState.layerEl.style.left = `${(movedRect.x / disp.width) * 100}%`;
            dragState.layerEl.style.top = `${(movedRect.y / disp.height) * 100}%`;
          });

          const finishDrag = (ev) => {
            if (!dragState || dragState.pointerId !== ev.pointerId) return;
            const finished = dragState;
            dragState = null;
            previewScreenEl.classList.remove("is-dragging");
            try {
              finished.layerEl.releasePointerCapture(ev.pointerId);
            } catch {}
            const changed =
              Math.abs(finished.curOffsetX - finished.startOffsetX) > 1e-4 ||
              Math.abs(finished.curOffsetY - finished.startOffsetY) > 1e-4;
            if (changed) {
              applyLocalDisplayConfig(finished.displayId, {
                fitMode: "cover",
                coverOffsetX: finished.curOffsetX,
                coverOffsetY: finished.curOffsetY,
              });
              void savePatch({
                displayId: finished.displayId === "fallback" ? "" : finished.displayId,
                fitMode: "cover",
                coverOffsetX: finished.curOffsetX,
                coverOffsetY: finished.curOffsetY,
              });
            }
          };

          inner.addEventListener("pointerup", finishDrag);
          inner.addEventListener("pointercancel", finishDrag);
          inner.addEventListener("dblclick", (ev) => {
            if (busy) return;
            ev.preventDefault();
            applyLocalDisplayConfig(disp.id, {
              fitMode: "cover",
              coverOffsetX: 0.5,
              coverOffsetY: 0.5,
            });
            void savePatch({
              displayId: disp.id === "fallback" ? "" : disp.id,
              fitMode: "cover",
              coverOffsetX: 0.5,
              coverOffsetY: 0.5,
            });
          });
        } else {
          previewScreenEl.title = "";
        }
      } else {
        previewScreenEl.title = "";
        // Lay out at full native monitor resolution and scale the whole layer uniformly with CSS
        // transform so WebView2/Chromium minimum font-size clamping never distorts text-to-logo ratio.
        const dw = Math.max(1, Number(disp.width) || 1920);
        const dh = Math.max(1, Number(disp.height) || 1080);
        const layout = computeBuiltinLogoLayout(dw, dh, disp.scalePercent);
        const scaleX = frame.width / dw;
        const scaleY = frame.height / dh;
        const layer = document.createElement("div");
        layer.className = "priv-builtin-abs-stage";
        layer.style.width = `${dw}px`;
        layer.style.height = `${dh}px`;
        layer.style.transformOrigin = "0 0";
        layer.style.transform = `scale(${scaleX}, ${scaleY})`;
        const logoBox = document.createElement("div");
        logoBox.className = "priv-builtin-logo";
        logoBox.style.position = "absolute";
        logoBox.style.left = `${layout.logoX}px`;
        logoBox.style.top = `${layout.logoY}px`;
        logoBox.style.width = `${layout.logoSize}px`;
        logoBox.style.height = `${layout.logoSize}px`;
        logoBox.innerHTML = PRIVACY_LOGO_SVG;
        const labelEl = document.createElement("div");
        labelEl.className = "priv-builtin-label";
        labelEl.style.position = "absolute";
        labelEl.style.left = "0";
        labelEl.style.right = "0";
        labelEl.style.top = `${layout.textY}px`;
        labelEl.style.textAlign = "center";
        labelEl.style.fontSize = `${layout.fontPx}px`;
        labelEl.style.lineHeight = "1.25";
        labelEl.textContent = "LDQ远程接管中";
        layer.appendChild(logoBox);
        layer.appendChild(labelEl);
        previewScreenEl.appendChild(layer);
      }

      if (previewMetaEl) {
        let extra = "默认黑屏 Logo · 自适应居中";
        if (custom) {
          extra = `${custom.name}${srcW > 0 && srcH > 0 ? ` (${srcW}×${srcH})` : ""} · ${FIT_LABELS[fit] || "等比适应"}`;
        }
        previewMetaEl.textContent = `${disp.name} · ${disp.width}×${disp.height} · ${extra}`;
      }
    }

    function renderFitSegmented() {
      if (!fitSegEl) return;
      const disp = getSelectedDisplay();
      const cur = getDisplayFitConfig(currentView, disp.id).fitMode;
      fitSegEl.querySelectorAll("[data-privacy-fit]").forEach((btn) => {
        const active = btn.dataset.privacyFit === cur;
        btn.classList.toggle("active", active);
        btn.setAttribute("aria-checked", active ? "true" : "false");
      });
    }

    function renderModeNotice() {
      if (!modeBannerEl) return;
      const show = Boolean(currentView && currentView.mode !== "screensaver");
      if (show) {
        const textEl = modeBannerEl.querySelector("span");
        if (textEl) {
          textEl.textContent = `当前隐私屏方式为「${getOffModeLabel(currentView)}」，切换为「隐私屏保」后生效。`;
        }
      }
      modeBannerEl.classList.toggle("hidden", !show);
    }

    function renderGallery() {
      if (!galleryEl) return;
      galleryEl.innerHTML = "";
      const disp = getSelectedDisplay();
      const dispId = disp.id === "fallback" ? "" : disp.id;
      const selId = getDisplayFitConfig(currentView, disp.id).selectedId;

      // Built-in black logo card (always first).
      const logoCard = document.createElement("button");
      logoCard.type = "button";
      logoCard.className = "priv-gallery-card" + (selId === BUILTIN_LOGO_ID ? " selected" : "");
      logoCard.innerHTML = `<div class="priv-gallery-thumb priv-thumb-16x9">${buildBuiltinLogoMarkup(true)}</div>
        <div class="priv-gallery-meta">
          <span class="priv-gallery-name">黑屏 Logo</span>
          <span class="priv-gallery-sub mono-small">内置 · 自适应</span>
        </div>`;
      logoCard.addEventListener("click", () => {
        if (selId !== BUILTIN_LOGO_ID) void savePatch({ displayId: dispId, selectedId: BUILTIN_LOGO_ID });
      });
      galleryEl.appendChild(logoCard);

      // Custom images.
      for (const item of currentView?.customImages || []) {
        const wrap = document.createElement("div");
        wrap.className = "priv-gallery-card" + (selId === item.id ? " selected" : "");
        wrap.setAttribute("role", "button");
        wrap.tabIndex = 0;

        const thumb = document.createElement("div");
        thumb.className = "priv-gallery-thumb priv-thumb-16x9";
        const img = document.createElement("img");
        img.src = item.previewUrl;
        img.alt = item.name || "自定义屏保";
        img.draggable = false;
        img.className = "priv-thumb-img";
        thumb.appendChild(img);

        const delBtn = document.createElement("button");
        delBtn.type = "button";
        delBtn.className = "priv-gallery-del";
        delBtn.title = "删除此图片";
        delBtn.setAttribute("aria-label", `删除 ${item.name}`);
        delBtn.textContent = "×";
        delBtn.addEventListener("click", (ev) => {
          ev.stopPropagation();
          openDeleteConfirm(item);
        });
        thumb.appendChild(delBtn);

        const meta = document.createElement("div");
        meta.className = "priv-gallery-meta";
        const nameEl = document.createElement("span");
        nameEl.className = "priv-gallery-name";
        nameEl.textContent = item.name || "自定义图片";
        const subEl = document.createElement("span");
        subEl.className = "priv-gallery-sub mono-small";
        subEl.textContent = item.width > 0 && item.height > 0 ? `${item.width}×${item.height}` : "自定义";
        meta.appendChild(nameEl);
        meta.appendChild(subEl);

        wrap.appendChild(thumb);
        wrap.appendChild(meta);
        wrap.addEventListener("click", () => {
          if (selId !== item.id) void savePatch({ displayId: dispId, selectedId: item.id });
        });
        wrap.addEventListener("keydown", (ev) => {
          if (ev.key === "Enter" || ev.key === " ") {
            ev.preventDefault();
            if (selId !== item.id) void savePatch({ displayId: dispId, selectedId: item.id });
          }
        });
        galleryEl.appendChild(wrap);
      }

      // Add image button card.
      const addCard = document.createElement("button");
      addCard.type = "button";
      addCard.className = "priv-gallery-card priv-gallery-add";
      addCard.disabled = busy;
      addCard.innerHTML = `<div class="priv-gallery-thumb priv-thumb-16x9 priv-add-inner">
          <span class="priv-add-plus">+</span>
          <span class="priv-add-text">添加图片</span>
        </div>
        <div class="priv-gallery-meta">
          <span class="priv-gallery-name">自定义图片</span>
          <span class="priv-gallery-sub">PNG / JPG / WebP</span>
        </div>`;
      addCard.addEventListener("click", () => void pickAndAddImage());
      galleryEl.appendChild(addCard);
    }

    function renderAll() {
      renderSettingsRow();
      if (modalEl && !modalEl.classList.contains("hidden")) {
        renderDisplayStrip();
        renderFitSegmented();
        renderModeNotice();
        renderGallery();
        renderPreview();
      }
    }

    async function loadSettings() {
      const api = appApi?.();
      if (!api?.GetPrivacySettings) return;
      try {
        currentView = await api.GetPrivacySettings();
        loadedOnce = true;
        renderAll();
      } catch (err) {
        if (!loadedOnce) {
          showToast?.(`读取隐私屏设置失败：${err?.message || err}`, true);
        }
      }
    }

    async function savePatch(patch) {
      const api = appApi?.();
      if (!api?.SavePrivacySettings || !currentView || busy) return;
      busy = true;
      try {
        const req = {
          mode: patch.mode ?? currentView.mode,
          fitMode: "",
          selectedId: "",
        };
        if (patch.displayId) {
          req.displayId = patch.displayId;
          if (patch.fitMode !== undefined) req.fitMode = patch.fitMode;
          if (patch.selectedId !== undefined) req.selectedId = patch.selectedId;
        } else {
          req.fitMode = patch.fitMode ?? "";
          req.selectedId = patch.selectedId ?? "";
        }
        if (typeof patch.coverOffsetX === "number") {
          req.coverOffsetX = clampCoverOffset(patch.coverOffsetX);
        }
        if (typeof patch.coverOffsetY === "number") {
          req.coverOffsetY = clampCoverOffset(patch.coverOffsetY);
        }
        currentView = await api.SavePrivacySettings(req);
        renderAll();
      } catch (err) {
        showToast?.(`保存隐私屏设置失败：${err?.message || err}`, true);
      } finally {
        busy = false;
      }
    }

    async function pickAndAddImage() {
      const api = appApi?.();
      if ((!api?.AddPrivacyImageForDisplay && !api?.AddPrivacyImage) || busy) return;
      const disp = getSelectedDisplay();
      const dispId = disp.id === "fallback" ? "" : disp.id;
      busy = true;
      renderGallery();
      try {
        const res = api.AddPrivacyImageForDisplay
          ? await api.AddPrivacyImageForDisplay(dispId)
          : await api.AddPrivacyImage();
        if (res?.view) {
          currentView = res.view;
        }
        if (res?.added) {
          showToast?.("已添加并选用隐私屏保图片");
        }
      } catch (err) {
        showToast?.(`添加图片失败：${err?.message || err}`, true);
      } finally {
        busy = false;
        renderAll();
      }
    }

    function openDeleteConfirm(item) {
      if (!item?.id || busy) return;
      if (!deleteConfirmModalEl || !deleteConfirmDescEl) {
        void removeImage(item.id);
        return;
      }
      pendingDeleteId = item.id;
      const name = item.name || "自定义图片";
      const usedBy = [];
      for (const d of currentView?.displays || []) {
        if (getDisplayFitConfig(currentView, d.id).selectedId === item.id) {
          usedBy.push(d.name || d.id);
        }
      }
      if (usedBy.length > 0) {
        deleteConfirmDescEl.textContent = `确定删除「${name}」吗？删除后将从本地移除且不可恢复。当前正用于 ${usedBy.join("、")}，删除后将回退为「黑屏 Logo」`;
      } else {
        deleteConfirmDescEl.textContent = `确定删除「${name}」吗？删除后将从本地移除且不可恢复。`;
      }
      deleteConfirmModalEl.classList.remove("hidden");
    }

    function closeDeleteConfirm() {
      pendingDeleteId = "";
      deleteConfirmModalEl?.classList.add("hidden");
    }

    async function removeImage(id) {
      const api = appApi?.();
      if (!api?.DeletePrivacyImage || busy) return;
      busy = true;
      try {
        currentView = await api.DeletePrivacyImage(id);
        naturalDimCache.delete(id);
        showToast?.("已删除自定义屏保图片");
      } catch (err) {
        showToast?.(`删除图片失败：${err?.message || err}`, true);
      } finally {
        busy = false;
        renderAll();
      }
    }

    async function openModal() {
      if (!modalEl) return;
      modalEl.classList.remove("hidden");
      await loadSettings();
      renderAll();
    }

    function closeModal() {
      closeDeleteConfirm();
      modalEl?.classList.add("hidden");
    }

    function wire() {
      modeSegEl?.querySelectorAll("[data-privacy-mode]").forEach((btn) => {
        btn.addEventListener("click", () => {
          const mode = btn.dataset.privacyMode;
          if (currentView && currentView.mode !== mode) {
            void savePatch({ mode });
          }
        });
      });
      fitSegEl?.querySelectorAll("[data-privacy-fit]").forEach((btn) => {
        btn.addEventListener("click", () => {
          const fitMode = btn.dataset.privacyFit;
          if (!currentView) return;
          const disp = getSelectedDisplay();
          const dispId = disp.id === "fallback" ? "" : disp.id;
          const curFit = getDisplayFitConfig(currentView, disp.id).fitMode;
          if (curFit !== fitMode) {
            void savePatch({ displayId: dispId, fitMode });
          }
        });
      });
      openBtn?.addEventListener("click", () => void openModal());
      closeBtn?.addEventListener("click", closeModal);
      doneBtn?.addEventListener("click", closeModal);
      deleteCancelBtn?.addEventListener("click", closeDeleteConfirm);
      deleteConfirmBtn?.addEventListener("click", () => {
        const id = pendingDeleteId;
        closeDeleteConfirm();
        if (id) void removeImage(id);
      });
      modeBannerBtn?.addEventListener("click", () => void savePatch({ mode: "screensaver" }));
      modalBackdrop?.bindBackdropDismiss?.(modalEl, closeModal);
      modalBackdrop?.bindBackdropDismiss?.(deleteConfirmModalEl, closeDeleteConfirm);
      document.addEventListener("keydown", (ev) => {
        if (ev.key !== "Escape") return;
        if (deleteConfirmModalEl && !deleteConfirmModalEl.classList.contains("hidden")) {
          closeDeleteConfirm();
          return;
        }
        if (modalEl && !modalEl.classList.contains("hidden")) {
          closeModal();
        }
      });
      window.addEventListener("resize", () => {
        if (modalEl && !modalEl.classList.contains("hidden")) {
          renderPreview();
        }
      });
      void loadSettings();
    }

    return { wire, loadSettings, openModal, closeModal };
  }

  const exported = {
    BUILTIN_LOGO_ID,
    BUILTIN_CANVAS_W,
    BUILTIN_CANVAS_H,
    PRIVACY_LOGO_SVG,
    clampCoverOffset,
    getDisplayFitConfig,
    computeCoverOffsetAfterDrag,
    computeFitRect,
    computeBuiltinLogoLayout,
    formatPrivacySummary,
    computePreviewFrameStyle,
    installPrivacySettingsController,
  };

  globalScope.LdqPrivacySettings = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
