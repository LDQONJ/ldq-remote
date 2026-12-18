import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const {
  findActiveControlledFilePeerForProfile,
  canProfileAcceptQuickDrop,
} = require("./quick_send_policy.js");

const CLI_FP = "a".repeat(64);
const HOST_FP = "b".repeat(64);
const OTHER_FP = "c".repeat(64);

test("findActiveControlledFilePeerForProfile matches direct peerClientFingerprint and authorizedClients fallback", () => {
  const activePeers = [
    { peerId: "host:AABB11", mode: "controlled", fingerprint: CLI_FP },
  ];

  const byClientFp = findActiveControlledFilePeerForProfile(
    { id: "p1", peerClientFingerprint: CLI_FP.toUpperCase() },
    activePeers,
    []
  );
  assert.equal(byClientFp?.peerId, "host:AABB11");

  const byLegacyAuth = findActiveControlledFilePeerForProfile(
    { id: "p2", peerCertFingerprint: HOST_FP },
    activePeers,
    [{ fingerprint: CLI_FP, peerHostFingerprint: HOST_FP }]
  );
  assert.equal(byLegacyAuth?.peerId, "host:AABB11");

  const unmatched = findActiveControlledFilePeerForProfile(
    { id: "p3", peerClientFingerprint: OTHER_FP, peerCertFingerprint: OTHER_FP },
    activePeers,
    [{ fingerprint: CLI_FP, peerHostFingerprint: HOST_FP }]
  );
  assert.equal(unmatched, null);
});

test("canProfileAcceptQuickDrop allows peer currently remote-controlling local host even when idleAccessDenied or offline", () => {
  const prof = {
    id: "p1",
    transportMode: "p2p_first",
    tunnelRoom: "r1",
    tunnelToken: "t1",
    peerClientFingerprint: CLI_FP,
  };
  const stIdleDenied = { online: true, controlDenied: false, idleAccessDenied: true };

  // Truly idle: blocked.
  const idleBlocked = canProfileAcceptQuickDrop(prof, stIdleDenied, false, false, null);
  assert.equal(idleBlocked.ok, false);
  assert.equal(idleBlocked.reason, "未开闲时传文件");

  // Peer is actively remote-controlling us: not idle -> allowed!
  const controlledAllowed = canProfileAcceptQuickDrop(
    prof,
    { online: false, controlDenied: true, idleAccessDenied: true },
    false,
    true,
    { peerId: "host:AABB11", mode: "controlled", fingerprint: CLI_FP }
  );
  assert.deepEqual(controlledAllowed, { ok: true, reason: "" });

  // Local host is actively controlling peer: allowed!
  const activeHostAllowed = canProfileAcceptQuickDrop(prof, stIdleDenied, true, false, null);
  assert.deepEqual(activeHostAllowed, { ok: true, reason: "" });
});
