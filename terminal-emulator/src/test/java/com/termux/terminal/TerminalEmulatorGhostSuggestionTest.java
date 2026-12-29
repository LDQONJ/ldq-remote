package com.termux.terminal;

import org.junit.Test;

import java.nio.charset.StandardCharsets;
import java.util.Base64;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertNull;
import static org.junit.Assert.assertTrue;

public class TerminalEmulatorGhostSuggestionTest {

    private static final class DummyOutput extends TerminalOutput {
        @Override
        public void write(byte[] data, int offset, int count) {}

        @Override
        public void titleChanged(String oldTitle, String newTitle) {}

        @Override
        public void onCopyTextToClipboard(String text) {}

        @Override
        public void onPasteTextFromClipboard() {}

        @Override
        public void onBell() {}

        @Override
        public void onColorsChanged() {}
    }

    private static void feed(TerminalEmulator emu, String text) {
        byte[] bytes = text.getBytes(StandardCharsets.UTF_8);
        emu.append(bytes, bytes.length);
    }

    private static String oscSuggest(int row, int col, boolean curAtEnd, String suffix) {
        String enc = Base64.getEncoder().encodeToString(suffix.getBytes(StandardCharsets.UTF_8));
        return "\033]7771;s;" + row + ";" + col + ";" + (curAtEnd ? "1" : "0") + ";" + enc + "\033\\";
    }

    @Test
    public void parsesOsc7771AndSupportsAcceptAllNextWordAndOptimisticTrim() {
        TerminalEmulator emu = new TerminalEmulator(new DummyOutput(), 40, 10, 10, 20, 100, null);
        feed(emu, "$ git s");
        assertEquals(0, emu.getCursorRow());
        assertEquals(7, emu.getCursorCol());

        feed(emu, oscSuggest(0, 7, true, "tatus --short"));
        TerminalEmulator.GhostSuggestion g = emu.getGhostSuggestion();
        assertNotNull(g);
        assertEquals(0, g.row);
        assertEquals(7, g.col);
        assertTrue(g.cursorAtEnd);
        assertEquals("tatus --short", g.suffix);
        assertTrue(emu.canAcceptGhostAtCursor());
        assertTrue(emu.isPointInsideGhost(0, 7));
        assertTrue(emu.isPointInsideGhost(0, 19));
        assertFalse(emu.isPointInsideGhost(0, 3));

        // Optimistic local char typing trims first matching char case-insensitively.
        emu.onLocalTypedChar('T');
        g = emu.getGhostSuggestion();
        assertNotNull(g);
        assertEquals(8, g.col);
        assertEquals("atus --short", g.suffix);
        assertTrue(emu.canAcceptGhostAtCursor());

        // Accept next word includes trailing space.
        assertEquals("atus ", emu.consumeGhostNextWord());
        g = emu.getGhostSuggestion();
        assertNotNull(g);
        assertEquals(13, g.col);
        assertEquals("--short", g.suffix);

        // Accept remaining suffix.
        assertEquals("--short", emu.consumeGhostAll());
        assertNull(emu.getGhostSuggestion());
        assertFalse(emu.canAcceptGhostAtCursor());
    }

    @Test
    public void clearsOnOscClearResizeAndAltScreen() {
        TerminalEmulator emu = new TerminalEmulator(new DummyOutput(), 40, 10, 10, 20, 100, null);
        feed(emu, "$ docker ");
        feed(emu, oscSuggest(0, 9, true, "compose up -d"));
        assertNotNull(emu.getGhostSuggestion());

        // Non-matching local char hides ghost immediately.
        emu.onLocalTypedChar('x');
        assertNull(emu.getGhostSuggestion());

        // Restore and clear via OSC 7771;c.
        feed(emu, oscSuggest(0, 9, true, "compose up -d"));
        assertNotNull(emu.getGhostSuggestion());
        feed(emu, "\033]7771;c\033\\");
        assertNull(emu.getGhostSuggestion());

        // Suppressed inside alt screen and cleared on resize.
        feed(emu, oscSuggest(0, 9, true, "compose up -d"));
        feed(emu, "\033[?1049h");
        assertNull(emu.getGhostSuggestion());
        feed(emu, "\033[?1049l");
        assertNotNull(emu.getGhostSuggestion());
        emu.resize(50, 12, 10, 20);
        assertNull(emu.getGhostSuggestion());
    }
}
