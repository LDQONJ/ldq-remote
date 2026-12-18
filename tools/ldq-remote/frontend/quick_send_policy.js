(function (globalScope) {
  function normalizeFpHex(fp) {
    return String(fp || "").toLowerCase().replace(/[^0-9a-f]/g, "");
  }

  function findMatchedAuthForProfile(profile, authorizedClients = []) {
    if (!profile || !Array.isArray(authorizedClients) || authorizedClients.length === 0) {
      return null;
    }
    const peerCli = normalizeFpHex(profile.peerClientFingerprint);
    if (peerCli.length === 64) {
      const byCli = authorizedClients.find((c) => normalizeFpHex(c?.fingerprint) === peerCli);
      if (byCli) return byCli;
    }
    const peerHost = normalizeFpHex(profile.peerCertFingerprint);
    if (peerHost.length === 64) {
      const byHost = authorizedClients.find((c) => normalizeFpHex(c?.peerHostFingerprint) === peerHost);
      if (byHost) return byHost;
    }
    return null;
  }

  function findActiveControlledFilePeerForProfile(profile, activeFilePeers = [], authorizedClients = [], matchedAuth = null) {
    if (!profile || !Array.isArray(activeFilePeers) || activeFilePeers.length === 0) {
      return null;
    }
    const resolvedAuth = matchedAuth || findMatchedAuthForProfile(profile, authorizedClients);
    const candidateFPs = new Set();
    const peerCli = normalizeFpHex(profile.peerClientFingerprint);
    if (peerCli.length === 64) {
      candidateFPs.add(peerCli);
    }
    const authFP = normalizeFpHex(resolvedAuth?.fingerprint);
    if (authFP.length === 64) {
      candidateFPs.add(authFP);
    }
    if (candidateFPs.size === 0) {
      return null;
    }
    return activeFilePeers.find((peer) => {
      if (!peer || !peer.peerId) return false;
      const fp = normalizeFpHex(peer.fingerprint);
      return fp.length === 64 && candidateFPs.has(fp);
    }) || null;
  }

  function canProfileAcceptQuickDrop(profile, st, isActiveHost, isOffline, controlledFilePeer = null) {
    if (!profile) {
      return { ok: false, reason: "未找到设备" };
    }
    if (controlledFilePeer) {
      return { ok: true, reason: "" };
    }
    if (profile.transportMode === "direct_tcp") {
      return { ok: false, reason: "IP直连不支持" };
    }
    if (!profile.tunnelRoom || !profile.tunnelToken) {
      return { ok: false, reason: "需先配对" };
    }
    if (!isActiveHost && st?.online && st?.controlDenied) {
      return { ok: false, reason: "无控制权限" };
    }
    if (!isActiveHost && st?.online && st?.idleAccessDenied) {
      return { ok: false, reason: "未开闲时传文件" };
    }
    if (isOffline) {
      return { ok: false, reason: "设备已离线" };
    }
    return { ok: true, reason: "" };
  }

  const exported = {
    normalizeFpHex,
    findMatchedAuthForProfile,
    findActiveControlledFilePeerForProfile,
    canProfileAcceptQuickDrop,
  };

  globalScope.LdqQuickSendPolicy = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
