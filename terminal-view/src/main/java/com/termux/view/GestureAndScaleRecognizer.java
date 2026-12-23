package com.termux.view;

import android.content.Context;
import android.util.TypedValue;
import android.view.GestureDetector;
import android.view.MotionEvent;
import android.view.ScaleGestureDetector;
import android.view.ViewConfiguration;

/** A combination of {@link GestureDetector} and {@link ScaleGestureDetector}. */
final class GestureAndScaleRecognizer {

    public interface Listener {
        boolean onSingleTapUp(MotionEvent e);

        boolean onDoubleTap(MotionEvent e);

        boolean onScroll(MotionEvent e2, float dx, float dy);

        boolean onFling(MotionEvent e, float velocityX, float velocityY);

        boolean onScale(float focusX, float focusY, float scale);

        default void onScaleEnd() {}

        boolean onDown(float x, float y);

        boolean onUp(MotionEvent e);

        void onLongPress(MotionEvent e);
    }

    private static final float MIN_PINCH_SPAN_RATIO_DELTA = 0.08f;

    private final GestureDetector mGestureDetector;
    private final ScaleGestureDetector mScaleDetector;
    private final float mMinPinchSpanDeltaPx;
    final Listener mListener;
    boolean isAfterLongPress;
    private float mInitialPinchSpan = 0f;
    private float mLastConfirmedSpan = 0f;
    private boolean mPinchConfirmed = false;
    private boolean mScaleDetectorActive = false;

    public GestureAndScaleRecognizer(Context context, Listener listener) {
        mListener = listener;
        float touchSlop = ViewConfiguration.get(context).getScaledTouchSlop();
        float minDpPx = TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP, 24f, context.getResources().getDisplayMetrics()
        );
        mMinPinchSpanDeltaPx = Math.max(minDpPx, touchSlop * 2f);

        mGestureDetector = new GestureDetector(context, new GestureDetector.SimpleOnGestureListener() {
            @Override
            public boolean onScroll(MotionEvent e1, MotionEvent e2, float dx, float dy) {
                return mListener.onScroll(e2, dx, dy);
            }

            @Override
            public boolean onFling(MotionEvent e1, MotionEvent e2, float velocityX, float velocityY) {
                return mListener.onFling(e2, velocityX, velocityY);
            }

            @Override
            public boolean onDown(MotionEvent e) {
                return mListener.onDown(e.getX(), e.getY());
            }

            @Override
            public void onLongPress(MotionEvent e) {
                mListener.onLongPress(e);
                isAfterLongPress = true;
            }
        }, null, true /* ignoreMultitouch */);

        mGestureDetector.setOnDoubleTapListener(new GestureDetector.OnDoubleTapListener() {
            @Override
            public boolean onSingleTapConfirmed(MotionEvent e) {
                return mListener.onSingleTapUp(e);
            }

            @Override
            public boolean onDoubleTap(MotionEvent e) {
                return mListener.onDoubleTap(e);
            }

            @Override
            public boolean onDoubleTapEvent(MotionEvent e) {
                return true;
            }
        });

        mScaleDetector = new ScaleGestureDetector(context, new ScaleGestureDetector.SimpleOnScaleGestureListener() {
            @Override
            public boolean onScaleBegin(ScaleGestureDetector detector) {
                mScaleDetectorActive = true;
                mPinchConfirmed = false;
                mInitialPinchSpan = detector.getCurrentSpan();
                mLastConfirmedSpan = mInitialPinchSpan;
                return true;
            }

            @Override
            public boolean onScale(ScaleGestureDetector detector) {
                float curSpan = detector.getCurrentSpan();
                if (!mPinchConfirmed) {
                    if (mInitialPinchSpan <= 0f) {
                        mInitialPinchSpan = curSpan;
                        return false;
                    }
                    float spanDelta = Math.abs(curSpan - mInitialPinchSpan);
                    float ratioDelta = Math.abs(curSpan / mInitialPinchSpan - 1f);
                    if (spanDelta < mMinPinchSpanDeltaPx || ratioDelta < MIN_PINCH_SPAN_RATIO_DELTA) {
                        return false;
                    }
                    mPinchConfirmed = true;
                    mLastConfirmedSpan = curSpan;
                    return false;
                }
                if (mLastConfirmedSpan <= 0f) {
                    mLastConfirmedSpan = curSpan;
                    return false;
                }
                float step = curSpan / mLastConfirmedSpan;
                if (Math.abs(step - 1f) < 0.002f) {
                    return false;
                }
                mLastConfirmedSpan = curSpan;
                return mListener.onScale(detector.getFocusX(), detector.getFocusY(), step);
            }

            @Override
            public void onScaleEnd(ScaleGestureDetector detector) {
                boolean wasConfirmed = mPinchConfirmed;
                resetScaleState();
                if (wasConfirmed) {
                    mListener.onScaleEnd();
                }
            }
        });
        mScaleDetector.setQuickScaleEnabled(false);
    }

    private void resetScaleState() {
        mScaleDetectorActive = false;
        mPinchConfirmed = false;
        mInitialPinchSpan = 0f;
        mLastConfirmedSpan = 0f;
    }

    public void onTouchEvent(MotionEvent event) {
        onTouchEvent(event, true);
    }

    public void onTouchEvent(MotionEvent event, boolean allowScale) {
        mGestureDetector.onTouchEvent(event);
        if (allowScale) {
            mScaleDetector.onTouchEvent(event);
        } else if (mScaleDetectorActive || mPinchConfirmed || mScaleDetector.isInProgress()) {
            boolean wasConfirmed = mPinchConfirmed;
            MotionEvent cancel = MotionEvent.obtain(event);
            cancel.setAction(MotionEvent.ACTION_CANCEL);
            mScaleDetector.onTouchEvent(cancel);
            cancel.recycle();
            resetScaleState();
            if (wasConfirmed) {
                mListener.onScaleEnd();
            }
        }
        switch (event.getActionMasked()) {
            case MotionEvent.ACTION_DOWN:
                isAfterLongPress = false;
                break;
            case MotionEvent.ACTION_UP:
                if (!isAfterLongPress) {
                    // This behaviour is desired when in e.g. vim with mouse events, where we do not
                    // want to move the cursor when lifting finger after a long press.
                    mListener.onUp(event);
                }
                resetScaleState();
                break;
            case MotionEvent.ACTION_CANCEL:
                resetScaleState();
                break;
        }
    }

    public boolean isInProgress() {
        return mPinchConfirmed;
    }

}
