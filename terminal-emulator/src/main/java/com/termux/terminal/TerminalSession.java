package com.termux.terminal;

import android.os.Handler;
import android.os.Looper;
import android.os.Message;

import java.nio.charset.StandardCharsets;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Remote terminal session backed by an external byte transport (e.g. QUIC tunnel),
 * driving {@link TerminalEmulator} without local /dev/ptmx or JNI dependencies.
 */
public final class TerminalSession extends TerminalOutput {

    public interface RemoteTransport {
        void sendToRemote(byte[] data, int offset, int count);
        void resizeRemote(int columns, int rows, int cellWidthPixels, int cellHeightPixels);
    }

    private static final int MSG_NEW_INPUT = 1;

    public final String mHandle = UUID.randomUUID().toString();

    TerminalEmulator mEmulator;

    /**
     * Buffered remote PTY output awaiting main-thread consumption by {@link #mEmulator}.
     */
    private static final class PendingChunk {
        final byte[] data;
        final boolean suppressNotifications;
        PendingChunk(byte[] data, boolean suppressNotifications) {
            this.data = data;
            this.suppressNotifications = suppressNotifications;
        }
    }

    final ByteQueue mProcessToTerminalIOQueue = new ByteQueue(256 * 1024);
    private final java.util.ArrayDeque<PendingChunk> mPendingChunks = new java.util.ArrayDeque<>();
    private final AtomicBoolean mNewInputMessagePending = new AtomicBoolean();
    private final byte[] mUtf8InputBuffer = new byte[5];

    TerminalSessionClient mClient;
    private RemoteTransport mRemoteTransport;
    private final Integer mTranscriptRows;

    private volatile boolean mRunning = true;
    private boolean mSuppressQueryReplies = true;
    private boolean mInAppend = false;
    private int mExitStatus;
    public String mSessionName;

    final Handler mMainThreadHandler = new MainThreadHandler(Looper.getMainLooper());

    public TerminalSession(Integer transcriptRows, TerminalSessionClient client, RemoteTransport remoteTransport) {
        this.mTranscriptRows = transcriptRows;
        this.mClient = client;
        this.mRemoteTransport = remoteTransport;
    }

    public void updateRemoteTransport(RemoteTransport remoteTransport) {
        this.mRemoteTransport = remoteTransport;
    }

    public void updateTerminalSessionClient(TerminalSessionClient client) {
        mClient = client;
        if (mEmulator != null) {
            mEmulator.updateTerminalSessionClient(client);
        }
    }

    /** Inform the attached remote pty of the new size and reflow or initialize the emulator. */
    public void updateSize(int columns, int rows, int cellWidthPixels, int cellHeightPixels) {
        if (mEmulator == null) {
            initializeEmulator(columns, rows, cellWidthPixels, cellHeightPixels);
        } else {
            mEmulator.resize(columns, rows, cellWidthPixels, cellHeightPixels);
            RemoteTransport transport = mRemoteTransport;
            if (transport != null && mRunning) {
                transport.resizeRemote(columns, rows, cellWidthPixels, cellHeightPixels);
            }
        }
    }

    public String getTitle() {
        return (mEmulator == null) ? null : mEmulator.getTitle();
    }

    public void initializeEmulator(int columns, int rows, int cellWidthPixels, int cellHeightPixels) {
        if (mEmulator != null) return;
        mEmulator = new TerminalEmulator(this, columns, rows, cellWidthPixels, cellHeightPixels, mTranscriptRows, mClient);
        drainPendingRemoteOutput();
    }

    /** Enqueue raw PTY bytes received from the remote host for rendering on the main thread. */
    public void appendRemoteOutput(byte[] data, int offset, int count) {
        appendRemoteOutput(data, offset, count, false);
    }

    /** Enqueue raw PTY bytes with optional notification suppression (for historical replay chunks). */
    public void appendRemoteOutput(byte[] data, int offset, int count, boolean suppressNotifications) {
        if (data == null || count <= 0) return;
        if (Looper.myLooper() == Looper.getMainLooper() && mEmulator != null) {
            drainPendingRemoteOutput();
            mEmulator.setNotificationsSuppressed(suppressNotifications);
            boolean prevInAppend = mInAppend;
            mInAppend = true;
            try {
                if (offset == 0) {
                    mEmulator.append(data, count);
                } else {
                    byte[] slice = java.util.Arrays.copyOfRange(data, offset, offset + count);
                    mEmulator.append(slice, count);
                }
            } finally {
                mInAppend = prevInAppend;
                mEmulator.setNotificationsSuppressed(false);
            }
            notifyScreenUpdate();
            return;
        }
        byte[] copy = java.util.Arrays.copyOfRange(data, offset, offset + count);
        synchronized (mPendingChunks) {
            mPendingChunks.addLast(new PendingChunk(copy, suppressNotifications));
        }
        if (mNewInputMessagePending.compareAndSet(false, true) &&
            !mMainThreadHandler.sendEmptyMessage(MSG_NEW_INPUT)) {
            mNewInputMessagePending.set(false);
        }
    }

    /** Convenience overload for main/IO threads receiving full byte arrays. */
    public void appendRemoteOutput(byte[] data) {
        if (data != null && data.length > 0) {
            appendRemoteOutput(data, 0, data.length, false);
        }
    }

    /** Convenience overload with explicit notification suppression flag. */
    public void appendRemoteOutput(byte[] data, boolean suppressNotifications) {
        if (data != null && data.length > 0) {
            appendRemoteOutput(data, 0, data.length, suppressNotifications);
        }
    }

    /** Forward user input bytes to the remote PTY transport. */
    @Override
    public void write(byte[] data, int offset, int count) {
        if (!mRunning || data == null || count <= 0) return;
        // Suppress TerminalEmulator auto-replies (CPR/DA/DECRQM/OSC 10-12/XTWINOPS) while
        // feeding remote PTY output: ldq-term-host's server emulator already answers queries
        // authoritatively, so client replies would arrive late and leak into the shell prompt.
        if (mInAppend && mSuppressQueryReplies) return;
        RemoteTransport transport = mRemoteTransport;
        if (transport != null) {
            transport.sendToRemote(data, offset, count);
        }
    }

    /** Write the Unicode code point to the terminal encoded in UTF-8. */
    public void writeCodePoint(boolean prependEscape, int codePoint) {
        if (codePoint > 1114111 || (codePoint >= 0xD800 && codePoint <= 0xDFFF)) {
            throw new IllegalArgumentException("Invalid code point: " + codePoint);
        }

        int bufferPosition = 0;
        if (prependEscape) mUtf8InputBuffer[bufferPosition++] = 27;

        if (codePoint <= 0b1111111) {
            mUtf8InputBuffer[bufferPosition++] = (byte) codePoint;
        } else if (codePoint <= 0b11111111111) {
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b11000000 | (codePoint >> 6));
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b10000000 | (codePoint & 0b111111));
        } else if (codePoint <= 0b1111111111111111) {
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b11100000 | (codePoint >> 12));
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b10000000 | ((codePoint >> 6) & 0b111111));
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b10000000 | (codePoint & 0b111111));
        } else {
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b11110000 | (codePoint >> 18));
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b10000000 | ((codePoint >> 12) & 0b111111));
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b10000000 | ((codePoint >> 6) & 0b111111));
            mUtf8InputBuffer[bufferPosition++] = (byte) (0b10000000 | (codePoint & 0b111111));
        }
        write(mUtf8InputBuffer, 0, bufferPosition);
    }

    public TerminalEmulator getEmulator() {
        return mEmulator;
    }

    public void notifyScreenUpdate() {
        if (mClient != null) {
            mClient.onTextChanged(this);
        }
    }

    public void reset() {
        if (mEmulator != null) {
            mEmulator.reset();
            notifyScreenUpdate();
        }
    }

    public void markExited(int exitCode, String message) {
        mRunning = false;
        mExitStatus = exitCode;
        if (message != null && !message.isEmpty()) {
            byte[] bytes = message.getBytes(StandardCharsets.UTF_8);
            appendRemoteOutput(bytes, 0, bytes.length, true);
        }
        if (mClient != null) {
            mClient.onSessionFinished(this);
        }
    }

    public void finishIfRunning() {
        if (mRunning) {
            mRunning = false;
            mProcessToTerminalIOQueue.close();
            synchronized (mPendingChunks) {
                mPendingChunks.clear();
            }
        }
    }

    public boolean isRunning() {
        return mRunning;
    }

    public int getExitStatus() {
        return mExitStatus;
    }

    @Override
    public void titleChanged(String oldTitle, String newTitle) {
        if (mClient != null) mClient.onTitleChanged(this);
    }

    @Override
    public void onCopyTextToClipboard(String text) {
        if (mClient != null) mClient.onCopyTextToClipboard(this, text);
    }

    @Override
    public void onPasteTextFromClipboard() {
        if (mClient != null) mClient.onPasteTextFromClipboard(this);
    }

    @Override
    public void onBell() {
        if (mClient != null) mClient.onBell(this);
    }

    @Override
    public void onTerminalNotification(String title, String body) {
        if (mClient != null) {
            mClient.onTerminalNotification(this, title == null ? "" : title, body == null ? "" : body);
        }
    }

    @Override
    public void onColorsChanged() {
        if (mClient != null) mClient.onColorsChanged(this);
    }

    private final byte[] mDrainBuffer = new byte[64 * 1024];

    private void drainPendingRemoteOutput() {
        if (mEmulator == null) return;
        boolean updated = false;
        while (true) {
            PendingChunk chunk;
            synchronized (mPendingChunks) {
                chunk = mPendingChunks.pollFirst();
            }
            if (chunk == null) break;
            mEmulator.setNotificationsSuppressed(chunk.suppressNotifications);
            boolean prevInAppend = mInAppend;
            mInAppend = true;
            try {
                mEmulator.append(chunk.data, chunk.data.length);
            } finally {
                mInAppend = prevInAppend;
                mEmulator.setNotificationsSuppressed(false);
            }
            updated = true;
        }
        while (true) {
            int bytesRead = mProcessToTerminalIOQueue.read(mDrainBuffer, false);
            if (bytesRead <= 0) break;
            boolean prevInAppend = mInAppend;
            mInAppend = true;
            try {
                mEmulator.append(mDrainBuffer, bytesRead);
            } finally {
                mInAppend = prevInAppend;
            }
            updated = true;
        }
        if (updated) {
            notifyScreenUpdate();
        }
    }

    class MainThreadHandler extends Handler {
        MainThreadHandler(Looper looper) {
            super(looper);
        }

        @Override
        public void handleMessage(Message msg) {
            if (msg.what == MSG_NEW_INPUT) {
                mNewInputMessagePending.set(false);
                drainPendingRemoteOutput();
            }
        }
    }
}
