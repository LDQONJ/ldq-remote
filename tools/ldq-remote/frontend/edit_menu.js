(function (globalScope) {
  "use strict";

  const NON_TEXT_INPUT_TYPES = new Set([
    "button",
    "checkbox",
    "color",
    "file",
    "hidden",
    "image",
    "radio",
    "range",
    "reset",
    "submit",
  ]);

  function getElementTagUpper(el) {
    return el && el.tagName ? String(el.tagName).toUpperCase() : "";
  }

  function isTextControlElement(el) {
    if (!el || el.disabled) return false;
    const tag = getElementTagUpper(el);
    if (tag === "TEXTAREA") return true;
    if (tag === "INPUT") {
      const type = String(el.type || "text").toLowerCase();
      return !NON_TEXT_INPUT_TYPES.has(type);
    }
    return Boolean(el.isContentEditable);
  }

  function isEditableTextElement(el) {
    if (!isTextControlElement(el)) return false;
    if (getElementTagUpper(el) === "INPUT" || getElementTagUpper(el) === "TEXTAREA") {
      return !el.readOnly;
    }
    return Boolean(el.isContentEditable);
  }

  function isPasswordInputElement(el) {
    return getElementTagUpper(el) === "INPUT" && String(el.type || "").toLowerCase() === "password";
  }

  function normalizePasteTextForTarget(rawText, options) {
    const opts = options || {};
    const text = String(rawText == null ? "" : rawText);
    const singleLine = opts.singleLine !== undefined
      ? Boolean(opts.singleLine)
      : getElementTagUpper(opts.element) === "INPUT";
    if (singleLine) {
      return text.replace(/\r\n|\r|\n/g, "");
    }
    return text.replace(/\r\n|\r/g, "\n");
  }

  function truncateUtf16Safely(text, maxUnits) {
    if (!Number.isFinite(maxUnits) || maxUnits < 0) return text;
    if (text.length <= maxUnits) return text;
    if (maxUnits === 0) return "";
    let end = Math.floor(maxUnits);
    const prev = text.charCodeAt(end - 1);
    const next = text.charCodeAt(end);
    if (prev >= 0xd800 && prev <= 0xdbff && next >= 0xdc00 && next <= 0xdfff) {
      end -= 1;
    }
    return text.slice(0, end);
  }

  function computePasteReplacement(params) {
    const value = String(params && params.value != null ? params.value : "");
    const rawStart = Number.isFinite(params && params.selectionStart) ? params.selectionStart : value.length;
    const rawEnd = Number.isFinite(params && params.selectionEnd) ? params.selectionEnd : rawStart;
    const start = Math.max(0, Math.min(value.length, Math.trunc(rawStart)));
    const end = Math.max(start, Math.min(value.length, Math.trunc(rawEnd)));
    const normalized = normalizePasteTextForTarget(params && params.clipText, {
      singleLine: params && params.singleLine,
    });
    const maxLength = params && typeof params.maxLength === "number" ? params.maxLength : -1;
    let inserted = normalized;
    if (maxLength > 0) {
      const remainingBeforeSelection = value.length - (end - start);
      const available = Math.max(0, maxLength - remainingBeforeSelection);
      inserted = truncateUtf16Safely(normalized, available);
    }
    const nextValue = value.slice(0, start) + inserted + value.slice(end);
    const nextCaret = start + inserted.length;
    return {
      inserted,
      nextValue,
      nextCaret,
    };
  }

  function buildEditMenuItems(state) {
    const st = state || {};
    const kind = st.kind === "selection" ? "selection" : "control";
    const editable = Boolean(st.editable);
    const password = Boolean(st.password);
    const hasSelection = Boolean(st.hasSelection);
    const hasValue = Boolean(st.hasValue);
    const canSelectContainer = st.canSelectContainer !== false;
    const isMac = Boolean(st.isMac);
    const mod = isMac ? "⌘" : "Ctrl+";

    if (kind === "selection") {
      const items = [
        { id: "copy", label: "复制", shortcut: mod + "C", enabled: hasSelection },
      ];
      if (canSelectContainer) {
        items.push({ id: "selectAll", label: "全选", shortcut: mod + "A", enabled: hasValue });
      }
      return items;
    }

    if (!editable) {
      return [
        { id: "copy", label: "复制", shortcut: mod + "C", enabled: !password && hasSelection },
        { id: "selectAll", label: "全选", shortcut: mod + "A", enabled: hasValue },
      ];
    }

    return [
      { id: "cut", label: "剪切", shortcut: mod + "X", enabled: !password && hasSelection },
      { id: "copy", label: "复制", shortcut: mod + "C", enabled: !password && hasSelection },
      { id: "paste", label: "粘贴", shortcut: mod + "V", enabled: true },
      { type: "separator" },
      { id: "selectAll", label: "全选", shortcut: mod + "A", enabled: hasValue },
      { id: "clear", label: "清空", shortcut: "", enabled: hasValue },
    ];
  }

  function computeEditMenuPosition(params) {
    const p = params || {};
    const margin = typeof p.margin === "number" ? p.margin : 8;
    const clientX = Number.isFinite(p.clientX) ? p.clientX : 0;
    const clientY = Number.isFinite(p.clientY) ? p.clientY : 0;
    const menuWidth = Math.max(0, Number.isFinite(p.menuWidth) ? p.menuWidth : 0);
    const menuHeight = Math.max(0, Number.isFinite(p.menuHeight) ? p.menuHeight : 0);
    const viewportWidth = Math.max(menuWidth + margin * 2, Number.isFinite(p.viewportWidth) ? p.viewportWidth : 800);
    const viewportHeight = Math.max(menuHeight + margin * 2, Number.isFinite(p.viewportHeight) ? p.viewportHeight : 600);

    let left = clientX + 2;
    let top = clientY + 2;

    if (left + menuWidth > viewportWidth - margin) {
      left = clientX - menuWidth - 2;
    }
    if (top + menuHeight > viewportHeight - margin) {
      top = clientY - menuHeight - 2;
    }

    left = Math.max(margin, Math.min(viewportWidth - menuWidth - margin, left));
    top = Math.max(margin, Math.min(viewportHeight - menuHeight - margin, top));

    return {
      left: Math.round(left),
      top: Math.round(top),
    };
  }

  const exported = {
    isTextControlElement,
    isEditableTextElement,
    isPasswordInputElement,
    normalizePasteTextForTarget,
    computePasteReplacement,
    buildEditMenuItems,
    computeEditMenuPosition,
  };

  globalScope.LdqEditMenu = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
