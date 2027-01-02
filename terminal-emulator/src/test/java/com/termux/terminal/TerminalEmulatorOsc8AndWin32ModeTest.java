package com.termux.terminal;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

import java.nio.charset.StandardCharsets;
import org.junit.Test;

public class TerminalEmulatorOsc8AndWin32ModeTest {

    private TerminalEmulator newEmulator(int cols, int rows) {
        TerminalOutput output = new TerminalOutput() {
            @Override public void write(byte[] data, int offset, int count) {}
            @Override public void titleChanged(String oldTitle, String newTitle) {}
            @Override public void onCopyTextToClipboard(String text) {}
            @Override public void onPasteTextFromClipboard() {}
            @Override public void onBell() {}
            @Override public void onTerminalNotification(String title, String body) {}
            @Override public void onColorsChanged() {}
        };
        TerminalSessionClient client = new TerminalSessionClient() {
            @Override public void onTextChanged(TerminalSession changedSession) {}
            @Override public void onTitleChanged(TerminalSession changedSession) {}
            @Override public void onSessionFinished(TerminalSession finishedSession) {}
            @Override public void onCopyTextToClipboard(TerminalSession session, String text) {}
            @Override public void onPasteTextFromClipboard(TerminalSession session) {}
            @Override public void onBell(TerminalSession session) {}
            @Override public void onColorsChanged(TerminalSession session) {}
            @Override public void onTerminalCursorStateChange(boolean state) {}
            @Override public void setTerminalShellPid(TerminalSession session, int pid) {}
            @Override public Integer getTerminalCursorStyle() { return TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR; }
            @Override public void logError(String tag, String message) {}
            @Override public void logWarn(String tag, String message) {}
            @Override public void logInfo(String tag, String message) {}
            @Override public void logDebug(String tag, String message) {}
            @Override public void logVerbose(String tag, String message) {}
            @Override public void logStackTraceWithMessage(String tag, String message, Exception e) {}
            @Override public void logStackTrace(String tag, Exception e) {}
            @Override public boolean hasLogLevelDebug() { return false; }
            @Override public boolean hasLogLevelVerbose() { return false; }
        };
        return new TerminalEmulator(output, cols, rows, 8, 16, 200, client);
    }

    private static void feed(TerminalEmulator emu, String text) {
        byte[] bytes = text.getBytes(StandardCharsets.UTF_8);
        emu.append(bytes, bytes.length);
    }

    @Test
    public void tracksDecset9001Win32InputModeAndClearsOnReset() {
        TerminalEmulator emu = newEmulator(80, 10);
        assertFalse(emu.isWin32InputMode());
        feed(emu, "\u001B[?1004;9001h");
        assertTrue(emu.isWin32InputMode());
        feed(emu, "\u001B[?9001l");
        assertFalse(emu.isWin32InputMode());
        feed(emu, "\u001B[?9001h");
        assertTrue(emu.isWin32InputMode());
        feed(emu, "\u001Bc");
        assertFalse(emu.isWin32InputMode());
    }

    @Test
    public void storesOsc8LinksOnAsciiAndWideCellsAndSurvivesScrollback() {
        TerminalEmulator emu = newEmulator(80, 6);
        feed(emu, "hi \u001B]8;;file:///D:/a%20b/test.cpp#L10\u0007中文ok\u001B]8;;\u0007 end\r\n");
        feed(emu, "\u001B]8;;javascript:alert(1)\u0007bad\u001B]8;;\u0007\r\n");

        // Row 0: "hi " (0..2), "中" (3..4), "文" (5..6), "o" (7), "k" (8), " end" (9..12)
        assertNull(emu.getOscLinkAt(0, 2));
        assertEquals("file:///D:/a%20b/test.cpp#L10", emu.getOscLinkAt(0, 3));
        assertEquals("file:///D:/a%20b/test.cpp#L10", emu.getOscLinkAt(0, 4));
        assertEquals("file:///D:/a%20b/test.cpp#L10", emu.getOscLinkAt(0, 5));
        assertEquals("file:///D:/a%20b/test.cpp#L10", emu.getOscLinkAt(0, 6));
        assertEquals("file:///D:/a%20b/test.cpp#L10", emu.getOscLinkAt(0, 8));
        assertNull(emu.getOscLinkAt(0, 9));

        // Disallowed scheme must be rejected.
        assertNull(emu.getOscLinkAt(1, 0));
        assertNull(emu.getOscLinkAt(1, 1));

        // Scroll row 0 into transcript history and confirm link survives.
        for (int i = 0; i < 8; i++) feed(emu, "line\r\n");
        int histTop = -emu.getScreen().getActiveTranscriptRows();
        assertEquals("file:///D:/a%20b/test.cpp#L10", emu.getOscLinkAt(histTop, 4));

        // Active link pen clears on RIS reset.
        feed(emu, "\u001B]8;;https://example.com/live\u001B\\A\u001BcB");
        assertNull(emu.getOscLinkAt(0, 0));
    }

    @Test
    public void evictsLeastRecentlyUsedOsc8LinkBeyond4096() {
        TerminalEmulator emu = newEmulator(80, 10);
        // Write link 0 at (0,0) and link 1 at (0,1).
        feed(emu, "\u001B]8;;https://example.com/0\u0007a\u001B]8;;https://example.com/1\u0007b\u001B]8;;\u0007");
        // Insert links 2..4095 so table reaches 4096 entries.
        for (int i = 2; i < 4096; i++) {
            feed(emu, "\u001B]8;;https://example.com/" + i + "\u0007\u001B]8;;\u0007");
        }
        // Touch link 0 so link 1 becomes the LRU victim.
        feed(emu, "\u001B]8;;https://example.com/0\u0007\u001B]8;;\u0007");
        // Insert link 4096 -> should evict link 1 while keeping link 0 and link 4096.
        feed(emu, "\u001B]8;;https://example.com/4096\u0007c\u001B]8;;\u0007");

        assertEquals("https://example.com/0", emu.getOscLinkAt(0, 0));
        assertNull(emu.getOscLinkAt(0, 1));
        assertEquals("https://example.com/4096", emu.getOscLinkAt(0, 2));
    }

    @Test
    public void widePrefixMapsColumnToExactCharIndexForPlaintextUrls() {
        TerminalEmulator emu = newEmulator(80, 4);
        feed(emu, "中文链接 https://example.com/docs");
        TerminalRow row = emu.getScreen().getLineForExternalRow(0);
        String line = new String(row.mText, 0, row.getSpaceUsed());
        // "中文链接 " occupies 4*2 + 1 = 9 columns, so 'h' is at column 9, char index 5.
        int charPos = row.findStartOfColumn(row.snapToCharStart(9));
        assertEquals('h', line.charAt(charPos));
        assertTrue(line.startsWith("https://example.com/docs", charPos));
    }

    @Test
    public void bracketedPasteWritesSingleAtomicChunk() {
        java.util.List<String> writes = new java.util.ArrayList<>();
        TerminalOutput output = new TerminalOutput() {
            @Override public void write(byte[] data, int offset, int count) {
                writes.add(new String(data, offset, count, StandardCharsets.UTF_8));
            }
            @Override public void titleChanged(String oldTitle, String newTitle) {}
            @Override public void onCopyTextToClipboard(String text) {}
            @Override public void onPasteTextFromClipboard() {}
            @Override public void onBell() {}
            @Override public void onTerminalNotification(String title, String body) {}
            @Override public void onColorsChanged() {}
        };
        TerminalSessionClient client = new TerminalSessionClient() {
            @Override public void onTextChanged(TerminalSession changedSession) {}
            @Override public void onTitleChanged(TerminalSession changedSession) {}
            @Override public void onSessionFinished(TerminalSession finishedSession) {}
            @Override public void onCopyTextToClipboard(TerminalSession session, String text) {}
            @Override public void onPasteTextFromClipboard(TerminalSession session) {}
            @Override public void onBell(TerminalSession session) {}
            @Override public void onColorsChanged(TerminalSession session) {}
            @Override public void onTerminalCursorStateChange(boolean state) {}
            @Override public void setTerminalShellPid(TerminalSession session, int pid) {}
            @Override public Integer getTerminalCursorStyle() { return TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR; }
            @Override public void logError(String tag, String message) {}
            @Override public void logWarn(String tag, String message) {}
            @Override public void logInfo(String tag, String message) {}
            @Override public void logDebug(String tag, String message) {}
            @Override public void logVerbose(String tag, String message) {}
            @Override public void logStackTraceWithMessage(String tag, String message, Exception e) {}
            @Override public void logStackTrace(String tag, Exception e) {}
            @Override public boolean hasLogLevelDebug() { return false; }
            @Override public boolean hasLogLevelVerbose() { return false; }
        };
        TerminalEmulator emu = new TerminalEmulator(output, 80, 10, 8, 16, 200, client);
        feed(emu, "\u001B[?2004h");
        assertTrue(emu.isBracketedPasteMode());
        emu.paste("/tmp/ldq-paste-1000/img-1.png");
        assertEquals(1, writes.size());
        assertEquals("\u001B[200~/tmp/ldq-paste-1000/img-1.png\u001B[201~", writes.get(0));
        feed(emu, "\u001B[?2004l");
        assertFalse(emu.isBracketedPasteMode());
    }

    @Test
    public void softWrapCopyAndSingleLineCopyJoinLinesCleanly() {
        TerminalEmulator emu = newEmulator(10, 6);
        // Row 0..1: soft-wrapped command with explicit trailing space at col 9
        // Row 2: short hard-broken line
        // Row 3: indented continuation line
        feed(emu, "echo abcd efgh\r\ngit status\r\n  --short");

        // Normal copy joins soft-wrapped row 0+1 (preserving space) and keeps hard newlines on row 1->2->3.
        assertEquals("echo abcd efgh\ngit status\n  --short", emu.getSelectedText(0, 0, 9, 3));

        // Single-line copy joins soft wrap AND collapses hard newlines cleanly.
        assertEquals("echo abcd efgh git status --short", emu.getSelectedTextSingleLine(0, 0, 9, 3));
    }
}
