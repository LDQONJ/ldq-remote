package com.freerdp.freerdpcore.services;

import android.content.Context;
import android.graphics.Bitmap;
import android.util.Log;

import java.util.concurrent.ConcurrentHashMap;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Clean JNI bridge matching the native symbols and callbacks of upstream FreeRDP's
 * libfreerdp-android.so without coupling to the sample app's Room/SQLCipher/GlobalApp classes.
 */
public class LibFreeRDP {
    private static final String TAG = "LibFreeRDP";

    // Must match JAVA_LIBFREERDP_CLASS constructor lookup in android_jni_callback.c
    public LibFreeRDP() {}

    public static final int KBD_MOD_LSHIFT = 0x01;
    public static final int KBD_MOD_RSHIFT = 0x02;
    public static final int KBD_MOD_LMENU = 0x04;
    public static final int KBD_MOD_RMENU = 0x08;
    public static final int KBD_MOD_LCONTROL = 0x10;
    public static final int KBD_MOD_RCONTROL = 0x20;
    public static final int KBD_MOD_LWIN = 0x40;
    public static final int KBD_MOD_RWIN = 0x80;

    public static final int EXPERIMENTAL_REMOTEAPP = 0;
    public static final int EXPERIMENTAL_CAMERA = 1;

    public interface CallbackHandler {
        void onPreConnect(long instance);
        void onConnectionSuccess(long instance);
        void onConnectionFailure(long instance);
        void onDisconnecting(long instance);
        void onDisconnected(long instance);
        void onReconnecting(long instance);
        void onSettingsChanged(int width, int height, int bpp);
        void onGraphicsUpdate(int x, int y, int width, int height);
        void onGraphicsResize(int width, int height, int bpp);
        boolean onAuthenticate(StringBuilder username, StringBuilder domain, StringBuilder password);
        int onVerifyCertificateEx(
            String host,
            long port,
            String commonName,
            String subject,
            String issuer,
            String fingerprint,
            long flags
        );
        void onRemoteClipboardChanged(String data);
        void onPointerSet(int[] pixels, int width, int height, int hotX, int hotY);
        void onPointerSetNull();
        void onPointerSetDefault();
    }

    private static final ConcurrentHashMap<Long, CallbackHandler> handlers = new ConcurrentHashMap<>();
    private static final Object instanceStateLock = new Object();
    private static final java.util.HashSet<Long> runningInstances = new java.util.HashSet<>();
    private static volatile boolean librariesLoaded = false;
    private static volatile boolean mHasH264 = false;
    private static volatile String loadError = null;

    private static synchronized void ensureLoaded() {
        if (librariesLoaded) {
            return;
        }
        try {
            try {
                System.loadLibrary("c++_shared");
            } catch (UnsatisfiedLinkError ignored) {
                // System or dependency loading may already resolve libc++_shared.so
            }
            System.loadLibrary("freerdp-android");
            String version = freerdp_get_jni_version();
            String[] versions = version.split("[\\.-]");
            if (versions.length > 0) {
                System.loadLibrary("freerdp-client" + versions[0]);
                System.loadLibrary("freerdp" + versions[0]);
                System.loadLibrary("winpr" + versions[0]);
            }
            Pattern pattern = Pattern.compile("^(\\d+)\\.(\\d+)\\.(\\d+).*");
            Matcher matcher = pattern.matcher(version);
            if (matcher.matches() && matcher.groupCount() >= 3) {
                int major = Integer.parseInt(matcher.group(1));
                int minor = Integer.parseInt(matcher.group(2));
                int patch = Integer.parseInt(matcher.group(3));
                if (major > 2 || minor > 5 || (minor == 5 && patch >= 1)) {
                    mHasH264 = freerdp_has_h264();
                }
            }
            librariesLoaded = true;
            loadError = null;
            Log.i(TAG, "Loaded FreeRDP native library " + version + ", H264=" + mHasH264);
        } catch (Throwable t) {
            loadError = t.getMessage();
            Log.e(TAG, "Failed to load FreeRDP native libraries", t);
            throw t;
        }
    }

    public static boolean isAvailable() {
        try {
            ensureLoaded();
            return true;
        } catch (Throwable ignored) {
            return false;
        }
    }

    public static String getLoadError() {
        return loadError;
    }

    public static boolean hasH264Support() {
        ensureLoaded();
        return mHasH264;
    }

    public static void registerHandler(long instance, CallbackHandler handler) {
        handlers.put(instance, handler);
    }

    public static void unregisterHandler(long instance) {
        handlers.remove(instance);
    }

    public static long newInstance(Context context) {
        ensureLoaded();
        return freerdp_new(context);
    }

    public static void freeInstance(long instance) {
        if (instance == 0) {
            return;
        }
        synchronized (instanceStateLock) {
            if (runningInstances.contains(instance)) {
                freerdp_disconnect(instance);
            }
            long deadline = System.currentTimeMillis() + 5000L;
            while (runningInstances.contains(instance)) {
                long remaining = deadline - System.currentTimeMillis();
                if (remaining <= 0) {
                    Log.w(TAG, "Timed out waiting for FreeRDP thread to exit before freeInstance");
                    break;
                }
                try {
                    instanceStateLock.wait(remaining);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    break;
                }
            }
        }
        unregisterHandler(instance);
        freerdp_free(instance);
    }

    public static boolean parseArguments(long instance, String[] args) {
        return freerdp_parse_arguments(instance, args);
    }

    public static boolean connect(long instance) {
        synchronized (instanceStateLock) {
            runningInstances.add(instance);
        }
        boolean started = freerdp_connect(instance);
        if (!started) {
            synchronized (instanceStateLock) {
                runningInstances.remove(instance);
                instanceStateLock.notifyAll();
            }
        }
        return started;
    }

    public static boolean disconnect(long instance) {
        return freerdp_disconnect(instance);
    }

    public static void setForeground(long instance, boolean foreground) {
        freerdp_set_foreground(instance, foreground);
    }

    public static boolean updateGraphics(long instance, Bitmap bitmap, int x, int y, int width, int height) {
        return freerdp_update_graphics(instance, bitmap, x, y, width, height);
    }

    public static boolean sendCursorEvent(long instance, int x, int y, int flags) {
        return freerdp_send_cursor_event(instance, x, y, flags);
    }

    public static boolean sendKeyEvent(long instance, int virtualKeyCode, boolean down) {
        return freerdp_send_key_event(instance, virtualKeyCode, down);
    }

    public static boolean sendUnicodeKeyEvent(long instance, int unicodeCode, boolean down) {
        return freerdp_send_unicodekey_event(instance, unicodeCode, down);
    }

    public static boolean sendClipboardData(long instance, String text) {
        return freerdp_send_clipboard_data(instance, text);
    }

    public static boolean sendMonitorLayout(long instance, int width, int height) {
        return freerdp_send_monitor_layout(instance, width, height);
    }

    public static String getLastErrorString(long instance) {
        if (instance == 0) {
            return "";
        }
        String err = freerdp_get_last_error_string(instance);
        return err != null ? err : "";
    }

    public static void setTargetBandwidthKbps(long instance, int targetKbps) {
        if (instance != 0) {
            freerdp_set_target_bandwidth_kbps(instance, Math.max(0, targetKbps));
        }
    }

    public static long[] getConnectionStats(long instance) {
        if (instance == 0) {
            return null;
        }
        return freerdp_get_connection_stats(instance);
    }

    public static String getVersion() {
        ensureLoaded();
        return freerdp_get_version();
    }

    // --- Native methods exported by libfreerdp-android.so ---
    private static native boolean freerdp_has_h264();
    private static native boolean freerdp_has_camera_redirection();
    private static native String freerdp_get_jni_version();
    private static native String freerdp_get_version();
    private static native String freerdp_get_build_revision();
    private static native String freerdp_get_build_config();
    private static native long freerdp_new(Context context);
    private static native void freerdp_free(long inst);
    private static native boolean freerdp_parse_arguments(long inst, String[] args);
    private static native boolean freerdp_connect(long inst);
    private static native boolean freerdp_disconnect(long inst);
    private static native void freerdp_set_foreground(long inst, boolean foreground);
    private static native boolean freerdp_update_graphics(long inst, Bitmap bitmap, int x, int y, int width, int height);
    private static native boolean freerdp_send_cursor_event(long inst, int x, int y, int flags);
    private static native boolean freerdp_send_key_event(long inst, int keycode, boolean down);
    private static native boolean freerdp_send_unicodekey_event(long inst, int keycode, boolean down);
    private static native boolean freerdp_send_key_as_unicode_event(long inst, int keycode, String text, int modmask, boolean down);
    private static native boolean freerdp_is_unicode_input_supported(long inst);
    private static native boolean freerdp_send_clipboard_data(long inst, String data);
    private static native boolean freerdp_send_clipboard_image_data(long inst, byte[] data, String mimeType);
    private static native boolean freerdp_send_monitor_layout(long inst, int width, int height);
    private static native String freerdp_get_last_error_string(long inst);
    private static native void freerdp_set_target_bandwidth_kbps(long inst, int targetKbps);
    private static native long[] freerdp_get_connection_stats(long inst);

    // --- Static callbacks invoked from native android_freerdp.c ---
    private static void OnPreConnect(long inst) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onPreConnect(inst);
    }

    private static void OnConnectionSuccess(long inst) {
        synchronized (instanceStateLock) {
            runningInstances.add(inst);
            instanceStateLock.notifyAll();
        }
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onConnectionSuccess(inst);
    }

    private static void OnConnectionFailure(long inst) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onConnectionFailure(inst);
        synchronized (instanceStateLock) {
            runningInstances.remove(inst);
            instanceStateLock.notifyAll();
        }
    }

    private static void OnDisconnecting(long inst) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onDisconnecting(inst);
    }

    private static void OnDisconnected(long inst) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onDisconnected(inst);
        synchronized (instanceStateLock) {
            runningInstances.remove(inst);
            instanceStateLock.notifyAll();
        }
    }

    private static void OnReconnecting(long inst) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onReconnecting(inst);
    }

    private static void OnSettingsChanged(long inst, int width, int height, int bpp) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onSettingsChanged(width, height, bpp);
    }

    private static boolean OnAuthenticate(
        long inst,
        StringBuilder username,
        StringBuilder domain,
        StringBuilder password
    ) {
        CallbackHandler h = handlers.get(inst);
        return h != null && h.onAuthenticate(username, domain, password);
    }

    private static boolean OnGatewayAuthenticate(
        long inst,
        StringBuilder username,
        StringBuilder domain,
        StringBuilder password
    ) {
        CallbackHandler h = handlers.get(inst);
        return h != null && h.onAuthenticate(username, domain, password);
    }

    private static String nonNull(String value) {
        return value != null ? value : "";
    }

    private static int OnVerifyCertificateEx(
        long inst,
        String host,
        long port,
        String commonName,
        String subject,
        String issuer,
        String fingerprint,
        long flags
    ) {
        CallbackHandler h = handlers.get(inst);
        return h != null
            ? h.onVerifyCertificateEx(
                nonNull(host),
                port,
                nonNull(commonName),
                nonNull(subject),
                nonNull(issuer),
                nonNull(fingerprint),
                flags
            )
            : 0;
    }

    private static int OnVerifyChangedCertificateEx(
        long inst,
        String host,
        long port,
        String commonName,
        String subject,
        String issuer,
        String fingerprint,
        String oldSubject,
        String oldIssuer,
        String oldFingerprint,
        long flags
    ) {
        CallbackHandler h = handlers.get(inst);
        return h != null
            ? h.onVerifyCertificateEx(
                nonNull(host),
                port,
                nonNull(commonName),
                nonNull(subject),
                nonNull(issuer),
                nonNull(fingerprint),
                flags
            )
            : 0;
    }

    private static boolean OnExperimentalFeature(long inst, int feature) {
        return false;
    }

    private static void OnGraphicsUpdate(long inst, int x, int y, int width, int height) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onGraphicsUpdate(x, y, width, height);
    }

    private static void OnGraphicsResize(long inst, int width, int height, int bpp) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onGraphicsResize(width, height, bpp);
    }

    private static void OnRemoteClipboardChanged(long inst, String data) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onRemoteClipboardChanged(data);
    }

    private static void OnRemoteClipboardImageChanged(long inst, byte[] data) {
        // Text clipboard is handled; image clipboard unused for now.
    }

    private static void OnPointerSet(long inst, int[] pixels, int width, int height, int hotX, int hotY) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onPointerSet(pixels, width, height, hotX, hotY);
    }

    private static void OnPointerSetNull(long inst) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onPointerSetNull();
    }

    private static void OnPointerSetDefault(long inst) {
        CallbackHandler h = handlers.get(inst);
        if (h != null) h.onPointerSetDefault();
    }

    private static void OnRailWindowUpdate(long inst, long windowId, int width, int height, int[] pixels) {}
    private static void OnRailWindowMove(long inst, long windowId, int x, int y, int w, int h) {}
    private static void OnRailWindowHide(long inst, long windowId) {}
    private static void OnRailWindowDestroy(long inst, long windowId) {}
    private static void OnRailSessionEnd(long inst) {}
    private static void OnRailMonitoredDesktop(long inst, long[] windowIds, long activeWindowId) {}
}
