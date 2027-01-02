package com.termux.view.textselection;

import android.content.ClipboardManager;
import android.content.Context;
import android.graphics.Rect;
import android.os.Build;
import android.text.TextUtils;
import android.view.ActionMode;
import android.view.Menu;
import android.view.MenuItem;
import android.view.MotionEvent;
import android.view.View;

import androidx.annotation.Nullable;

import com.termux.terminal.TerminalBuffer;
import com.termux.terminal.TerminalRow;
import com.termux.terminal.WcWidth;
import com.termux.view.R;
import com.termux.view.TerminalView;

public class TextSelectionCursorController implements CursorController {

    private final TerminalView terminalView;
    private final TextSelectionHandleView mStartHandle, mEndHandle;
    private String mStoredSelectedText;
    private boolean mIsSelectingText = false;
    private boolean mShowHandles = true;
    private boolean mHandlesSwapped = false;
    private long mShowStartTime = System.currentTimeMillis();

    private final int mHandleHeight;
    private int mSelX1 = -1, mSelX2 = -1, mSelY1 = -1, mSelY2 = -1;

    private ActionMode mActionMode;
    public final int ACTION_COPY = 1;
    public final int ACTION_PASTE = 2;
    public final int ACTION_MORE = 3;

    public TextSelectionCursorController(TerminalView terminalView) {
        this.terminalView = terminalView;
        mStartHandle = new TextSelectionHandleView(terminalView, this, TextSelectionHandleView.LEFT);
        mEndHandle = new TextSelectionHandleView(terminalView, this, TextSelectionHandleView.RIGHT);

        mHandleHeight = Math.max(mStartHandle.getHandleHeight(), mEndHandle.getHandleHeight());
    }

    public void setHandleTintColor(int color) {
        mStartHandle.setHandleTintColor(color);
        mEndHandle.setHandleTintColor(color);
    }

    @Override
    public void show(MotionEvent event) {
        show(event, true);
    }

    public void show(MotionEvent event, boolean showHandles) {
        mShowHandles = showHandles;
        resetHandleRoles();
        setInitialTextSelectionPosition(event);
        updateHandlesAndActionMode(true);
        mShowStartTime = System.currentTimeMillis();
        mIsSelectingText = true;
        terminalView.notifySelectionStateChanged();
    }

    public void showAtRange(int x1, int y1, int x2, int y2, boolean showHandles) {
        if (terminalView.mEmulator == null) return;
        TerminalBuffer screen = terminalView.mEmulator.getScreen();
        int minRow = -screen.getActiveTranscriptRows();
        int maxRow = terminalView.mEmulator.mRows - 1;
        int cols = terminalView.mEmulator.mColumns;

        int ry1 = Math.max(minRow, Math.min(maxRow, y1));
        int ry2 = Math.max(minRow, Math.min(maxRow, y2));
        int rx1 = Math.max(0, Math.min(cols - 1, x1));
        int rx2 = Math.max(0, Math.min(cols - 1, x2));
        if (ry1 > ry2 || (ry1 == ry2 && rx1 > rx2)) {
            int tx = rx1; rx1 = rx2; rx2 = tx;
            int ty = ry1; ry1 = ry2; ry2 = ty;
        }

        mSelY1 = ry1;
        mSelY2 = ry2;
        mSelX1 = screen.snapColumnForSelection(ry1, rx1, false);
        mSelX2 = screen.snapColumnForSelection(ry2, rx2, true);
        if (mSelY1 == mSelY2 && mSelX2 < mSelX1) {
            mSelX2 = screen.snapColumnForSelection(mSelY2, mSelX1, true);
        }

        mShowHandles = showHandles;
        resetHandleRoles();
        mShowStartTime = System.currentTimeMillis();
        mIsSelectingText = true;
        updateHandlesAndActionMode(true);
        terminalView.notifySelectionStateChanged();
    }

    public void selectAll(boolean showHandles) {
        if (terminalView.mEmulator == null) return;
        TerminalBuffer screen = terminalView.mEmulator.getScreen();
        int top = -screen.getActiveTranscriptRows();
        int bottom = terminalView.mEmulator.mRows - 1;
        int cols = terminalView.mEmulator.mColumns;
        showAtRange(0, top, Math.max(0, cols - 1), bottom, showHandles);
    }

    private void resetHandleRoles() {
        mHandlesSwapped = false;
        mStartHandle.setPreferredOrientation(TextSelectionHandleView.LEFT);
        mEndHandle.setPreferredOrientation(TextSelectionHandleView.RIGHT);
    }

    private TextSelectionHandleView startHandleView() {
        return mHandlesSwapped ? mEndHandle : mStartHandle;
    }

    private TextSelectionHandleView endHandleView() {
        return mHandlesSwapped ? mStartHandle : mEndHandle;
    }

    private void updateHandlesAndActionMode(boolean forceOrientationCheck) {
        if (mShowHandles) {
            startHandleView().positionAtCursor(mSelX1, mSelY1, forceOrientationCheck);
            endHandleView().positionAtCursor(mSelX2 + 1, mSelY2, forceOrientationCheck);
        } else {
            mStartHandle.hide();
            mEndHandle.hide();
        }
        if (terminalView.isUseSystemActionMode()) {
            if (mActionMode == null) {
                setActionModeCallBacks();
            } else {
                mActionMode.invalidate();
            }
        } else if (mActionMode != null) {
            mActionMode.finish();
            mActionMode = null;
        }
    }

    @Override
    public boolean hide() {
        return hide(false);
    }

    public boolean hide(boolean force) {
        if (!isActive()) return false;

        if (!force && System.currentTimeMillis() - mShowStartTime < 220) {
            return false;
        }

        mStartHandle.hide();
        mEndHandle.hide();
        resetHandleRoles();

        if (mActionMode != null) {
            mActionMode.finish();
            mActionMode = null;
        }

        mSelX1 = mSelY1 = mSelX2 = mSelY2 = -1;
        mIsSelectingText = false;
        terminalView.notifySelectionStateChanged();
        return true;
    }

    @Override
    public void render() {
        if (!isActive()) return;
        if (mShowHandles) {
            startHandleView().positionAtCursor(mSelX1, mSelY1, false);
            endHandleView().positionAtCursor(mSelX2 + 1, mSelY2, false);
        } else {
            mStartHandle.hide();
            mEndHandle.hide();
        }
        if (mActionMode != null) {
            mActionMode.invalidate();
        }
    }

    /** Default Windows Terminal word delimiters plus CJK punctuation separators. */
    public static final String WINDOWS_TERMINAL_WORD_DELIMITERS =
        " /\\()\"'-.,:;<>~!@#$%^&*|+=[]{}?│，。、；：“”‘’（）【】《》！？—…";

    /**
     * Classify a code point using Windows Terminal's 3-class delimiter model:
     * 0 = whitespace/control, 1 = delimiter/box-drawing, 2 = regular word character.
     */
    public static int classifyCodePoint(int cp) {
        if (cp <= 0x20 || Character.isWhitespace(cp) || cp == '\u00A0' || cp == '\u3000') {
            return 0;
        }
        if (cp >= 0x2500 && cp <= 0x259F) {
            return 1;
        }
        if (cp < 0x10000 && WINDOWS_TERMINAL_WORD_DELIMITERS.indexOf((char) cp) >= 0) {
            return 1;
        }
        return 2;
    }

    /** Read-only terminal grid view used by word/line range resolution (testable without Android runtime). */
    public interface CellGrid {
        int getMinRow();
        int getMaxRow();
        int getColumns();
        int snapColumn(int row, int col, boolean endInclusive);
        int getCodePoint(int row, int col);
        boolean isLineWrapped(int row);
    }

    private static CellGrid wrapBuffer(final TerminalBuffer screen, final int screenRows, final int cols) {
        return new CellGrid() {
            @Override public int getMinRow() { return -screen.getActiveTranscriptRows(); }
            @Override public int getMaxRow() { return screenRows - 1; }
            @Override public int getColumns() { return cols; }
            @Override public int snapColumn(int row, int col, boolean endInclusive) {
                return screen.snapColumnForSelection(row, col, endInclusive);
            }
            @Override public int getCodePoint(int row, int col) {
                return screen.getCodePointAt(row, col);
            }
            @Override public boolean isLineWrapped(int row) {
                return screen.getLineWrap(row);
            }
        };
    }

    /** Resolve the word range {x1, y1, x2, y2} (inclusive) at (col, row), following soft wraps. */
    public static int[] resolveWordRange(TerminalBuffer screen, int screenRows, int cols, int col, int row) {
        if (screen == null || screenRows <= 0 || cols <= 0) {
            return new int[]{0, 0, 0, 0};
        }
        return resolveWordRange(wrapBuffer(screen, screenRows, cols), col, row);
    }

    /** Resolve the word range {x1, y1, x2, y2} (inclusive) over an abstract grid, following soft wraps. */
    public static int[] resolveWordRange(CellGrid grid, int col, int row) {
        if (grid == null || grid.getColumns() <= 0 || grid.getMaxRow() < grid.getMinRow()) {
            return new int[]{0, 0, 0, 0};
        }
        int minRow = grid.getMinRow();
        int maxRow = grid.getMaxRow();
        int cols = grid.getColumns();
        int clampedRow = Math.max(minRow, Math.min(maxRow, row));
        int clampedCol = Math.max(0, Math.min(cols - 1, col));

        int startRow = clampedRow;
        int endRow = clampedRow;
        int startCol = grid.snapColumn(clampedRow, clampedCol, false);
        int endCol = grid.snapColumn(clampedRow, clampedCol, true);
        int targetClass = classifyCodePoint(grid.getCodePoint(startRow, startCol));

        while (true) {
            int prevRow = startRow;
            int prevCol = startCol - 1;
            if (prevCol < 0) {
                if (startRow > minRow && grid.isLineWrapped(startRow - 1)) {
                    prevRow = startRow - 1;
                    prevCol = cols - 1;
                } else {
                    break;
                }
            }
            int prevStart = grid.snapColumn(prevRow, prevCol, false);
            int prevCp = grid.getCodePoint(prevRow, prevStart);
            if (classifyCodePoint(prevCp) != targetClass) break;
            startRow = prevRow;
            startCol = prevStart;
        }

        while (true) {
            int nextRow = endRow;
            int nextCol = endCol + 1;
            if (nextCol >= cols) {
                if (endRow < maxRow && grid.isLineWrapped(endRow)) {
                    nextRow = endRow + 1;
                    nextCol = 0;
                } else {
                    break;
                }
            }
            int nextStart = grid.snapColumn(nextRow, nextCol, false);
            int nextCp = grid.getCodePoint(nextRow, nextStart);
            if (classifyCodePoint(nextCp) != targetClass) break;
            endRow = nextRow;
            endCol = grid.snapColumn(nextRow, nextStart, true);
        }

        return new int[]{startCol, startRow, endCol, endRow};
    }

    /** Resolve the logical line range {x1, y1, x2, y2} (inclusive) containing row, following soft wraps. */
    public static int[] resolveLogicalLineRange(TerminalBuffer screen, int screenRows, int cols, int row) {
        if (screen == null || screenRows <= 0 || cols <= 0) {
            return new int[]{0, 0, 0, 0};
        }
        return resolveLogicalLineRange(wrapBuffer(screen, screenRows, cols), row);
    }

    /** Resolve the logical line range {x1, y1, x2, y2} (inclusive) over an abstract grid. */
    public static int[] resolveLogicalLineRange(CellGrid grid, int row) {
        if (grid == null || grid.getColumns() <= 0 || grid.getMaxRow() < grid.getMinRow()) {
            return new int[]{0, 0, 0, 0};
        }
        int minRow = grid.getMinRow();
        int maxRow = grid.getMaxRow();
        int cols = grid.getColumns();
        int startRow = Math.max(minRow, Math.min(maxRow, row));
        int endRow = startRow;
        while (startRow > minRow && grid.isLineWrapped(startRow - 1)) {
            startRow--;
        }
        while (endRow < maxRow && grid.isLineWrapped(endRow)) {
            endRow++;
        }
        int endCol = grid.snapColumn(endRow, Math.max(0, cols - 1), true);
        return new int[]{0, startRow, endCol, endRow};
    }

    /** Write the bounding union of inclusive ranges a and b ({x1, y1, x2, y2}) into out. */
    public static void unionRanges(int[] a, int[] b, int[] out) {
        boolean aStartFirst = a[1] < b[1] || (a[1] == b[1] && a[0] <= b[0]);
        out[0] = aStartFirst ? a[0] : b[0];
        out[1] = aStartFirst ? a[1] : b[1];
        boolean aEndLast = a[3] > b[3] || (a[3] == b[3] && a[2] >= b[2]);
        out[2] = aEndLast ? a[2] : b[2];
        out[3] = aEndLast ? a[3] : b[3];
    }

    public int[] resolveWordRange(int col, int row) {
        if (terminalView.mEmulator == null) return new int[]{0, 0, 0, 0};
        return resolveWordRange(
            terminalView.mEmulator.getScreen(),
            terminalView.mEmulator.mRows,
            terminalView.mEmulator.mColumns,
            col,
            row
        );
    }

    public int[] resolveLogicalLineRange(int row) {
        if (terminalView.mEmulator == null) return new int[]{0, 0, 0, 0};
        return resolveLogicalLineRange(
            terminalView.mEmulator.getScreen(),
            terminalView.mEmulator.mRows,
            terminalView.mEmulator.mColumns,
            row
        );
    }

    public void setInitialTextSelectionPosition(MotionEvent event) {
        int[] columnAndRow = terminalView.getColumnAndRow(event, true);
        int[] range = resolveWordRange(columnAndRow[0], columnAndRow[1]);
        mSelX1 = range[0];
        mSelY1 = range[1];
        mSelX2 = range[2];
        mSelY2 = range[3];
    }

    public void setActionModeCallBacks() {
        final ActionMode.Callback callback = new ActionMode.Callback() {
            @Override
            public boolean onCreateActionMode(ActionMode mode, Menu menu) {
                int show = MenuItem.SHOW_AS_ACTION_IF_ROOM | MenuItem.SHOW_AS_ACTION_WITH_TEXT;

                ClipboardManager clipboard = (ClipboardManager) terminalView.getContext().getSystemService(Context.CLIPBOARD_SERVICE);
                menu.add(Menu.NONE, ACTION_COPY, Menu.NONE, R.string.copy_text).setShowAsAction(show);
                menu.add(Menu.NONE, ACTION_PASTE, Menu.NONE, R.string.paste_text).setEnabled(clipboard != null && clipboard.hasPrimaryClip()).setShowAsAction(show);
                menu.add(Menu.NONE, ACTION_MORE, Menu.NONE, R.string.text_selection_more);
                return true;
            }

            @Override
            public boolean onPrepareActionMode(ActionMode mode, Menu menu) {
                return false;
            }

            @Override
            public boolean onActionItemClicked(ActionMode mode, MenuItem item) {
                if (!isActive()) {
                    return true;
                }

                switch (item.getItemId()) {
                    case ACTION_COPY:
                        String selectedText = getSelectedText();
                        terminalView.mTermSession.onCopyTextToClipboard(selectedText);
                        terminalView.stopTextSelectionMode();
                        break;
                    case ACTION_PASTE:
                        terminalView.stopTextSelectionMode();
                        terminalView.mTermSession.onPasteTextFromClipboard();
                        break;
                    case ACTION_MORE:
                        mStoredSelectedText = getSelectedText();
                        terminalView.stopTextSelectionMode();
                        terminalView.showContextMenu();
                        break;
                }

                return true;
            }

            @Override
            public void onDestroyActionMode(ActionMode mode) {
            }

        };

        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.M) {
            mActionMode = terminalView.startActionMode(callback);
            return;
        }

        mActionMode = terminalView.startActionMode(new ActionMode.Callback2() {
            @Override
            public boolean onCreateActionMode(ActionMode mode, Menu menu) {
                return callback.onCreateActionMode(mode, menu);
            }

            @Override
            public boolean onPrepareActionMode(ActionMode mode, Menu menu) {
                return false;
            }

            @Override
            public boolean onActionItemClicked(ActionMode mode, MenuItem item) {
                return callback.onActionItemClicked(mode, item);
            }

            @Override
            public void onDestroyActionMode(ActionMode mode) {
            }

            @Override
            public void onGetContentRect(ActionMode mode, View view, Rect outRect) {
                int x1 = Math.round(mSelX1 * terminalView.mRenderer.getFontWidth());
                int x2 = Math.round((mSelX2 + 1) * terminalView.mRenderer.getFontWidth());
                int y1 = terminalView.getSelectionHandlePointY(mSelY1 - 1);
                int y2 = terminalView.getSelectionHandlePointY(mSelY2 + 1);

                if (x1 > x2) {
                    int tmp = x1;
                    x1 = x2;
                    x2 = tmp;
                }

                int terminalBottom = Math.max(0, terminalView.getBottom() - terminalView.getBottomOverlapPx());
                int top = Math.min(terminalBottom, y1 + mHandleHeight);
                int bottom = Math.min(terminalBottom, y2 + mHandleHeight);

                outRect.set(x1, top, x2, bottom);
            }
        }, ActionMode.TYPE_FLOATING);
    }

    /** Snap pixel X to nearest valid column boundary [0..cols] on external row. */
    private int snapBoundaryFromPixelX(TerminalBuffer screen, int row, int px, int minBoundary, int maxBoundary) {
        float fontW = Math.max(1f, terminalView.mRenderer.getFontWidth());
        int rawBoundary = Math.round(px / fontW);
        rawBoundary = Math.max(minBoundary, Math.min(maxBoundary, rawBoundary));

        int cols = terminalView.mEmulator.mColumns;
        int clampedRow = Math.max(-screen.getActiveTranscriptRows(), Math.min(terminalView.mEmulator.mRows - 1, row));
        TerminalRow lineObject = screen.allocateFullLineIfNecessary(screen.externalToInternalRow(clampedRow));

        if (rawBoundary > 0 && rawBoundary < cols && lineObject.wideDisplayCharacterStartingAt(rawBoundary - 1)) {
            int leftBoundary = rawBoundary - 1;
            int rightBoundary = rawBoundary + 1;
            boolean leftValid = leftBoundary >= minBoundary && leftBoundary <= maxBoundary;
            boolean rightValid = rightBoundary >= minBoundary && rightBoundary <= maxBoundary;
            if (leftValid && rightValid) {
                float distLeft = Math.abs(px - leftBoundary * fontW);
                float distRight = Math.abs(px - rightBoundary * fontW);
                return distLeft <= distRight ? leftBoundary : rightBoundary;
            } else if (leftValid) {
                return leftBoundary;
            } else if (rightValid) {
                return rightBoundary;
            }
        }
        return rawBoundary;
    }

    /**
     * Resolve inclusive cell range and swap flag when dragging either selection handle freely
     * across the fixed opposite anchor boundary (allowing seamless reverse selection).
     *
     * @return {x1, y1, x2, y2, swapped(0|1)}
     */
    public static int[] resolveHandleDragRange(
        CellGrid grid,
        int dragBoundary,
        int dragRow,
        int anchorBoundary,
        int anchorRow,
        boolean wasStartRole
    ) {
        if (grid == null || grid.getColumns() <= 0 || grid.getMaxRow() < grid.getMinRow()) {
            return new int[]{0, 0, 0, 0, 0};
        }
        int minRow = grid.getMinRow();
        int maxRow = grid.getMaxRow();
        int cols = grid.getColumns();
        int dRow = Math.max(minRow, Math.min(maxRow, dragRow));
        int dCol = Math.max(0, Math.min(cols, dragBoundary));
        int aRow = Math.max(minRow, Math.min(maxRow, anchorRow));
        int aCol = Math.max(0, Math.min(cols, anchorBoundary));

        int cmp = (dRow != aRow) ? Integer.compare(dRow, aRow) : Integer.compare(dCol, aCol);
        int startCol, startRow, endCol, endRow;
        boolean swapped = false;

        if (cmp < 0) {
            startCol = dCol;
            startRow = dRow;
            endCol = aCol;
            endRow = aRow;
            swapped = !wasStartRole;
        } else if (cmp > 0) {
            startCol = aCol;
            startRow = aRow;
            endCol = dCol;
            endRow = dRow;
            swapped = wasStartRole;
        } else if (wasStartRole) {
            endCol = aCol;
            endRow = aRow;
            if (aCol > 0) {
                startRow = aRow;
                startCol = grid.snapColumn(aRow, aCol - 1, false);
            } else if (aRow > minRow) {
                startRow = aRow - 1;
                startCol = grid.snapColumn(startRow, cols - 1, false);
            } else {
                startRow = minRow;
                startCol = 0;
                endCol = grid.snapColumn(minRow, 0, true) + 1;
            }
        } else {
            startCol = aCol;
            startRow = aRow;
            if (aCol < cols) {
                endRow = aRow;
                endCol = grid.snapColumn(aRow, aCol, true) + 1;
            } else if (aRow < maxRow) {
                endRow = aRow + 1;
                endCol = grid.snapColumn(endRow, 0, true) + 1;
            } else {
                startCol = grid.snapColumn(maxRow, cols - 1, false);
                endRow = maxRow;
                endCol = cols;
            }
        }

        int sy = startRow;
        int sx = startCol;
        if (sx >= cols) {
            if (sy < maxRow) {
                sy++;
                sx = 0;
            } else {
                sx = cols - 1;
            }
        }
        int x1 = grid.snapColumn(sy, Math.max(0, Math.min(cols - 1, sx)), false);

        int ey = endRow;
        int ex = endCol - 1;
        if (ex < 0) {
            if (ey > minRow) {
                ey--;
                ex = cols - 1;
            } else {
                ex = 0;
            }
        }
        int x2 = grid.snapColumn(ey, Math.max(0, Math.min(cols - 1, ex)), true);

        if (sy > ey || (sy == ey && x1 > x2)) {
            ey = sy;
            x2 = grid.snapColumn(sy, x1, true);
        }

        return new int[]{x1, sy, x2, ey, swapped ? 1 : 0};
    }

    @Override
    public void updatePosition(TextSelectionHandleView handle, int x, int y) {
        if (terminalView.mEmulator == null) return;
        TerminalBuffer screen = terminalView.mEmulator.getScreen();
        final int scrollRows = screen.getActiveRows() - terminalView.mEmulator.mRows;
        final int cols = terminalView.mEmulator.mColumns;
        final boolean wasStartRole = (handle == mStartHandle) != mHandlesSwapped;

        int dragRow = terminalView.getHandleDragRow(y);
        if (dragRow < -scrollRows) dragRow = -scrollRows;
        else if (dragRow > terminalView.mEmulator.mRows - 1) dragRow = terminalView.mEmulator.mRows - 1;

        int dragBoundary = snapBoundaryFromPixelX(screen, dragRow, x, 0, cols);
        int anchorBoundary = wasStartRole ? (mSelX2 + 1) : mSelX1;
        int anchorRow = wasStartRole ? mSelY2 : mSelY1;

        CellGrid grid = wrapBuffer(screen, terminalView.mEmulator.mRows, cols);
        int[] resolved = resolveHandleDragRange(grid, dragBoundary, dragRow, anchorBoundary, anchorRow, wasStartRole);
        mSelX1 = resolved[0];
        mSelY1 = resolved[1];
        mSelX2 = resolved[2];
        mSelY2 = resolved[3];

        if (resolved[4] != 0) {
            mHandlesSwapped = !mHandlesSwapped;
            startHandleView().setPreferredOrientation(TextSelectionHandleView.LEFT);
            endHandleView().setPreferredOrientation(TextSelectionHandleView.RIGHT);
        }

        if (!terminalView.mEmulator.isAlternateBufferActive()) {
            int topRow = terminalView.getTopRow();
            int visibleBottomRow = topRow + Math.max(1, terminalView.getVisibleRowsAboveOverlap());

            if (dragRow <= topRow) {
                topRow--;
                if (topRow < -scrollRows) topRow = -scrollRows;
            } else if (dragRow >= visibleBottomRow) {
                topRow++;
                if (topRow > 0) topRow = 0;
            }

            terminalView.setTopRow(topRow);
        }

        terminalView.invalidate();
        terminalView.notifySelectionStateChanged();
    }

    public void decrementYTextSelectionCursors(int decrement) {
        mSelY1 -= decrement;
        mSelY2 -= decrement;
    }

    public boolean onTouchEvent(MotionEvent event) {
        return false;
    }

    public void onTouchModeChanged(boolean isInTouchMode) {
        // Keep selection active when hardware mouse/keyboard toggles touch mode unless explicitly cleared.
    }

    @Override
    public void onDetached() {
    }

    @Override
    public boolean isActive() {
        return mIsSelectingText;
    }

    public void getSelectors(int[] sel) {
        if (sel == null || sel.length != 4) {
            return;
        }

        sel[0] = mSelY1;
        sel[1] = mSelY2;
        sel[2] = mSelX1;
        sel[3] = mSelX2;
    }

    /** Get the currently selected text. */
    public String getSelectedText() {
        if (!mIsSelectingText || terminalView.mEmulator == null) return "";
        return terminalView.mEmulator.getSelectedText(mSelX1, mSelY1, mSelX2, mSelY2);
    }

    /** Get the currently selected text collapsed to a single line. */
    public String getSelectedTextSingleLine() {
        if (!mIsSelectingText || terminalView.mEmulator == null) return "";
        return terminalView.mEmulator.getSelectedTextSingleLine(mSelX1, mSelY1, mSelX2, mSelY2);
    }

    @Nullable
    public String getStoredSelectedText() {
        return mStoredSelectedText;
    }

    public void unsetStoredSelectedText() {
        mStoredSelectedText = null;
    }

    public ActionMode getActionMode() {
        return mActionMode;
    }

    public boolean isSelectionStartDragged() {
        return startHandleView().isDragging();
    }

    public boolean isSelectionEndDragged() {
        return endHandleView().isDragging();
    }

}
