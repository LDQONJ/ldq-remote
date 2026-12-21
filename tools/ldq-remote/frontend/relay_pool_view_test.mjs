import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const {
  FREE_P2P_GROUP_ID,
  FREE_P2P_GROUP_NAME,
  hasFreeP2PEntries,
  buildDisplayRelayPoolRows,
  isDisplayRelaySelected,
  toggleDisplayRelaySelection,
  expandPoolIdsWithFreeGroup,
} = require("./relay_pool_view.js");

const SAMPLE_POOL = [
  { id: "priv-1", name: "自建广州", addr: "gz.priv.test:34880", token: "tok-1", presetKey: "", p2pOnly: false },
  { id: "free-1", name: "LDQ免费1", addr: "f1.secret.test:34880", token: "ft-1", presetKey: "k1", p2pOnly: true },
  { id: "free-2", name: "LDQ免费2", addr: "f2.secret.test:35880", token: "ft-2", presetKey: "k2", p2pOnly: true },
  { id: "priv-2", name: "自建上海", addr: "sh.priv.test:34880", token: "", presetKey: "", p2pOnly: false },
];

test("buildDisplayRelayPoolRows merges all free P2P nodes without exposing addr", () => {
  const rows = buildDisplayRelayPoolRows(SAMPLE_POOL);
  assert.equal(rows.length, 3);
  assert.deepEqual(rows.map((r) => r.name), ["自建广州", FREE_P2P_GROUP_NAME, "自建上海"]);

  const freeRow = rows[1];
  assert.equal(freeRow.id, FREE_P2P_GROUP_ID);
  assert.equal(freeRow.isFreeGroup, true);
  assert.equal(freeRow.addr, "");
  assert.equal(freeRow.p2pOnly, true);
  assert.deepEqual(freeRow.memberIds, ["free-1", "free-2"]);

  assert.equal(rows[0].isFreeGroup, false);
  assert.equal(rows[0].addr, "gz.priv.test:34880");
});

test("toggling merged LDQ free P2P chip enables or disables all free P2P nodes at once", () => {
  const rows = buildDisplayRelayPoolRows(SAMPLE_POOL);
  const freeRow = rows[1];

  // Unchecked -> checking enables ALL free memberIds while keeping manual IDs.
  let selected = ["priv-1"];
  assert.equal(isDisplayRelaySelected(freeRow, selected), false);
  selected = toggleDisplayRelaySelection(freeRow, selected);
  assert.deepEqual(selected, ["priv-1", "free-1", "free-2"]);
  assert.equal(isDisplayRelaySelected(freeRow, selected), true);

  // Checked (even partially) -> unchecking disables ALL free memberIds while keeping manual IDs.
  selected = toggleDisplayRelaySelection(freeRow, selected);
  assert.deepEqual(selected, ["priv-1"]);
  assert.equal(isDisplayRelaySelected(freeRow, selected), false);

  assert.deepEqual(expandPoolIdsWithFreeGroup([FREE_P2P_GROUP_ID, "priv-2"], SAMPLE_POOL), ["free-1", "free-2", "priv-2"]);
  assert.deepEqual(expandPoolIdsWithFreeGroup(["priv-1", "free-1"], SAMPLE_POOL), ["priv-1", "free-1", "free-2"]);
});

test("hasFreeP2PEntries reflects whether relay pool contains any managed free P2P node", () => {
  assert.equal(hasFreeP2PEntries([]), false);
  assert.equal(hasFreeP2PEntries([SAMPLE_POOL[0], SAMPLE_POOL[3]]), false);
  assert.equal(hasFreeP2PEntries(SAMPLE_POOL), true);
  assert.equal(hasFreeP2PEntries([SAMPLE_POOL[1]]), true);
});
