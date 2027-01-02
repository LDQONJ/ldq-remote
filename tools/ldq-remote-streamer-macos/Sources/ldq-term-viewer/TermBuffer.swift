import CLdqTermCore
import Foundation

struct TermCellData {
    var chars: [UInt32]
    var width: UInt8
    var underline: UInt8
    var bold: Bool
    var italic: Bool
    var strike: Bool
    var reverse: Bool
    var conceal: Bool
    var selected: Bool
    var fg: UInt32
    var bg: UInt32
}

struct TermBufferState {
    var cols: Int
    var rows: Int
    var scrollbackSize: Int
    var scrollOffset: Int
    var totalLines: Int
    var cursorRow: Int
    var cursorCol: Int
    var mouseMode: Int
    var altScreen: Bool
    var framedMode: Bool
    var win32InputMode: Bool
    var bracketedPaste: Bool
    var cursorVisible: Bool
    var hasSelection: Bool
}

enum TermNotificationKind: Int32 {
    case bell = 0
    case osc9 = 1
    case osc99 = 2
    case osc777 = 3
}

/// Safe Swift wrapper around the vendored `CLdqTermCore` (`TerminalBuffer` + patched `libvterm`).
final class TermBuffer {
    private var handle: OpaquePointer?
    private var callbackBox: UnsafeMutableRawPointer?
    private var rowScratch: [LdqTermCell]

    var onOutput: ((Data) -> Void)?
    var onTitle: ((String) -> Void)?
    var onClipboard: ((Int32, String) -> Void)?
    var onNotification: ((TermNotificationKind, String, String) -> Void)?

    init(cols: Int, rows: Int, scheme: TermColorScheme) {
        self.rowScratch = Array(repeating: LdqTermCell(), count: max(120, cols))
        self.handle = scheme.id.withCString { sid in
            ldq_term_buffer_create(Int32(cols), Int32(rows), sid, scheme.isLight)
        }
        if let handle {
            var raw = scheme.raw
            ldq_term_buffer_apply_scheme(handle, &raw)
            let box = Unmanaged.passUnretained(self).toOpaque()
            self.callbackBox = box
            ldq_term_buffer_set_callbacks(
                handle,
                { data, len, ctx in
                    guard let ctx, let data, len > 0 else { return }
                    let me = Unmanaged<TermBuffer>.fromOpaque(ctx).takeUnretainedValue()
                    let bytes = Data(bytes: data, count: len)
                    me.onOutput?(bytes)
                },
                { titlePtr, ctx in
                    guard let ctx, let titlePtr else { return }
                    let me = Unmanaged<TermBuffer>.fromOpaque(ctx).takeUnretainedValue()
                    me.onTitle?(String(cString: titlePtr))
                },
                box
            )
            ldq_term_buffer_set_clipboard_callback(
                handle,
                { mask, textPtr, len, ctx in
                    guard let ctx, let textPtr, len > 0 else { return }
                    let me = Unmanaged<TermBuffer>.fromOpaque(ctx).takeUnretainedValue()
                    let data = Data(bytes: textPtr, count: len)
                    let text = String(decoding: data, as: UTF8.self)
                    me.onClipboard?(mask, text)
                },
                box
            )
            ldq_term_buffer_set_notification_callback(
                handle,
                { kindRaw, titlePtr, bodyPtr, ctx in
                    guard let ctx else { return }
                    let me = Unmanaged<TermBuffer>.fromOpaque(ctx).takeUnretainedValue()
                    let kind = TermNotificationKind(rawValue: kindRaw) ?? .bell
                    let title = titlePtr.map { String(cString: $0) } ?? ""
                    let body = bodyPtr.map { String(cString: $0) } ?? ""
                    me.onNotification?(kind, title, body)
                },
                box
            )
        }
    }

    deinit {
        if let handle {
            ldq_term_buffer_set_callbacks(handle, nil, nil, nil)
            ldq_term_buffer_set_clipboard_callback(handle, nil, nil)
            ldq_term_buffer_set_notification_callback(handle, nil, nil)
            ldq_term_buffer_destroy(handle)
        }
        handle = nil
        callbackBox = nil
    }

    func setNotificationsSuppressed(_ suppressed: Bool) {
        guard let handle else { return }
        ldq_term_buffer_set_notifications_suppressed(handle, suppressed)
    }

    func applyScheme(_ scheme: TermColorScheme) {
        guard let handle else { return }
        var raw = scheme.raw
        ldq_term_buffer_apply_scheme(handle, &raw)
    }

    func setContrastBoost(_ mode: String) {
        guard let handle else { return }
        let code: Int32
        switch mode {
        case "off": code = 0
        case "high": code = 2
        default: code = 1
        }
        ldq_term_buffer_set_contrast_boost(handle, code)
    }

    func write(_ data: Data) {
        guard let handle, !data.isEmpty else { return }
        data.withUnsafeBytes { raw in
            if let ptr = raw.baseAddress {
                ldq_term_buffer_write(handle, ptr, raw.count)
            }
        }
    }

    func appendLocalText(_ text: String) {
        guard let handle, !text.isEmpty else { return }
        text.withCString { ldq_term_buffer_append_local_text(handle, $0) }
    }

    func resize(cols: Int, rows: Int) {
        guard let handle else { return }
        if rowScratch.count < cols {
            rowScratch = Array(repeating: LdqTermCell(), count: max(cols, 120))
        }
        ldq_term_buffer_resize(handle, Int32(cols), Int32(rows))
    }

    func sendUnichar(_ scalar: Unicode.Scalar, mod: Int32) {
        guard let handle else { return }
        ldq_term_buffer_send_unichar(handle, scalar.value, mod)
    }

    func sendKey(_ vtermKey: Int32, mod: Int32) {
        guard let handle else { return }
        ldq_term_buffer_send_key(handle, vtermKey, mod)
    }

    func sendPaste(_ text: String) {
        guard let handle, !text.isEmpty else { return }
        text.withCString { ldq_term_buffer_send_paste(handle, $0) }
    }

    func sendMouseMove(row: Int, col: Int, mod: Int32) {
        guard let handle else { return }
        ldq_term_buffer_send_mouse_move(handle, Int32(row), Int32(col), mod)
    }

    func sendMouseButton(button: Int32, pressed: Bool, mod: Int32) {
        guard let handle else { return }
        ldq_term_buffer_send_mouse_button(handle, button, pressed, mod)
    }

    func setFocus(_ focused: Bool) {
        guard let handle else { return }
        ldq_term_buffer_set_focus(handle, focused)
    }

    func state() -> TermBufferState {
        var st = LdqTermState()
        if let handle {
            ldq_term_buffer_get_state(handle, &st)
        }
        return TermBufferState(
            cols: Int(st.cols),
            rows: Int(st.rows),
            scrollbackSize: Int(st.scrollback_size),
            scrollOffset: Int(st.scroll_offset),
            totalLines: Int(st.total_lines),
            cursorRow: Int(st.cursor_row),
            cursorCol: Int(st.cursor_col),
            mouseMode: Int(st.mouse_mode),
            altScreen: st.alt_screen,
            framedMode: st.framed_mode,
            win32InputMode: st.win32_input_mode,
            bracketedPaste: st.bracketed_paste,
            cursorVisible: st.cursor_visible,
            hasSelection: st.has_selection
        )
    }

    @discardableResult
    func consumeDirty() -> Bool {
        guard let handle else { return false }
        return ldq_term_buffer_consume_dirty(handle)
    }

    func markDirty() {
        guard let handle else { return }
        ldq_term_buffer_mark_dirty(handle)
    }

    func scrollBy(_ deltaLines: Int) {
        guard let handle else { return }
        ldq_term_buffer_scroll_by(handle, Int32(deltaLines))
    }

    func scrollToOffset(_ offset: Int) {
        guard let handle else { return }
        ldq_term_buffer_scroll_to_offset(handle, Int32(offset))
    }

    func scrollToBottom() {
        guard let handle else { return }
        ldq_term_buffer_scroll_to_bottom(handle)
    }

    func clearSelection() {
        guard let handle else { return }
        ldq_term_buffer_clear_selection(handle)
    }

    func startSelection(anchor: LdqTermPos) {
        guard let handle else { return }
        ldq_term_buffer_start_selection(handle, anchor)
    }

    func updateSelection(active: LdqTermPos) {
        guard let handle else { return }
        ldq_term_buffer_update_selection(handle, active)
    }

    func setSelectionRange(anchor: LdqTermPos, active: LdqTermPos) {
        guard let handle else { return }
        ldq_term_buffer_set_selection_range(handle, anchor, active)
    }

    func snapSelectionBoundary(absLine: Int, fracCol: Float) -> Int {
        guard let handle else { return 0 }
        return Int(ldq_term_buffer_snap_selection_boundary(handle, Int32(absLine), fracCol))
    }

    func selectWordAt(_ pos: LdqTermPos) {
        guard let handle else { return }
        ldq_term_buffer_select_word_at(handle, pos)
    }

    func selectLineAt(absLine: Int) {
        guard let handle else { return }
        ldq_term_buffer_select_line_at(handle, Int32(absLine))
    }

    func wordRange(at pos: LdqTermPos) -> (start: LdqTermPos, end: LdqTermPos)? {
        guard let handle else { return nil }
        var s = LdqTermPos(line: 0, col: 0)
        var e = LdqTermPos(line: 0, col: 0)
        guard ldq_term_buffer_get_word_range_at(handle, pos, &s, &e) else { return nil }
        return (s, e)
    }

    func logicalLineRange(absLine: Int) -> (start: LdqTermPos, end: LdqTermPos)? {
        guard let handle else { return nil }
        var s = LdqTermPos(line: 0, col: 0)
        var e = LdqTermPos(line: 0, col: 0)
        guard ldq_term_buffer_get_logical_line_range_at(handle, Int32(absLine), &s, &e) else { return nil }
        return (s, e)
    }

    func selectAll() {
        guard let handle else { return }
        ldq_term_buffer_select_all(handle)
    }

    func viewportRowToAbs(_ viewRow: Int) -> Int {
        guard let handle else { return 0 }
        return Int(ldq_term_buffer_viewport_row_to_abs(handle, Int32(viewRow)))
    }

    func viewportToAbs(viewRow: Int, col: Int) -> LdqTermPos {
        guard let handle else { return LdqTermPos(line: 0, col: 0) }
        return ldq_term_buffer_viewport_to_abs(handle, Int32(viewRow), Int32(col))
    }

    func copySelectedText(singleLine: Bool = false) -> String {
        guard let handle else { return "" }
        let cstr = singleLine
            ? ldq_term_buffer_copy_selected_text_single_line(handle)
            : ldq_term_buffer_copy_selected_text(handle)
        guard let cstr else { return "" }
        defer { ldq_term_free_string(cstr) }
        return String(cString: cstr)
    }

    func urlAtViewport(viewRow: Int, col: Int) -> String {
        guard let handle, let cstr = ldq_term_buffer_copy_url_at_viewport(handle, Int32(viewRow), Int32(col)) else {
            return ""
        }
        defer { ldq_term_free_string(cstr) }
        return String(cString: cstr)
    }

    func urlSpanAtViewport(viewRow: Int, col: Int) -> (url: String, startCol: Int, endCol: Int)? {
        guard let handle else { return nil }
        var sc: Int32 = 0
        var ec: Int32 = 0
        guard let cstr = ldq_term_buffer_copy_url_span_at_viewport(handle, Int32(viewRow), Int32(col), &sc, &ec) else {
            return nil
        }
        defer { ldq_term_free_string(cstr) }
        let url = String(cString: cstr)
        return url.isEmpty ? nil : (url, Int(sc), Int(ec))
    }

    func readViewportRow(_ viewRow: Int, into buffer: inout [LdqTermCell], cols: Int) -> Int {
        guard let handle, cols > 0 else { return 0 }
        if buffer.count < cols {
            buffer = Array(repeating: LdqTermCell(), count: cols)
        }
        let n = buffer.withUnsafeMutableBufferPointer { ptr in
            ldq_term_buffer_get_viewport_row(handle, Int32(viewRow), ptr.baseAddress, Int32(cols))
        }
        return Int(max(0, n))
    }

    static func string(from cell: LdqTermCell) -> String {
        guard cell.char_count > 0 else { return "" }
        var copy = cell.chars
        let count = Int(min(cell.char_count, UInt8(LDQ_TERM_MAX_CHARS_PER_CELL)))
        var scalars = String.UnicodeScalarView()
        withUnsafeBytes(of: &copy) { raw in
            let buf = raw.bindMemory(to: UInt32.self)
            for i in 0..<count {
                let cp = buf[i]
                if cp == 0 || cp == LDQ_TERM_WIDE_TAIL_SENTINEL { break }
                if let sc = Unicode.Scalar(cp) {
                    scalars.append(sc)
                }
            }
        }
        return String(scalars)
    }

    static func firstCodepoint(of cell: LdqTermCell) -> UInt32 {
        var copy = cell.chars
        return withUnsafeBytes(of: &copy) { raw in
            raw.bindMemory(to: UInt32.self).first ?? 0
        }
    }

    struct GhostSuggestion {
        let row: Int
        let col: Int
        let cursorAtEnd: Bool
        let suffix: String
    }

    func ghostSuggestion() -> GhostSuggestion? {
        guard let handle else { return nil }
        var meta = LdqTermGhostMeta()
        guard let cstr = ldq_term_buffer_copy_ghost_suggestion(handle, &meta) else { return nil }
        defer { ldq_term_free_string(cstr) }
        guard meta.active else { return nil }
        let s = String(cString: cstr)
        guard !s.isEmpty else { return nil }
        return GhostSuggestion(
            row: Int(meta.row),
            col: Int(meta.col),
            cursorAtEnd: meta.cursor_at_end,
            suffix: s
        )
    }

    func clearGhostSuggestion() {
        guard let handle else { return }
        ldq_term_buffer_clear_ghost_suggestion(handle)
    }

    func canAcceptGhostAtCursor() -> Bool {
        guard let handle else { return false }
        return ldq_term_buffer_can_accept_ghost(handle)
    }

    func consumeGhostAll() -> String? {
        guard let handle, let cstr = ldq_term_buffer_consume_ghost_all(handle) else { return nil }
        defer { ldq_term_free_string(cstr) }
        let s = String(cString: cstr)
        return s.isEmpty ? nil : s
    }

    func consumeGhostNextWord() -> String? {
        guard let handle, let cstr = ldq_term_buffer_consume_ghost_next_word(handle) else { return nil }
        defer { ldq_term_free_string(cstr) }
        let s = String(cString: cstr)
        return s.isEmpty ? nil : s
    }

    func onLocalTypedChar(_ codepoint: UInt32) {
        guard let handle else { return }
        ldq_term_buffer_on_local_typed_char(handle, codepoint)
    }

    static func codepointDisplayWidth(_ codepoint: UInt32) -> Int {
        Int(ldq_term_codepoint_display_width(codepoint))
    }
}
