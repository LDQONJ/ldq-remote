(function (globalScope) {
  const FREE_P2P_GROUP_ID = "__ldq_free_p2p__";
  const FREE_P2P_GROUP_NAME = "LDQ免费P2P节点";

  function isFreeP2PEntry(entry) {
    return Boolean(String(entry?.presetKey || "").trim());
  }

  function buildDisplayRelayPoolRows(pool) {
    const list = Array.isArray(pool) ? pool : [];
    if (list.length === 0) return [];
    const freeEntries = list.filter(isFreeP2PEntry);
    const freeIds = freeEntries.map((e) => String(e?.id || "").trim()).filter(Boolean);
    const freeAllP2POnly = freeEntries.length > 0 && freeEntries.every((e) => Boolean(e?.p2pOnly));

    const out = [];
    let emittedFree = false;
    for (const e of list) {
      if (isFreeP2PEntry(e)) {
        if (!emittedFree) {
          emittedFree = true;
          out.push({
            id: FREE_P2P_GROUP_ID,
            name: FREE_P2P_GROUP_NAME,
            addr: "",
            token: "",
            tokenConfigured: false,
            presetKey: FREE_P2P_GROUP_ID,
            p2pOnly: freeAllP2POnly,
            isFreeGroup: true,
            memberIds: freeIds,
          });
        }
        continue;
      }
      const id = String(e?.id || "").trim();
      out.push({
        id,
        name: String(e?.name || ""),
        addr: String(e?.addr || ""),
        token: String(e?.token || ""),
        tokenConfigured: Boolean(e?.tokenConfigured || String(e?.token || "").trim() !== ""),
        presetKey: "",
        p2pOnly: Boolean(e?.p2pOnly),
        isFreeGroup: false,
        memberIds: id ? [id] : [],
      });
    }
    return out;
  }

  function isDisplayRelaySelected(item, selectedIds) {
    const sel = new Set((Array.isArray(selectedIds) ? selectedIds : []).map((x) => String(x || "").trim()));
    if (item?.isFreeGroup) {
      if (sel.has(FREE_P2P_GROUP_ID)) return true;
      return Array.isArray(item.memberIds) && item.memberIds.some((id) => sel.has(id));
    }
    return sel.has(String(item?.id || "").trim());
  }

  function toggleDisplayRelaySelection(item, selectedIds) {
    const clean = [];
    const seen = new Set();
    for (const raw of (Array.isArray(selectedIds) ? selectedIds : [])) {
      const id = String(raw || "").trim();
      if (id && !seen.has(id)) {
        seen.add(id);
        clean.push(id);
      }
    }
    if (item?.isFreeGroup) {
      const members = Array.isArray(item.memberIds) ? item.memberIds : [];
      const memberSet = new Set([FREE_P2P_GROUP_ID, ...members]);
      const currentlySelected = clean.some((id) => memberSet.has(id));
      const withoutFree = clean.filter((id) => !memberSet.has(id));
      return currentlySelected ? withoutFree : [...withoutFree, ...members];
    }
    const targetId = String(item?.id || "").trim();
    if (!targetId) return clean;
    return clean.includes(targetId)
      ? clean.filter((id) => id !== targetId)
      : [...clean, targetId];
  }

  function expandPoolIdsWithFreeGroup(selectedIds, pool) {
    const list = Array.isArray(pool) ? pool : [];
    const validSet = new Set();
    const freeIds = [];
    const freeSet = new Set();
    for (const e of list) {
      const id = String(e?.id || "").trim();
      if (!id) continue;
      validSet.add(id);
      if (isFreeP2PEntry(e)) {
        freeIds.push(id);
        freeSet.add(id);
      }
    }
    const rawList = Array.isArray(selectedIds) ? selectedIds : [];
    const hasAnyFree = rawList.some((raw) => {
      const id = String(raw || "").trim();
      return id === FREE_P2P_GROUP_ID || freeSet.has(id);
    });
    const out = [];
    const seen = new Set();
    const appendAllFree = () => {
      for (const fid of freeIds) {
        if (!seen.has(fid)) {
          seen.add(fid);
          out.push(fid);
        }
      }
    };
    for (const raw of rawList) {
      const id = String(raw || "").trim();
      if (!id) continue;
      if (id === FREE_P2P_GROUP_ID) {
        appendAllFree();
        continue;
      }
      if (validSet.has(id) && !seen.has(id)) {
        seen.add(id);
        out.push(id);
      }
    }
    if (hasAnyFree) {
      appendAllFree();
    }
    return out;
  }

  function hasFreeP2PEntries(pool) {
    return Array.isArray(pool) && pool.some(isFreeP2PEntry);
  }

  const exported = {
    FREE_P2P_GROUP_ID,
    FREE_P2P_GROUP_NAME,
    isFreeP2PEntry,
    hasFreeP2PEntries,
    buildDisplayRelayPoolRows,
    isDisplayRelaySelected,
    toggleDisplayRelaySelection,
    expandPoolIdsWithFreeGroup,
  };

  globalScope.LdqRelayPoolView = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
