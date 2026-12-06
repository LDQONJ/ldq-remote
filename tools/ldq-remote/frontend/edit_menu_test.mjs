import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const {
  isTextControlElement,
  isEditableTextElement,
  isPasswordInputElement,
  normalizePasteTextForTarget,
  computePasteReplacement,
  buildEditMenuItems,
  computeEditMenuPosition,
} = require("./edit_menu.js");

test("classifies text inputs, textareas, readonly controls, and non-text inputs", () => {
  assert.equal(isTextControlElement({ tagName: "INPUT", type: "text" }), true);
  assert.equal(isEditableTextElement({ tagName: "INPUT", type: "text" }), true);

  assert.equal(isTextControlElement({ tagName: "INPUT", type: "password" }), true);
  assert.equal(isPasswordInputElement({ tagName: "INPUT", type: "password" }), true);
  assert.equal(isTextControlElement({ tagName: "INPUT", type: "search" }), true);
  assert.equal(isTextControlElement({ tagName: "TEXTAREA" }), true);

  // Readonly inputs stay selectable/copyable as controls, but not editable.
  assert.equal(isTextControlElement({ tagName: "INPUT", type: "text", readOnly: true }), true);
  assert.equal(isEditableTextElement({ tagName: "INPUT", type: "text", readOnly: true }), false);

  // Disabled or non-text inputs are excluded.
  assert.equal(isTextControlElement({ tagName: "INPUT", type: "text", disabled: true }), false);
  assert.equal(isTextControlElement({ tagName: "INPUT", type: "checkbox" }), false);
  assert.equal(isTextControlElement({ tagName: "INPUT", type: "radio" }), false);
  assert.equal(isTextControlElement({ tagName: "INPUT", type: "button" }), false);
  assert.equal(isTextControlElement({ tagName: "BUTTON" }), false);
  assert.equal(isTextControlElement({ tagName: "DIV", isContentEditable: true }), true);
});

test("normalizes pasted text and enforces single-line + maxLength + surrogate safety", () => {
  assert.equal(normalizePasteTextForTarget("K7M3P-9WQ2R\r\n", { singleLine: true }), "K7M3P-9WQ2R");
  assert.equal(normalizePasteTextForTarget("line1\r\nline2\r", { singleLine: false }), "line1\nline2\n");

  const replaced = computePasteReplacement({
    value: "hello world",
    selectionStart: 6,
    selectionEnd: 11,
    clipText: "ldq\n",
    maxLength: -1,
    singleLine: true,
  });
  assert.deepEqual(replaced, {
    inserted: "ldq",
    nextValue: "hello ldq",
    nextCaret: 9,
  });

  // Respects maxLength budget when replacing selection.
  const limited = computePasteReplacement({
    value: "12345",
    selectionStart: 2,
    selectionEnd: 3,
    clipText: "ABCDEF",
    maxLength: 6,
    singleLine: true,
  });
  assert.deepEqual(limited, {
    inserted: "AB",
    nextValue: "12AB45",
    nextCaret: 4,
  });

  // Does not split surrogate pairs when maxLength leaves only 1 UTF-16 code unit before emoji.
  const emojiLimited = computePasteReplacement({
    value: "a",
    selectionStart: 1,
    selectionEnd: 1,
    clipText: "x😀",
    maxLength: 3,
    singleLine: true,
  });
  assert.deepEqual(emojiLimited, {
    inserted: "x",
    nextValue: "ax",
    nextCaret: 2,
  });
});

test("builds context menu items per platform, password flag, readonly flag, and selection", () => {
  const winEditable = buildEditMenuItems({
    kind: "control",
    editable: true,
    password: false,
    hasSelection: false,
    hasValue: true,
    isMac: false,
  });
  assert.deepEqual(
    winEditable.map((item) => item.type || `${item.id}:${item.shortcut}:${item.enabled}`),
    [
      "cut:Ctrl+X:false",
      "copy:Ctrl+C:false",
      "paste:Ctrl+V:true",
      "separator",
      "selectAll:Ctrl+A:true",
      "clear::true",
    ]
  );

  // Password field keeps paste/selectAll/clear while disabling cut & copy even when selected.
  const macPassword = buildEditMenuItems({
    kind: "control",
    editable: true,
    password: true,
    hasSelection: true,
    hasValue: true,
    isMac: true,
  });
  assert.deepEqual(
    macPassword.map((item) => item.type || `${item.id}:${item.shortcut}:${item.enabled}`),
    [
      "cut:⌘X:false",
      "copy:⌘C:false",
      "paste:⌘V:true",
      "separator",
      "selectAll:⌘A:true",
      "clear::true",
    ]
  );

  // Readonly control omits cut/paste/clear.
  const readonlyItems = buildEditMenuItems({
    kind: "control",
    editable: false,
    password: false,
    hasSelection: true,
    hasValue: true,
    isMac: true,
  });
  assert.deepEqual(
    readonlyItems.map((item) => `${item.id}:${item.enabled}`),
    ["copy:true", "selectAll:true"]
  );

  // Page selection only allows copy (and selectAll inside selectable containers).
  const selectionOnly = buildEditMenuItems({
    kind: "selection",
    hasSelection: true,
    hasValue: true,
    canSelectContainer: false,
    isMac: false,
  });
  assert.deepEqual(selectionOnly.map((item) => `${item.id}:${item.enabled}`), ["copy:true"]);
});

test("clamps menu coordinates within viewport boundaries", () => {
  assert.deepEqual(
    computeEditMenuPosition({
      clientX: 120,
      clientY: 80,
      menuWidth: 180,
      menuHeight: 160,
      viewportWidth: 1020,
      viewportHeight: 680,
    }),
    { left: 122, top: 82 }
  );

  assert.deepEqual(
    computeEditMenuPosition({
      clientX: 1005,
      clientY: 660,
      menuWidth: 180,
      menuHeight: 160,
      viewportWidth: 1020,
      viewportHeight: 680,
    }),
    { left: 823, top: 498 }
  );
});
