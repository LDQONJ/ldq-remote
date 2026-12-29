package com.termux.terminal;

import org.junit.Test;

import java.nio.charset.StandardCharsets;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertTrue;

public class TerminalEmulatorTuiExitTest {

    private static final class RecordingOutput extends TerminalOutput {
        final StringBuilder written = new StringBuilder();

        @Override
        public void write(byte[] data, int offset, int count) {
            written.append(new String(data, offset, count, StandardCharsets.UTF_8));
        }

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

    private static void feed(TerminalEmulator emu, String s) {
        byte[] bytes = s.getBytes(StandardCharsets.UTF_8);
        emu.append(bytes, bytes.length);
    }

    @Test
    public void osc133PromptHealsHiddenCursorOnPrimaryScreen() {
        RecordingOutput out = new RecordingOutput();
        TerminalEmulator emu = new TerminalEmulator(out, 80, 24, 10, 20, 200, null);

        feed(emu, "\u001b[?25l");
        assertFalse("cursor should be hidden after ?25l", emu.isCursorEnabled());

        // Inside alt screen, OSC 133;A must NOT force cursor visible.
        feed(emu, "\u001b[?1049h\u001b]133;A\u0007");
        assertFalse("cursor should remain hidden in alt screen", emu.isCursorEnabled());

        // Back on primary screen, OSC 133;A heals cursor visibility.
        feed(emu, "\u001b[?1049l\u001b]133;A\u0007");
        assertTrue("cursor should be healed on primary screen OSC 133;A", emu.isCursorEnabled());
    }

    @Test
    public void altScreenExitResetsScrollMarginsAndRestoresPrimaryCursor() {
        RecordingOutput out = new RecordingOutput();
        TerminalEmulator emu = new TerminalEmulator(out, 80, 24, 10, 20, 200, null);

        // Move primary cursor to row 10, col 5.
        feed(emu, "\u001b[11;6Hprompt$ ");
        int savedRow = emu.getCursorRow();
        int savedCol = emu.getCursorCol();

        // Enter alt screen, set restrictive scroll region, overwrite alt saved cursor with ESC 7, exit alt.
        feed(emu, "\u001b[?1049h\u001b[2;10r\u001b[1;1H\u001b7alt content\u001b[?1049l");

        assertEquals(savedRow, emu.getCursorRow());
        assertEquals(savedCol, emu.getCursorCol());

        // Verify full-screen vertical movement works past row 10 (margins were reset on alt exit).
        feed(emu, "\u001b[20;1Hbottom");
        assertEquals(19, emu.getCursorRow());
    }

    @Test
    public void osc7773TracksFramedModeState() {
        RecordingOutput out = new RecordingOutput();
        TerminalEmulator emu = new TerminalEmulator(out, 80, 24, 10, 20, 200, null);

        assertFalse(emu.isFramedMode());
        feed(emu, "\u001b]7773;1\u001b\\");
        assertTrue(emu.isFramedMode());
        feed(emu, "\u001b]7773;0\u001b\\");
        assertFalse(emu.isFramedMode());
        feed(emu, "\u001b]7773;1\u0007");
        assertTrue(emu.isFramedMode());
        emu.reset();
        assertFalse(emu.isFramedMode());
    }
}
