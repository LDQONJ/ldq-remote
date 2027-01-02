package com.termux.view;

import android.annotation.SuppressLint;
import android.annotation.TargetApi;
import android.app.Activity;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.graphics.Canvas;
import android.graphics.DashPathEffect;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.Typeface;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.text.Editable;
import android.text.InputType;
import android.text.TextUtils;
import android.util.AttributeSet;
import android.util.TypedValue;
import android.view.ActionMode;
import android.view.ContentInfo;
import android.view.HapticFeedbackConstants;
import android.view.InputDevice;
import android.view.KeyCharacterMap;
import android.view.KeyEvent;
import android.view.Menu;
import android.view.MotionEvent;
import android.view.PointerIcon;
import android.view.View;
import android.view.ViewConfiguration;
import android.view.ViewTreeObserver;
import android.view.accessibility.AccessibilityManager;
import android.view.autofill.AutofillManager;
import android.view.autofill.AutofillValue;
import android.view.inputmethod.BaseInputConnection;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputConnection;
import android.view.inputmethod.InputContentInfo;
import android.os.Bundle;
import android.widget.Scroller;
import android.widget.Toast;

import java.util.Locale;
import java.util.Objects;

import androidx.annotation.Nullable;
import androidx.annotation.RequiresApi;

import com.termux.terminal.KeyHandler;
import com.termux.terminal.TerminalColors;
import com.termux.terminal.TerminalEmulator;
import com.termux.terminal.TerminalSession;
import com.termux.terminal.TextStyle;
import com.termux.view.textselection.TextSelectionCursorController;

/** View displaying and interacting with a {@link TerminalSession}. */
public final class TerminalView extends View {

    /** Log terminal view key and IME events. */
    private static boolean TERMINAL_VIEW_KEY_LOGGING_ENABLED = false;

    /** The currently displayed terminal session, whose emulator is {@link #mEmulator}. */
    public TerminalSession mTermSession;
    /** Our terminal emulator whose session is {@link #mTermSession}. */
    public TerminalEmulator mEmulator;

    public TerminalRenderer mRenderer;

    public TerminalViewClient mClient;

    private TextSelectionCursorController mTextSelectionCursorController;

    private Handler mTerminalCursorBlinkerHandler;
    private TerminalCursorBlinkerRunnable mTerminalCursorBlinkerRunnable;
    private int mTerminalCursorBlinkerRate;
    private boolean mCursorInvisibleIgnoreOnce;
    public static final int TERMINAL_CURSOR_BLINK_RATE_MIN = 100;
    public static final int TERMINAL_CURSOR_BLINK_RATE_MAX = 2000;

    /** The top row of text to display. Ranges from -activeTranscriptRows to 0. */
    int mTopRow;
    int[] mDefaultSelectors = new int[]{-1,-1,-1,-1};

    float mScaleFactor = 1.f;
    final GestureAndScaleRecognizer mGestureRecognizer;

    /** Keep track of where mouse touch event started which we report as mouse scroll. */
    private int mMouseScrollStartX = -1, mMouseScrollStartY = -1;
    /** Keep track of the time when a touch event leading to sending mouse scroll events started. */
    private long mMouseStartDownTime = -1;

    final Scroller mScroller;

    /** What was left in from scrolling movement. */
    float mScrollRemainder;

    /** If non-zero, this is the last unicode code point received if that was a combining character. */
    int mCombiningAccent;

    /** Callbacks tailored for ldq-rdp remote terminal host integration. */
    public interface LdqTerminalCallbacks {
        default void onTerminalSizeChanged(int cols, int rows) {}
        default void onSelectionStateChanged(String selectedText, boolean isFinalSelection) {}
        default void onAutoCopySelection(String selectedText) {}
        default void onAutoCopySelectionSingleLine(String selectedText) { onAutoCopySelection(selectedText); }
        default void onRequestPaste() {}
        default void onPasteImageUri(Uri uri, @Nullable Runnable onDone) {}
        default void onPointerClickNonTracked() {}
        default void onNativeTap(boolean wasMouseTracked) {}
        default void onUserScroll() {}
        default void onTwoFingerTap() {}
        default void onThreeFingerSwipe(boolean isNextTab) {}
        default void onPinchScale(float scaleFactor, boolean isFinal) {}
        default void onPanStateChanged(boolean canPanUp, boolean canPanDown) {}
        default void onCursorAnchorChanged(int leftPx, int topPx, int bottomPx) {}
        default void onEmptyBackspace() {}
        default boolean shouldHideSystemPointer(MotionEvent event) { return false; }
        default boolean onHardwareKey(int keyCode, boolean isDown, KeyEvent event) { return false; }
    }

    private LdqTerminalCallbacks mLdqCallbacks;
    private volatile boolean mAllowSystemIme = false;
    private boolean mUseSystemActionMode = false;
    private boolean mNaturalScroll = true;
    private int mTuiWheelLines = 3;
    private int mContrastBoostMode = TerminalRenderer.CONTRAST_BOOST_BALANCED;
    private boolean mLastScrollMouseTracking = false;
    private boolean mLastPointerWheelMouseTracking = false;
    private boolean mAutoCopySelection = false;
    private boolean mInlineSuggestEnabled = true;
    private boolean mNativeTouchEnabled = true;
    private int mBackgroundColor = 0xFF0C0C0C;
    private final Paint mBgPaint = new Paint();
    private String mImePreeditText = "";
    private int mImePreeditCursorBytePos = 0;
    private final Paint mPreeditTextPaint = new Paint();
    private final Paint mPreeditCjkPaint = new Paint();
    private final Paint mPreeditBgPaint = new Paint();
    private final Paint mPreeditCaretPaint = new Paint();
    private final Paint mPreeditUnderlinePaint = new Paint();
    private final Path mPreeditUnderlinePath = new Path();
    private float mLastPreeditUnderlineStrokePx = -1f;
    private final int[] mPreeditAnchorOut = new int[3];
    private int mSelectionAccentColor = 0xFF3B82F6;
    private int mBottomOverlapPx = 0;
    private int mViewportPanY = 0;
    private int mManualPanOffsetY = 0;
    private final Runnable mDeferredPanDownRunnable = new Runnable() {
        @Override
        public void run() {
            applyAutoEnsureCursorVisible(false);
        }
    };
    private int mContentPaddingLeft = 0;
    private int mBaseContentPaddingTop = 0;
    private int mContentPaddingTop = 0;
    private int mContentPaddingRight = 0;
    private int mContentPaddingBottom = 0;
    private boolean mBottomAlignGrid = true;
    private int mLastCursorAnchorLeft = Integer.MIN_VALUE;
    private int mLastCursorAnchorTop = Integer.MIN_VALUE;
    private int mLastCursorAnchorBottom = Integer.MIN_VALUE;

    // Physical pointer selection tracking (mouse / trackpad / captured pointer)
    private boolean mMouseSelecting = false;
    private int mMouseAnchorCol = -1;
    private int mMouseAnchorRow = -1;
    private int mMouseLastMoveCol = -1;
    private int mMouseLastMoveRow = -1;
    private boolean mMouseDragged = false;
    private int mMouseClickCount = 0;
    private long mLastMouseDownTimeMs = 0L;
    private float mLastMouseDownX = 0f;
    private float mLastMouseDownY = 0f;
    private int mLastMouseDownRow = -1;
    private boolean mLastMouseClickDragged = false;
    private int mMouseDownBtnCode = -1;
    private boolean mRightMouseForwarded = false;
    private final int[] mMouseAnchorRange = new int[4];
    private final int[] mMouseTempRange = new int[4];
    private final long mMouseDoubleClickTimeoutMs;
    private final float mMouseDoubleClickSlopPx;
    private float mPointerWheelRemainder = 0f;

    // Borderless overlay scrollbar (normal scrollback only; hidden in TUI alternate buffer / mouse tracking)
    private final Paint mScrollbarPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final float mScrollbarWidthRestPx;
    private final float mScrollbarWidthActivePx;
    private final float mScrollbarRightMarginPx;
    private final float mScrollbarMinThumbHeightPx;
    private final float mScrollbarTouchHitWidthPx;
    private final float mScrollbarMouseHitWidthPx;
    private boolean mScrollbarDragging = false;
    private boolean mScrollbarDragByMouse = false;
    private int mScrollbarDragPointerId = MotionEvent.INVALID_POINTER_ID;
    private float mScrollbarDragOffsetY = 0f;
    private boolean mScrollbarHovered = false;

    /** Pure geometry snapshot for the borderless overlay scrollbar (testable on JVM). */
    public static final class ScrollbarMetrics {
        public final float trackTop;
        public final float trackBottom;
        public final float thumbTop;
        public final float thumbBottom;
        public final int historyRows;
        public final float scrollablePx;

        ScrollbarMetrics(float trackTop, float trackBottom, float thumbTop, float thumbBottom, int historyRows, float scrollablePx) {
            this.trackTop = trackTop;
            this.trackBottom = trackBottom;
            this.thumbTop = thumbTop;
            this.thumbBottom = thumbBottom;
            this.historyRows = historyRows;
            this.scrollablePx = scrollablePx;
        }
    }

    public static ScrollbarMetrics computeScrollbarMetrics(
        int visibleRows,
        int historyRows,
        int topRow,
        float trackTop,
        float trackBottom,
        float minThumbHeightPx
    ) {
        if (historyRows <= 0 || visibleRows <= 0 || trackBottom <= trackTop) {
            return null;
        }
        float trackHeight = trackBottom - trackTop;
        float totalRows = historyRows + visibleRows;
        float rawThumbH = trackHeight * (visibleRows / totalRows);
        float thumbH = Math.min(trackHeight, Math.max(Math.min(minThumbHeightPx, trackHeight), rawThumbH));
        float scrollablePx = Math.max(0f, trackHeight - thumbH);
        int clampedTop = Math.max(-historyRows, Math.min(0, topRow));
        float progress = (clampedTop + historyRows) / (float) historyRows;
        float thumbTop = trackTop + scrollablePx * progress;
        return new ScrollbarMetrics(trackTop, trackBottom, thumbTop, thumbTop + thumbH, historyRows, scrollablePx);
    }

    public static int topRowFromThumbTop(float thumbTop, ScrollbarMetrics metrics) {
        if (metrics == null || metrics.historyRows <= 0 || metrics.scrollablePx <= 0.5f) {
            return 0;
        }
        float progress = (thumbTop - metrics.trackTop) / metrics.scrollablePx;
        if (progress < 0f) progress = 0f;
        else if (progress > 1f) progress = 1f;
        int topRow = Math.round(progress * metrics.historyRows) - metrics.historyRows;
        return Math.max(-metrics.historyRows, Math.min(0, topRow));
    }

    // Multi-finger touch tracking (2-finger tap -> context pill, 3-finger swipe -> tab switch)
    private static final int MULTI_LOCK_NONE = 0;
    private static final int MULTI_LOCK_SCROLL = 1;
    private static final int MULTI_LOCK_PINCH = 2;
    private final float mTouchSlopPx;
    private final float mThreeFingerSwipeThresholdPx;
    private boolean mTwoFingerPending = false;
    private long mTwoFingerDownTimeMs = 0L;
    private float mTwoFingerDownX0, mTwoFingerDownY0, mTwoFingerDownX1, mTwoFingerDownY1;
    private float mTwoFingerDownSpan = 0f;
    private boolean mThreeFingerPending = false;
    private boolean mThreeFingerTriggered = false;
    private float mThreeFingerStartAvgX = 0f;
    private boolean mMultiTouchSawThreeOrMore = false;
    private boolean mMultiTouchConsumed = false;
    private boolean mMultiTouchSuppressRemaining = false;
    private boolean mScaleActive = false;
    private int mMultiTouchLock = MULTI_LOCK_NONE;
    private int mLastTouchPointerCount = 0;

    /**
     * The current AutoFill type returned for {@link View#getAutofillType()} by {@link #getAutofillType()}.
     *
     * The default is {@link #AUTOFILL_TYPE_NONE} so that AutoFill UI, like toolbar above keyboard
     * is not shown automatically, like on Activity starts/View create. This value should be updated
     * to required value, like {@link #AUTOFILL_TYPE_TEXT} before calling
     * {@link AutofillManager#requestAutofill(View)} so that AutoFill UI shows. The updated value
     * set will automatically be restored to {@link #AUTOFILL_TYPE_NONE} in
     * {@link #autofill(AutofillValue)} so that AutoFill UI isn't shown anymore by calling
     * {@link #resetAutoFill()}.
     */
    @RequiresApi(api = Build.VERSION_CODES.O)
    private int mAutoFillType = AUTOFILL_TYPE_NONE;

    /**
     * The current AutoFill type returned for {@link View#getImportantForAutofill()} by
     * {@link #getImportantForAutofill()}.
     *
     * The default is {@link #IMPORTANT_FOR_AUTOFILL_NO} so that view is not considered important
     * for AutoFill. This value should be updated to required value, like
     * {@link #IMPORTANT_FOR_AUTOFILL_YES} before calling {@link AutofillManager#requestAutofill(View)}
     * so that Android and apps consider the view as important for AutoFill to process the request.
     * The updated value set will automatically be restored to {@link #IMPORTANT_FOR_AUTOFILL_NO} in
     * {@link #autofill(AutofillValue)} by calling {@link #resetAutoFill()}.
     */
    @RequiresApi(api = Build.VERSION_CODES.O)
    private int mAutoFillImportance = IMPORTANT_FOR_AUTOFILL_NO;

    /**
     * The current AutoFill hints returned for {@link View#getAutofillHints()} ()} by {@link #getAutofillHints()} ()}.
     *
     * The default is an empty `string[]`. This value should be updated to required value. The
     * updated value set will automatically be restored an empty `string[]` in
     * {@link #autofill(AutofillValue)} by calling {@link #resetAutoFill()}.
     */
    private String[] mAutoFillHints = new String[0];

    private final boolean mAccessibilityEnabled;

    /** The {@link KeyEvent} is generated from a virtual keyboard, like manually with the {@link KeyEvent#KeyEvent(int, int)} constructor. */
    public final static int KEY_EVENT_SOURCE_VIRTUAL_KEYBOARD = KeyCharacterMap.VIRTUAL_KEYBOARD; // -1

    /** The {@link KeyEvent} is generated from a non-physical device, like if 0 value is returned by {@link KeyEvent#getDeviceId()}. */
    public final static int KEY_EVENT_SOURCE_SOFT_KEYBOARD = 0;

    private static final String LOG_TAG = "TerminalView";

    public TerminalView(Context context, AttributeSet attributes) { // NO_UCD (unused code)
        super(context, attributes);
        setDefaultFocusHighlightEnabled(false);
        setForeground(null);
        mTouchSlopPx = ViewConfiguration.get(context).getScaledTouchSlop();
        mMouseDoubleClickTimeoutMs = ViewConfiguration.getDoubleTapTimeout();
        mMouseDoubleClickSlopPx = mTouchSlopPx;
        mThreeFingerSwipeThresholdPx = TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP, 42f, context.getResources().getDisplayMetrics()
        );
        mScrollbarWidthRestPx = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 4f, context.getResources().getDisplayMetrics());
        mScrollbarWidthActivePx = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 6f, context.getResources().getDisplayMetrics());
        mScrollbarRightMarginPx = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 2.5f, context.getResources().getDisplayMetrics());
        mScrollbarMinThumbHeightPx = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 32f, context.getResources().getDisplayMetrics());
        mScrollbarTouchHitWidthPx = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 24f, context.getResources().getDisplayMetrics());
        mScrollbarMouseHitWidthPx = TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 14f, context.getResources().getDisplayMetrics());
        mGestureRecognizer = new GestureAndScaleRecognizer(context, new GestureAndScaleRecognizer.Listener() {

            boolean scrolledWithFinger;

            @Override
            public boolean onUp(MotionEvent event) {
                mScrollRemainder = 0.0f;
                boolean wasScrolled = scrolledWithFinger;
                scrolledWithFinger = false;
                boolean suppressClick = mMultiTouchConsumed
                    || mMultiTouchSuppressRemaining
                    || mMultiTouchSawThreeOrMore
                    || mMultiTouchLock != MULTI_LOCK_NONE
                    || mScaleActive
                    || mGestureRecognizer.isInProgress();
                if (mEmulator != null && mEmulator.isMouseTrackingActive()
                    && !event.isFromSource(InputDevice.SOURCE_MOUSE)
                    && !isSelectingText()
                    && !wasScrolled
                    && !suppressClick) {
                    sendMouseEventCode(event, TerminalEmulator.MOUSE_LEFT_BUTTON, true);
                    sendMouseEventCode(event, TerminalEmulator.MOUSE_LEFT_BUTTON, false);
                    return true;
                }
                return false;
            }

            @Override
            public boolean onSingleTapUp(MotionEvent event) {
                if (mEmulator == null || mMultiTouchConsumed || mMultiTouchSuppressRemaining) return true;

                if (isSelectingText()) {
                    stopTextSelectionMode(true);
                    return true;
                }
                if (mInlineSuggestEnabled && mTopRow == 0 && !mEmulator.isMouseTrackingActive()
                    && mEmulator.canAcceptGhostAtCursor() && mTermSession != null) {
                    int[] colRow = getColumnAndRow(event, false);
                    if (mEmulator.isPointInsideGhost(colRow[1], colRow[0])) {
                        String accepted = mEmulator.consumeGhostAll();
                        if (accepted != null && !accepted.isEmpty()) {
                            mTermSession.write(accepted);
                            invalidate();
                            return true;
                        }
                    }
                }
                if (mAllowSystemIme) {
                    requestFocus();
                }
                boolean tracked = mEmulator.isMouseTrackingActive();
                if (mClient != null) mClient.onSingleTapUp(event);
                if (mLdqCallbacks != null) mLdqCallbacks.onNativeTap(tracked);
                return true;
            }

            @Override
            public boolean onScroll(MotionEvent e, float distanceX, float distanceY) {
                if (mEmulator == null || mTwoFingerPending || mThreeFingerPending) return true;
                if (mMultiTouchLock == MULTI_LOCK_PINCH || mScaleActive || mGestureRecognizer.isInProgress()) {
                    return true;
                }
                if (mLastTouchPointerCount == 2 && mMultiTouchLock == MULTI_LOCK_NONE) {
                    return true;
                }
                if (mLdqCallbacks != null) mLdqCallbacks.onUserScroll();
                if (mEmulator.isMouseTrackingActive() && e.isFromSource(InputDevice.SOURCE_MOUSE)) {
                    sendMouseEventCode(e, TerminalEmulator.MOUSE_LEFT_BUTTON_MOVED, true);
                } else {
                    scrolledWithFinger = true;
                    boolean mouseTracking = mEmulator.isMouseTrackingActive();
                    if (mouseTracking != mLastScrollMouseTracking) {
                        mScrollRemainder = 0.0f;
                        mLastScrollMouseTracking = mouseTracking;
                    }
                    float stepPx = mRenderer.mFontLineSpacing * (mouseTracking && !e.isFromSource(InputDevice.SOURCE_MOUSE)
                        ? Math.max(1, mTuiWheelLines)
                        : 1f);
                    float effectiveDy = mNaturalScroll ? distanceY : -distanceY;
                    effectiveDy += mScrollRemainder;
                    int deltaRows = (int) (effectiveDy / stepPx);
                    mScrollRemainder = effectiveDy - deltaRows * stepPx;
                    if (!e.isFromSource(InputDevice.SOURCE_MOUSE) && (deltaRows != 0 || Math.abs(effectiveDy) >= mRenderer.mFontLineSpacing)) {
                        mMultiTouchLock = MULTI_LOCK_SCROLL;
                    }
                    if (deltaRows != 0) {
                        doScroll(e, deltaRows);
                    }
                }
                return true;
            }

            @Override
            public boolean onScale(float focusX, float focusY, float scale) {
                if (mEmulator == null || isSelectingText() || mMultiTouchSawThreeOrMore ||
                    mThreeFingerPending || mThreeFingerTriggered || mMultiTouchLock == MULTI_LOCK_SCROLL) {
                    return true;
                }
                mMultiTouchLock = MULTI_LOCK_PINCH;
                mScaleActive = true;
                mTwoFingerPending = false;
                mScaleFactor *= scale;
                if (mClient != null) mScaleFactor = mClient.onScale(mScaleFactor);
                if (mLdqCallbacks != null) mLdqCallbacks.onPinchScale(mScaleFactor, false);
                return true;
            }

            @Override
            public void onScaleEnd() {
                boolean wasActive = mScaleActive;
                float finalScale = mScaleFactor;
                mScaleActive = false;
                mScaleFactor = 1.f;
                if (wasActive && mLdqCallbacks != null) {
                    mLdqCallbacks.onPinchScale(finalScale, true);
                }
            }

            @Override
            public boolean onFling(final MotionEvent e2, float velocityX, float velocityY) {
                if (mEmulator == null || mTwoFingerPending || mThreeFingerPending || mMultiTouchLock == MULTI_LOCK_PINCH) return true;
                if (!mScroller.isFinished()) return true;

                float effectiveVy = mNaturalScroll ? velocityY : -velocityY;
                final boolean mouseTrackingAtStartOfFling = mEmulator.isMouseTrackingActive();
                float SCALE = 0.25f;
                if (mouseTrackingAtStartOfFling) {
                    int wheelLines = Math.max(1, mTuiWheelLines);
                    int maxTicks = Math.max(1, Math.round(mEmulator.mRows / (2f * wheelLines)));
                    mScroller.fling(0, 0, 0, -(int) (effectiveVy * SCALE / wheelLines), 0, 0, -maxTicks, maxTicks);
                } else {
                    mScroller.fling(0, mTopRow, 0, -(int) (effectiveVy * SCALE), 0, 0, -mEmulator.getScreen().getActiveTranscriptRows(), 0);
                }

                post(new Runnable() {
                    private int mLastY = 0;

                    @Override
                    public void run() {
                        if (mouseTrackingAtStartOfFling != mEmulator.isMouseTrackingActive()) {
                            mScroller.abortAnimation();
                            return;
                        }
                        if (mScroller.isFinished()) return;
                        boolean more = mScroller.computeScrollOffset();
                        int newY = mScroller.getCurrY();
                        int diff = mouseTrackingAtStartOfFling ? (newY - mLastY) : (newY - mTopRow);
                        doScroll(e2, diff);
                        mLastY = newY;
                        if (more) post(this);
                    }
                });

                return true;
            }

            @Override
            public boolean onDown(float x, float y) {
                return false;
            }

            @Override
            public boolean onDoubleTap(MotionEvent event) {
                if (mEmulator == null || mEmulator.isMouseTrackingActive()) return false;
                performHapticFeedback(HapticFeedbackConstants.LONG_PRESS);
                startTextSelectionMode(event);
                return true;
            }

            @Override
            public void onLongPress(MotionEvent event) {
                if (mGestureRecognizer.isInProgress() || mTwoFingerPending || mThreeFingerPending || mMultiTouchConsumed || mMultiTouchSuppressRemaining) return;
                if (mClient != null && mClient.onLongPress(event)) return;
                if (!isSelectingText()) {
                    performHapticFeedback(HapticFeedbackConstants.LONG_PRESS);
                    startTextSelectionMode(event);
                }
            }
        });
        mScroller = new Scroller(context);
        AccessibilityManager am = (AccessibilityManager) context.getSystemService(Context.ACCESSIBILITY_SERVICE);
        mAccessibilityEnabled = am.isEnabled();
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            setOnReceiveContentListener(new String[]{"image/*"}, (view, payload) -> {
                ClipData clip = payload.getClip();
                if (clip != null && clip.getItemCount() > 0 && mLdqCallbacks != null) {
                    Uri uri = clip.getItemAt(0).getUri();
                    if (uri != null) {
                        mLdqCallbacks.onPasteImageUri(uri, null);
                        return null;
                    }
                }
                return payload;
            });
        }
    }



    /**
     * @param client The {@link TerminalViewClient} interface implementation to allow
     *                           for communication between {@link TerminalView} and its client.
     */
    public void setTerminalViewClient(TerminalViewClient client) {
        this.mClient = client;
    }

    /**
     * Sets whether terminal view key logging is enabled or not.
     *
     * @param value The boolean value that defines the state.
     */
    public void setIsTerminalViewKeyLoggingEnabled(boolean value) {
        TERMINAL_VIEW_KEY_LOGGING_ENABLED = value;
    }



    /**
     * Attach a {@link TerminalSession} to this view.
     *
     * @param session The {@link TerminalSession} this view will be displaying.
     */
    public boolean attachSession(TerminalSession session) {
        if (session == mTermSession) return false;

        mTermSession = session;
        mEmulator = null;
        mCombiningAccent = 0;
        resetMouseSelectionState();
        resetScrollbarState();

        // The emulator's cached value will be read in `updateSize()` when emulator is set.
        setTopRow(0, false);

        updateSize();

        // Use custom borderless overlay scrollbar instead of Android's built-in scrollbar.
        setVerticalScrollBarEnabled(false);

        return true;
    }

    @Override
    public InputConnection onCreateInputConnection(EditorInfo outAttrs) {
        if (!mAllowSystemIme) {
            return null;
        }
        // Always expose standard text class + NO_SUGGESTIONS so Pinyin/CJK IMEs work reliably.
        // an alternate view is not selected, like an EditText. This is necessary if an activity is
        // initially started with the alternate view or if activity is returned to from another app
        // and the alternate view was the one selected the last time.
        if (mClient.isTerminalViewSelected()) {
            if (mClient.shouldEnforceCharBasedInput()) {
                outAttrs.inputType = InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS;
            } else {
                outAttrs.inputType = InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS;
            }
        } else {
            outAttrs.inputType = InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_NORMAL;
        }

        outAttrs.imeOptions = EditorInfo.IME_ACTION_NONE | EditorInfo.IME_FLAG_NO_EXTRACT_UI | EditorInfo.IME_FLAG_NO_FULLSCREEN;
        outAttrs.contentMimeTypes = new String[]{"image/*"};

        return new BaseInputConnection(this, true) {

            @Override
            public boolean commitContent(InputContentInfo inputContentInfo, int flags, Bundle opts) {
                if (inputContentInfo == null || mLdqCallbacks == null) {
                    return false;
                }
                Uri contentUri = inputContentInfo.getContentUri();
                if (contentUri == null) return false;
                final boolean needPerm = (flags & InputConnection.INPUT_CONTENT_GRANT_READ_URI_PERMISSION) != 0;
                if (needPerm) {
                    try {
                        inputContentInfo.requestPermission();
                    } catch (Exception ignored) {
                        return false;
                    }
                }
                Runnable release = needPerm ? () -> {
                    try {
                        inputContentInfo.releasePermission();
                    } catch (Exception ignored) {
                    }
                } : null;
                mLdqCallbacks.onPasteImageUri(contentUri, release);
                return true;
            }

            @Override
            public boolean finishComposingText() {
                if (TERMINAL_VIEW_KEY_LOGGING_ENABLED) mClient.logInfo(LOG_TAG, "IME: finishComposingText()");
                super.finishComposingText();

                sendTextToTerminal(getEditable());
                getEditable().clear();
                return true;
            }

            @Override
            public boolean commitText(CharSequence text, int newCursorPosition) {
                if (TERMINAL_VIEW_KEY_LOGGING_ENABLED) {
                    mClient.logInfo(LOG_TAG, "IME: commitText(\"" + text + "\", " + newCursorPosition + ")");
                }
                super.commitText(text, newCursorPosition);

                if (mEmulator == null) return true;

                Editable content = getEditable();
                sendTextToTerminal(content);
                content.clear();
                return true;
            }

            @Override
            public boolean deleteSurroundingText(int leftLength, int rightLength) {
                if (TERMINAL_VIEW_KEY_LOGGING_ENABLED && mClient != null) {
                    mClient.logInfo(LOG_TAG, "IME: deleteSurroundingText(" + leftLength + ", " + rightLength + ")");
                }
                if (leftLength > 0 && rightLength == 0 && getEditable().length() == 0 && mLdqCallbacks != null) {
                    mLdqCallbacks.onEmptyBackspace();
                    return true;
                }
                // The stock Samsung keyboard with 'Auto check spelling' enabled sends leftLength > 1.
                KeyEvent deleteKey = new KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DEL);
                for (int i = 0; i < leftLength; i++) sendKeyEvent(deleteKey);
                return super.deleteSurroundingText(leftLength, rightLength);
            }

            void sendTextToTerminal(CharSequence text) {
                stopTextSelectionMode();
                final int textLengthInChars = text.length();
                for (int i = 0; i < textLengthInChars; i++) {
                    char firstChar = text.charAt(i);
                    int codePoint;
                    if (Character.isHighSurrogate(firstChar)) {
                        if (++i < textLengthInChars) {
                            codePoint = Character.toCodePoint(firstChar, text.charAt(i));
                        } else {
                            // At end of string, with no low surrogate following the high:
                            codePoint = TerminalEmulator.UNICODE_REPLACEMENT_CHAR;
                        }
                    } else {
                        codePoint = firstChar;
                    }

                    // Check onKeyDown() for details.
                    if (mClient.readShiftKey())
                        codePoint = Character.toUpperCase(codePoint);

                    boolean ctrlHeld = false;
                    if (codePoint <= 31 && codePoint != 27) {
                        if (codePoint == '\n') {
                            // The AOSP keyboard and descendants seems to send \n as text when the enter key is pressed,
                            // instead of a key event like most other keyboard apps. A terminal expects \r for the enter
                            // key (although when icrnl is enabled this doesn't make a difference - run 'stty -icrnl' to
                            // check the behaviour).
                            codePoint = '\r';
                        }

                        // E.g. penti keyboard for ctrl input.
                        ctrlHeld = true;
                        switch (codePoint) {
                            case 31:
                                codePoint = '_';
                                break;
                            case 30:
                                codePoint = '^';
                                break;
                            case 29:
                                codePoint = ']';
                                break;
                            case 28:
                                codePoint = '\\';
                                break;
                            default:
                                codePoint += 96;
                                break;
                        }
                    }

                    inputCodePoint(KEY_EVENT_SOURCE_SOFT_KEYBOARD, codePoint, ctrlHeld, false);
                }
            }

        };
    }

    @Override
    protected int computeVerticalScrollRange() {
        return mEmulator == null ? 1 : mEmulator.getScreen().getActiveRows();
    }

    @Override
    protected int computeVerticalScrollExtent() {
        return mEmulator == null ? 1 : mEmulator.mRows;
    }

    @Override
    protected int computeVerticalScrollOffset() {
        return mEmulator == null ? 1 : mEmulator.getScreen().getActiveRows() + mTopRow - mEmulator.mRows;
    }

    public void onScreenUpdated() {
        onScreenUpdated(false);
    }

    public void onScreenUpdated(boolean skipScrolling) {
        if (mEmulator == null) return;

        int rowsInHistory = mEmulator.getScreen().getActiveTranscriptRows();
        if (mTopRow < -rowsInHistory) setTopRow(-rowsInHistory);

        if (isSelectingText() || mEmulator.isAutoScrollDisabled()) {
            // Do not scroll when selecting text.
            int rowShift = mEmulator.getScrollCounter();
            if (-mTopRow + rowShift > rowsInHistory) {
                // .. unless we're hitting the end of history transcript, in which
                // case we abort text selection and scroll to end.
                if (isSelectingText())
                    stopTextSelectionMode();

                if (mEmulator.isAutoScrollDisabled()) {
                    setTopRow(-rowsInHistory);
                    skipScrolling = true;
                }
            } else {
                skipScrolling = true;
                setTopRow(mTopRow - rowShift);
                decrementYTextSelectionCursors(rowShift);
            }
        }

        if (!skipScrolling && mTopRow != 0) {
            // Scroll down if not already there.
            if (mTopRow < -3) {
                // Awaken scroll bars only if scrolling a noticeable amount
                // - we do not want visible scroll bars during normal typing
                // of one row at a time.
                awakenScrollBars();
            }
            setTopRow(0);
        }

        mEmulator.clearScrollCounter();

        autoEnsureCursorVisible();
        invalidate();
        if (mAccessibilityEnabled) setContentDescription(getText());
    }

    /** This must be called by the hosting activity in {@link Activity#onContextMenuClosed(Menu)}
     * when context menu for the {@link TerminalView} is started by
     * {@link TextSelectionCursorController#ACTION_MORE} is closed. */
    public void onContextMenuClosed(Menu menu) {
        // Unset the stored text since it shouldn't be used anymore and should be cleared from memory
        unsetStoredSelectedText();
    }

    /**
     * Sets the text size, which in turn sets the number of rows and columns.
     *
     * @param textSize the new font size, in density-independent pixels.
     */
    public void setTextSize(int textSize) {
        float lh = mRenderer != null ? mRenderer.mLineHeight : TerminalRenderer.DEFAULT_LINE_HEIGHT;
        float cw = mRenderer != null ? mRenderer.mCellWidthFactor : TerminalRenderer.DEFAULT_CELL_WIDTH;
        Typeface cjkTf = mRenderer != null ? mRenderer.mCjkTypeface : null;
        Typeface boldTf = mRenderer != null ? mRenderer.mBoldTypeface : null;
        Typeface italicTf = mRenderer != null ? mRenderer.mItalicTypeface : null;
        Typeface boldItalicTf = mRenderer != null ? mRenderer.mBoldItalicTypeface : null;
        mRenderer = new TerminalRenderer(textSize, mRenderer == null ? Typeface.MONOSPACE : mRenderer.mTypeface,
            boldTf, italicTf, boldItalicTf, cjkTf, lh, cw);
        mRenderer.setContrastBoostMode(mContrastBoostMode);
        updateSize();
    }

    public void setTypeface(Typeface newTypeface) {
        Typeface cjkTf = mRenderer != null ? mRenderer.mCjkTypeface : null;
        setTypefaces(newTypeface, cjkTf);
    }

    public void setTypefaces(Typeface latinTypeface, Typeface cjkTypeface) {
        setTypefaces(latinTypeface, null, null, null, cjkTypeface);
    }

    public void setTypefaces(Typeface latinTypeface, Typeface latinBoldTypeface,
                             Typeface latinItalicTypeface, Typeface latinBoldItalicTypeface,
                             Typeface cjkTypeface) {
        Typeface resolvedLatin = latinTypeface != null ? latinTypeface : Typeface.MONOSPACE;
        if (mRenderer != null &&
            Objects.equals(mRenderer.mTypeface, resolvedLatin) &&
            Objects.equals(mRenderer.mBoldTypeface, latinBoldTypeface) &&
            Objects.equals(mRenderer.mItalicTypeface, latinItalicTypeface) &&
            Objects.equals(mRenderer.mBoldItalicTypeface, latinBoldItalicTypeface) &&
            Objects.equals(mRenderer.mCjkTypeface, cjkTypeface)) {
            return;
        }
        int curSize = mRenderer != null ? mRenderer.mTextSize : Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 13f, getResources().getDisplayMetrics()));
        float lh = mRenderer != null ? mRenderer.mLineHeight : TerminalRenderer.DEFAULT_LINE_HEIGHT;
        float cw = mRenderer != null ? mRenderer.mCellWidthFactor : TerminalRenderer.DEFAULT_CELL_WIDTH;
        mRenderer = new TerminalRenderer(curSize, resolvedLatin, latinBoldTypeface, latinItalicTypeface,
            latinBoldItalicTypeface, cjkTypeface, lh, cw);
        mRenderer.setContrastBoostMode(mContrastBoostMode);
        updateSize();
        invalidate();
        renderTextSelection();
    }

    @Override
    public boolean onCheckIsTextEditor() {
        return mAllowSystemIme;
    }

    @Override
    public PointerIcon onResolvePointerIcon(MotionEvent event, int pointerIndex) {
        if (mLdqCallbacks != null && mLdqCallbacks.shouldHideSystemPointer(event)) {
            return PointerIcon.getSystemIcon(getContext(), PointerIcon.TYPE_NULL);
        }
        return super.onResolvePointerIcon(event, pointerIndex);
    }

    @Override
    public boolean isOpaque() {
        return true;
    }

    /**
     * Get the zero indexed column and row of the terminal view for the
     * position of the event.
     *
     * @param event The event with the position to get the column and row for.
     * @param relativeToScroll If true the column number will take the scroll
     * position into account. E.g. if scrolled 3 lines up and the event
     * position is in the top left, column will be -3 if relativeToScroll is
     * true and 0 if relativeToScroll is false.
     * @return Array with the column and row.
     */
    public int[] getColumnAndRow(MotionEvent event, boolean relativeToScroll) {
        int column = (int) Math.floor((event.getX() - mContentPaddingLeft) / mRenderer.mFontWidth);
        int row = (int) Math.floor((event.getY() - mContentPaddingTop + mViewportPanY - mRenderer.mFontLineSpacingAndAscent) / (float) mRenderer.mFontLineSpacing);
        if (relativeToScroll) {
            row += mTopRow;
        }
        return new int[] { column, row };
    }

    /** Send a single mouse event code to the terminal. */
    void sendMouseEventCode(MotionEvent e, int button, boolean pressed) {
        int[] columnAndRow = getColumnAndRow(e, false);
        int x = columnAndRow[0] + 1;
        int y = columnAndRow[1] + 1;
        if (pressed && (button == TerminalEmulator.MOUSE_WHEELDOWN_BUTTON || button == TerminalEmulator.MOUSE_WHEELUP_BUTTON)) {
            if (mMouseStartDownTime == e.getDownTime()) {
                x = mMouseScrollStartX;
                y = mMouseScrollStartY;
            } else {
                mMouseStartDownTime = e.getDownTime();
                mMouseScrollStartX = x;
                mMouseScrollStartY = y;
            }
        }
        mEmulator.sendMouseEvent(button, x, y, pressed);
    }

    /** Perform a scroll, either from dragging the screen or by scrolling a mouse wheel. */
    void doScroll(MotionEvent event, int rowsDown) {
        boolean up = rowsDown < 0;
        int amount = Math.abs(rowsDown);
        for (int i = 0; i < amount; i++) {
            if (mEmulator.isMouseTrackingActive()) {
                int[] colRow = event != null ? getColumnAndRow(event, false) : new int[]{0, 0};
                mEmulator.sendMouseEvent(up ? TerminalEmulator.MOUSE_WHEELUP_BUTTON : TerminalEmulator.MOUSE_WHEELDOWN_BUTTON, colRow[0] + 1, colRow[1] + 1, true);
            } else if (mEmulator.isAlternateBufferActive()) {
                if (!mEmulator.isFramedMode()) {
                    handleKeyCode(up ? KeyEvent.KEYCODE_DPAD_UP : KeyEvent.KEYCODE_DPAD_DOWN, 0);
                }
            } else {
                setTopRow(Math.min(0, Math.max(-(mEmulator.getScreen().getActiveTranscriptRows()), mTopRow + (up ? -1 : 1))));
                if (!awakenScrollBars()) invalidate();
            }
        }
    }

    /** Overriding {@link View#onGenericMotionEvent(MotionEvent)}. */
    @Override
    public boolean onGenericMotionEvent(MotionEvent event) {
        if (mEmulator != null && event.isFromSource(InputDevice.SOURCE_MOUSE) && event.getAction() == MotionEvent.ACTION_SCROLL) {
            float vScroll = event.getAxisValue(MotionEvent.AXIS_VSCROLL);
            if (vScroll != 0.0f) {
                if (mLdqCallbacks != null) mLdqCallbacks.onUserScroll();
                boolean up = vScroll > 0.0f;
                int step = mEmulator.isMouseTrackingActive() ? 1 : 3;
                doScroll(event, up ? -step : step);
            }
            return true;
        }
        return false;
    }

    @SuppressLint("ClickableViewAccessibility")
    @Override
    @TargetApi(23)
    public boolean onTouchEvent(MotionEvent event) {
        if (mEmulator == null) return true;
        final int action = event.getActionMasked();

        if (!event.isFromSource(InputDevice.SOURCE_MOUSE) && !mNativeTouchEnabled) {
            return true;
        }

        final boolean isMouseEvent = event.isFromSource(InputDevice.SOURCE_MOUSE);
        final boolean shouldResetMultiTouchAfterGesture = !isMouseEvent
            && (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL);
        if (!isMouseEvent) {
            if (mScrollbarDragging && !mScrollbarDragByMouse) {
                if (action == MotionEvent.ACTION_MOVE) {
                    int idx = event.findPointerIndex(mScrollbarDragPointerId);
                    if (idx >= 0) {
                        updateScrollbarDrag(event.getY(idx));
                    }
                    return true;
                } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL
                    || (action == MotionEvent.ACTION_POINTER_UP && event.getPointerId(event.getActionIndex()) == mScrollbarDragPointerId)) {
                    mScrollbarDragging = false;
                    mScrollbarDragPointerId = MotionEvent.INVALID_POINTER_ID;
                    invalidate();
                    return true;
                }
                return true;
            }
            if (action == MotionEvent.ACTION_DOWN && event.getPointerCount() == 1 && tryStartScrollbarDrag(event.getX(), event.getY(), false, event.getPointerId(0))) {
                return true;
            }
            int pointerCount = event.getPointerCount();
            mLastTouchPointerCount = pointerCount;
            if (mMultiTouchSuppressRemaining) {
                if (shouldResetMultiTouchAfterGesture) {
                    resetMultiTouchState();
                }
                return true;
            }
            if (action == MotionEvent.ACTION_DOWN) {
                resetMultiTouchState();
                mLastTouchPointerCount = pointerCount;
            } else if (action == MotionEvent.ACTION_POINTER_DOWN) {
                mMultiTouchConsumed = true;
                if (pointerCount == 2 && !mMultiTouchSawThreeOrMore) {
                    mTwoFingerPending = (mMultiTouchLock == MULTI_LOCK_NONE);
                    mThreeFingerPending = false;
                    mTwoFingerDownTimeMs = event.getEventTime();
                    mTwoFingerDownX0 = event.getX(0);
                    mTwoFingerDownY0 = event.getY(0);
                    mTwoFingerDownX1 = event.getX(1);
                    mTwoFingerDownY1 = event.getY(1);
                    mTwoFingerDownSpan = (float) Math.hypot(mTwoFingerDownX1 - mTwoFingerDownX0, mTwoFingerDownY1 - mTwoFingerDownY0);
                } else if (pointerCount == 3) {
                    mMultiTouchSawThreeOrMore = true;
                    mTwoFingerPending = false;
                    mThreeFingerPending = true;
                    mThreeFingerTriggered = false;
                    mThreeFingerStartAvgX = (event.getX(0) + event.getX(1) + event.getX(2)) / 3f;
                } else if (pointerCount > 3) {
                    mMultiTouchSawThreeOrMore = true;
                    mTwoFingerPending = false;
                    mThreeFingerPending = false;
                }
            } else if (action == MotionEvent.ACTION_MOVE) {
                if (mThreeFingerPending && !mThreeFingerTriggered && pointerCount >= 3) {
                    float avgX = (event.getX(0) + event.getX(1) + event.getX(2)) / 3f;
                    float dx = avgX - mThreeFingerStartAvgX;
                    if (Math.abs(dx) >= mThreeFingerSwipeThresholdPx) {
                        mThreeFingerTriggered = true;
                        mMultiTouchConsumed = true;
                        mMultiTouchSuppressRemaining = true;
                        cancelGestureRecognizer(event);
                        performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY);
                        if (mLdqCallbacks != null) {
                            mLdqCallbacks.onThreeFingerSwipe(dx < 0f);
                        }
                        return true;
                    }
                }
                if (pointerCount == 2 && !mMultiTouchSawThreeOrMore && mMultiTouchLock == MULTI_LOCK_NONE) {
                    float dx0 = event.getX(0) - mTwoFingerDownX0;
                    float dy0 = event.getY(0) - mTwoFingerDownY0;
                    float dx1 = event.getX(1) - mTwoFingerDownX1;
                    float dy1 = event.getY(1) - mTwoFingerDownY1;
                    float curSpan = (float) Math.hypot(event.getX(1) - event.getX(0), event.getY(1) - event.getY(0));
                    float spanDelta = Math.abs(curSpan - mTwoFingerDownSpan);
                    float avgMove = (float) Math.hypot((dx0 + dx1) * 0.5f, (dy0 + dy1) * 0.5f);
                    boolean sameDir = (dx0 * dx1 + dy0 * dy1) > 0f;
                    if (avgMove >= mTouchSlopPx * 1.4f && (sameDir || avgMove > spanDelta * 1.1f)) {
                        mMultiTouchLock = MULTI_LOCK_SCROLL;
                        mTwoFingerPending = false;
                    }
                }
                if (mTwoFingerPending && pointerCount >= 2) {
                    double d0 = Math.hypot(event.getX(0) - mTwoFingerDownX0, event.getY(0) - mTwoFingerDownY0);
                    double d1 = Math.hypot(event.getX(1) - mTwoFingerDownX1, event.getY(1) - mTwoFingerDownY1);
                    if (d0 > mTouchSlopPx * 1.4f || d1 > mTouchSlopPx * 1.4f) {
                        mTwoFingerPending = false;
                    }
                }
            } else if (action == MotionEvent.ACTION_POINTER_UP || action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                if (mTwoFingerPending && action == MotionEvent.ACTION_POINTER_UP && pointerCount == 2) {
                    long elapsed = event.getEventTime() - mTwoFingerDownTimeMs;
                    if (elapsed <= 340L && !mGestureRecognizer.isInProgress()) {
                        mTwoFingerPending = false;
                        mMultiTouchConsumed = true;
                        mMultiTouchSuppressRemaining = true;
                        cancelGestureRecognizer(event);
                        performHapticFeedback(HapticFeedbackConstants.VIRTUAL_KEY);
                        if (mLdqCallbacks != null) {
                            mLdqCallbacks.onTwoFingerTap();
                        }
                        return true;
                    }
                    mTwoFingerPending = false;
                }
            }
            if (mThreeFingerTriggered) {
                return true;
            }
        }

        if (isMouseEvent) {
            int btnCode = -1;
            if ((event.getButtonState() & MotionEvent.BUTTON_PRIMARY) != 0) btnCode = 0;
            else if ((event.getButtonState() & MotionEvent.BUTTON_TERTIARY) != 0) btnCode = 1;
            else if ((event.getButtonState() & MotionEvent.BUTTON_SECONDARY) != 0) btnCode = 2;

            final boolean shiftBypass = (event.getMetaState() & KeyEvent.META_SHIFT_ON) != 0;
            final boolean ctrlClick = (event.getMetaState() & KeyEvent.META_CTRL_ON) != 0
                || (mClient != null && mClient.readControlKey());
            switch (action) {
                case MotionEvent.ACTION_DOWN:
                    mMouseDownBtnCode = btnCode >= 0 ? btnCode : 0;
                    if (mMouseDownBtnCode == 0 && ctrlClick && tryOpenUrlAtPixel(event.getX(), event.getY())) {
                        return true;
                    }
                    pointerMouseDown(event.getX(), event.getY(), mMouseDownBtnCode, shiftBypass);
                    return true;
                case MotionEvent.ACTION_MOVE:
                    pointerMouseMove(event.getX(), event.getY(), btnCode);
                    return true;
                case MotionEvent.ACTION_UP:
                    int actionBtn = event.getActionButton();
                    int upBtn = actionBtn == MotionEvent.BUTTON_SECONDARY ? 2
                        : (actionBtn == MotionEvent.BUTTON_TERTIARY ? 1
                        : (actionBtn == MotionEvent.BUTTON_PRIMARY ? 0
                        : (mMouseDownBtnCode >= 0 ? mMouseDownBtnCode : 0)));
                    mMouseDownBtnCode = -1;
                    pointerMouseUp(event.getX(), event.getY(), upBtn, mAutoCopySelection);
                    return true;
                case MotionEvent.ACTION_CANCEL:
                    mMouseDownBtnCode = -1;
                    mRightMouseForwarded = false;
                    resetMouseSelectionState();
                    if (mScrollbarDragging && mScrollbarDragByMouse) {
                        mScrollbarDragging = false;
                        mScrollbarDragByMouse = false;
                        invalidate();
                    }
                    return true;
            }
        } else if (isSelectingText()) {
            updateFloatingToolbarVisibility(event);
            mGestureRecognizer.onTouchEvent(event, false);
            if (shouldResetMultiTouchAfterGesture) {
                resetMultiTouchState();
            }
            return true;
        }

        boolean allowScale = event.getPointerCount() == 2
            && !mMultiTouchSawThreeOrMore
            && !mThreeFingerPending
            && !mThreeFingerTriggered
            && mMultiTouchLock != MULTI_LOCK_SCROLL;
        mGestureRecognizer.onTouchEvent(event, allowScale);
        if (shouldResetMultiTouchAfterGesture) {
            resetMultiTouchState();
        }
        return true;
    }

    private void resetMultiTouchState() {
        mTwoFingerPending = false;
        mThreeFingerPending = false;
        mThreeFingerTriggered = false;
        mMultiTouchSawThreeOrMore = false;
        mMultiTouchConsumed = false;
        mMultiTouchSuppressRemaining = false;
        mScaleActive = false;
        mScaleFactor = 1.f;
        mMultiTouchLock = MULTI_LOCK_NONE;
        mTwoFingerDownSpan = 0f;
        mLastTouchPointerCount = 0;
    }

    private void cancelGestureRecognizer(MotionEvent event) {
        MotionEvent cancel = MotionEvent.obtain(event);
        cancel.setAction(MotionEvent.ACTION_CANCEL);
        mGestureRecognizer.onTouchEvent(cancel, false);
        cancel.recycle();
    }

    @Override
    public boolean onKeyPreIme(int keyCode, KeyEvent event) {
        if (TERMINAL_VIEW_KEY_LOGGING_ENABLED)
            mClient.logInfo(LOG_TAG, "onKeyPreIme(keyCode=" + keyCode + ", event=" + event + ")");
        if (keyCode == KeyEvent.KEYCODE_BACK) {
            cancelRequestAutoFill();
            if (isSelectingText()) {
                stopTextSelectionMode();
                return true;
            } else if (mClient.shouldBackButtonBeMappedToEscape()) {
                // Intercept back button to treat it as escape:
                switch (event.getAction()) {
                    case KeyEvent.ACTION_DOWN:
                        return onKeyDown(keyCode, event);
                    case KeyEvent.ACTION_UP:
                        return onKeyUp(keyCode, event);
                }
            }
        } else if (mClient.shouldUseCtrlSpaceWorkaround() &&
                   keyCode == KeyEvent.KEYCODE_SPACE && event.isCtrlPressed()) {
            /* ctrl+space does not work on some ROMs without this workaround.
               However, this breaks it on devices where it works out of the box. */
            return onKeyDown(keyCode, event);
        }
        return super.onKeyPreIme(keyCode, event);
    }

    /**
     * Key presses in software keyboards will generally NOT trigger this listener, although some
     * may elect to do so in some situations. Do not rely on this to catch software key presses.
     * Gboard calls this when shouldEnforceCharBasedInput() is disabled (InputType.TYPE_NULL) instead
     * of calling commitText(), with deviceId=-1. However, Hacker's Keyboard, OpenBoard, LG Keyboard
     * call commitText().
     *
     * This function may also be called directly without android calling it, like by
     * `TerminalExtraKeys` which generates a KeyEvent manually which uses {@link KeyCharacterMap#VIRTUAL_KEYBOARD}
     * as the device (deviceId=-1), as does Gboard. That would normally use mappings defined in
     * `/system/usr/keychars/Virtual.kcm`. You can run `dumpsys input` to find the `KeyCharacterMapFile`
     * used by virtual keyboard or hardware keyboard. Note that virtual keyboard device is not the
     * same as software keyboard, like Gboard, etc. Its a fake device used for generating events and
     * for testing.
     *
     * We handle shift key in `commitText()` to convert codepoint to uppercase case there with a
     * call to {@link Character#toUpperCase(int)}, but here we instead rely on getUnicodeChar() for
     * conversion of keyCode, for both hardware keyboard shift key (via effectiveMetaState) and
     * `mClient.readShiftKey()`, based on value in kcm files.
     * This may result in different behaviour depending on keyboard and android kcm files set for the
     * InputDevice for the event passed to this function. This will likely be an issue for non-english
     * languages since `Virtual.kcm` in english only by default or at least in AOSP. For both hardware
     * shift key (via effectiveMetaState) and `mClient.readShiftKey()`, `getUnicodeChar()` is used
     * for shift specific behaviour which usually is to uppercase.
     *
     * For fn key on hardware keyboard, android checks kcm files for hardware keyboards, which is
     * `Generic.kcm` by default, unless a vendor specific one is defined. The event passed will have
     * {@link KeyEvent#META_FUNCTION_ON} set. If the kcm file only defines a single character or unicode
     * code point `\\uxxxx`, then only one event is passed with that value. However, if kcm defines
     * a `fallback` key for fn or others, like `key DPAD_UP { ... fn: fallback PAGE_UP }`, then
     * android will first pass an event with original key `DPAD_UP` and {@link KeyEvent#META_FUNCTION_ON}
     * set. But this function will not consume it and android will pass another event with `PAGE_UP`
     * and {@link KeyEvent#META_FUNCTION_ON} not set, which will be consumed.
     *
     * Now there are some other issues as well, firstly ctrl and alt flags are not passed to
     * `getUnicodeChar()`, so modified key values in kcm are not used. Secondly, if the kcm file
     * for other modifiers like shift or fn define a non-alphabet, like { fn: '\u0015' } to act as
     * DPAD_LEFT, the `getUnicodeChar()` will correctly return `21` as the code point but action will
     * not happen because the `handleKeyCode()` function that transforms DPAD_LEFT to `\033[D`
     * escape sequence for the terminal to perform the left action would not be called since its
     * called before `getUnicodeChar()` and terminal will instead get `21 0x15 Negative Acknowledgement`.
     * The solution to such issues is calling `getUnicodeChar()` before the call to `handleKeyCode()`
     * if user has defined a custom kcm file, like done in POC mentioned in #2237. Note that
     * Hacker's Keyboard calls `commitText()` so don't test fn/shift with it for this function.
     * https://github.com/termux/termux-app/pull/2237
     * https://github.com/agnostic-apollo/termux-app/blob/terminal-code-point-custom-mapping/terminal-view/src/main/java/com/termux/view/TerminalView.java
     *
     * Key Character Map (kcm) and Key Layout (kl) files info:
     * https://source.android.com/devices/input/key-character-map-files
     * https://source.android.com/devices/input/key-layout-files
     * https://source.android.com/devices/input/keyboard-devices
     * AOSP kcm and kl files:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/data/keyboards
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/packages/InputDevices/res/raw
     *
     * KeyCodes:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/core/java/android/view/KeyEvent.java
     * https://cs.android.com/android/platform/superproject/+/master:frameworks/native/include/android/keycodes.h
     *
     * `dumpsys input`:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/services/inputflinger/reader/EventHub.cpp;l=1917
     *
     * Loading of keymap:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/services/inputflinger/reader/EventHub.cpp;l=1644
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/libs/input/Keyboard.cpp;l=41
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/libs/input/InputDevice.cpp
     * OVERLAY keymaps for hardware keyboards may be combined as well:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/libs/input/KeyCharacterMap.cpp;l=165
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/libs/input/KeyCharacterMap.cpp;l=831
     *
     * Parse kcm file:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/libs/input/KeyCharacterMap.cpp;l=727
     * Parse key value:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/libs/input/KeyCharacterMap.cpp;l=981
     *
     * `KeyEvent.getUnicodeChar()`
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/core/java/android/view/KeyEvent.java;l=2716
     * https://cs.android.com/android/platform/superproject/+/master:frameworks/base/core/java/android/view/KeyCharacterMap.java;l=368
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/core/jni/android_view_KeyCharacterMap.cpp;l=117
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/native/libs/input/KeyCharacterMap.cpp;l=231
     *
     * Keyboard layouts advertised by applications, like for hardware keyboards via #ACTION_QUERY_KEYBOARD_LAYOUTS
     * Config is stored in `/data/system/input-manager-state.xml`
     * https://github.com/ris58h/custom-keyboard-layout
     * Loading from apps:
     * https://cs.android.com/android/platform/superproject/+/master:frameworks/base/services/core/java/com/android/server/input/InputManagerService.java;l=1221
     * Set:
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/core/java/android/hardware/input/InputManager.java;l=89
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/core/java/android/hardware/input/InputManager.java;l=543
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:packages/apps/Settings/src/com/android/settings/inputmethod/KeyboardLayoutDialogFragment.java;l=167
     * https://cs.android.com/android/platform/superproject/+/master:frameworks/base/services/core/java/com/android/server/input/InputManagerService.java;l=1385
     * https://cs.android.com/android/platform/superproject/+/master:frameworks/base/services/core/java/com/android/server/input/PersistentDataStore.java
     * Get overlay keyboard layout
     * https://cs.android.com/android/platform/superproject/+/master:frameworks/base/services/core/java/com/android/server/input/InputManagerService.java;l=2158
     * https://cs.android.com/android/platform/superproject/+/android-11.0.0_r40:frameworks/base/services/core/jni/com_android_server_input_InputManagerService.cpp;l=616
     */
    @Override
    public boolean onKeyDown(int keyCode, KeyEvent event) {
        if (TERMINAL_VIEW_KEY_LOGGING_ENABLED && mClient != null)
            mClient.logInfo(LOG_TAG, "onKeyDown(keyCode=" + keyCode + ", isSystem()=" + event.isSystem() + ", event=" + event + ")");
        if (mLdqCallbacks != null && mLdqCallbacks.onHardwareKey(keyCode, true, event)) {
            return true;
        }
        if (mEmulator == null) return true;
        final boolean earlyCtrl = event.isCtrlPressed() || (mClient != null && mClient.readControlKey());
        final boolean earlyShift = event.isShiftPressed() || (mClient != null && mClient.readShiftKey());
        final boolean earlyAlt = event.isAltPressed() || (mClient != null && mClient.readAltKey());
        if (earlyAlt && earlyShift && !earlyCtrl && keyCode == KeyEvent.KEYCODE_C) {
            if (isSelectingText()) {
                String txt = getSelectedTextSingleLine();
                if (txt != null && !txt.isEmpty()) {
                    if (mLdqCallbacks != null) mLdqCallbacks.onAutoCopySelectionSingleLine(txt);
                    else if (mTermSession != null) mTermSession.onCopyTextToClipboard(txt);
                }
                stopTextSelectionMode(true);
                invalidate();
                return true;
            }
        }
        if (earlyCtrl && !earlyAlt && (keyCode == KeyEvent.KEYCODE_C || keyCode == KeyEvent.KEYCODE_V)) {
            if (keyCode == KeyEvent.KEYCODE_C) {
                if (isSelectingText()) {
                    String txt = getSelectedText();
                    if (txt != null && !txt.isEmpty()) {
                        if (mLdqCallbacks != null) mLdqCallbacks.onAutoCopySelection(txt);
                        else if (mTermSession != null) mTermSession.onCopyTextToClipboard(txt);
                    }
                    stopTextSelectionMode(true);
                    invalidate();
                    return true;
                }
                if (earlyShift) return true;
            } else {
                String clip = readClipboardPlainText();
                if (!clip.isEmpty()) {
                    if (isSelectingText()) stopTextSelectionMode(true);
                    if (mLdqCallbacks != null && !mEmulator.isBracketedPasteMode()
                        && (clip.indexOf('\n') >= 0 || clip.indexOf('\r') >= 0)) {
                        mLdqCallbacks.onRequestPaste();
                        invalidate();
                        return true;
                    }
                    mEmulator.clearGhostSuggestion();
                    if (mTopRow != 0) setTopRow(0);
                    mEmulator.paste(clip);
                    invalidate();
                    return true;
                }
                Uri imgUri = readClipboardImageUri();
                if (imgUri != null && mLdqCallbacks != null) {
                    if (isSelectingText()) stopTextSelectionMode(true);
                    mLdqCallbacks.onPasteImageUri(imgUri, null);
                    invalidate();
                    return true;
                }
                if (earlyShift) return true;
            }
        }
        if (isSelectingText() && !KeyEvent.isModifierKey(keyCode)) {
            stopTextSelectionMode(true);
        }

        if (mClient.onKeyDown(keyCode, event, mTermSession)) {
            invalidate();
            return true;
        } else if (event.isSystem() && (!mClient.shouldBackButtonBeMappedToEscape() || keyCode != KeyEvent.KEYCODE_BACK)) {
            return super.onKeyDown(keyCode, event);
        } else if (event.getAction() == KeyEvent.ACTION_MULTIPLE && keyCode == KeyEvent.KEYCODE_UNKNOWN) {
            mTermSession.write(event.getCharacters());
            return true;
        } else if (keyCode == KeyEvent.KEYCODE_LANGUAGE_SWITCH) {
            return super.onKeyDown(keyCode, event);
        }

        final int metaState = event.getMetaState();
        final boolean controlDown = event.isCtrlPressed() || mClient.readControlKey();
        final boolean leftAltDown = (metaState & KeyEvent.META_ALT_LEFT_ON) != 0 || mClient.readAltKey();
        final boolean shiftDown = event.isShiftPressed() || mClient.readShiftKey();
        final boolean rightAltDownFromEvent = (metaState & KeyEvent.META_ALT_RIGHT_ON) != 0;

        int keyMod = 0;
        if (controlDown) keyMod |= KeyHandler.KEYMOD_CTRL;
        if (event.isAltPressed() || leftAltDown) keyMod |= KeyHandler.KEYMOD_ALT;
        if (shiftDown) keyMod |= KeyHandler.KEYMOD_SHIFT;
        if (event.isNumLockOn()) keyMod |= KeyHandler.KEYMOD_NUM_LOCK;
        // https://github.com/termux/termux-app/issues/731
        if (!event.isFunctionPressed() && handleKeyCode(keyCode, keyMod)) {
            if (TERMINAL_VIEW_KEY_LOGGING_ENABLED) mClient.logInfo(LOG_TAG, "handleKeyCode() took key event");
            return true;
        }

        // Clear Ctrl since we handle that ourselves:
        int bitsToClear = KeyEvent.META_CTRL_MASK;
        if (rightAltDownFromEvent) {
            // Let right Alt/Alt Gr be used to compose characters.
        } else {
            // Use left alt to send to terminal (e.g. Left Alt+B to jump back a word), so remove:
            bitsToClear |= KeyEvent.META_ALT_ON | KeyEvent.META_ALT_LEFT_ON;
        }
        int effectiveMetaState = event.getMetaState() & ~bitsToClear;

        if (shiftDown) effectiveMetaState |= KeyEvent.META_SHIFT_ON | KeyEvent.META_SHIFT_LEFT_ON;
        if (mClient.readFnKey()) effectiveMetaState |= KeyEvent.META_FUNCTION_ON;

        int result = event.getUnicodeChar(effectiveMetaState);
        if (TERMINAL_VIEW_KEY_LOGGING_ENABLED)
            mClient.logInfo(LOG_TAG, "KeyEvent#getUnicodeChar(" + effectiveMetaState + ") returned: " + result);
        if (result == 0) {
            return false;
        }

        int oldCombiningAccent = mCombiningAccent;
        if ((result & KeyCharacterMap.COMBINING_ACCENT) != 0) {
            // If entered combining accent previously, write it out:
            if (mCombiningAccent != 0)
                inputCodePoint(event.getDeviceId(), mCombiningAccent, controlDown, leftAltDown);
            mCombiningAccent = result & KeyCharacterMap.COMBINING_ACCENT_MASK;
        } else {
            if (mCombiningAccent != 0) {
                int combinedChar = KeyCharacterMap.getDeadChar(mCombiningAccent, result);
                if (combinedChar > 0) result = combinedChar;
                mCombiningAccent = 0;
            }
            inputCodePoint(event.getDeviceId(), result, controlDown, leftAltDown);
        }

        if (mCombiningAccent != oldCombiningAccent) invalidate();

        return true;
    }

    public void inputCodePoint(int eventSource, int codePoint, boolean controlDownFromEvent, boolean leftAltDownFromEvent) {
        if (TERMINAL_VIEW_KEY_LOGGING_ENABLED) {
            mClient.logInfo(LOG_TAG, "inputCodePoint(eventSource=" + eventSource + ", codePoint=" + codePoint + ", controlDownFromEvent=" + controlDownFromEvent + ", leftAltDownFromEvent="
                + leftAltDownFromEvent + ")");
        }

        if (mTermSession == null) return;

        // Ensure cursor is shown when a key is pressed down like long hold on (arrow) keys
        if (mEmulator != null)
            mEmulator.setCursorBlinkState(true);

        final boolean controlDown = controlDownFromEvent || mClient.readControlKey();
        final boolean altDown = leftAltDownFromEvent || mClient.readAltKey();

        if (mClient.onCodePoint(codePoint, controlDown, mTermSession)) return;

        if (controlDown) {
            if (codePoint >= 'a' && codePoint <= 'z') {
                codePoint = codePoint - 'a' + 1;
            } else if (codePoint >= 'A' && codePoint <= 'Z') {
                codePoint = codePoint - 'A' + 1;
            } else if (codePoint == ' ' || codePoint == '2') {
                codePoint = 0;
            } else if (codePoint == '[' || codePoint == '3') {
                codePoint = 27; // ^[ (Esc)
            } else if (codePoint == '\\' || codePoint == '4') {
                codePoint = 28;
            } else if (codePoint == ']' || codePoint == '5') {
                codePoint = 29;
            } else if (codePoint == '^' || codePoint == '6') {
                codePoint = 30; // control-^
            } else if (codePoint == '_' || codePoint == '7' || codePoint == '/') {
                // "Ctrl-/ sends 0x1f which is equivalent of Ctrl-_ since the days of VT102"
                // - http://apple.stackexchange.com/questions/24261/how-do-i-send-c-that-is-control-slash-to-the-terminal
                codePoint = 31;
            } else if (codePoint == '8') {
                codePoint = 127; // DEL
            }
        }

        if (codePoint > -1) {
            // If not virtual or soft keyboard.
            if (eventSource > KEY_EVENT_SOURCE_SOFT_KEYBOARD) {
                // Work around bluetooth keyboards sending funny unicode characters instead
                // of the more normal ones from ASCII that terminal programs expect - the
                // desire to input the original characters should be low.
                switch (codePoint) {
                    case 0x02DC: // SMALL TILDE.
                        codePoint = 0x007E; // TILDE (~).
                        break;
                    case 0x02CB: // MODIFIER LETTER GRAVE ACCENT.
                        codePoint = 0x0060; // GRAVE ACCENT (`).
                        break;
                    case 0x02C6: // MODIFIER LETTER CIRCUMFLEX ACCENT.
                        codePoint = 0x005E; // CIRCUMFLEX ACCENT (^).
                        break;
                }
            }

            // Once ConPTY has seen any win32-input-mode sequence, raw ESC followed by a VT
            // sequence introducer ('[', ']', 'O', 'P', 'X', '^', '_') leaves ConPTY's parser
            // stuck outside Ground, stalling or swallowing subsequent keys.
            TerminalEmulator term = mTermSession.getEmulator();
            if (term != null && term.isWin32InputMode() && altDown && !controlDown) {
                String w32 = encodeWin32AltIntroducer(codePoint, mClient.readShiftKey());
                if (w32 != null) {
                    mTermSession.write(w32);
                    return;
                }
            }

            // If left alt, send escape before the code point to make e.g. Alt+B and Alt+F work in readline:
            mTermSession.writeCodePoint(altDown, codePoint);
        }
    }

    private static String encodeWin32AltIntroducer(int codePoint, boolean shiftHeld) {
        final int vk;
        final int sc;
        final boolean impliedShift;
        switch (codePoint) {
            case '[': vk = 0xDB; sc = 26; impliedShift = false; break;
            case ']': vk = 0xDD; sc = 27; impliedShift = false; break;
            case 'O': vk = 'O';  sc = 24; impliedShift = true;  break;
            case 'P': vk = 'P';  sc = 25; impliedShift = true;  break;
            case 'X': vk = 'X';  sc = 45; impliedShift = true;  break;
            case '^': vk = '6';  sc = 7;  impliedShift = true;  break;
            case '_': vk = 0xBD; sc = 12; impliedShift = true;  break;
            default: return null;
        }
        int cs = 0x0002 | ((shiftHeld || impliedShift) ? 0x0010 : 0);
        return "\u001b[" + vk + ";" + sc + ";" + codePoint + ";1;" + cs + ";1_"
            + "\u001b[" + vk + ";" + sc + ";" + codePoint + ";0;" + cs + ";1_";
    }

    /** Input the specified keyCode if applicable and return if the input was consumed. */
    public boolean handleKeyCode(int keyCode, int keyMod) {
        // Ensure cursor is shown when a key is pressed down like long hold on (arrow) keys
        if (mEmulator != null)
            mEmulator.setCursorBlinkState(true);

        if (handleKeyCodeAction(keyCode, keyMod))
            return true;

        TerminalEmulator term = mTermSession.getEmulator();
        if (term != null && mInlineSuggestEnabled && keyCode == KeyEvent.KEYCODE_DPAD_RIGHT
            && (keyMod & (KeyHandler.KEYMOD_SHIFT | KeyHandler.KEYMOD_ALT)) == 0
            && mTopRow == 0 && term.canAcceptGhostAtCursor()) {
            boolean ctrl = (keyMod & KeyHandler.KEYMOD_CTRL) != 0;
            String accepted = ctrl ? term.consumeGhostNextWord() : term.consumeGhostAll();
            if (accepted != null && !accepted.isEmpty()) {
                mTermSession.write(accepted);
                invalidate();
                return true;
            }
        }
        if (term != null && (keyCode == KeyEvent.KEYCODE_ENTER || keyCode == KeyEvent.KEYCODE_NUMPAD_ENTER
            || keyCode == KeyEvent.KEYCODE_ESCAPE || keyCode == KeyEvent.KEYCODE_TAB)) {
            term.clearGhostSuggestion();
        }
        if (term != null && term.isWin32InputMode()) {
            final boolean ctrl = (keyMod & KeyHandler.KEYMOD_CTRL) != 0;
            final boolean alt = (keyMod & KeyHandler.KEYMOD_ALT) != 0;
            final boolean shift = (keyMod & KeyHandler.KEYMOD_SHIFT) != 0;
            int cs = 0;
            if (alt) cs |= 0x0002;
            if (ctrl) cs |= 0x0008;
            if (shift) cs |= 0x0010;
            if ((keyCode == KeyEvent.KEYCODE_ENTER || keyCode == KeyEvent.KEYCODE_NUMPAD_ENTER) && cs != 0) {
                int uc = ctrl ? 10 : 13;
                mTermSession.write("\u001b[13;28;" + uc + ";1;" + cs + ";1_");
                return true;
            }
            if (keyCode == KeyEvent.KEYCODE_ESCAPE) {
                mTermSession.write("\u001b[27;1;27;1;" + cs + ";1_\u001b[27;1;27;0;" + cs + ";1_");
                return true;
            }
            if (keyCode == KeyEvent.KEYCODE_LEFT_BRACKET && ctrl && !alt && !shift) {
                mTermSession.write("\u001b[27;1;27;1;0;1_\u001b[27;1;27;0;0;1_");
                return true;
            }
            if (keyCode == KeyEvent.KEYCODE_DEL && (shift || alt)) {
                int uc = ctrl ? 127 : 8;
                mTermSession.write("\u001b[8;14;" + uc + ";1;" + cs + ";1_\u001b[8;14;" + uc + ";0;" + cs + ";1_");
                return true;
            }
            if (keyCode == KeyEvent.KEYCODE_TAB && ctrl) {
                mTermSession.write("\u001b[9;15;9;1;" + cs + ";1_\u001b[9;15;9;0;" + cs + ";1_");
                return true;
            }
            if (keyCode == KeyEvent.KEYCODE_SPACE && shift) {
                int uc = ctrl ? 0 : 32;
                mTermSession.write("\u001b[32;57;" + uc + ";1;" + cs + ";1_\u001b[32;57;" + uc + ";0;" + cs + ";1_");
                return true;
            }
            if (ctrl && shift && keyCode >= KeyEvent.KEYCODE_A && keyCode <= KeyEvent.KEYCODE_Z) {
                int vk = 'A' + (keyCode - KeyEvent.KEYCODE_A);
                int uc = (keyCode - KeyEvent.KEYCODE_A) + 1;
                mTermSession.write("\u001b[" + vk + ";0;" + uc + ";1;" + cs + ";1_\u001b[" + vk + ";0;" + uc + ";0;" + cs + ";1_");
                return true;
            }
        }
        String code = KeyHandler.getCode(keyCode, keyMod, term.isCursorKeysApplicationMode(), term.isKeypadApplicationMode());
        if (code == null) return false;
        mTermSession.write(code);
        return true;
    }

    public boolean handleKeyCodeAction(int keyCode, int keyMod) {
        boolean shiftDown = (keyMod & KeyHandler.KEYMOD_SHIFT) != 0;

        switch (keyCode) {
            case KeyEvent.KEYCODE_PAGE_UP:
            case KeyEvent.KEYCODE_PAGE_DOWN:
                // shift+page_up and shift+page_down should scroll scrollback history instead of
                // scrolling command history or changing pages
                if (shiftDown) {
                    long time = SystemClock.uptimeMillis();
                    MotionEvent motionEvent = MotionEvent.obtain(time, time, MotionEvent.ACTION_DOWN, 0, 0, 0);
                    doScroll(motionEvent, keyCode == KeyEvent.KEYCODE_PAGE_UP ? -mEmulator.mRows : mEmulator.mRows);
                    motionEvent.recycle();
                    return true;
                }
        }

       return false;
    }

    /**
     * Called when a key is released in the view.
     *
     * @param keyCode The keycode of the key which was released.
     * @param event   A {@link KeyEvent} describing the event.
     * @return Whether the event was handled.
     */
    @Override
    public boolean onKeyUp(int keyCode, KeyEvent event) {
        if (TERMINAL_VIEW_KEY_LOGGING_ENABLED && mClient != null)
            mClient.logInfo(LOG_TAG, "onKeyUp(keyCode=" + keyCode + ", event=" + event + ")");
        if (mLdqCallbacks != null && mLdqCallbacks.onHardwareKey(keyCode, false, event)) {
            return true;
        }

        // Do not return for KEYCODE_BACK and send it to the client since user may be trying
        // to exit the activity.
        if (mEmulator == null && keyCode != KeyEvent.KEYCODE_BACK) return true;

        if (mClient.onKeyUp(keyCode, event)) {
            invalidate();
            return true;
        } else if (event.isSystem()) {
            // Let system key events through.
            return super.onKeyUp(keyCode, event);
        }

        return true;
    }

    /**
     * This is called during layout when the size of this view has changed. If you were just added to the view
     * hierarchy, you're called with the old values of 0.
     */
    @Override
    protected void onSizeChanged(int w, int h, int oldw, int oldh) {
        updateSize();
    }

    /** Check if the terminal size in rows and columns should be updated. */
    public void updateSize() {
        int viewWidth = getWidth();
        int viewHeight = getHeight();
        if (viewWidth == 0 || viewHeight == 0 || mTermSession == null) return;
        if (mRenderer == null) {
            int defaultPx = Math.max(12, Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, 13f, getResources().getDisplayMetrics())));
            mRenderer = new TerminalRenderer(defaultPx, Typeface.MONOSPACE);
            mRenderer.setContrastBoostMode(mContrastBoostMode);
        }

        // Set to 80 and 24 if you want to enable vttest.
        int availWidth = Math.max(1, viewWidth - mContentPaddingLeft - mContentPaddingRight);
        int baseAvailHeight = Math.max(1, viewHeight - mBaseContentPaddingTop - mContentPaddingBottom);
        int lineH = Math.max(1, mRenderer.mFontLineSpacing);
        int topExtra = mBottomAlignGrid
            ? Math.max(0, (baseAvailHeight - mRenderer.mFontLineSpacingAndAscent) % lineH)
            : 0;
        int targetTop = mBaseContentPaddingTop + topExtra;
        boolean padTopChanged = (targetTop != mContentPaddingTop);
        mContentPaddingTop = targetTop;
        int availHeight = Math.max(1, viewHeight - mContentPaddingTop - mContentPaddingBottom);
        int newColumns = Math.max(4, (int) (availWidth / mRenderer.mFontWidth));
        int newRows = Math.max(4, (availHeight - mRenderer.mFontLineSpacingAndAscent) / lineH);

        if (mEmulator == null || (newColumns != mEmulator.mColumns || newRows != mEmulator.mRows)) {
            mTermSession.updateSize(newColumns, newRows, (int) mRenderer.getFontWidth(), mRenderer.getFontLineSpacing());
            mEmulator = mTermSession.getEmulator();
            if (mClient != null) mClient.onEmulatorSet();

            // Update mTerminalCursorBlinkerRunnable inner class mEmulator on session change
            if (mTerminalCursorBlinkerRunnable != null)
                mTerminalCursorBlinkerRunnable.setEmulator(mEmulator);

            // Restore cached top row value if session/emulator was switched back from a
            // different session or after activity restart. The top row value also needs to be
            // maintained after opening/closing soft keyboard.
            int topRow = 0;
            if (mEmulator != null) {
                int rowsInHistory = mEmulator.getScreen().getActiveTranscriptRows();
                int cachedTopRow = mEmulator.getTopRow();
                if (cachedTopRow >= -rowsInHistory) {
                    topRow = cachedTopRow;
                }
            }
            setTopRow(topRow);

            scrollTo(0, 0);
            autoEnsureCursorVisible();
            if (mLdqCallbacks != null) {
                mLdqCallbacks.onTerminalSizeChanged(newColumns, newRows);
            }
            invalidate();
        } else if (padTopChanged) {
            autoEnsureCursorVisible();
            invalidate();
            renderTextSelection();
        }
    }

    @Override
    protected void onDraw(Canvas canvas) {
        final int w = getWidth();
        final int h = getHeight();
        if (w <= 0 || h <= 0) return;

        canvas.save();
        canvas.clipRect(0, 0, w, h);
        int bgColor = (mEmulator != null && mEmulator.isReverseVideo())
            ? mEmulator.mColors.mCurrentColors[TextStyle.COLOR_INDEX_FOREGROUND]
            : mBackgroundColor;
        mBgPaint.setColor(bgColor);
        canvas.drawRect(0f, 0f, w, h, mBgPaint);

        int anchorLeft = 0;
        int anchorTop = 0;
        int anchorBottom = 0;
        boolean hasCustomAnchor = false;
        if (mEmulator != null) {
            int[] sel = mDefaultSelectors;
            if (mTextSelectionCursorController != null) {
                mTextSelectionCursorController.getSelectors(sel);
            }

            if (mContentPaddingLeft != 0 || mContentPaddingTop != 0 || mViewportPanY != 0) {
                canvas.translate(mContentPaddingLeft, mContentPaddingTop - mViewportPanY);
            }
            boolean hasPreedit = mImePreeditText != null && !mImePreeditText.isEmpty() && mRenderer != null;
            boolean preeditDrawn = false;
            int fgColor = mEmulator.isReverseVideo()
                ? mEmulator.mColors.mCurrentColors[TextStyle.COLOR_INDEX_BACKGROUND]
                : mEmulator.mColors.mCurrentColors[TextStyle.COLOR_INDEX_FOREGROUND];
            mRenderer.render(mEmulator, canvas, mTopRow, sel[0], sel[1], sel[2], sel[3], hasPreedit);
            if (mInlineSuggestEnabled && !hasPreedit) {
                mRenderer.renderGhostSuggestion(mEmulator, canvas, mTopRow, sel[0], sel[1], sel[2], sel[3]);
            }
            if (hasPreedit) {
                int contentW = Math.max(1, w - mContentPaddingLeft - mContentPaddingRight);
                preeditDrawn = drawImePreedit(canvas, bgColor, fgColor, contentW, mPreeditAnchorOut);
                if (preeditDrawn) {
                    anchorLeft = mPreeditAnchorOut[0];
                    anchorTop = mPreeditAnchorOut[1];
                    anchorBottom = mPreeditAnchorOut[2];
                    hasCustomAnchor = true;
                }
            }
        }
        canvas.restore();

        if (mEmulator != null) {
            drawScrollbar(canvas, w, h, bgColor);
            renderTextSelection();
            if (hasCustomAnchor) {
                notifyCursorAnchorIfChanged(anchorLeft, anchorTop, anchorBottom);
            } else {
                notifyCursorAnchorIfChanged();
            }
        }
    }

    public void setImePreedit(String text, int cursorBytePos) {
        String normalized = text != null ? text : "";
        int clamped = Math.max(0, cursorBytePos);
        if (normalized.equals(mImePreeditText) && clamped == mImePreeditCursorBytePos) {
            return;
        }
        mImePreeditText = normalized;
        mImePreeditCursorBytePos = clamped;
        if (!normalized.isEmpty()) {
            autoEnsureCursorVisible();
        }
        invalidate();
    }

    private int utf8ByteOffsetToCharIndex(String text, int targetBytePos) {
        int len = text.length();
        int bytes = 0;
        int i = 0;
        while (i < len && bytes < targetBytePos) {
            int cp = Character.codePointAt(text, i);
            if (cp < 0x80) {
                bytes += 1;
            } else if (cp < 0x800) {
                bytes += 2;
            } else if (cp < 0x10000) {
                bytes += 3;
            } else {
                bytes += 4;
            }
            i += Character.charCount(cp);
        }
        return i;
    }

    private boolean drawImePreedit(Canvas canvas, int bgColor, int fgColor, int viewWidth, int[] outAnchor) {
        if (mEmulator == null || mRenderer == null || mImePreeditText.isEmpty()) return false;
        int startRow = mEmulator.getCursorRow();
        if (startRow < mTopRow || startRow >= mTopRow + mEmulator.mRows) return false;

        int startCol = Math.max(0, Math.min(mEmulator.mColumns, mEmulator.getCursorCol()));
        float lineSpacing = mRenderer.mFontLineSpacing;
        float lineSpacingAndAscent = mRenderer.mFontLineSpacingAndAscent;
        float baselineOffset = mRenderer.getFontBaselineOffsetFromBottom();
        float caretWidth = Math.max(2f, TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP, 1.5f, getResources().getDisplayMetrics()
        ));
        float caretInset = Math.max(1f, lineSpacing * 0.08f);
        float maxLineX = Math.max(mRenderer.mFontWidth, viewWidth - caretWidth);
        float underlineStrokePx = Math.max(1f, TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP, 1f, getResources().getDisplayMetrics()
        ));
        float underlineYOffset = Math.max(1f, underlineStrokePx * 1.1f);

        mPreeditTextPaint.setTypeface(mRenderer.mTypeface);
        mPreeditTextPaint.setAntiAlias(true);
        mPreeditTextPaint.setTextSize(mRenderer.mTextSize);
        mPreeditTextPaint.setColor(fgColor);
        Typeface preeditCjkTf = mRenderer.getCjkTypeface();
        if (preeditCjkTf != null) {
            mPreeditCjkPaint.setTypeface(preeditCjkTf);
            mPreeditCjkPaint.setAntiAlias(true);
            mPreeditCjkPaint.setTextSize(mRenderer.mTextSize);
            mPreeditCjkPaint.setColor(fgColor);
        }
        mPreeditBgPaint.setColor(bgColor);
        mPreeditCaretPaint.setColor(fgColor);
        if (underlineStrokePx != mLastPreeditUnderlineStrokePx) {
            mLastPreeditUnderlineStrokePx = underlineStrokePx;
            float dash = Math.max(2f, underlineStrokePx * 2f);
            mPreeditUnderlinePaint.setStyle(Paint.Style.STROKE);
            mPreeditUnderlinePaint.setStrokeWidth(underlineStrokePx);
            mPreeditUnderlinePaint.setPathEffect(new DashPathEffect(new float[]{dash, dash}, 0f));
        }
        mPreeditUnderlinePaint.setColor((fgColor & 0x00FFFFFF) | 0xB3000000);

        String text = mImePreeditText;
        int len = text.length();
        int caretCharIndex = utf8ByteOffsetToCharIndex(text, mImePreeditCursorBytePos);

        float curX = startCol * mRenderer.mFontWidth;
        float curLineBottomY = lineSpacingAndAscent + (startRow - mTopRow + 1) * lineSpacing;
        float anchorLeftX = curX;
        float blockTopY = curLineBottomY - lineSpacing;
        boolean started = false;

        int segStart = 0;
        float segStartX = curX;
        float segWidth = 0f;
        boolean segUseCjk = false;
        int i = 0;
        boolean caretDrawn = false;

        while (i < len) {
            int cp = Character.codePointAt(text, i);
            int charCount = Character.charCount(cp);
            boolean useCjk = preeditCjkTf != null && TerminalRenderer.isCjkCodePoint(cp);
            Paint cpPaint = useCjk ? mPreeditCjkPaint : mPreeditTextPaint;
            float adv = cpPaint.measureText(text, i, i + charCount);

            if (curX + adv > maxLineX && curX > 0.5f) {
                if (segStart < i) {
                    Paint segPaint = segUseCjk ? mPreeditCjkPaint : mPreeditTextPaint;
                    float bgRight = Math.min(viewWidth, segStartX + segWidth);
                    canvas.drawRect(segStartX, curLineBottomY - lineSpacing, bgRight, curLineBottomY, mPreeditBgPaint);
                    canvas.drawText(text, segStart, i, segStartX, curLineBottomY - baselineOffset, segPaint);
                    float underlineY = curLineBottomY - underlineYOffset;
                    mPreeditUnderlinePath.reset();
                    mPreeditUnderlinePath.moveTo(segStartX, underlineY);
                    mPreeditUnderlinePath.lineTo(Math.min(viewWidth, segStartX + segWidth), underlineY);
                    canvas.drawPath(mPreeditUnderlinePath, mPreeditUnderlinePaint);
                    if (!caretDrawn && caretCharIndex >= segStart && caretCharIndex < i) {
                        float caretX = segStartX + segPaint.measureText(text, segStart, caretCharIndex);
                        canvas.drawRect(caretX, curLineBottomY - lineSpacing + caretInset, caretX + caretWidth, curLineBottomY - caretInset, mPreeditCaretPaint);
                        caretDrawn = true;
                    }
                    started = true;
                }
                curX = 0f;
                curLineBottomY += lineSpacing;
                if (!started) {
                    anchorLeftX = 0f;
                    blockTopY = curLineBottomY - lineSpacing;
                }
                segStart = i;
                segStartX = 0f;
                segWidth = 0f;
                segUseCjk = useCjk;
            } else if (segStart < i && useCjk != segUseCjk) {
                Paint segPaint = segUseCjk ? mPreeditCjkPaint : mPreeditTextPaint;
                float bgRight = Math.min(viewWidth, segStartX + segWidth);
                canvas.drawRect(segStartX, curLineBottomY - lineSpacing, bgRight, curLineBottomY, mPreeditBgPaint);
                canvas.drawText(text, segStart, i, segStartX, curLineBottomY - baselineOffset, segPaint);
                float underlineY = curLineBottomY - underlineYOffset;
                mPreeditUnderlinePath.reset();
                mPreeditUnderlinePath.moveTo(segStartX, underlineY);
                mPreeditUnderlinePath.lineTo(Math.min(viewWidth, segStartX + segWidth), underlineY);
                canvas.drawPath(mPreeditUnderlinePath, mPreeditUnderlinePaint);
                if (!caretDrawn && caretCharIndex >= segStart && caretCharIndex < i) {
                    float caretX = segStartX + segPaint.measureText(text, segStart, caretCharIndex);
                    canvas.drawRect(caretX, curLineBottomY - lineSpacing + caretInset, caretX + caretWidth, curLineBottomY - caretInset, mPreeditCaretPaint);
                    caretDrawn = true;
                }
                segStart = i;
                segStartX = curX;
                segWidth = 0f;
                segUseCjk = useCjk;
            } else if (segStart == i) {
                segUseCjk = useCjk;
            }

            if (!started && segStart == i) {
                anchorLeftX = segStartX;
                blockTopY = curLineBottomY - lineSpacing;
                started = true;
            }
            curX += adv;
            segWidth += adv;
            i += charCount;
        }

        // Flush final segment and caret (at end or inside final segment).
        Paint finalPaint = segUseCjk ? mPreeditCjkPaint : mPreeditTextPaint;
        boolean caretAtEndOnFinalSeg = !caretDrawn && caretCharIndex >= segStart;
        float bgRight = Math.min(viewWidth, segStartX + segWidth + (caretAtEndOnFinalSeg ? caretWidth + 1f : 0f));
        canvas.drawRect(segStartX, curLineBottomY - lineSpacing, bgRight, curLineBottomY, mPreeditBgPaint);
        if (segStart < len) {
            canvas.drawText(text, segStart, len, segStartX, curLineBottomY - baselineOffset, finalPaint);
            float underlineY = curLineBottomY - underlineYOffset;
            mPreeditUnderlinePath.reset();
            mPreeditUnderlinePath.moveTo(segStartX, underlineY);
            mPreeditUnderlinePath.lineTo(Math.min(viewWidth, segStartX + segWidth), underlineY);
            canvas.drawPath(mPreeditUnderlinePath, mPreeditUnderlinePaint);
        }
        if (caretAtEndOnFinalSeg) {
            float caretX = segStartX + (caretCharIndex <= segStart ? 0f : finalPaint.measureText(text, segStart, Math.min(len, caretCharIndex)));
            caretX = Math.min(caretX, Math.max(0f, viewWidth - caretWidth));
            canvas.drawRect(caretX, curLineBottomY - lineSpacing + caretInset, caretX + caretWidth, curLineBottomY - caretInset, mPreeditCaretPaint);
        }

        outAnchor[0] = mContentPaddingLeft + Math.round(anchorLeftX);
        outAnchor[1] = mContentPaddingTop + Math.round(blockTopY - mViewportPanY);
        outAnchor[2] = mContentPaddingTop + Math.round(curLineBottomY - mViewportPanY);
        return true;
    }

    public void getCursorAnchorInView(int[] out) {
        if (out == null || out.length < 3 || mEmulator == null || mRenderer == null) return;
        int col = Math.max(0, Math.min(mEmulator.mColumns, mEmulator.getCursorCol()));
        int row = mEmulator.getCursorRow();
        int left = mContentPaddingLeft + Math.round(col * mRenderer.mFontWidth);
        int bottom = mContentPaddingTop + mRenderer.getFontLineSpacingAndAscent() + Math.round((row - mTopRow + 1) * mRenderer.mFontLineSpacing) - mViewportPanY;
        int top = bottom - mRenderer.mFontLineSpacing;
        out[0] = left;
        out[1] = top;
        out[2] = bottom;
    }

    private void notifyCursorAnchorIfChanged() {
        if (mLdqCallbacks == null || mEmulator == null || mRenderer == null) return;
        int col = Math.max(0, Math.min(mEmulator.mColumns, mEmulator.getCursorCol()));
        int row = mEmulator.getCursorRow();
        final int left = mContentPaddingLeft + Math.round(col * mRenderer.mFontWidth);
        final int bottom = mContentPaddingTop + mRenderer.getFontLineSpacingAndAscent() + Math.round((row - mTopRow + 1) * mRenderer.mFontLineSpacing) - mViewportPanY;
        final int top = bottom - mRenderer.mFontLineSpacing;
        notifyCursorAnchorIfChanged(left, top, bottom);
    }

    private void notifyCursorAnchorIfChanged(final int left, final int top, final int bottom) {
        if (mLdqCallbacks == null) return;
        if (left == mLastCursorAnchorLeft && top == mLastCursorAnchorTop && bottom == mLastCursorAnchorBottom) {
            return;
        }
        mLastCursorAnchorLeft = left;
        mLastCursorAnchorTop = top;
        mLastCursorAnchorBottom = bottom;
        post(() -> {
            if (mLdqCallbacks != null) {
                mLdqCallbacks.onCursorAnchorChanged(left, top, bottom);
            }
        });
    }

    public TerminalSession getCurrentSession() {
        return mTermSession;
    }

    private CharSequence getText() {
        return mEmulator.getScreen().getSelectedText(0, mTopRow, mEmulator.mColumns, mTopRow + mEmulator.mRows);
    }

    public int getCursorX(float x) {
        return (int) Math.floor((x - mContentPaddingLeft) / mRenderer.mFontWidth);
    }

    public int getCursorY(float y) {
        return (int) Math.floor((y - mContentPaddingTop + mViewportPanY - mRenderer.mFontLineSpacingAndAscent) / (float) mRenderer.mFontLineSpacing) + mTopRow;
    }

    public int getHandleDragRow(float y) {
        return (int) Math.floor((y - mContentPaddingTop + mViewportPanY - mRenderer.mFontLineSpacingAndAscent - mRenderer.mFontLineSpacing * 0.5f) / (float) mRenderer.mFontLineSpacing) + mTopRow;
    }

    public int getPointX(int cx) {
        if (mEmulator != null && cx > mEmulator.mColumns) {
            cx = mEmulator.mColumns;
        }
        return mContentPaddingLeft + Math.round(cx * mRenderer.mFontWidth);
    }

    public int getPointY(int cy) {
        return mContentPaddingTop + Math.round((cy - mTopRow) * mRenderer.mFontLineSpacing) - mViewportPanY;
    }

    public int getSelectionHandlePointY(int cyPlus1) {
        return mContentPaddingTop + mRenderer.getFontLineSpacingAndAscent() + Math.round((cyPlus1 - mTopRow) * mRenderer.mFontLineSpacing) - mViewportPanY;
    }

    public int getVisibleRowsAboveOverlap() {
        if (mRenderer == null) return 1;
        int visibleH = Math.max(mRenderer.mFontLineSpacing, getHeight() - mBottomOverlapPx - mContentPaddingBottom);
        return Math.max(1, (int) Math.floor((visibleH - mContentPaddingTop + mViewportPanY - mRenderer.mFontLineSpacingAndAscent) / (float) mRenderer.mFontLineSpacing));
    }

    public int getTopRow() {
        return mTopRow;
    }

    public void setTopRow(int topRow) {
        setTopRow(topRow, true);
    }

    public void setTopRow(int topRow, boolean updateEmulator) {
        mTopRow = topRow;
        if (updateEmulator && mEmulator != null) {
            mEmulator.setTopRow(mTopRow);
        }
    }



    /**
     * Define functions required for AutoFill API
     */
    @RequiresApi(api = Build.VERSION_CODES.O)
    @Override
    public void autofill(AutofillValue value) {
        if (value.isText()) {
            mTermSession.write(value.getTextValue().toString());
        }

        resetAutoFill();
    }

    @RequiresApi(api = Build.VERSION_CODES.O)
    @Override
    public int getAutofillType() {
        return mAutoFillType;
    }

    @RequiresApi(api = Build.VERSION_CODES.O)
    @Override
    public String[] getAutofillHints() {
        return mAutoFillHints;
    }

    @RequiresApi(api = Build.VERSION_CODES.O)
    @Override
    public AutofillValue getAutofillValue() {
        return AutofillValue.forText("");
    }

    @RequiresApi(api = Build.VERSION_CODES.O)
    @Override
    public int getImportantForAutofill() {
        return mAutoFillImportance;
    }

    @RequiresApi(api = Build.VERSION_CODES.O)
    private synchronized void resetAutoFill() {
        // Restore none type so that AutoFill UI isn't shown anymore.
        mAutoFillType = AUTOFILL_TYPE_NONE;
        mAutoFillImportance = IMPORTANT_FOR_AUTOFILL_NO;
        mAutoFillHints = new String[0];
    }

    public AutofillManager getAutoFillManagerService() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return null;

        try {
            Context context = getContext();
            if (context == null) return null;
            return context.getSystemService(AutofillManager.class);
        } catch (Exception e) {
            mClient.logStackTraceWithMessage(LOG_TAG, "Failed to get AutofillManager service", e);
            return null;
        }
    }

    public boolean isAutoFillEnabled() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return false;

        try {
            AutofillManager autofillManager = getAutoFillManagerService();
            return autofillManager != null && autofillManager.isEnabled();
        } catch (Exception e) {
            mClient.logStackTraceWithMessage(LOG_TAG, "Failed to check if Autofill is enabled", e);
            return false;
        }
    }

    public synchronized void requestAutoFillUsername() {
        requestAutoFill(
            Build.VERSION.SDK_INT >= Build.VERSION_CODES.O ? new String[]{View.AUTOFILL_HINT_USERNAME} :
                null);
    }

    public synchronized void requestAutoFillPassword() {
        requestAutoFill(
            Build.VERSION.SDK_INT >= Build.VERSION_CODES.O ? new String[]{View.AUTOFILL_HINT_PASSWORD} :
            null);
    }

    public synchronized void requestAutoFill(String[] autoFillHints) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return;
        if (autoFillHints == null || autoFillHints.length < 1) return;

        try {
            AutofillManager autofillManager = getAutoFillManagerService();
            if (autofillManager != null && autofillManager.isEnabled()) {
                // Update type that will be returned by `getAutofillType()` so that AutoFill UI is shown.
                mAutoFillType = AUTOFILL_TYPE_TEXT;
                // Update importance that will be returned by `getImportantForAutofill()` so that
                // AutoFill considers the view as important.
                mAutoFillImportance = IMPORTANT_FOR_AUTOFILL_YES;
                // Update hints that will be returned by `getAutofillHints()` for which to show AutoFill UI.
                mAutoFillHints = autoFillHints;
                autofillManager.requestAutofill(this);
            }
        } catch (Exception e) {
            mClient.logStackTraceWithMessage(LOG_TAG, "Failed to request Autofill", e);
        }
    }

    public synchronized void cancelRequestAutoFill() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return;
        if (mAutoFillType == AUTOFILL_TYPE_NONE) return;

        try {
            AutofillManager autofillManager = getAutoFillManagerService();
            if (autofillManager != null && autofillManager.isEnabled()) {
                resetAutoFill();
                autofillManager.cancel();
            }
        } catch (Exception e) {
            mClient.logStackTraceWithMessage(LOG_TAG, "Failed to cancel Autofill request", e);
        }
    }





    /**
     * Set terminal cursor blinker rate. It must be between {@link #TERMINAL_CURSOR_BLINK_RATE_MIN}
     * and {@link #TERMINAL_CURSOR_BLINK_RATE_MAX}, otherwise it will be disabled.
     *
     * The {@link #setTerminalCursorBlinkerState(boolean, boolean)} must be called after this
     * for changes to take effect if not disabling.
     *
     * @param blinkRate The value to set.
     * @return Returns {@code true} if setting blinker rate was successfully set, otherwise [@code false}.
     */
    public synchronized boolean setTerminalCursorBlinkerRate(int blinkRate) {
        boolean result;

        // If cursor blinking rate is not valid
        if (blinkRate != 0 && (blinkRate < TERMINAL_CURSOR_BLINK_RATE_MIN || blinkRate > TERMINAL_CURSOR_BLINK_RATE_MAX)) {
            if (mClient != null) mClient.logError(LOG_TAG, "The cursor blink rate must be in between " + TERMINAL_CURSOR_BLINK_RATE_MIN + "-" + TERMINAL_CURSOR_BLINK_RATE_MAX + ": " + blinkRate);
            mTerminalCursorBlinkerRate = 0;
            result = false;
        } else {
            if (mClient != null) mClient.logVerbose(LOG_TAG, "Setting cursor blinker rate to " + blinkRate);
            mTerminalCursorBlinkerRate = blinkRate;
            result = true;
        }

        if (mTerminalCursorBlinkerRate == 0) {
            if (mClient != null) mClient.logVerbose(LOG_TAG, "Cursor blinker disabled");
            stopTerminalCursorBlinker();
        }

        return result;
    }

    /**
     * Sets whether cursor blinker should be started or stopped. Cursor blinker will only be
     * started if {@link #mTerminalCursorBlinkerRate} does not equal 0 and is between
     * {@link #TERMINAL_CURSOR_BLINK_RATE_MIN} and {@link #TERMINAL_CURSOR_BLINK_RATE_MAX}.
     *
     * This should be called when the view holding this activity is resumed or stopped so that
     * cursor blinker does not run when activity is not visible. If you call this on onResume()
     * to start cursor blinking, then ensure that {@link #mEmulator} is set, otherwise wait for the
     * {@link TerminalViewClient#onEmulatorSet()} event after calling {@link #attachSession(TerminalSession)}
     * for the first session added in the activity since blinking will not start if {@link #mEmulator}
     * is not set, like if activity is started again after exiting it with double back press. Do not
     * call this directly after {@link #attachSession(TerminalSession)} since {@link #updateSize()}
     * may return without setting {@link #mEmulator} since width/height may be 0. Its called again in
     * {@link #onSizeChanged(int, int, int, int)}. Calling on onResume() if emulator is already set
     * is necessary, since onEmulatorSet() may not be called after activity is started after device
     * display timeout with double tap and not power button.
     *
     * It should also be called on the
     * {@link com.termux.terminal.TerminalSessionClient#onTerminalCursorStateChange(boolean)}
     * callback when cursor is enabled or disabled so that blinker is disabled if cursor is not
     * to be shown. It should also be checked if activity is visible if blinker is to be started
     * before calling this.
     *
     * It should also be called after terminal is reset with {@link TerminalSession#reset()} in case
     * cursor blinker was disabled before reset due to call to
     * {@link com.termux.terminal.TerminalSessionClient#onTerminalCursorStateChange(boolean)}.
     *
     * How cursor blinker starting works is by registering a {@link Runnable} with the looper of
     * the main thread of the app which when run, toggles the cursor blinking state and re-registers
     * itself to be called with the delay set by {@link #mTerminalCursorBlinkerRate}. When cursor
     * blinking needs to be disabled, we just cancel any callbacks registered. We don't run our own
     * "thread" and let the thread for the main looper do the work for us, whose usage is also
     * required to update the UI, since it also handles other calls to update the UI as well based
     * on a queue.
     *
     * Note that when moving cursor in text editors like nano, the cursor state is quickly
     * toggled `-> off -> on`, which would call this very quickly sequentially. So that if cursor
     * is moved 2 or more times quickly, like long hold on arrow keys, it would trigger
     * `-> off -> on -> off -> on -> ...`, and the "on" callback at index 2 is automatically
     * cancelled by next "off" callback at index 3 before getting a chance to be run. For this case
     * we log only if {@link #TERMINAL_VIEW_KEY_LOGGING_ENABLED} is enabled, otherwise would clutter
     * the log. We don't start the blinking with a delay to immediately show cursor in case it was
     * previously not visible.
     *
     * @param start If cursor blinker should be started or stopped.
     * @param startOnlyIfCursorEnabled If set to {@code true}, then it will also be checked if the
     *                                 cursor is even enabled by {@link TerminalEmulator} before
     *                                 starting the cursor blinker.
     */
    public synchronized void setTerminalCursorBlinkerState(boolean start, boolean startOnlyIfCursorEnabled) {
        // Stop any existing cursor blinker callbacks
        stopTerminalCursorBlinker();

        if (mEmulator == null) return;

        mEmulator.setCursorBlinkingEnabled(false);

        if (start) {
            // If cursor blinker is not enabled or is not valid
            if (mTerminalCursorBlinkerRate < TERMINAL_CURSOR_BLINK_RATE_MIN || mTerminalCursorBlinkerRate > TERMINAL_CURSOR_BLINK_RATE_MAX)
                return;
            // If cursor blinder is to be started only if cursor is enabled
            else if (startOnlyIfCursorEnabled && ! mEmulator.isCursorEnabled()) {
                if (TERMINAL_VIEW_KEY_LOGGING_ENABLED && mClient != null)
                    mClient.logVerbose(LOG_TAG, "Ignoring call to start cursor blinker since cursor is not enabled");
                return;
            }

            // Start cursor blinker runnable
            if (TERMINAL_VIEW_KEY_LOGGING_ENABLED && mClient != null)
                mClient.logVerbose(LOG_TAG, "Starting cursor blinker with the blink rate " + mTerminalCursorBlinkerRate);
            if (mTerminalCursorBlinkerHandler == null)
                mTerminalCursorBlinkerHandler = new Handler(Looper.getMainLooper());
            mTerminalCursorBlinkerRunnable = new TerminalCursorBlinkerRunnable(mEmulator, mTerminalCursorBlinkerRate);
            mEmulator.setCursorBlinkingEnabled(true);
            mTerminalCursorBlinkerRunnable.run();
        }
    }

    /**
     * Cancel the terminal cursor blinker callbacks
     */
    private void stopTerminalCursorBlinker() {
        if (mTerminalCursorBlinkerHandler != null && mTerminalCursorBlinkerRunnable != null) {
            if (TERMINAL_VIEW_KEY_LOGGING_ENABLED && mClient != null)
                mClient.logVerbose(LOG_TAG, "Stopping cursor blinker");
            mTerminalCursorBlinkerHandler.removeCallbacks(mTerminalCursorBlinkerRunnable);
        }
    }

    private class TerminalCursorBlinkerRunnable implements Runnable {

        private TerminalEmulator mEmulator;
        private final int mBlinkRate;

        // Initialize with false so that initial blink state is visible after toggling
        boolean mCursorVisible = false;

        public TerminalCursorBlinkerRunnable(TerminalEmulator emulator, int blinkRate) {
            mEmulator = emulator;
            mBlinkRate = blinkRate;
        }

        public void setEmulator(TerminalEmulator emulator) {
            mEmulator = emulator;
        }

        public void run() {
            try {
                if (mEmulator != null) {
                    // Toggle the blink state and then invalidate() the view so
                    // that onDraw() is called, which then calls TerminalRenderer.render()
                    // which checks with TerminalEmulator.shouldCursorBeVisible() to decide whether
                    // to draw the cursor or not
                    mCursorVisible = !mCursorVisible;
                    //mClient.logVerbose(LOG_TAG, "Toggling cursor blink state to " + mCursorVisible);
                    mEmulator.setCursorBlinkState(mCursorVisible);
                    invalidate();
                }
            } finally {
                // Recall the Runnable after mBlinkRate milliseconds to toggle the blink state
                mTerminalCursorBlinkerHandler.postDelayed(this, mBlinkRate);
            }
        }
    }



    /**
     * Define functions required for text selection and its handles.
     */
    TextSelectionCursorController getTextSelectionCursorController() {
        if (mTextSelectionCursorController == null) {
            mTextSelectionCursorController = new TextSelectionCursorController(this);

            final ViewTreeObserver observer = getViewTreeObserver();
            if (observer != null) {
                observer.addOnTouchModeChangeListener(mTextSelectionCursorController);
            }
        }

        return mTextSelectionCursorController;
    }

    private void showTextSelectionCursors(MotionEvent event) {
        getTextSelectionCursorController().show(event);
    }

    private boolean hideTextSelectionCursors() {
        return getTextSelectionCursorController().hide();
    }

    private void renderTextSelection() {
        if (mTextSelectionCursorController != null)
            mTextSelectionCursorController.render();
    }

    public boolean isSelectingText() {
        if (mTextSelectionCursorController != null) {
            return mTextSelectionCursorController.isActive();
        } else {
            return false;
        }
    }

    /** Get the currently selected text if selecting. */
    public String getSelectedText() {
        if (isSelectingText() && mTextSelectionCursorController != null)
            return mTextSelectionCursorController.getSelectedText();
        else
            return null;
    }

    /** Get the currently selected text collapsed to a single line if selecting. */
    public String getSelectedTextSingleLine() {
        if (isSelectingText() && mTextSelectionCursorController != null)
            return mTextSelectionCursorController.getSelectedTextSingleLine();
        else
            return null;
    }

    /** Get the selected text stored before "MORE" button was pressed on the context menu. */
    @Nullable
    public String getStoredSelectedText() {
        return mTextSelectionCursorController != null ? mTextSelectionCursorController.getStoredSelectedText() : null;
    }

    /** Unset the selected text stored before "MORE" button was pressed on the context menu. */
    public void unsetStoredSelectedText() {
        if (mTextSelectionCursorController != null) mTextSelectionCursorController.unsetStoredSelectedText();
    }

    private ActionMode getTextSelectionActionMode() {
        if (mTextSelectionCursorController != null) {
            return mTextSelectionCursorController.getActionMode();
        } else {
            return null;
        }
    }

    public void startTextSelectionMode(MotionEvent event) {
        if (mAllowSystemIme) {
            requestFocus();
        }

        showTextSelectionCursors(event);
        if (mClient != null) mClient.copyModeChanged(isSelectingText());

        invalidate();
    }

    public void stopTextSelectionMode() {
        stopTextSelectionMode(false);
    }

    public void stopTextSelectionMode(boolean force) {
        if (getTextSelectionCursorController().hide(force)) {
            if (mClient != null) mClient.copyModeChanged(isSelectingText());
            invalidate();
        }
    }

    public boolean isUseSystemActionMode() {
        return mUseSystemActionMode;
    }

    public void setUseSystemActionMode(boolean enabled) {
        mUseSystemActionMode = enabled;
    }

    public void notifySelectionStateChanged() {
        if (mLdqCallbacks != null) {
            String txt = getSelectedText();
            mLdqCallbacks.onSelectionStateChanged(txt != null ? txt : "", isSelectingText());
        }
    }

    public void setLdqCallbacks(LdqTerminalCallbacks callbacks) {
        mLdqCallbacks = callbacks;
    }

    public void setAllowSystemIme(boolean allow) {
        mAllowSystemIme = allow;
    }

    public void setNaturalScroll(boolean naturalScroll) {
        mNaturalScroll = naturalScroll;
    }

    public void setTuiWheelLines(int lines) {
        mTuiWheelLines = Math.max(1, Math.min(5, lines));
    }

    public void setContrastBoost(String mode) {
        int next = TerminalRenderer.parseContrastBoostMode(mode);
        mContrastBoostMode = next;
        if (mRenderer != null) {
            mRenderer.setContrastBoostMode(next);
        }
        invalidate();
    }

    public void setAutoCopySelection(boolean autoCopy) {
        mAutoCopySelection = autoCopy;
    }

    public void setInlineSuggestEnabled(boolean enabled) {
        if (mInlineSuggestEnabled != enabled) {
            mInlineSuggestEnabled = enabled;
            invalidate();
        }
    }

    public void setNativeTouchEnabled(boolean enabled) {
        mNativeTouchEnabled = enabled;
    }

    public void setFontSizeDp(float dpSize) {
        int px = Math.max(12, Math.round(TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP, dpSize, getResources().getDisplayMetrics()
        )));
        if (mRenderer == null || mRenderer.mTextSize != px) {
            Typeface tf = mRenderer != null ? mRenderer.mTypeface : Typeface.MONOSPACE;
            Typeface boldTf = mRenderer != null ? mRenderer.mBoldTypeface : null;
            Typeface italicTf = mRenderer != null ? mRenderer.mItalicTypeface : null;
            Typeface boldItalicTf = mRenderer != null ? mRenderer.mBoldItalicTypeface : null;
            Typeface cjkTf = mRenderer != null ? mRenderer.mCjkTypeface : null;
            float lh = mRenderer != null ? mRenderer.mLineHeight : TerminalRenderer.DEFAULT_LINE_HEIGHT;
            float cw = mRenderer != null ? mRenderer.mCellWidthFactor : TerminalRenderer.DEFAULT_CELL_WIDTH;
            mRenderer = new TerminalRenderer(px, tf, boldTf, italicTf, boldItalicTf, cjkTf, lh, cw);
            mRenderer.setContrastBoostMode(mContrastBoostMode);
            updateSize();
            invalidate();
            renderTextSelection();
        }
    }

    public void setLineHeight(float lineHeight) {
        float snapped = TerminalRenderer.sanitizeLineHeight(lineHeight);
        if (mRenderer == null || Math.abs(mRenderer.mLineHeight - snapped) >= 0.001f) {
            int curSize = mRenderer != null
                ? mRenderer.mTextSize
                : Math.max(12, Math.round(TypedValue.applyDimension(
                    TypedValue.COMPLEX_UNIT_DIP, 13f, getResources().getDisplayMetrics()
                )));
            Typeface tf = mRenderer != null ? mRenderer.mTypeface : Typeface.MONOSPACE;
            Typeface boldTf = mRenderer != null ? mRenderer.mBoldTypeface : null;
            Typeface italicTf = mRenderer != null ? mRenderer.mItalicTypeface : null;
            Typeface boldItalicTf = mRenderer != null ? mRenderer.mBoldItalicTypeface : null;
            Typeface cjkTf = mRenderer != null ? mRenderer.mCjkTypeface : null;
            float cw = mRenderer != null ? mRenderer.mCellWidthFactor : TerminalRenderer.DEFAULT_CELL_WIDTH;
            mRenderer = new TerminalRenderer(curSize, tf, boldTf, italicTf, boldItalicTf, cjkTf, snapped, cw);
            mRenderer.setContrastBoostMode(mContrastBoostMode);
            updateSize();
            invalidate();
            renderTextSelection();
        }
    }

    public void setCellWidth(float cellWidth) {
        float snapped = TerminalRenderer.sanitizeCellWidth(cellWidth);
        if (mRenderer == null || Math.abs(mRenderer.mCellWidthFactor - snapped) >= 0.001f) {
            int curSize = mRenderer != null
                ? mRenderer.mTextSize
                : Math.max(12, Math.round(TypedValue.applyDimension(
                    TypedValue.COMPLEX_UNIT_DIP, 13f, getResources().getDisplayMetrics()
                )));
            Typeface tf = mRenderer != null ? mRenderer.mTypeface : Typeface.MONOSPACE;
            Typeface boldTf = mRenderer != null ? mRenderer.mBoldTypeface : null;
            Typeface italicTf = mRenderer != null ? mRenderer.mItalicTypeface : null;
            Typeface boldItalicTf = mRenderer != null ? mRenderer.mBoldItalicTypeface : null;
            Typeface cjkTf = mRenderer != null ? mRenderer.mCjkTypeface : null;
            float lh = mRenderer != null ? mRenderer.mLineHeight : TerminalRenderer.DEFAULT_LINE_HEIGHT;
            mRenderer = new TerminalRenderer(curSize, tf, boldTf, italicTf, boldItalicTf, cjkTf, lh, snapped);
            mRenderer.setContrastBoostMode(mContrastBoostMode);
            updateSize();
            invalidate();
            renderTextSelection();
        }
    }

    public float getNaturalCellWidthFactor() {
        return mRenderer != null ? mRenderer.mNaturalCellWidthFactor : 0.60f;
    }

    public void setContentPaddingDp(float leftDp, float topDp, float rightDp, float bottomDp) {
        float density = getResources().getDisplayMetrics().density;
        int l = Math.max(0, Math.round(leftDp * density));
        int t = Math.max(0, Math.round(topDp * density));
        int r = Math.max(0, Math.round(rightDp * density));
        int b = Math.max(0, Math.round(bottomDp * density));
        if (l == mContentPaddingLeft && t == mBaseContentPaddingTop && r == mContentPaddingRight && b == mContentPaddingBottom) {
            return;
        }
        mContentPaddingLeft = l;
        mBaseContentPaddingTop = t;
        mContentPaddingTop = t;
        mContentPaddingRight = r;
        mContentPaddingBottom = b;
        updateSize();
        invalidate();
        renderTextSelection();
    }

    public int[] measureColsRowsForSize(int widthPx, int heightPx) {
        if (mRenderer == null || widthPx <= 0 || heightPx <= 0) {
            return new int[]{44, 26};
        }
        int availWidth = Math.max(1, widthPx - mContentPaddingLeft - mContentPaddingRight);
        int availHeight = Math.max(1, heightPx - mBaseContentPaddingTop - mContentPaddingBottom);
        int cols = Math.max(20, (int) (availWidth / mRenderer.mFontWidth));
        int rows = Math.max(5, (availHeight - mRenderer.mFontLineSpacingAndAscent) / mRenderer.mFontLineSpacing);
        return new int[]{cols, rows};
    }

    public void applyColorScheme(int[] ansi16, int foreground, int background, int cursor, int accent) {
        mBackgroundColor = background;
        mSelectionAccentColor = accent;
        setBackgroundColor(background);
        TerminalColors.COLOR_SCHEME.updateWithPalette(ansi16, foreground, background, cursor);
        if (mEmulator != null) {
            mEmulator.mColors.reset();
        }
        if (mTextSelectionCursorController != null) {
            mTextSelectionCursorController.setHandleTintColor(accent);
        }
        invalidate();
    }

    public void applyColorSchemeToSession(TerminalSession session) {
        if (session != null && session.getEmulator() != null) {
            session.getEmulator().mColors.reset();
        }
        if (mTextSelectionCursorController != null) {
            mTextSelectionCursorController.setHandleTintColor(mSelectionAccentColor);
        }
    }

    public void setCursorStyleCode(int cursorStyle) {
        if (mEmulator != null) {
            mEmulator.setCursorStyle(cursorStyle);
            invalidate();
        }
    }

    public int getBottomOverlapPx() {
        return mBottomOverlapPx;
    }

    public void setBottomOverlapPx(int overlapPx) {
        int clamped = Math.max(0, overlapPx);
        if (mBottomOverlapPx == clamped) return;
        boolean shrinking = clamped < mBottomOverlapPx;
        mBottomOverlapPx = clamped;
        if (clamped == 0) {
            removeCallbacks(mDeferredPanDownRunnable);
            mManualPanOffsetY = 0;
            mViewportPanY = 0;
        } else {
            if (shrinking && mViewportPanY > clamped) {
                mViewportPanY = clamped;
            }
            if (shrinking && mManualPanOffsetY > clamped) {
                mManualPanOffsetY = clamped;
            }
            autoEnsureCursorVisible();
        }
        notifyPanStateChanged();
        invalidate();
        renderTextSelection();
    }

    public void panStepPx(int deltaPx) {
        if (mBottomOverlapPx <= 0) return;
        removeCallbacks(mDeferredPanDownRunnable);
        int next = Math.max(0, Math.min(mBottomOverlapPx, mViewportPanY + deltaPx));
        mManualPanOffsetY = next;
        mViewportPanY = next;
        notifyPanStateChanged();
        invalidate();
        renderTextSelection();
    }

    private void autoEnsureCursorVisible() {
        applyAutoEnsureCursorVisible(true);
    }

    private void applyAutoEnsureCursorVisible(boolean allowDeferDown) {
        if (mBottomOverlapPx <= 0 || mEmulator == null || mRenderer == null || getHeight() <= 0) {
            removeCallbacks(mDeferredPanDownRunnable);
            if (mBottomOverlapPx <= 0 && mViewportPanY != 0) {
                mViewportPanY = 0;
                notifyPanStateChanged();
            }
            return;
        }
        int lineH = Math.max(1, mRenderer.mFontLineSpacing);
        int visibleBottom = Math.max(lineH, getHeight() - mBottomOverlapPx);
        int baseTop = mContentPaddingTop + mRenderer.getFontLineSpacingAndAscent();
        int cursorTopContentY = baseTop + (mEmulator.getCursorRow() - mTopRow) * lineH;
        int cursorBottomContentY = cursorTopContentY + lineH;

        // Reserve up to 4 rows below the cursor so CLI suggestions/dropdowns stay visible above the keyboard,
        // while keeping the cursor itself inside the top edge on short screens.
        int bottomMarginPx = Math.min(4 * lineH, Math.round(visibleBottom * 0.40f));
        int topMarginPx = lineH;
        int maxPanForCursor = Math.max(0, cursorTopContentY - (mContentPaddingTop + topMarginPx));
        int minPanNeeded = Math.max(0, cursorBottomContentY + bottomMarginPx - visibleBottom);
        if (minPanNeeded > maxPanForCursor) {
            minPanNeeded = maxPanForCursor;
        }
        int maxPanAllowed = Math.min(mBottomOverlapPx, maxPanForCursor);

        // Keep viewport steady while cursor stays inside the comfortable [topMargin, bottomMargin] band
        // so TUI list navigation and transient redraws do not bounce the screen up and down.
        int targetPan = mViewportPanY;
        if (targetPan < minPanNeeded) {
            targetPan = Math.min(mBottomOverlapPx, minPanNeeded);
        } else if (targetPan > maxPanAllowed) {
            targetPan = maxPanAllowed;
        }
        if (mManualPanOffsetY > targetPan) {
            targetPan = Math.min(mManualPanOffsetY, maxPanAllowed);
        }

        if (targetPan > mViewportPanY) {
            removeCallbacks(mDeferredPanDownRunnable);
            mViewportPanY = targetPan;
            notifyPanStateChanged();
        } else if (targetPan < mViewportPanY) {
            if (allowDeferDown) {
                removeCallbacks(mDeferredPanDownRunnable);
                postDelayed(mDeferredPanDownRunnable, 120L);
            } else {
                mViewportPanY = targetPan;
                notifyPanStateChanged();
                invalidate();
                renderTextSelection();
            }
        } else {
            removeCallbacks(mDeferredPanDownRunnable);
        }
    }

    private void notifyPanStateChanged() {
        if (mLdqCallbacks != null) {
            boolean canUp = mBottomOverlapPx > 0 && mViewportPanY < mBottomOverlapPx;
            boolean canDown = mBottomOverlapPx > 0 && mViewportPanY > 0;
            mLdqCallbacks.onPanStateChanged(canUp, canDown);
        }
    }

    public void selectAll() {
        if (mEmulator == null) return;
        getTextSelectionCursorController().selectAll(mNativeTouchEnabled);
        if (mTextSelectionCursorController != null) {
            mTextSelectionCursorController.setHandleTintColor(mSelectionAccentColor);
        }
        invalidate();
    }

    public void clearSelection() {
        stopTextSelectionMode(true);
    }

    private int clampCol(int col) {
        if (mEmulator == null) return 0;
        return Math.max(0, Math.min(mEmulator.mColumns - 1, col));
    }

    private int clampAbsRow(int absRow) {
        if (mEmulator == null) return 0;
        int minRow = -mEmulator.getScreen().getActiveTranscriptRows();
        int maxRow = mEmulator.mRows - 1;
        return Math.max(minRow, Math.min(maxRow, absRow));
    }

    private void resetScrollbarState() {
        mScrollbarDragging = false;
        mScrollbarDragByMouse = false;
        mScrollbarDragPointerId = MotionEvent.INVALID_POINTER_ID;
        mScrollbarHovered = false;
    }

    private boolean isScrollbarVisible() {
        return mEmulator != null
            && !mEmulator.isAlternateBufferActive()
            && !mEmulator.isMouseTrackingActive()
            && mEmulator.getScreen().getActiveTranscriptRows() > 0;
    }

    private ScrollbarMetrics currentScrollbarMetrics(int viewHeight) {
        if (!isScrollbarVisible()) return null;
        float trackTop = mContentPaddingTop;
        float trackBottom = Math.max(trackTop, viewHeight - mContentPaddingBottom - mBottomOverlapPx);
        if (trackBottom <= trackTop + 1f) return null;
        return computeScrollbarMetrics(
            mEmulator.mRows,
            mEmulator.getScreen().getActiveTranscriptRows(),
            mTopRow,
            trackTop,
            trackBottom,
            mScrollbarMinThumbHeightPx
        );
    }

    private boolean isInScrollbarHitZone(float xPx, float yPx, float hitWidthPx, ScrollbarMetrics metrics) {
        return metrics != null
            && xPx >= getWidth() - hitWidthPx
            && xPx <= getWidth()
            && yPx >= metrics.trackTop
            && yPx <= metrics.trackBottom;
    }

    private boolean tryStartScrollbarDrag(float xPx, float yPx, boolean byMouse, int pointerId) {
        ScrollbarMetrics metrics = currentScrollbarMetrics(getHeight());
        float hitW = byMouse ? mScrollbarMouseHitWidthPx : mScrollbarTouchHitWidthPx;
        if (!isInScrollbarHitZone(xPx, yPx, hitW, metrics)) {
            return false;
        }
        if (mScroller != null && !mScroller.isFinished()) {
            mScroller.abortAnimation();
        }
        mScrollbarDragging = true;
        mScrollbarDragByMouse = byMouse;
        mScrollbarDragPointerId = pointerId;
        float thumbH = metrics.thumbBottom - metrics.thumbTop;
        if (yPx >= metrics.thumbTop - mTouchSlopPx * 0.5f && yPx <= metrics.thumbBottom + mTouchSlopPx * 0.5f) {
            mScrollbarDragOffsetY = yPx - metrics.thumbTop;
        } else {
            mScrollbarDragOffsetY = thumbH * 0.5f;
            updateScrollbarDrag(yPx);
        }
        invalidate();
        return true;
    }

    private void updateScrollbarDrag(float yPx) {
        ScrollbarMetrics metrics = currentScrollbarMetrics(getHeight());
        if (metrics == null) {
            resetScrollbarState();
            invalidate();
            return;
        }
        int nextTop = topRowFromThumbTop(yPx - mScrollbarDragOffsetY, metrics);
        if (nextTop != mTopRow) {
            setTopRow(nextTop);
        }
        invalidate();
    }

    private void drawScrollbar(Canvas canvas, int viewWidth, int viewHeight, int bgColor) {
        ScrollbarMetrics metrics = currentScrollbarMetrics(viewHeight);
        if (metrics == null) {
            if (mScrollbarDragging || mScrollbarHovered) {
                resetScrollbarState();
            }
            return;
        }
        int lum = (((bgColor >> 16) & 0xFF) * 299 + ((bgColor >> 8) & 0xFF) * 587 + (bgColor & 0xFF) * 114);
        boolean darkBg = lum < 128000;
        boolean active = mScrollbarDragging || mScrollbarHovered;
        mScrollbarPaint.setColor(darkBg
            ? (active ? 0xA6FFFFFF : 0x52FFFFFF)
            : (active ? 0x8A000000 : 0x42000000));
        float barW = active ? mScrollbarWidthActivePx : mScrollbarWidthRestPx;
        float right = viewWidth - mScrollbarRightMarginPx;
        float left = right - barW;
        float radius = barW * 0.5f;
        canvas.drawRoundRect(left, metrics.thumbTop, right, metrics.thumbBottom, radius, radius, mScrollbarPaint);
    }

    private void resetMouseSelectionState() {
        mMouseSelecting = false;
        mMouseDragged = false;
        mMouseClickCount = 0;
        mLastMouseClickDragged = false;
        mMouseLastMoveCol = -1;
        mMouseLastMoveRow = -1;
    }

    private String readClipboardPlainText() {
        try {
            ClipboardManager cm = (ClipboardManager) getContext().getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm == null) return "";
            ClipData cd = cm.getPrimaryClip();
            if (cd == null || cd.getItemCount() == 0) return "";
            ClipData.Item item = cd.getItemAt(0);
            CharSequence direct = item.getText();
            if (direct != null && direct.length() > 0) return direct.toString();
            Uri uri = item.getUri();
            if (uri != null) {
                String mime = getContext().getContentResolver().getType(uri);
                if ((mime != null && mime.startsWith("image/"))
                    || (cd.getDescription() != null && cd.getDescription().hasMimeType("image/*"))) {
                    return "";
                }
            }
            CharSequence cs = item.coerceToText(getContext());
            return cs != null ? cs.toString() : "";
        } catch (Exception ignored) {
            return "";
        }
    }

    @Nullable
    private Uri readClipboardImageUri() {
        try {
            ClipboardManager cm = (ClipboardManager) getContext().getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm == null) return null;
            ClipData cd = cm.getPrimaryClip();
            if (cd == null || cd.getItemCount() == 0) return null;
            Uri uri = cd.getItemAt(0).getUri();
            if (uri == null) return null;
            String mime = getContext().getContentResolver().getType(uri);
            if ((mime != null && mime.startsWith("image/"))
                || (cd.getDescription() != null && cd.getDescription().hasMimeType("image/*"))) {
                return uri;
            }
            return null;
        } catch (Exception ignored) {
            return null;
        }
    }

    private boolean tryOpenUrlAtPixel(float xPx, float yPx) {
        if (mEmulator == null || mRenderer == null) return false;
        int col = Math.max(0, Math.min(mEmulator.mColumns - 1, getCursorX(xPx)));
        int absRow = getCursorY(yPx);
        String hit = mEmulator.getOscLinkAt(absRow, col);
        if (hit == null || hit.isEmpty()) {
            com.termux.terminal.TerminalRow row = mEmulator.getScreen().getLineForExternalRow(absRow);
            if (row == null) return false;
            int spaceUsed = row.getSpaceUsed();
            if (spaceUsed <= 0) return false;
            String line = new String(row.mText, 0, spaceUsed);
            int snappedCol = row.snapToCharStart(col);
            int charPos = Math.max(0, Math.min(spaceUsed - 1, row.findStartOfColumn(snappedCol)));
            hit = findUrlAtCharPos(line, charPos);
        }
        if (hit == null || hit.isEmpty()) return false;
        String lower = hit.toLowerCase(Locale.ROOT);
        if (lower.startsWith("file://")) {
            Toast.makeText(getContext(), "远程终端中的文件路径不在本机设备", Toast.LENGTH_SHORT).show();
            return true;
        }
        if (lower.startsWith("http://") || lower.startsWith("https://")) {
            try {
                Intent intent = new Intent(Intent.ACTION_VIEW, Uri.parse(hit));
                intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
                getContext().startActivity(intent);
            } catch (Exception ignored) {
                Toast.makeText(getContext(), "无法打开链接: " + hit, Toast.LENGTH_SHORT).show();
            }
            return true;
        }
        return false;
    }

    private static String findUrlAtCharPos(String line, int charPos) {
        String[] schemes = new String[]{"https://", "http://", "file://"};
        int lineLen = line.length();
        for (String scheme : schemes) {
            int sLen = scheme.length();
            for (int search = 0; search + sLen <= lineLen; search++) {
                if (!line.regionMatches(true, search, scheme, 0, sLen)) continue;
                int end = search + sLen;
                while (end < lineLen && isUrlChar(line.charAt(end))) end++;
                while (end > search + sLen) {
                    char tail = line.charAt(end - 1);
                    if (tail == '.' || tail == ',' || tail == ';' || tail == ':') end--;
                    else break;
                }
                if (charPos >= search && charPos < end && end > search + sLen + 2) {
                    return line.substring(search, end);
                }
                search = Math.max(end - 1, search);
            }
        }
        return null;
    }

    private static boolean isUrlChar(char ch) {
        if (ch >= 0x80) return true;
        return ch > 0x20 && ch < 0x7F && ch != '"' && ch != '\'' && ch != '<' && ch != '>'
            && ch != '`' && ch != '(' && ch != ')' && ch != '[' && ch != ']' && ch != '{' && ch != '}';
    }

    public void pointerMouseDown(float xPx, float yPx, int btnCode) {
        pointerMouseDown(xPx, yPx, btnCode, false);
    }

    public void pointerMouseDown(float xPx, float yPx, int btnCode, boolean bypassMouseTracking) {
        if (mEmulator == null || mRenderer == null) return;
        boolean shiftBypass = bypassMouseTracking || (mClient != null && mClient.readShiftKey());
        if (btnCode == 2) {
            resetMouseSelectionState();
            mRightMouseForwarded = false;
            // Match Windows Terminal: no context menu; right-click copies active selection
            // (even in mouse-tracking TUIs), otherwise forwards to mouse-tracking TUIs
            // unless Shift is held, else pastes from clipboard.
            if (isSelectingText()) {
                String txt = getSelectedText();
                clearSelection();
                if (txt != null && !txt.isEmpty() && mLdqCallbacks != null) {
                    mLdqCallbacks.onAutoCopySelection(txt);
                }
                invalidate();
                return;
            }
            if (mEmulator.isMouseTrackingActive() && !shiftBypass) {
                mRightMouseForwarded = true;
                int col1 = Math.max(1, Math.min(mEmulator.mColumns, getCursorX(xPx) + 1));
                int row1 = Math.max(1, Math.min(mEmulator.mRows, getCursorY(yPx) - mTopRow + 1));
                mEmulator.sendMouseEvent(2, col1, row1, true);
                return;
            }
            if (mTopRow != 0) {
                setTopRow(0);
                invalidate();
            }
            if (mLdqCallbacks != null) {
                mLdqCallbacks.onRequestPaste();
            }
            return;
        }
        if (mEmulator.isMouseTrackingActive()) {
            resetMouseSelectionState();
            int col1 = Math.max(1, Math.min(mEmulator.mColumns, getCursorX(xPx) + 1));
            int row1 = Math.max(1, Math.min(mEmulator.mRows, getCursorY(yPx) - mTopRow + 1));
            mEmulator.sendMouseEvent(btnCode, col1, row1, true);
            return;
        }
        if (btnCode == 0) {
            if (tryStartScrollbarDrag(xPx, yPx, true, MotionEvent.INVALID_POINTER_ID)) {
                resetMouseSelectionState();
                return;
            }
            long now = SystemClock.uptimeMillis();
            int col = clampCol(getCursorX(xPx));
            int row = clampAbsRow(getCursorY(yPx));
            boolean isMultiClick = !mLastMouseClickDragged
                && mMouseClickCount > 0
                && (now - mLastMouseDownTimeMs) <= mMouseDoubleClickTimeoutMs
                && row == mLastMouseDownRow
                && Math.hypot(xPx - mLastMouseDownX, yPx - mLastMouseDownY) <= mMouseDoubleClickSlopPx;
            mMouseClickCount = isMultiClick ? ((mMouseClickCount >= 3) ? 1 : (mMouseClickCount + 1)) : 1;
            mLastMouseDownTimeMs = now;
            mLastMouseDownX = xPx;
            mLastMouseDownY = yPx;
            mLastMouseDownRow = row;
            mLastMouseClickDragged = false;

            mMouseSelecting = true;
            mMouseDragged = false;
            mMouseAnchorCol = col;
            mMouseAnchorRow = row;
            mMouseLastMoveCol = col;
            mMouseLastMoveRow = row;

            if (mMouseClickCount == 1) {
                clearSelection();
            } else {
                TextSelectionCursorController ctrl = getTextSelectionCursorController();
                int[] range = (mMouseClickCount == 2)
                    ? ctrl.resolveWordRange(col, row)
                    : ctrl.resolveLogicalLineRange(row);
                System.arraycopy(range, 0, mMouseAnchorRange, 0, 4);
                ctrl.showAtRange(range[0], range[1], range[2], range[3], false);
                invalidate();
            }
        } else {
            resetMouseSelectionState();
        }
    }

    public void pointerMouseMove(float xPx, float yPx, int heldBtnCode) {
        if (mEmulator == null || mRenderer == null) return;
        if (mEmulator.isMouseTrackingActive()) {
            if (heldBtnCode >= 0) {
                int col1 = Math.max(1, Math.min(mEmulator.mColumns, getCursorX(xPx) + 1));
                int row1 = Math.max(1, Math.min(mEmulator.mRows, getCursorY(yPx) - mTopRow + 1));
                mEmulator.sendMouseEvent(TerminalEmulator.MOUSE_LEFT_BUTTON_MOVED + heldBtnCode, col1, row1, true);
            }
            return;
        }
        if (mScrollbarDragging && mScrollbarDragByMouse) {
            if (heldBtnCode == 0) {
                updateScrollbarDrag(yPx);
            } else {
                mScrollbarDragging = false;
                mScrollbarDragByMouse = false;
                invalidate();
            }
            return;
        }
        if (heldBtnCode < 0) {
            ScrollbarMetrics metrics = currentScrollbarMetrics(getHeight());
            boolean hovered = isInScrollbarHitZone(xPx, yPx, mScrollbarMouseHitWidthPx, metrics);
            if (hovered != mScrollbarHovered) {
                mScrollbarHovered = hovered;
                invalidate();
            }
        }
        if (heldBtnCode == 0 && mMouseSelecting) {
            int curCol = clampCol(getCursorX(xPx));
            int curRow = clampAbsRow(getCursorY(yPx));
            if (curCol != mMouseAnchorCol || curRow != mMouseAnchorRow) {
                mMouseDragged = true;
                mLastMouseClickDragged = true;
            }
            if (mMouseClickCount >= 2) {
                if (curCol != mMouseLastMoveCol || curRow != mMouseLastMoveRow) {
                    mMouseLastMoveCol = curCol;
                    mMouseLastMoveRow = curRow;
                    TextSelectionCursorController ctrl = getTextSelectionCursorController();
                    int[] curRange = (mMouseClickCount == 2)
                        ? ctrl.resolveWordRange(curCol, curRow)
                        : ctrl.resolveLogicalLineRange(curRow);
                    TextSelectionCursorController.unionRanges(mMouseAnchorRange, curRange, mMouseTempRange);
                    ctrl.showAtRange(mMouseTempRange[0], mMouseTempRange[1], mMouseTempRange[2], mMouseTempRange[3], false);
                    invalidate();
                }
            } else if (mMouseDragged) {
                getTextSelectionCursorController().showAtRange(mMouseAnchorCol, mMouseAnchorRow, curCol, curRow, false);
                invalidate();
            }
        }
    }

    public void pointerMouseUp(float xPx, float yPx, int btnCode, boolean autoCopyIfSelected) {
        if (mEmulator == null || mRenderer == null) return;
        if (btnCode == 2) {
            if (mRightMouseForwarded) {
                mRightMouseForwarded = false;
                int col1 = Math.max(1, Math.min(mEmulator.mColumns, getCursorX(xPx) + 1));
                int row1 = Math.max(1, Math.min(mEmulator.mRows, getCursorY(yPx) - mTopRow + 1));
                mEmulator.sendMouseEvent(2, col1, row1, false);
            }
            resetMouseSelectionState();
            return;
        }
        if (mEmulator.isMouseTrackingActive()) {
            int col1 = Math.max(1, Math.min(mEmulator.mColumns, getCursorX(xPx) + 1));
            int row1 = Math.max(1, Math.min(mEmulator.mRows, getCursorY(yPx) - mTopRow + 1));
            mEmulator.sendMouseEvent(btnCode, col1, row1, false);
            resetMouseSelectionState();
            return;
        }
        if (btnCode == 0) {
            if (mScrollbarDragging && mScrollbarDragByMouse) {
                mScrollbarDragging = false;
                mScrollbarDragByMouse = false;
                invalidate();
                return;
            }
            boolean wasSelecting = mMouseSelecting;
            boolean wasDragging = mMouseSelecting && mMouseDragged;
            int clickCount = mMouseClickCount;
            mMouseSelecting = false;
            mMouseDragged = false;
            mMouseLastMoveCol = -1;
            mMouseLastMoveRow = -1;
            if (wasDragging) {
                mMouseClickCount = 0;
            }
            if (wasSelecting && (wasDragging || clickCount >= 2) && isSelectingText()) {
                String txt = getSelectedText();
                if (txt != null && !txt.isEmpty()) {
                    if (autoCopyIfSelected) {
                        clearSelection();
                        if (mLdqCallbacks != null) mLdqCallbacks.onAutoCopySelection(txt);
                    } else if (mLdqCallbacks != null) {
                        mLdqCallbacks.onSelectionStateChanged(txt, true);
                    }
                    return;
                }
            }
            clearSelection();
            if (mLdqCallbacks != null) mLdqCallbacks.onPointerClickNonTracked();
        } else if (btnCode == 1) {
            resetMouseSelectionState();
            if (isSelectingText()) {
                String txt = getSelectedText();
                clearSelection();
                if (txt != null && !txt.isEmpty() && mLdqCallbacks != null) {
                    mLdqCallbacks.onAutoCopySelection(txt);
                }
            } else if (mLdqCallbacks != null) {
                mLdqCallbacks.onRequestPaste();
            }
        }
    }

    public void pointerWheel(float xPx, float yPx, float deltaLines) {
        if (mEmulator == null || mRenderer == null || deltaLines == 0f) return;
        if (mLdqCallbacks != null) mLdqCallbacks.onUserScroll();
        mMouseClickCount = 0;
        mLastMouseClickDragged = false;
        boolean mouseTracking = mEmulator.isMouseTrackingActive();
        if (mouseTracking != mLastPointerWheelMouseTracking) {
            mPointerWheelRemainder = 0f;
            mLastPointerWheelMouseTracking = mouseTracking;
        }
        float scaledDelta = mouseTracking ? (deltaLines / Math.max(1, mTuiWheelLines)) : deltaLines;
        if (mPointerWheelRemainder != 0f && (mPointerWheelRemainder > 0f) != (scaledDelta > 0f)) {
            mPointerWheelRemainder = 0f;
        }
        float combined = mPointerWheelRemainder + scaledDelta;
        int steps = (int) combined;
        mPointerWheelRemainder = combined - steps;
        if (steps == 0) {
            if (mouseTracking) {
                return;
            }
            steps = deltaLines > 0f ? 1 : -1;
            mPointerWheelRemainder = 0f;
        }
        if (mouseTracking) {
            int col1 = Math.max(1, Math.min(mEmulator.mColumns, getCursorX(xPx) + 1));
            int row1 = Math.max(1, Math.min(mEmulator.mRows, getCursorY(yPx) - mTopRow + 1));
            int btn = steps < 0 ? TerminalEmulator.MOUSE_WHEELUP_BUTTON : TerminalEmulator.MOUSE_WHEELDOWN_BUTTON;
            int count = Math.abs(steps);
            for (int i = 0; i < count; i++) {
                mEmulator.sendMouseEvent(btn, col1, row1, true);
            }
        } else if (mEmulator.isAlternateBufferActive()) {
            if (!mEmulator.isFramedMode()) {
                int count = Math.abs(steps);
                int key = steps < 0 ? KeyEvent.KEYCODE_DPAD_UP : KeyEvent.KEYCODE_DPAD_DOWN;
                for (int i = 0; i < count; i++) {
                    handleKeyCode(key, 0);
                }
            }
        } else {
            int nextTop = Math.min(0, Math.max(-mEmulator.getScreen().getActiveTranscriptRows(), mTopRow + steps));
            setTopRow(nextTop);
            if (!awakenScrollBars()) invalidate();
        }
    }

    private void decrementYTextSelectionCursors(int decrement) {
        if (mTextSelectionCursorController != null) {
            mTextSelectionCursorController.decrementYTextSelectionCursors(decrement);
        }
    }

    @Override
    protected void onAttachedToWindow() {
        super.onAttachedToWindow();

        if (mTextSelectionCursorController != null) {
            getViewTreeObserver().addOnTouchModeChangeListener(mTextSelectionCursorController);
        }
    }

    @Override
    protected void onDetachedFromWindow() {
        removeCallbacks(mDeferredPanDownRunnable);
        super.onDetachedFromWindow();

        if (mTextSelectionCursorController != null) {
            // Might solve the following exception
            // android.view.WindowLeaked: Activity com.termux.app.TermuxActivity has leaked window android.widget.PopupWindow
            stopTextSelectionMode();

            getViewTreeObserver().removeOnTouchModeChangeListener(mTextSelectionCursorController);
            mTextSelectionCursorController.onDetached();
        }
    }



    /**
     * Define functions required for long hold toolbar.
     */
    private final Runnable mShowFloatingToolbar = new Runnable() {
        @RequiresApi(api = Build.VERSION_CODES.M)
        @Override
        public void run() {
            if (getTextSelectionActionMode() != null) {
                getTextSelectionActionMode().hide(0);  // hide off.
            }
        }
    };

    @RequiresApi(api = Build.VERSION_CODES.M)
    private void showFloatingToolbar() {
        if (getTextSelectionActionMode() != null) {
            int delay = ViewConfiguration.getDoubleTapTimeout();
            postDelayed(mShowFloatingToolbar, delay);
        }
    }

    @RequiresApi(api = Build.VERSION_CODES.M)
    void hideFloatingToolbar() {
        if (getTextSelectionActionMode() != null) {
            removeCallbacks(mShowFloatingToolbar);
            getTextSelectionActionMode().hide(-1);
        }
    }

    public void updateFloatingToolbarVisibility(MotionEvent event) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M && getTextSelectionActionMode() != null) {
            switch (event.getActionMasked()) {
                case MotionEvent.ACTION_MOVE:
                    hideFloatingToolbar();
                    break;
                case MotionEvent.ACTION_UP:  // fall through
                case MotionEvent.ACTION_CANCEL:
                    showFloatingToolbar();
            }
        }
    }

}
