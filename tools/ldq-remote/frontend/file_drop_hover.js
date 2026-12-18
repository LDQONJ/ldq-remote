(function (globalScope) {
  function toElement(target) {
    if (!target) return null;
    if (typeof target.closest === "function") return target;
    return target.parentElement || null;
  }

  function resolveHoveredDropFolderRow(side, targetEl) {
    const el = toElement(targetEl);
    if (!el || typeof el.closest !== "function") return null;
    return el.closest(`.file-entry-row[data-side="${side}"][data-is-dir="true"]`) || null;
  }

  function syncZoneDropHover(zone, side, targetEl, active = true) {
    if (!zone) return null;
    if (!active) {
      zone.classList.remove("drop-active", "has-row-drop-target");
      zone.querySelectorAll(".file-entry-row.row-drop-target").forEach((row) => {
        row.classList.remove("row-drop-target");
      });
      return null;
    }

    zone.classList.add("drop-active");
    const nextRow = resolveHoveredDropFolderRow(side, targetEl);
    zone.querySelectorAll(`.file-entry-row[data-side="${side}"].row-drop-target`).forEach((row) => {
      if (row !== nextRow) {
        row.classList.remove("row-drop-target");
      }
    });
    if (nextRow) {
      nextRow.classList.add("row-drop-target");
    }
    zone.classList.toggle("has-row-drop-target", Boolean(nextRow));
    return nextRow;
  }

  const exported = {
    toElement,
    resolveHoveredDropFolderRow,
    syncZoneDropHover,
  };

  globalScope.LdqFileDropHover = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
