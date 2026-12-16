(function (globalScope) {
  function isPrimaryPress(ev) {
    return ev != null && (ev.button == null || ev.button === 0);
  }

  /**
   * Close a modal backdrop only when both pointer press and release land directly
   * on the backdrop element, so dragging out of an input/card never dismisses it.
   */
  function bindBackdropDismiss(modal, onClose) {
    if (!modal || typeof onClose !== "function") return () => {};
    let armedOnBackdrop = false;

    const reset = () => {
      armedOnBackdrop = false;
    };
    const onPointerDown = (ev) => {
      armedOnBackdrop = isPrimaryPress(ev) && ev.target === modal;
    };
    const onPointerUp = (ev) => {
      if (ev.target !== modal) {
        armedOnBackdrop = false;
      }
    };
    const onClick = (ev) => {
      const shouldClose = armedOnBackdrop && ev.target === modal;
      armedOnBackdrop = false;
      if (shouldClose) {
        onClose(ev);
      }
    };

    modal.addEventListener("pointerdown", onPointerDown, true);
    modal.addEventListener("mousedown", onPointerDown, true);
    modal.addEventListener("pointerup", onPointerUp, true);
    modal.addEventListener("mouseup", onPointerUp, true);
    modal.addEventListener("pointercancel", reset, true);
    modal.addEventListener("click", onClick);

    const ownerWin = modal.ownerDocument?.defaultView || globalScope?.window || null;
    ownerWin?.addEventListener?.("blur", reset);

    return () => {
      modal.removeEventListener("pointerdown", onPointerDown, true);
      modal.removeEventListener("mousedown", onPointerDown, true);
      modal.removeEventListener("pointerup", onPointerUp, true);
      modal.removeEventListener("mouseup", onPointerUp, true);
      modal.removeEventListener("pointercancel", reset, true);
      modal.removeEventListener("click", onClick);
      ownerWin?.removeEventListener?.("blur", reset);
    };
  }

  /**
   * Close a floating popover only when both pointer press and click happen outside.
   */
  function bindOutsideClickDismiss({ doc, isOpen, isInside, onClose }) {
    if (!doc || typeof isOpen !== "function" || typeof isInside !== "function" || typeof onClose !== "function") {
      return () => {};
    }
    let armedOutside = false;

    const reset = () => {
      armedOutside = false;
    };
    const onPointerDown = (ev) => {
      if (!isOpen()) {
        armedOutside = false;
        return;
      }
      armedOutside = isPrimaryPress(ev) && !isInside(ev.target);
    };
    const onPointerUp = (ev) => {
      if (isInside(ev.target)) {
        armedOutside = false;
      }
    };
    const onClick = (ev) => {
      const shouldClose = armedOutside && isOpen() && !isInside(ev.target);
      armedOutside = false;
      if (shouldClose) {
        onClose(ev);
      }
    };

    doc.addEventListener("pointerdown", onPointerDown, true);
    doc.addEventListener("mousedown", onPointerDown, true);
    doc.addEventListener("pointerup", onPointerUp, true);
    doc.addEventListener("mouseup", onPointerUp, true);
    doc.addEventListener("pointercancel", reset, true);
    doc.addEventListener("click", onClick);

    const ownerWin = doc.defaultView || globalScope?.window || null;
    ownerWin?.addEventListener?.("blur", reset);

    return () => {
      doc.removeEventListener("pointerdown", onPointerDown, true);
      doc.removeEventListener("mousedown", onPointerDown, true);
      doc.removeEventListener("pointerup", onPointerUp, true);
      doc.removeEventListener("mouseup", onPointerUp, true);
      doc.removeEventListener("pointercancel", reset, true);
      doc.removeEventListener("click", onClick);
      ownerWin?.removeEventListener?.("blur", reset);
    };
  }

  const exported = {
    bindBackdropDismiss,
    bindOutsideClickDismiss,
  };

  globalScope.LdqModalBackdrop = exported;
  if (typeof module !== "undefined" && module.exports) {
    module.exports = exported;
  }
})(typeof globalThis !== "undefined" ? globalThis : window);
