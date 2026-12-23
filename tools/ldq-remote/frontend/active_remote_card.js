(function (globalScope) {
  function setTextIfChanged(el, text) {
    if (el && el.textContent !== text) {
      el.textContent = text;
    }
  }

  function setClassIfChanged(el, className) {
    if (el && el.className !== className) {
      el.className = className;
    }
  }

  function buildUniqueKey(baseKey, seenCounts) {
    const count = seenCounts.get(baseKey) || 0;
    seenCounts.set(baseKey, count + 1);
    return count === 0 ? baseKey : `${baseKey}#${count}`;
  }

  /**
   * Reconcile container children to match desiredElements in order without
   * detaching elements that are already in place, preserving inner scroll state.
   */
  function reconcileKeyedChildren(container, desiredElements) {
    const desiredSet = new Set(desiredElements);
    for (const child of Array.from(container.children)) {
      if (!desiredSet.has(child)) {
        container.removeChild(child);
      }
    }
    for (let i = 0; i < desiredElements.length; i += 1) {
      const target = desiredElements[i];
      const current = container.children[i] || null;
      if (current !== target) {
        container.insertBefore(target, current);
      }
    }
  }

  function createActiveRemoteCardRenderer(deps) {
    const {
      getDocument = () => globalScope.document,
      expandedActiveRemoteIds,
      appApi,
      onSnapUpdated,
      showToast,
      transportModeLabel,
      protocolBadgeLabel,
      formatBytesHuman,
      sortRouteCandidatesForDisplay,
      formatRouteAddrForDisplay,
      controlledStatusSvgIcon,
      onToggleDetails,
      isCollapsed = () => false,
      onApplyCollapse = null,
    } = deps;

    function el(tag, className = "", text = null) {
      const node = getDocument().createElement(tag);
      if (className) node.className = className;
      if (text !== null) node.textContent = text;
      return node;
    }

    function createRouteRow(routeKey, item) {
      const row = el("div", "route-row");
      row.dataset.routeKey = routeKey;

      const left = el("div", "utility-title-row");
      const dot = el("span", "dot");
      const lbl = el("span", "mono-small");
      left.appendChild(dot);
      left.appendChild(lbl);

      const right = el("div", "btn-row");
      const metric = el("span", "muted mono-small");
      right.appendChild(metric);

      const curTag = el("span", "tag tag-success", "当前");
      const swBtn = el("button", "btn btn-xs btn-outline", "切换");
      swBtn.type = "button";
      swBtn.onclick = async () => {
        const cand = row._cand;
        const session = item._session;
        const profileId = session?.profileId || "";
        if (!cand) return;
        swBtn.disabled = true;
        try {
          const api = appApi();
          const next = api.SwitchRemoteRouteForHost
            ? await api.SwitchRemoteRouteForHost(profileId, cand.kind, cand.addr)
            : await api.SwitchRemoteRoute(cand.kind, cand.addr);
          onSnapUpdated(next);
          const switchedTarget = (cand.nodeName && cand.nodeName.trim()) || cand.addr;
          showToast(`已切换至 ${cand.label || cand.kind}${switchedTarget ? ` (${switchedTarget})` : ""}`);
        } catch (err) {
          const msg = String(err?.message || err || "");
          showToast(msg.includes("当前节点仅提供P2P打洞直连远控") ? msg : `切换线路失败：${msg}`, true);
        } finally {
          swBtn.disabled = false;
        }
      };

      row.appendChild(left);
      row.appendChild(right);
      row._refs = { dot, lbl, right, metric, curTag, swBtn };
      row._actionMode = "none";
      return row;
    }

    function syncRouteRow(row, cand, session) {
      const refs = row._refs;
      row._cand = cand;

      setClassIfChanged(refs.dot, `dot ${cand.reachable ? "dot-success" : "dot-danger"}`);
      const baseLabel = cand.label || cand.kind;
      const nodeDisplay = (cand.nodeName && cand.nodeName.trim()) || formatRouteAddrForDisplay(cand.addr);
      setTextIfChanged(refs.lbl, nodeDisplay ? `${baseLabel} · ${nodeDisplay}` : baseLabel);

      const metricText = cand.reachable
        ? `${Number(cand.rttMs ?? 0).toFixed(0)}ms · ${Number(cand.lossPct ?? 0).toFixed(1)}%`
        : "不可达";
      setTextIfChanged(refs.metric, metricText);

      const isCurrent = cand.kind === session.activeRoute &&
        (!cand.addr || !session.activeAddr || cand.addr === session.activeAddr);
      const nextMode = isCurrent ? "current" : (cand.reachable ? "switch" : "none");
      if (row._actionMode !== nextMode) {
        if (refs.curTag.parentNode === refs.right) refs.right.removeChild(refs.curTag);
        if (refs.swBtn.parentNode === refs.right) refs.right.removeChild(refs.swBtn);
        if (nextMode === "current") {
          refs.right.appendChild(refs.curTag);
        } else if (nextMode === "switch") {
          refs.right.appendChild(refs.swBtn);
        }
        row._actionMode = nextMode;
      }
    }

    function syncRouteList(routeList, cands, session, item) {
      const prevScrollTop = routeList.scrollTop;
      const existingByKey = new Map();
      for (const child of Array.from(routeList.children)) {
        const key = child.dataset?.routeKey;
        if (key) existingByKey.set(key, child);
      }

      const seenCounts = new Map();
      const desiredRows = cands.map((cand) => {
        const baseKey = `${String(cand?.kind || "")}|${String(cand?.addr || "")}|${String(cand?.nodeName || "")}`;
        const key = buildUniqueKey(baseKey, seenCounts);
        const row = existingByKey.get(key) || createRouteRow(key, item);
        syncRouteRow(row, cand, session);
        return row;
      });

      reconcileKeyedChildren(routeList, desiredRows);
      if (prevScrollTop > 0 && routeList.scrollTop !== prevScrollTop) {
        routeList.scrollTop = prevScrollTop;
      }
    }

    function createSessionItem(sessionKey) {
      const item = el("div", "active-remote-session-item");
      item.dataset.sessionKey = sessionKey;

      const head = el("div", "utility-head");
      const titleRow = el("div", "utility-title-row");
      const nameEl = el("span", "active-remote-session-name");
      const modeTag = el("span", "tag tag-success");
      const rttInline = el("span", "tag mono");
      titleRow.appendChild(nameEl);
      titleRow.appendChild(modeTag);
      titleRow.appendChild(rttInline);

      const actions = el("div", "btn-row");
      const detailsBtn = el("button", "btn btn-xs btn-ghost");
      detailsBtn.type = "button";
      detailsBtn.title = "查看实时网络延迟与传输线路";
      detailsBtn.onclick = () => {
        const profileId = item._session?.profileId || "";
        if (expandedActiveRemoteIds.has(profileId)) {
          expandedActiveRemoteIds.delete(profileId);
        } else {
          expandedActiveRemoteIds.add(profileId);
        }
        onToggleDetails();
      };
      actions.appendChild(detailsBtn);

      const focusBtn = el("button", "btn btn-xs btn-outline hidden", "回到窗口");
      focusBtn.type = "button";
      focusBtn.onclick = async () => {
        const profileId = item._session?.profileId || "";
        focusBtn.disabled = true;
        try {
          const api = appApi();
          const ok = await api.FocusRemoteHost(profileId);
          if (!ok) {
            const next = await api.ReopenRemoteHostWindow(profileId);
            onSnapUpdated(next);
            showToast("已重新打开远控窗口");
          }
        } catch (err) {
          showToast(`切换窗口失败：${err?.message || err}`, true);
        } finally {
          focusBtn.disabled = false;
        }
      };
      actions.appendChild(focusBtn);

      const reopenBtn = el("button", "btn btn-xs btn-outline", "重开窗口");
      reopenBtn.type = "button";
      reopenBtn.onclick = async () => {
        const curSession = item._session || {};
        const profileId = curSession.profileId || "";
        reopenBtn.disabled = true;
        try {
          const api = appApi();
          const next = api.ReopenRemoteHostWindow
            ? await api.ReopenRemoteHostWindow(profileId)
            : await api.ReopenRemoteRDPWindow();
          onSnapUpdated(next);
          showToast(`已重新打开 ${curSession.profileName || "远端主机"} 窗口`);
        } catch (err) {
          showToast(`打开失败：${err?.message || err}`, true);
        } finally {
          reopenBtn.disabled = false;
        }
      };
      actions.appendChild(reopenBtn);

      const disconnectBtn = el("button", "btn btn-xs btn-danger-outline", "断开");
      disconnectBtn.type = "button";
      disconnectBtn.onclick = async () => {
        const curSession = item._session || {};
        const profileId = curSession.profileId || "";
        disconnectBtn.disabled = true;
        try {
          const api = appApi();
          const next = api.DisconnectRemoteHost
            ? await api.DisconnectRemoteHost(profileId)
            : await api.DisconnectRemoteClient();
          onSnapUpdated(next);
          showToast(`已断开 ${curSession.profileName || "远程桌面"}`);
        } catch (err) {
          showToast(`断开失败：${err?.message || err}`, true);
        } finally {
          disconnectBtn.disabled = false;
        }
      };
      actions.appendChild(disconnectBtn);

      head.appendChild(titleRow);
      head.appendChild(actions);
      item.appendChild(head);

      const noticeEl = el("div", "inline-banner");

      item._refs = {
        head,
        nameEl,
        modeTag,
        rttInline,
        detailsBtn,
        focusBtn,
        noticeEl,
        details: null,
      };
      return item;
    }

    function ensureDetailsRefs(refs) {
      if (refs.details) return refs.details;

      const root = el("div", "remote-details");
      const metaRow = el("div", "remote-details-meta");
      const metaLbl = el("span", "muted", "目标节点");
      const metaTag = el("span", "tag mono");
      metaRow.appendChild(metaLbl);
      metaRow.appendChild(metaTag);

      const metrics = el("div", "remote-metrics-row");
      const metricLabels = [
        { label: "网络延迟", mono: false },
        { label: "抖动丢包", mono: false },
        { label: "本地端口", mono: true },
        { label: "累计流量", mono: false },
      ];
      const metricVals = metricLabels.map((m) => {
        const cell = el("div", "remote-metric-cell");
        const lbl = el("div", "remote-metric-label", m.label);
        const val = el("div", `remote-metric-val${m.mono ? " mono" : ""}`);
        cell.appendChild(lbl);
        cell.appendChild(val);
        metrics.appendChild(cell);
        return val;
      });
      root.appendChild(metrics);

      const routesWrap = el("div");
      const routeHead = el("div", "utility-head");
      routeHead.style.marginBottom = "4px";
      const routeLbl = el("span", "section-label", "线路质量监测");
      const routeCnt = el("span", "muted");
      routeHead.appendChild(routeLbl);
      routeHead.appendChild(routeCnt);
      const routeList = el("div", "route-list");
      routesWrap.appendChild(routeHead);
      routesWrap.appendChild(routeList);

      refs.details = { root, metaRow, metaTag, metrics, metricVals, routesWrap, routeCnt, routeList };
      return refs.details;
    }

    function syncSessionItem(item, session) {
      item._session = session;
      const refs = item._refs;
      const profileId = session.profileId || "";
      const isStream = session.sessionProtocol === "DIRECT_STREAM";
      const isDirectTcp = session.transportMode === "DIRECT_TCP";
      const isExpanded = expandedActiveRemoteIds.has(profileId);

      setTextIfChanged(refs.nameEl, session.profileName || "已连接远端设备");
      const modeBase = session.modeLabel || transportModeLabel(session.transportMode);
      setTextIfChanged(refs.modeTag, `${protocolBadgeLabel(session.sessionProtocol)} · ${modeBase}`);
      setTextIfChanged(
        refs.rttInline,
        isDirectTcp
          ? "RDP 直连"
          : (session.rttMs > 0 ? `${session.rttMs.toFixed(1)} ms` : "探测中")
      );

      setTextIfChanged(refs.detailsBtn, isExpanded ? "收起 ▴" : "详情 ▾");
      const showFocus = Boolean(session.rdpRunning && session.usingBuiltIn && appApi().FocusRemoteHost);
      refs.focusBtn.classList.toggle("hidden", !showFocus);

      const errMsg = session.error || "";
      const showBannerNotice = Boolean(
        errMsg ||
        session.sessionEnded ||
        session.hostUpdating ||
        session.lastNotice === "网络波动，正在尝试恢复"
      );
      const noticeMsg = errMsg || (showBannerNotice ? (session.lastNotice || "") : "");
      if (noticeMsg) {
        const toneClass = errMsg || session.sessionEnded ? "error" : (session.hostUpdating ? "warn" : "");
        setClassIfChanged(refs.noticeEl, toneClass ? `inline-banner ${toneClass}` : "inline-banner");
        setTextIfChanged(refs.noticeEl, noticeMsg);
        if (refs.noticeEl.parentNode !== item) {
          item.insertBefore(refs.noticeEl, refs.head.nextSibling);
        }
      } else if (refs.noticeEl.parentNode === item) {
        item.removeChild(refs.noticeEl);
      }

      if (!isExpanded) {
        if (refs.details && refs.details.root.parentNode === item) {
          item.removeChild(refs.details.root);
        }
        refs.details = null;
        return;
      }

      const dRefs = ensureDetailsRefs(refs);
      if (dRefs.root.parentNode !== item) {
        item.appendChild(dRefs.root);
      }

      const fwdPort = isStream ? (session.localStreamPort || session.localPort) : session.localPort;
      const localPortDisplay = fwdPort > 0 ? `127.0.0.1:${fwdPort}` : (session.targetEndpoint || "--");
      if (session.targetEndpoint && session.targetEndpoint !== localPortDisplay) {
        setTextIfChanged(dRefs.metaTag, session.targetEndpoint);
        if (dRefs.metaRow.parentNode !== dRefs.root) {
          dRefs.root.insertBefore(dRefs.metaRow, dRefs.metrics);
        }
      } else if (dRefs.metaRow.parentNode === dRefs.root) {
        dRefs.root.removeChild(dRefs.metaRow);
      }

      const metricValues = [
        isDirectTcp ? "直连 TCP" : (session.rttMs > 0 ? `${session.rttMs.toFixed(1)} ms` : "探测中"),
        isDirectTcp ? "--" : `${(session.jitterMs || 0).toFixed(1)} ms · ${(session.lossPercent || 0).toFixed(2)}%`,
        localPortDisplay,
        isDirectTcp
          ? (session.rdpRunning ? (isStream ? "串流查看器运行中" : (session.usingBuiltIn ? "内置查看器运行中" : "mstsc 运行中")) : (isStream ? "已启动串流" : "已启动 RDP"))
          : `↓${formatBytesHuman(session.bytesReceived)} / ↑${formatBytesHuman(session.bytesSent)}`,
      ];
      metricValues.forEach((val, idx) => {
        setTextIfChanged(dRefs.metricVals[idx], val);
      });

      const cands = sortRouteCandidatesForDisplay(
        (session.candidateStats || []).filter((c) => !c?.relayDisabled),
        session.activeRoute || "",
        session.activeAddr || ""
      );
      if (!isDirectTcp && cands.length > 0) {
        if (dRefs.routesWrap.parentNode !== dRefs.root) {
          dRefs.root.appendChild(dRefs.routesWrap);
        }
        setTextIfChanged(dRefs.routeCnt, `${cands.filter((c) => c.reachable).length} 条可达`);
        syncRouteList(dRefs.routeList, cands, session, item);
      } else if (dRefs.routesWrap.parentNode === dRefs.root) {
        dRefs.root.removeChild(dRefs.routesWrap);
      }
    }

    function renderActiveRemoteCard(sessionsOrSession) {
      const doc = getDocument();
      const card = doc.getElementById("activeRemoteCard");
      const iconEl = doc.getElementById("activeRemoteIcon");
      const listEl = doc.getElementById("activeRemoteSessionList");
      const countEl = doc.getElementById("activeRemoteCountTitle");
      const countTag = doc.getElementById("activeRemoteCountTag");
      const disconnectAllBtn = doc.getElementById("disconnectAllRemoteBtn");
      if (!card || !listEl) return;

      const sessions = Array.isArray(sessionsOrSession)
        ? sessionsOrSession.filter((s) => s && s.active)
        : (sessionsOrSession?.active ? [sessionsOrSession] : []);

      if (sessions.length === 0) {
        expandedActiveRemoteIds.clear();
        card.classList.add("hidden");
        listEl.innerHTML = "";
        if (countTag) countTag.classList.add("hidden");
        if (disconnectAllBtn) disconnectAllBtn.classList.add("hidden");
        return;
      }

      const liveIds = new Set(sessions.map((s) => s.profileId || ""));
      for (const existingId of Array.from(expandedActiveRemoteIds)) {
        if (!liveIds.has(existingId)) {
          expandedActiveRemoteIds.delete(existingId);
        }
      }

      card.classList.remove("hidden");
      if (iconEl && !iconEl.dataset.rendered) {
        iconEl.innerHTML = controlledStatusSvgIcon(15, "currentColor");
        iconEl.dataset.rendered = "1";
      }
      if (countEl) {
        setTextIfChanged(countEl, "正在进行的远控");
      }
      if (countTag) {
        setTextIfChanged(countTag, `${sessions.length} 台`);
        countTag.classList.remove("hidden");
      }
      if (disconnectAllBtn) {
        disconnectAllBtn.classList.toggle("hidden", sessions.length === 0);
      }
      if (typeof onApplyCollapse === "function") {
        onApplyCollapse();
      }
      if (typeof isCollapsed === "function" && isCollapsed()) {
        return;
      }

      const existingByKey = new Map();
      const savedScrollTops = new Map();
      for (const child of Array.from(listEl.children)) {
        const key = child.dataset?.sessionKey;
        if (!key) continue;
        existingByKey.set(key, child);
        const routeList = child._refs?.details?.routeList || child.querySelector?.(".route-list");
        if (routeList) {
          savedScrollTops.set(key, routeList.scrollTop);
        }
      }

      const seenSessionKeys = new Map();
      const desiredItems = sessions.map((sess) => {
        const key = buildUniqueKey(sess.profileId || "", seenSessionKeys);
        const item = existingByKey.get(key) || createSessionItem(key);
        syncSessionItem(item, sess);
        return item;
      });

      reconcileKeyedChildren(listEl, desiredItems);

      for (const item of desiredItems) {
        const key = item.dataset?.sessionKey;
        const savedTop = key ? savedScrollTops.get(key) : undefined;
        const routeList = item._refs?.details?.routeList || item.querySelector?.(".route-list");
        if (routeList && typeof savedTop === "number" && savedTop > 0 && routeList.scrollTop !== savedTop) {
          routeList.scrollTop = savedTop;
        }
      }
    }

    return {
      renderActiveRemoteCard,
    };
  }

  const exported = {
    reconcileKeyedChildren,
    createActiveRemoteCardRenderer,
  };

  globalScope.LdqActiveRemoteCard = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
