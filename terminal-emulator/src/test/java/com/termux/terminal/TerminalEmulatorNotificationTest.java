package com.termux.terminal;

import static org.junit.Assert.assertEquals;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import org.junit.Test;

public class TerminalEmulatorNotificationTest {

    private static final class CapturedNotif {
        final boolean isBell;
        final String title;
        final String body;

        CapturedNotif(boolean isBell, String title, String body) {
            this.isBell = isBell;
            this.title = title;
            this.body = body;
        }

        @Override
        public String toString() {
            return (isBell ? "BEL" : "OSC") + "(" + title + "|" + body + ")";
        }
    }

    private TerminalEmulator newEmulator(List<CapturedNotif> events) {
        TerminalOutput output = new TerminalOutput() {
            @Override public void write(byte[] data, int offset, int count) {}
            @Override public void titleChanged(String oldTitle, String newTitle) {}
            @Override public void onCopyTextToClipboard(String text) {}
            @Override public void onPasteTextFromClipboard() {}
            @Override public void onBell() {
                events.add(new CapturedNotif(true, "", ""));
            }
            @Override public void onTerminalNotification(String title, String body) {
                events.add(new CapturedNotif(false, title == null ? "" : title, body == null ? "" : body));
            }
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
        return new TerminalEmulator(output, 80, 24, 8, 16, 200, client);
    }

    private static void feed(TerminalEmulator emu, String text) {
        byte[] bytes = text.getBytes(StandardCharsets.UTF_8);
        emu.append(bytes, bytes.length);
    }

    @Test
    public void parsesBelAndOsc9ExcludingProgressAndCwd() {
        List<CapturedNotif> events = new ArrayList<>();
        TerminalEmulator emu = newEmulator(events);

        feed(emu, "\u0007");
        feed(emu, "\u001B]9;Build succeeded!\u0007");
        feed(emu, "\u001B]9;Tests passed\u001B\\");
        // ConEmu progress + WT CWD must NOT fire notifications
        feed(emu, "\u001B]9;4;1;50\u0007");
        feed(emu, "\u001B]9;4\u0007");
        feed(emu, "\u001B]9;9;/home/ldq\u001B\\");

        assertEquals(3, events.size());
        assertEquals("BEL(|)", events.get(0).toString());
        assertEquals("OSC(|Build succeeded!)", events.get(1).toString());
        assertEquals("OSC(|Tests passed)", events.get(2).toString());
    }

    @Test
    public void parsesOsc777AndKittyOsc99ChunkedAndBase64() {
        List<CapturedNotif> events = new ArrayList<>();
        TerminalEmulator emu = newEmulator(events);

        feed(emu, "\u001B]777;notify;Claude Code;等待你的确认\u0007");
        feed(emu, "\u001B]99;i=job1:d=0:p=title;Deploy\u001B\\");
        feed(emu, "\u001B]99;i=job1:d=1:p=body:e=1;5ZCM5q2l5a6M5oiQ\u001B\\"); // UTF-8 "同步完成"
        // Capability queries / close / alive must be ignored
        feed(emu, "\u001B]99;i=q1:p=?;\u001B\\");
        feed(emu, "\u001B]99;i=job1:p=close;\u001B\\");

        assertEquals(2, events.size());
        assertEquals("OSC(Claude Code|等待你的确认)", events.get(0).toString());
        assertEquals("OSC(Deploy|同步完成)", events.get(1).toString());
    }

    @Test
    public void suppressesNotificationsDuringHistoricalReplay() {
        List<CapturedNotif> events = new ArrayList<>();
        TerminalEmulator emu = newEmulator(events);

        emu.setNotificationsSuppressed(true);
        feed(emu, "\u0007\u001B]9;Old alert\u0007\u001B]777;notify;Old;Body\u0007");
        emu.setNotificationsSuppressed(false);
        feed(emu, "\u001B]9;Live alert\u0007");

        assertEquals(1, events.size());
        assertEquals("OSC(|Live alert)", events.get(0).toString());
    }
}
