package com.termux.view;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.PorterDuff;
import android.graphics.Rect;
import android.graphics.RectF;
import android.graphics.Typeface;
import android.os.Build;

import com.termux.terminal.TerminalBitmap;
import com.termux.terminal.TerminalBuffer;
import com.termux.terminal.TerminalEmulator;
import com.termux.terminal.TerminalRow;
import com.termux.terminal.TextStyle;
import com.termux.terminal.WcWidth;

import java.util.HashMap;

/**
 * Renderer of a {@link TerminalEmulator} into a {@link Canvas}.
 * <p/>
 * Saves font metrics, so needs to be recreated each time the typeface or font size changes.
 */
public final class TerminalRenderer {

    public static final float DEFAULT_LINE_HEIGHT = 0.0f; // 0 = auto (font ascent+descent+leading)
    public static final float MIN_LINE_HEIGHT = 0.90f;
    public static final float MAX_LINE_HEIGHT = 2.20f;
    public static final float DEFAULT_CELL_WIDTH = 0.0f; // 0 = auto (font advance)
    public static final float MIN_CELL_WIDTH = 0.46f;
    public static final float MAX_CELL_WIDTH = 0.90f;

    final int mTextSize;
    final Typeface mTypeface;
    final Typeface mBoldTypeface;
    final Typeface mItalicTypeface;
    final Typeface mBoldItalicTypeface;
    final Typeface mCjkTypeface;
    final float mLineHeight;
    final float mCellWidthFactor;
    final float mNaturalCellWidthFactor;
    public static final int CONTRAST_BOOST_OFF = 0;
    public static final int CONTRAST_BOOST_BALANCED = 1;
    public static final int CONTRAST_BOOST_HIGH = 2;

    private static final int CONTRAST_CACHE_SIZE = 128;
    private static final double BALANCED_MIN_CONTRAST = 3.0;
    private static final double BALANCED_DIM_MIN_CONTRAST = 2.4;
    private static final double HIGH_MIN_CONTRAST = 4.5;
    private static final double HIGH_DIM_MIN_CONTRAST = 3.2;
    private int mContrastBoostMode = CONTRAST_BOOST_BALANCED;
    private final int[] mContrastCacheFg = new int[CONTRAST_CACHE_SIZE];
    private final int[] mContrastCacheBg = new int[CONTRAST_CACHE_SIZE];
    private final int[] mContrastCacheOut = new int[CONTRAST_CACHE_SIZE];
    private final boolean[] mContrastCacheValid = new boolean[CONTRAST_CACHE_SIZE];

    private final Paint mTextPaint = new Paint();
    private final Paint mCjkTextPaint = new Paint();
    private final Paint mBgPaint = new Paint();

    /** The width of a single mono spaced character obtained by {@link Paint#measureText(String)} on a single 'X'. */
    final float mFontWidth;
    /** Row height in pixels (derived from textSize * lineHeight). */
    final int mFontLineSpacing;
    /** Vertical offset from row-0 top to grid origin (kept 0 so large line heights don't add top blank space). */
    final int mFontLineSpacingAndAscent;
    /** Distance from row bottom to text baseline, vertically centering glyphs within each cell. */
    private final float mFontBaselineOffsetFromBottom;


    /*
     * Reusable variables are defined so that new instances are not created/calculated for
     * each cell/loop and instead setter methods can be called on a single instance before use to
     * increase performance and reduce garbage collection.
     */

    /**
     * Reusable bitmap {@link Rect} variables on which {@link Rect#set(int, int, int, int)} method
     * can be called for reuse.
     */
    private final Rect mReusableBitmapSrcRect = new Rect();
    private final RectF mReusableBitmapDestRect = new RectF();

    /**
     * Reusable bitmap {@link Paint} variable on which {@link Paint#setColor(int)} method
     * can be called for reuse.
     */
    private final Paint mReusableBitmapOverlayPaint = new Paint();
    private final float mBitmapCursorUnderlineHeight;
    private final float mBitmapCursorBarWidth;

    private final float[] asciiMeasures = new float[127];
    private final HashMap<Integer, Float> mCjkWidthCache = new HashMap<>();
    private final TerminalGlyphDrawer mGlyphDrawer = new TerminalGlyphDrawer();

    public TerminalRenderer(int textSize, Typeface typeface) {
        this(textSize, typeface, null, DEFAULT_LINE_HEIGHT);
    }

    public TerminalRenderer(int textSize, Typeface typeface, float lineHeight) {
        this(textSize, typeface, null, lineHeight);
    }

    public TerminalRenderer(int textSize, Typeface typeface, Typeface cjkTypeface, float lineHeight) {
        this(textSize, typeface, null, null, null, cjkTypeface, lineHeight);
    }

    public TerminalRenderer(int textSize, Typeface typeface, Typeface boldTypeface,
                            Typeface italicTypeface, Typeface boldItalicTypeface,
                            Typeface cjkTypeface, float lineHeight) {
        this(textSize, typeface, boldTypeface, italicTypeface, boldItalicTypeface,
            cjkTypeface, lineHeight, DEFAULT_CELL_WIDTH);
    }

    public TerminalRenderer(int textSize, Typeface typeface, Typeface boldTypeface,
                            Typeface italicTypeface, Typeface boldItalicTypeface,
                            Typeface cjkTypeface, float lineHeight, float cellWidthFactor) {
        mTextSize = textSize;
        mTypeface = typeface != null ? typeface : Typeface.MONOSPACE;
        mBoldTypeface = boldTypeface;
        mItalicTypeface = italicTypeface;
        mBoldItalicTypeface = boldItalicTypeface;
        mCjkTypeface = cjkTypeface;
        mLineHeight = sanitizeLineHeight(lineHeight);
        mCellWidthFactor = sanitizeCellWidth(cellWidthFactor);

        mTextPaint.setTypeface(mTypeface);
        mTextPaint.setAntiAlias(true);
        mTextPaint.setTextSize(textSize);
        if (mCjkTypeface != null) {
            mCjkTextPaint.setTypeface(mCjkTypeface);
            mCjkTextPaint.setAntiAlias(true);
            mCjkTextPaint.setTextSize(textSize);
        }
        mBgPaint.setAntiAlias(false);
        mBgPaint.setStyle(Paint.Style.FILL);

        Paint.FontMetrics fm = mTextPaint.getFontMetrics();
        float ascent = -fm.ascent;
        float descent = fm.descent;
        float leading = Math.max(0.0f, fm.leading);
        float advanceHeight = ascent + descent + leading;
        float rawLineH = mLineHeight > 0.0f ? (textSize * mLineHeight) : advanceHeight;
        mFontLineSpacing = Math.max(8, Math.round(rawLineH));
        mFontLineSpacingAndAscent = 0;
        // Equivalent to Windows Terminal baseline: ascent + (lineGap + cellH - advanceHeight) / 2 from top.
        mFontBaselineOffsetFromBottom = (mFontLineSpacing - (ascent + descent)) * 0.5f + descent;
        float naturalWidth = mTextPaint.measureText("X");
        mNaturalCellWidthFactor = textSize > 0
            ? Math.max(MIN_CELL_WIDTH, Math.min(MAX_CELL_WIDTH, naturalWidth / (float) textSize))
            : 0.60f;
        mFontWidth = mCellWidthFactor > 0.0f
            ? Math.max(4.0f, textSize * mCellWidthFactor)
            : naturalWidth;

        mBitmapCursorUnderlineHeight = Math.max(2.f, mFontLineSpacing / 12.f);
        mBitmapCursorBarWidth = Math.max(2.f, mFontWidth / 12.f);

        StringBuilder sb = new StringBuilder(" ");
        for (int i = 0; i < asciiMeasures.length; i++) {
            sb.setCharAt(0, (char) i);
            asciiMeasures[i] = mTextPaint.measureText(sb, 0, 1);
        }
    }

    /** Render the terminal to a canvas with at a specified row scroll, and an optional rectangular selection. */
    public final void render(TerminalEmulator mEmulator, Canvas canvas, int topRow,
                             int selectionY1, int selectionY2, int selectionX1, int selectionX2) {
        render(mEmulator, canvas, topRow, selectionY1, selectionY2, selectionX1, selectionX2, false);
    }

    /** Render the terminal to a canvas, optionally hiding the terminal cursor while inline IME preedit is active. */
    public final void render(TerminalEmulator mEmulator, Canvas canvas, int topRow,
                             int selectionY1, int selectionY2, int selectionX1, int selectionX2,
                             boolean hideCursor) {
        final boolean reverseVideo = mEmulator.isReverseVideo();
        final int endRow = topRow + mEmulator.mRows;
        final int columns = mEmulator.mColumns;
        final int cursorCol = mEmulator.getCursorCol();
        final int cursorRow = mEmulator.getCursorRow();
        final boolean cursorVisible = !hideCursor && mEmulator.shouldCursorBeVisible();
        final TerminalBuffer screen = mEmulator.getScreen();
        final int[] palette = mEmulator.mColors.mCurrentColors;
        final int cursorShape = mEmulator.getCursorStyle();

        if (reverseVideo) {
            mBgPaint.setColor(palette[TextStyle.COLOR_INDEX_FOREGROUND]);
            canvas.drawRect(0f, 0f, columns * mFontWidth, mFontLineSpacingAndAscent + mEmulator.mRows * mFontLineSpacing, mBgPaint);
        }

        float heightOffset = mFontLineSpacingAndAscent;
        for (int row = topRow; row < endRow; row++) {
            heightOffset += mFontLineSpacing;

            final int cursorX = (row == cursorRow && cursorVisible) ? cursorCol : -1;
            int selx1 = -1, selx2 = -1;
            if (row >= selectionY1 && row <= selectionY2) {
                if (row == selectionY1) selx1 = selectionX1;
                selx2 = (row == selectionY2) ? selectionX2 : mEmulator.mColumns;
            }

            TerminalRow lineObject = screen.allocateFullLineIfNecessary(screen.externalToInternalRow(row));
            final char[] line = lineObject.mText;
            final int charsUsedInLine = lineObject.getSpaceUsed();

            long lastRunStyle = 0;
            boolean lastRunInsideCursor = false;
            boolean lastRunInsideSelection = false;
            boolean lastRunUseCjk = false;
            int lastRunStartColumn = -1;
            int lastRunStartIndex = 0;
            boolean lastRunFontWidthMismatch = false;
            int currentCharIndex = 0;
            float measuredWidthForRun = 0.f;

            for (int column = 0; column < columns; ) {
                final char charAtIndex = line[currentCharIndex];
                final boolean charIsHighsurrogate = Character.isHighSurrogate(charAtIndex);
                final int charsForCodePoint = charIsHighsurrogate ? 2 : 1;
                final int codePoint = charIsHighsurrogate ? Character.toCodePoint(charAtIndex, line[currentCharIndex + 1]) : charAtIndex;
                final long style = lineObject.getStyle(column);
                if (TextStyle.isTerminalBitmap(style)) {
                    // If transitioning from text cells to bitmap, flush the pending text run
                    // for text on the left of the bitmap.
                    if (column > 0 && column != lastRunStartColumn) {
                        final int columnWidthSinceLastRun = column - lastRunStartColumn;
                        final int charsSinceLastRun = currentCharIndex - lastRunStartIndex;
                        int cursorColor = lastRunInsideCursor ? palette[TextStyle.COLOR_INDEX_CURSOR] : 0;
                        boolean invertCursorTextColor = lastRunInsideCursor && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK;
                        drawTextRun(canvas, line, palette, heightOffset, lastRunStartColumn, columnWidthSinceLastRun,
                            lastRunStartIndex, charsSinceLastRun, measuredWidthForRun,
                            cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection, lastRunUseCjk);
                    }

                    // Batch draw contiguous cells belonging to the same terminal bitmap row
                    // (same bitmap num and Y, and X incremented by 1) by drawing one wider src/dst
                    // rect and making a single call to `drawBitmap()` instead of one draw call
                    // per cell.
                    final int bitmapNum = TextStyle.getTerminalBitmapNum(style);
                    final int bitmapY = TextStyle.getTerminalBitmapY(style);
                    int expectedBitmapX = TextStyle.getTerminalBitmapX(style);

                    final int bitmapRunStartColumn = column;
                    int bitmapRunEndColumn = column;
                    int bitmapRunEndCharIndex = currentCharIndex;

                    while (bitmapRunEndColumn < columns) {
                        final long candidateStyle = lineObject.getStyle(bitmapRunEndColumn);
                        if (!TextStyle.isTerminalBitmap(candidateStyle)) break;
                        if (TextStyle.getTerminalBitmapNum(candidateStyle) != bitmapNum ||
                            TextStyle.getTerminalBitmapY(candidateStyle) != bitmapY ||
                            TextStyle.getTerminalBitmapX(candidateStyle) != expectedBitmapX) {
                            break;
                        }

                        bitmapRunEndCharIndex = advanceToNextCodePointIndex(line, charsUsedInLine, bitmapRunEndCharIndex);
                        bitmapRunEndColumn++;
                        expectedBitmapX++;
                    }

                    // Draw the batched bitmap slice spanning (bitmapRunStartColumn, bitmapRunEndColumn).
                    final float bitmapTop = heightOffset - mFontLineSpacing;
                    final TerminalBitmap terminalBitmap = screen.getTerminalBitmap(style);
                    final Bitmap bitmap = terminalBitmap != null ? terminalBitmap.getBitmap() : null;
                    if (bitmap != null && !bitmap.isRecycled()) {
                        screen.setSixelRect(style, terminalBitmap, mReusableBitmapSrcRect);

                        final int runColumns = bitmapRunEndColumn - bitmapRunStartColumn;
                        final int srcCellWidth = mReusableBitmapSrcRect.width();
                        mReusableBitmapSrcRect.right += (runColumns - 1) * srcCellWidth;

                        mReusableBitmapDestRect.set(
                            bitmapRunStartColumn * mFontWidth,
                            bitmapTop,
                            bitmapRunEndColumn * mFontWidth,
                            bitmapTop + mFontLineSpacing
                        );
                        canvas.drawBitmap(bitmap, mReusableBitmapSrcRect, mReusableBitmapDestRect, null);
                    }

                    // Draw selection and cursor overlays across the bitmap cells even if bitmap is unavailable.
                    drawBitmapOverlayRange(
                        canvas, palette, cursorShape, cursorX, selx1, selx2,
                        bitmapTop, bitmapRunStartColumn, bitmapRunEndColumn
                    );

                    // Reset text run state to begin after the bitmap run.
                    column = bitmapRunEndColumn;
                    currentCharIndex = bitmapRunEndCharIndex;

                    measuredWidthForRun = 0.f;
                    lastRunStyle = 0;
                    lastRunInsideCursor = false;
                    lastRunInsideSelection = false;
                    lastRunUseCjk = false;
                    lastRunStartColumn = column;
                    lastRunStartIndex = currentCharIndex;
                    lastRunFontWidthMismatch = false;
                    continue;
                }

                final int codePointWcWidth = WcWidth.width(codePoint);
                final boolean insideCursor = (cursorX == column || (codePointWcWidth == 2 && cursorX == column + 1));
                final boolean insideSelection = column >= selx1 && column <= selx2;

                if (TerminalGlyphDrawer.isCustomGlyph(codePoint) && codePointWcWidth >= 1) {
                    if (column > 0 && column != lastRunStartColumn) {
                        final int columnWidthSinceLastRun = column - lastRunStartColumn;
                        final int charsSinceLastRun = currentCharIndex - lastRunStartIndex;
                        int cursorColor = lastRunInsideCursor ? palette[TextStyle.COLOR_INDEX_CURSOR] : 0;
                        boolean invertCursorTextColor = lastRunInsideCursor && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK;
                        drawTextRun(canvas, line, palette, heightOffset, lastRunStartColumn, columnWidthSinceLastRun,
                            lastRunStartIndex, charsSinceLastRun, measuredWidthForRun,
                            cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection, lastRunUseCjk);
                    }
                    int cursorColor = insideCursor ? palette[TextStyle.COLOR_INDEX_CURSOR] : 0;
                    boolean invertCursorTextColor = insideCursor && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK;
                    boolean cellReverse = reverseVideo || invertCursorTextColor;
                    if (!drawCustomGlyphCell(canvas, codePoint, palette, heightOffset, column, codePointWcWidth,
                        cursorColor, cursorShape, style, cellReverse, insideSelection)) {
                        drawTextRun(canvas, line, palette, heightOffset, column, codePointWcWidth,
                            currentCharIndex, charsForCodePoint, mFontWidth * codePointWcWidth,
                            cursorColor, cursorShape, style, cellReverse, insideSelection,
                            mCjkTypeface != null && isCjkCodePoint(codePoint));
                    }
                    column += codePointWcWidth;
                    currentCharIndex = advanceToNextCodePointIndex(line, charsUsedInLine, charsForCodePoint, currentCharIndex);
                    measuredWidthForRun = 0.f;
                    lastRunStyle = 0;
                    lastRunInsideCursor = false;
                    lastRunInsideSelection = false;
                    lastRunUseCjk = false;
                    lastRunStartColumn = column;
                    lastRunStartIndex = currentCharIndex;
                    lastRunFontWidthMismatch = false;
                    continue;
                }

                // Check if the measured text width for this code point is not the same as that expected by wcwidth().
                // This could happen for some fonts which are not truly monospace, or for more exotic characters such as
                // smileys which android font renders as wide.
                // If this is detected, we draw this code point scaled to match what wcwidth() expects.
                final boolean useCjk = mCjkTypeface != null && isCjkCodePoint(codePoint);
                final float measuredCodePointWidth;
                if (codePoint < asciiMeasures.length) {
                    measuredCodePointWidth = asciiMeasures[codePoint];
                } else if (useCjk) {
                    Float cached = mCjkWidthCache.get(codePoint);
                    if (cached != null) {
                        measuredCodePointWidth = cached;
                    } else {
                        float w = mCjkTextPaint.measureText(line, currentCharIndex, charsForCodePoint);
                        if (mCjkWidthCache.size() < 2048) {
                            mCjkWidthCache.put(codePoint, w);
                        }
                        measuredCodePointWidth = w;
                    }
                } else {
                    measuredCodePointWidth = mTextPaint.measureText(line, currentCharIndex, charsForCodePoint);
                }
                final boolean fontWidthMismatch = Math.abs(measuredCodePointWidth / mFontWidth - codePointWcWidth) > 0.01;

                if (style != lastRunStyle || insideCursor != lastRunInsideCursor || insideSelection != lastRunInsideSelection || useCjk != lastRunUseCjk || fontWidthMismatch || lastRunFontWidthMismatch) {
                    if (column == 0 || column == lastRunStartColumn) {
                        // Skip first column as there is nothing to draw, just record the current style.
                    } else {
                        final int columnWidthSinceLastRun = column - lastRunStartColumn;
                        final int charsSinceLastRun = currentCharIndex - lastRunStartIndex;
                        int cursorColor = lastRunInsideCursor ? palette[TextStyle.COLOR_INDEX_CURSOR] : 0;
                        boolean invertCursorTextColor = lastRunInsideCursor && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK;
                        drawTextRun(canvas, line, palette, heightOffset, lastRunStartColumn, columnWidthSinceLastRun,
                            lastRunStartIndex, charsSinceLastRun, measuredWidthForRun,
                            cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection, lastRunUseCjk);
                    }
                    measuredWidthForRun = 0.f;
                    lastRunStyle = style;
                    lastRunInsideCursor = insideCursor;
                    lastRunInsideSelection = insideSelection;
                    lastRunUseCjk = useCjk;
                    lastRunStartColumn = column;
                    lastRunStartIndex = currentCharIndex;
                    lastRunFontWidthMismatch = fontWidthMismatch;
                }
                measuredWidthForRun += measuredCodePointWidth;
                column += codePointWcWidth;
                currentCharIndex = advanceToNextCodePointIndex(line, charsUsedInLine, charsForCodePoint, currentCharIndex);
            }

            // Skip trailing text run flush if the row ended on a bitmap run.
            if (lastRunStartColumn >= columns) continue;

            final int columnWidthSinceLastRun = columns - lastRunStartColumn;
            final int charsSinceLastRun = currentCharIndex - lastRunStartIndex;
            int cursorColor = lastRunInsideCursor ? palette[TextStyle.COLOR_INDEX_CURSOR] : 0;
            boolean invertCursorTextColor = lastRunInsideCursor && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK;
            drawTextRun(canvas, line, palette, heightOffset, lastRunStartColumn, columnWidthSinceLastRun, lastRunStartIndex, charsSinceLastRun,
                measuredWidthForRun, cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection, lastRunUseCjk);
        }
    }

    /**
     * Draw the visual-only inline ghost command suggestion overlay without mutating TerminalBuffer.
     */
    public final void renderGhostSuggestion(TerminalEmulator emulator, Canvas canvas, int topRow,
                                            int selectionY1, int selectionY2, int selectionX1, int selectionX2) {
        if (emulator == null || topRow != 0) return;
        TerminalEmulator.GhostSuggestion ghost = emulator.getGhostSuggestion();
        if (ghost == null || ghost.suffix == null || ghost.suffix.isEmpty()) return;

        final int rows = emulator.mRows;
        final int columns = emulator.mColumns;
        if (ghost.row < 0 || ghost.row >= rows || ghost.col < 0 || ghost.col >= columns) return;

        final int[] palette = emulator.mColors.mCurrentColors;
        final boolean reverseVideo = emulator.isReverseVideo();
        final int fgRgb = reverseVideo
            ? palette[TextStyle.COLOR_INDEX_BACKGROUND]
            : palette[TextStyle.COLOR_INDEX_FOREGROUND];
        final int bgRgb = reverseVideo
            ? palette[TextStyle.COLOR_INDEX_FOREGROUND]
            : palette[TextStyle.COLOR_INDEX_BACKGROUND];
        final int ghostAlpha = isDarkBackground(bgRgb) ? 108 : 114; // ~42-45%
        final int ghostColor = (ghostAlpha << 24) | (fgRgb & 0x00FFFFFF);

        final com.termux.terminal.TerminalBuffer screen = emulator.getScreen();
        final Typeface prevTf = mTextPaint.getTypeface();
        final int prevColor = mTextPaint.getColor();
        final float prevSkew = mTextPaint.getTextSkewX();

        final Typeface latinItalic = mItalicTypeface != null ? mItalicTypeface : mTypeface;
        final boolean latinFakeItalic = (mItalicTypeface == null);
        final char[] glyphBuf = new char[2];

        try {
            int gr = ghost.row;
            int gc = ghost.col;
            int cachedRowIdx = -1;
            TerminalRow cachedRow = null;
            String suf = ghost.suffix;

            for (int i = 0; i < suf.length(); ) {
                int cp = Character.codePointAt(suf, i);
                int charCount = Character.charCount(cp);
                int span = Math.max(1, WcWidth.width(cp));
                if (gc + span > columns) {
                    gr++;
                    gc = 0;
                }
                if (gr >= rows) break;

                // Stop if target cell is inside active text selection.
                if (gr >= selectionY1 && gr <= selectionY2) {
                    int sx1 = (gr == selectionY1) ? selectionX1 : 0;
                    int sx2 = (gr == selectionY2) ? selectionX2 : columns - 1;
                    if (gc >= sx1 && gc <= sx2) break;
                    if (span == 2 && (gc + 1) >= sx1 && (gc + 1) <= sx2) break;
                }

                // Never paint ghost text over existing non-blank terminal cells.
                if (gr != cachedRowIdx) {
                    cachedRow = screen.allocateFullLineIfNecessary(screen.externalToInternalRow(gr));
                    cachedRowIdx = gr;
                }
                if (cachedRow != null) {
                    int idx = cachedRow.findStartOfColumn(gc);
                    if (idx < cachedRow.getSpaceUsed()) {
                        char ch = cachedRow.mText[idx];
                        if (ch != ' ' && ch != 0) break;
                    }
                    if (span == 2 && gc + 1 < columns) {
                        int idx2 = cachedRow.findStartOfColumn(gc + 1);
                        if (idx2 < cachedRow.getSpaceUsed()) {
                            char ch2 = cachedRow.mText[idx2];
                            if (ch2 != ' ' && ch2 != 0) break;
                        }
                    }
                }

                if (cp != ' ') {
                    int n = Character.toChars(cp, glyphBuf, 0);
                    boolean useCjk = mCjkTypeface != null && isCjkCodePoint(cp);
                    if (useCjk) {
                        mTextPaint.setTypeface(mCjkTypeface);
                        mTextPaint.setTextSkewX(-0.22f);
                    } else {
                        mTextPaint.setTypeface(latinItalic);
                        mTextPaint.setTextSkewX(latinFakeItalic ? -0.22f : 0f);
                    }
                    mTextPaint.setColor(ghostColor);
                    float x = gc * mFontWidth;
                    float y = mFontLineSpacingAndAscent + (gr + 1) * mFontLineSpacing - mFontBaselineOffsetFromBottom;
                    float slotW = span * mFontWidth;
                    float measured = mTextPaint.measureText(glyphBuf, 0, n);
                    float drawX = (measured > 0f && measured < slotW) ? (x + (slotW - measured) * 0.5f) : x;
                    canvas.drawText(glyphBuf, 0, n, drawX, y, mTextPaint);
                }
                gc += span;
                i += charCount;
            }
        } finally {
            mTextPaint.setTypeface(prevTf);
            mTextPaint.setColor(prevColor);
            mTextPaint.setTextSkewX(prevSkew);
        }
    }

    private static boolean isDarkBackground(int argb) {
        int r = (argb >> 16) & 0xFF;
        int g = (argb >> 8) & 0xFF;
        int b = argb & 0xFF;
        return (r * 299 + g * 587 + b * 114) < 128000;
    }

    private static int clampByte(int v) {
        return v < 0 ? 0 : (v > 255 ? 255 : v);
    }

    private static double linearizeChannel(int c) {
        double s = c / 255.0;
        return s <= 0.04045 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
    }

    private static double relativeLuminance(int rgb) {
        int r = (rgb >> 16) & 0xFF;
        int g = (rgb >> 8) & 0xFF;
        int b = rgb & 0xFF;
        return 0.2126 * linearizeChannel(r) + 0.7152 * linearizeChannel(g) + 0.0722 * linearizeChannel(b);
    }

    private static double contrastRatio(double lum1, double lum2) {
        double hi = Math.max(lum1, lum2);
        double lo = Math.min(lum1, lum2);
        return (hi + 0.05) / (lo + 0.05);
    }

    private static int hslToRgb(double h, double s, double l) {
        double c = (1.0 - Math.abs(2.0 * l - 1.0)) * s;
        double x = c * (1.0 - Math.abs((h % 2.0) - 1.0));
        double m = l - c * 0.5;
        double r1, g1, b1;
        if (h < 1.0) {
            r1 = c; g1 = x; b1 = 0.0;
        } else if (h < 2.0) {
            r1 = x; g1 = c; b1 = 0.0;
        } else if (h < 3.0) {
            r1 = 0.0; g1 = c; b1 = x;
        } else if (h < 4.0) {
            r1 = 0.0; g1 = x; b1 = c;
        } else if (h < 5.0) {
            r1 = x; g1 = 0.0; b1 = c;
        } else {
            r1 = c; g1 = 0.0; b1 = x;
        }
        int r = clampByte((int) Math.round((r1 + m) * 255.0));
        int g = clampByte((int) Math.round((g1 + m) * 255.0));
        int b = clampByte((int) Math.round((b1 + m) * 255.0));
        return (r << 16) | (g << 8) | b;
    }

    /**
     * Adapt explicit 24-bit/256-color foregrounds when a TUI emits dark-theme colors onto a light
     * theme (or vice versa). Near-neutral grays reflect lightness to preserve visual hierarchy;
     * chromatic hues keep hue/saturation and shift lightness until WCAG contrast is satisfied.
     */
    private int ensureMinContrast(int fg, int bg, double minRatio, int minRatioKey) {
        int fgRgb = fg & 0x00FFFFFF;
        int bgRgb = bg & 0x00FFFFFF;
        int keyFg = fgRgb | (minRatioKey << 24);
        int slot = ((keyFg * 31) ^ (bgRgb * 17)) & (CONTRAST_CACHE_SIZE - 1);
        if (mContrastCacheValid[slot] && mContrastCacheFg[slot] == keyFg && mContrastCacheBg[slot] == bgRgb) {
            return mContrastCacheOut[slot];
        }

        double bgLum = relativeLuminance(bgRgb);
        double fgLum = relativeLuminance(fgRgb);
        int result = 0xFF000000 | fgRgb;
        if (contrastRatio(fgLum, bgLum) < minRatio) {
            double r = ((fgRgb >> 16) & 0xFF) / 255.0;
            double g = ((fgRgb >> 8) & 0xFF) / 255.0;
            double b = (fgRgb & 0xFF) / 255.0;
            double max = Math.max(r, Math.max(g, b));
            double min = Math.min(r, Math.min(g, b));
            double delta = max - min;
            double l = (max + min) * 0.5;
            double s = delta == 0.0 ? 0.0 : delta / (1.0 - Math.abs(2.0 * l - 1.0));
            double h = 0.0;
            if (delta != 0.0) {
                if (max == r) {
                    h = ((g - b) / delta) % 6.0;
                    if (h < 0.0) h += 6.0;
                } else if (max == g) {
                    h = ((b - r) / delta) + 2.0;
                } else {
                    h = ((r - g) / delta) + 4.0;
                }
            }

            boolean lightBg = bgLum > 0.35;
            if (s < 0.18) {
                double reflected = 1.0 - l;
                if ((lightBg && reflected < l) || (!lightBg && reflected > l)) {
                    l = reflected;
                }
            }

            int candidate = hslToRgb(h, s, l);
            if (contrastRatio(relativeLuminance(candidate), bgLum) < minRatio) {
                int extremeRgb = lightBg ? 0x000000 : 0xFFFFFF;
                if (contrastRatio(relativeLuminance(extremeRgb), bgLum) < minRatio) {
                    double blackCr = contrastRatio(0.0, bgLum);
                    double whiteCr = contrastRatio(1.0, bgLum);
                    candidate = (whiteCr > blackCr) ? 0xFFFFFF : 0x000000;
                } else {
                    double lo = lightBg ? 0.0 : l;
                    double hi = lightBg ? l : 1.0;
                    int best = extremeRgb;
                    for (int i = 0; i < 10; i++) {
                        double mid = (lo + hi) * 0.5;
                        int rgb = hslToRgb(h, s, mid);
                        if (contrastRatio(relativeLuminance(rgb), bgLum) >= minRatio) {
                            best = rgb;
                            if (lightBg) lo = mid;
                            else hi = mid;
                        } else {
                            if (lightBg) hi = mid;
                            else lo = mid;
                        }
                    }
                    candidate = best;
                }
            }
            result = 0xFF000000 | candidate;
        }

        mContrastCacheValid[slot] = true;
        mContrastCacheFg[slot] = keyFg;
        mContrastCacheBg[slot] = bgRgb;
        mContrastCacheOut[slot] = result;
        return result;
    }

    public static int parseContrastBoostMode(String mode) {
        if ("off".equals(mode)) return CONTRAST_BOOST_OFF;
        if ("high".equals(mode)) return CONTRAST_BOOST_HIGH;
        return CONTRAST_BOOST_BALANCED;
    }

    public int getContrastBoostMode() {
        return mContrastBoostMode;
    }

    public void setContrastBoostMode(int mode) {
        int clamped = (mode == CONTRAST_BOOST_OFF || mode == CONTRAST_BOOST_HIGH) ? mode : CONTRAST_BOOST_BALANCED;
        mContrastBoostMode = clamped;
    }

    private int adaptBackgroundForTheme(int backColor, int termBg) {
        if (mContrastBoostMode == CONTRAST_BOOST_OFF) return backColor;
        int bgRgb = backColor & 0x00FFFFFF;
        int termRgb = termBg & 0x00FFFFFF;
        if (bgRgb == termRgb) return backColor;
        double bgLum = relativeLuminance(bgRgb);
        double termLum = relativeLuminance(termRgb);
        boolean lightTerm = termLum > 0.35;
        if (lightTerm) {
            if (bgLum < 0.004 || bgLum > 0.16) return backColor;
        } else {
            if (bgLum < 0.45 || bgLum > 0.98) return backColor;
        }

        double r = ((bgRgb >> 16) & 0xFF) / 255.0;
        double g = ((bgRgb >> 8) & 0xFF) / 255.0;
        double b = (bgRgb & 0xFF) / 255.0;
        double mx = Math.max(r, Math.max(g, b));
        double mn = Math.min(r, Math.min(g, b));
        double delta = mx - mn;
        double l = (mx + mn) * 0.5;
        double s = delta == 0.0 ? 0.0 : delta / (1.0 - Math.abs(2.0 * l - 1.0));
        double h = 0.0;
        if (delta != 0.0) {
            if (mx == r) {
                h = ((g - b) / delta) % 6.0;
                if (h < 0.0) h += 6.0;
            } else if (mx == g) {
                h = ((b - r) / delta) + 2.0;
            } else {
                h = ((r - g) / delta) + 4.0;
            }
        }

        int tr = (termRgb >> 16) & 0xFF;
        int tg = (termRgb >> 8) & 0xFF;
        int tb = termRgb & 0xFF;
        if (lightTerm) {
            if (s <= 0.22) {
                double shade = Math.max(0.0, Math.min(1.0, (bgLum - 0.004) / 0.156));
                double f = 0.92 - 0.06 * shade;
                return 0xFF000000
                    | (clampByte((int) Math.round(tr * f)) << 16)
                    | (clampByte((int) Math.round(tg * f)) << 8)
                    | clampByte((int) Math.round(tb * f));
            }
            double targetL = 0.92 - 0.06 * Math.max(0.0, Math.min(1.0, (l - 0.08) / 0.32));
            double targetS = Math.min(s, 0.55);
            return 0xFF000000 | hslToRgb(h, targetS, targetL);
        } else {
            if (s <= 0.22) {
                double shade = Math.max(0.0, Math.min(1.0, (bgLum - 0.45) / 0.53));
                double mix = 0.10 + 0.06 * (1.0 - shade);
                return 0xFF000000
                    | (clampByte((int) Math.round(tr + (255 - tr) * mix)) << 16)
                    | (clampByte((int) Math.round(tg + (255 - tg) * mix)) << 8)
                    | clampByte((int) Math.round(tb + (255 - tb) * mix));
            }
            double targetL = 0.15 + 0.08 * Math.max(0.0, Math.min(1.0, (0.95 - l) / 0.25));
            double targetS = Math.min(s, 0.50);
            return 0xFF000000 | hslToRgb(h, targetS, targetL);
        }
    }

    private int resolveReadableForeground(int foreColor, int backColor, boolean dim, boolean insideSelection) {
        if (insideSelection) return foreColor;
        int mode = mContrastBoostMode;
        int adapted = foreColor;
        if (mode == CONTRAST_BOOST_BALANCED) {
            adapted = ensureMinContrast(foreColor, backColor, BALANCED_MIN_CONTRAST, 30);
        } else if (mode == CONTRAST_BOOST_HIGH) {
            adapted = ensureMinContrast(foreColor, backColor, HIGH_MIN_CONTRAST, 45);
        }
        if (!dim) return adapted;
        int fgR = (adapted >> 16) & 0xFF;
        int fgG = (adapted >> 8) & 0xFF;
        int fgB = adapted & 0xFF;
        int dimmed;
        if (isDarkBackground(backColor)) {
            // Dim color handling used by libvte which in turn took it from xterm
            // (https://bug735245.bugzilla-attachments.gnome.org/attachment.cgi?id=284267):
            dimmed = 0xFF000000 | ((fgR * 2 / 3) << 16) | ((fgG * 2 / 3) << 8) | (fgB * 2 / 3);
        } else {
            // On light backgrounds, dim blends toward the cell background rather than darkening.
            int bgR = (backColor >> 16) & 0xFF;
            int bgG = (backColor >> 8) & 0xFF;
            int bgB = backColor & 0xFF;
            dimmed = 0xFF000000
                | (((fgR * 2 + bgR) / 3) << 16)
                | (((fgG * 2 + bgG) / 3) << 8)
                | ((fgB * 2 + bgB) / 3);
        }
        if (mode == CONTRAST_BOOST_BALANCED) {
            return ensureMinContrast(dimmed, backColor, BALANCED_DIM_MIN_CONTRAST, 24);
        } else if (mode == CONTRAST_BOOST_HIGH) {
            return ensureMinContrast(dimmed, backColor, HIGH_DIM_MIN_CONTRAST, 32);
        }
        return dimmed;
    }

    private void drawTextRun(Canvas canvas, char[] text, int[] palette, float y, int startColumn, int runWidthColumns,
                             int startCharIndex, int runWidthChars, float mes, int cursor, int cursorStyle,
                             long textStyle, boolean reverseVideo, boolean insideSelection, boolean useCjk) {
        int foreColor = TextStyle.decodeForeColor(textStyle);
        final int effect = TextStyle.decodeEffect(textStyle);
        int backColor = TextStyle.decodeBackColor(textStyle);
        final boolean bold = (effect & (TextStyle.CHARACTER_ATTRIBUTE_BOLD | TextStyle.CHARACTER_ATTRIBUTE_BLINK)) != 0;
        final boolean underline = (effect & TextStyle.CHARACTER_ATTRIBUTE_UNDERLINE) != 0;
        final boolean italic = (effect & TextStyle.CHARACTER_ATTRIBUTE_ITALIC) != 0;
        final boolean strikeThrough = (effect & TextStyle.CHARACTER_ATTRIBUTE_STRIKETHROUGH) != 0;
        final boolean dim = (effect & TextStyle.CHARACTER_ATTRIBUTE_DIM) != 0;

        if ((foreColor & 0xff000000) != 0xff000000) {
            // Let bold have bright colors if applicable (one of the first 8):
            if (bold && foreColor >= 0 && foreColor < 8) foreColor += 8;
            foreColor = palette[foreColor];
        }

        if ((backColor & 0xff000000) != 0xff000000) {
            backColor = palette[backColor];
        }

        // Match Windows Terminal monochrome selection colors, ignoring per-cell syntax/dim/inverse colors.
        final boolean reverseVideoHere = reverseVideo ^ (effect & (TextStyle.CHARACTER_ATTRIBUTE_INVERSE)) != 0;
        if (insideSelection) {
            boolean darkBg = isDarkBackground(palette[TextStyle.COLOR_INDEX_BACKGROUND]);
            backColor = darkBg ? 0xFFFFFFFF : 0xFF000000;
            foreColor = darkBg ? 0xFF000000 : 0xFFFFFFFF;
        } else if (reverseVideoHere) {
            int tmp = foreColor;
            foreColor = backColor;
            backColor = tmp;
        } else {
            backColor = adaptBackgroundForTheme(backColor, palette[TextStyle.COLOR_INDEX_BACKGROUND]);
        }

        float cellLeft = startColumn * mFontWidth;
        float cellRight = cellLeft + runWidthColumns * mFontWidth;

        // Paint cell background, cursor, and selection across the exact pixel-snapped column slot.
        final int pxLeft = Math.round(cellLeft);
        final int pxRight = Math.round(cellRight);
        final int pxTop = Math.round(y - mFontLineSpacing);
        final int pxBottom = Math.round(y);
        if (backColor != palette[TextStyle.COLOR_INDEX_BACKGROUND]) {
            mBgPaint.setColor(backColor);
            canvas.drawRect(pxLeft, pxTop, pxRight, pxBottom, mBgPaint);
        }

        if (cursor != 0) {
            mTextPaint.setColor(cursor);
            float cursorHeight = mFontLineSpacing;
            float cursorTop = y - cursorHeight;
            float cursorRight = cellRight;
            if (cursorStyle == TerminalEmulator.TERMINAL_CURSOR_STYLE_UNDERLINE) {
                cursorTop = y - Math.max(2f, cursorHeight / 6.f);
            } else if (cursorStyle == TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR) {
                float cellSpan = (cellRight - cellLeft) / Math.max(1, runWidthColumns);
                cursorRight = cellLeft + Math.max(2.f, cellSpan / 6.f);
            }
            canvas.drawRect(cellLeft, cursorTop, cursorRight, y, mTextPaint);
        }

        if ((effect & TextStyle.CHARACTER_ATTRIBUTE_INVISIBLE) == 0) {
            foreColor = resolveReadableForeground(foreColor, backColor, dim, insideSelection);

            Paint textPaint;
            if (useCjk && mCjkTypeface != null) {
                textPaint = mCjkTextPaint;
                textPaint.setFakeBoldText(bold);
                textPaint.setTextSkewX(italic ? -0.35f : 0.f);
            } else {
                textPaint = mTextPaint;
                if (bold && italic && mBoldItalicTypeface != null) {
                    textPaint.setTypeface(mBoldItalicTypeface);
                    textPaint.setFakeBoldText(false);
                    textPaint.setTextSkewX(0.f);
                } else if (bold && mBoldTypeface != null) {
                    textPaint.setTypeface(mBoldTypeface);
                    textPaint.setFakeBoldText(false);
                    textPaint.setTextSkewX(italic ? -0.35f : 0.f);
                } else if (italic && mItalicTypeface != null) {
                    textPaint.setTypeface(mItalicTypeface);
                    textPaint.setFakeBoldText(bold);
                    textPaint.setTextSkewX(0.f);
                } else {
                    textPaint.setTypeface(mTypeface);
                    textPaint.setFakeBoldText(bold);
                    textPaint.setTextSkewX(italic ? -0.35f : 0.f);
                }
            }
            textPaint.setUnderlineText(underline);
            textPaint.setStrikeThruText(strikeThrough);
            textPaint.setColor(foreColor);

            float mesCols = mes / mFontWidth;
            float drawX = cellLeft;
            boolean savedMatrix = false;
            if (mesCols > runWidthColumns + 0.01f) {
                // Only compress horizontally when a glyph overflows its allotted columns (e.g. wide emoji).
                canvas.save();
                canvas.scale(runWidthColumns / mesCols, 1.f);
                drawX = cellLeft * (mesCols / runWidthColumns);
                savedMatrix = true;
            } else if (mesCols < runWidthColumns - 0.01f && mes > 0f) {
                // Never stretch narrower CJK/symbol glyphs horizontally; center at 1:1 aspect ratio.
                drawX = cellLeft + (runWidthColumns * mFontWidth - mes) * 0.5f;
            }

            // The text alignment is the default Paint.Align.LEFT.
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                canvas.drawTextRun(text, startCharIndex, runWidthChars, startCharIndex, runWidthChars, drawX, y - mFontBaselineOffsetFromBottom, false, textPaint);
            } else {
                canvas.drawText(text, startCharIndex, runWidthChars, drawX, y - mFontBaselineOffsetFromBottom, textPaint);
            }

            if (savedMatrix) canvas.restore();
        }
    }


    private boolean drawCustomGlyphCell(Canvas canvas, int codePoint, int[] palette, float y,
                                        int column, int runWidthColumns, int cursor, int cursorStyle,
                                        long textStyle, boolean reverseVideo, boolean insideSelection) {
        int foreColor = TextStyle.decodeForeColor(textStyle);
        final int effect = TextStyle.decodeEffect(textStyle);
        int backColor = TextStyle.decodeBackColor(textStyle);
        final boolean bold = (effect & (TextStyle.CHARACTER_ATTRIBUTE_BOLD | TextStyle.CHARACTER_ATTRIBUTE_BLINK)) != 0;
        final boolean dim = (effect & TextStyle.CHARACTER_ATTRIBUTE_DIM) != 0;
        final boolean underline = (effect & TextStyle.CHARACTER_ATTRIBUTE_UNDERLINE) != 0;
        final boolean strikeThrough = (effect & TextStyle.CHARACTER_ATTRIBUTE_STRIKETHROUGH) != 0;

        if ((foreColor & 0xff000000) != 0xff000000) {
            if (bold && foreColor >= 0 && foreColor < 8) foreColor += 8;
            foreColor = palette[foreColor];
        }
        if ((backColor & 0xff000000) != 0xff000000) {
            backColor = palette[backColor];
        }

        final boolean reverseVideoHere = reverseVideo ^ (effect & TextStyle.CHARACTER_ATTRIBUTE_INVERSE) != 0;
        if (insideSelection) {
            boolean darkBg = isDarkBackground(palette[TextStyle.COLOR_INDEX_BACKGROUND]);
            backColor = darkBg ? 0xFFFFFFFF : 0xFF000000;
            foreColor = darkBg ? 0xFF000000 : 0xFFFFFFFF;
        } else if (reverseVideoHere) {
            int tmp = foreColor;
            foreColor = backColor;
            backColor = tmp;
        } else {
            backColor = adaptBackgroundForTheme(backColor, palette[TextStyle.COLOR_INDEX_BACKGROUND]);
        }

        final int pxLeft = Math.round(column * mFontWidth);
        final int pxRight = Math.round((column + runWidthColumns) * mFontWidth);
        final int pxTop = Math.round(y - mFontLineSpacing);
        final int pxBottom = Math.round(y);

        if (backColor != palette[TextStyle.COLOR_INDEX_BACKGROUND]) {
            mBgPaint.setColor(backColor);
            canvas.drawRect(pxLeft, pxTop, pxRight, pxBottom, mBgPaint);
        }

        if (cursor != 0) {
            mBgPaint.setColor(cursor);
            int cursorHeight = pxBottom - pxTop;
            int cursorTop = pxTop;
            int cursorRight = pxRight;
            if (cursorStyle == TerminalEmulator.TERMINAL_CURSOR_STYLE_UNDERLINE) {
                cursorTop = pxBottom - Math.max(2, Math.round(cursorHeight / 6.f));
            } else if (cursorStyle == TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR) {
                int cellSpan = (pxRight - pxLeft) / Math.max(1, runWidthColumns);
                cursorRight = pxLeft + Math.max(2, Math.round(cellSpan / 6.f));
            }
            canvas.drawRect(pxLeft, cursorTop, cursorRight, pxBottom, mBgPaint);
        }

        if ((effect & TextStyle.CHARACTER_ATTRIBUTE_INVISIBLE) != 0) {
            return true;
        }

        foreColor = resolveReadableForeground(foreColor, backColor, dim, insideSelection);

        if (!mGlyphDrawer.drawGlyph(canvas, codePoint, pxLeft, pxTop, pxRight, pxBottom, foreColor)) {
            return false;
        }

        if (underline || strikeThrough) {
            mBgPaint.setColor(foreColor);
            int stroke = Math.max(1, Math.round(mFontLineSpacing / 16f));
            if (underline) {
                int ulTop = pxBottom - stroke - Math.max(1, stroke);
                canvas.drawRect(pxLeft, ulTop, pxRight, ulTop + stroke, mBgPaint);
            }
            if (strikeThrough) {
                int stTop = pxTop + (pxBottom - pxTop - stroke) / 2;
                canvas.drawRect(pxLeft, stTop, pxRight, stTop + stroke, mBgPaint);
            }
        }
        return true;
    }

    private static int advanceToNextCodePointIndex(char[] line, int charsUsedInLine, int currentCharIndex) {
        int charsForCodePoint = Character.isHighSurrogate(line[currentCharIndex]) ? 2 : 1;
        return advanceToNextCodePointIndex(line, charsUsedInLine, charsForCodePoint, currentCharIndex);
    }

    /** Advance char index past the current code point and any trailing zero-width combining chars. */
    private static int advanceToNextCodePointIndex(char[] line, int charsUsedInLine, int charsForCodePoint, int currentCharIndex) {
        currentCharIndex += charsForCodePoint;
        while (currentCharIndex < charsUsedInLine && WcWidth.width(line, currentCharIndex) <= 0) {
            /// Eat combining chars so that they are treated as part of the last non-combining code point,
            /// instead of e.g. being considered inside the cursor in the next run.
            currentCharIndex += Character.isHighSurrogate(line[currentCharIndex]) ? 2 : 1;
        }
        return currentCharIndex;
    }


    /** Draw semi-transparent selection and cursor overlays over a contiguous range of bitmap cells. */
    private void drawBitmapOverlayRange(Canvas canvas, int[] palette, int cursorShape, int cursorX,
                                        int selx1, int selx2, float top, int startColumn, int endColumn) {
        final boolean runContainsCursor = cursorX >= startColumn && cursorX < endColumn;
        final boolean runContainsSelection = selx2 >= startColumn && selx1 < endColumn;
        if (!runContainsCursor && !runContainsSelection) return;

        final float bottom = top + mFontLineSpacing;

        // Batch contiguous selected bitmap columns into a single rectangle.
        if (runContainsSelection) {
            final int clampedSelStart = Math.max(startColumn, selx1);
            final int clampedSelEnd = Math.min(endColumn - 1, selx2);
            if (clampedSelStart <= clampedSelEnd) {
                mReusableBitmapOverlayPaint.setColor((palette[TextStyle.COLOR_INDEX_FOREGROUND] & 0x00FFFFFF) | 0x60000000);
                canvas.drawRect(
                    clampedSelStart * mFontWidth,
                    top,
                    (clampedSelEnd + 1) * mFontWidth,
                    bottom,
                    mReusableBitmapOverlayPaint
                );
            }
        }

        // Draw cursor overlay, use full-cell block if cursor overlaps an active selection.
        if (runContainsCursor) {
            final boolean cursorInsideSelection = cursorX >= selx1 && cursorX <= selx2;
            mReusableBitmapOverlayPaint.setColor((palette[TextStyle.COLOR_INDEX_CURSOR] & 0x00FFFFFF) | 0x60000000);
            final float left = cursorX * mFontWidth;
            final float right = left + mFontWidth;
            if (!cursorInsideSelection && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_UNDERLINE) {
                canvas.drawRect(left, bottom - mBitmapCursorUnderlineHeight, right, bottom, mReusableBitmapOverlayPaint);
            } else if (!cursorInsideSelection && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BAR) {
                canvas.drawRect(left, top, left + mBitmapCursorBarWidth, bottom, mReusableBitmapOverlayPaint);
            } else {
                canvas.drawRect(left, top, right, bottom, mReusableBitmapOverlayPaint);
            }
        }
    }

    public float getFontWidth() {
        return mFontWidth;
    }

    public int getFontLineSpacing() {
        return mFontLineSpacing;
    }

    public static boolean isCjkCodePoint(int cp) {
        if (cp < 0x2E80) return false;
        return (cp <= 0x303F)
            || (cp >= 0x3040 && cp <= 0x30FF)
            || (cp >= 0x3100 && cp <= 0x31FF)
            || (cp >= 0x3200 && cp <= 0x9FFF)
            || (cp >= 0xAC00 && cp <= 0xD7AF)
            || (cp >= 0xF900 && cp <= 0xFAFF)
            || (cp >= 0xFE10 && cp <= 0xFE1F)
            || (cp >= 0xFE30 && cp <= 0xFE6F)
            || (cp >= 0xFF00 && cp <= 0xFFEF)
            || (cp >= 0x20000 && cp <= 0x3FFFF);
    }

    public Typeface getCjkTypeface() {
        return mCjkTypeface;
    }

    public static float sanitizeLineHeight(float lineHeight) {
        if (!Float.isFinite(lineHeight) || lineHeight <= 0.01f) {
            return DEFAULT_LINE_HEIGHT;
        }
        float clamped = Math.max(MIN_LINE_HEIGHT, Math.min(MAX_LINE_HEIGHT, lineHeight));
        return Math.round(clamped * 20.0f) / 20.0f;
    }

    public float getCellWidthFactor() {
        return mCellWidthFactor;
    }

    public float getNaturalCellWidthFactor() {
        return mNaturalCellWidthFactor;
    }

    public static float sanitizeCellWidth(float cellWidth) {
        if (!Float.isFinite(cellWidth) || cellWidth <= 0.01f) {
            return DEFAULT_CELL_WIDTH;
        }
        float clamped = Math.max(MIN_CELL_WIDTH, Math.min(MAX_CELL_WIDTH, cellWidth));
        return Math.round(clamped * 50.0f) / 50.0f;
    }

    public float getLineHeight() {
        return mLineHeight;
    }

    public float getFontBaselineOffsetFromBottom() {
        return mFontBaselineOffsetFromBottom;
    }

    public int getFontLineSpacingAndAscent() {
        return mFontLineSpacingAndAscent;
    }
}
