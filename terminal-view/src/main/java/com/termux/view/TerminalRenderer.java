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

/**
 * Renderer of a {@link TerminalEmulator} into a {@link Canvas}.
 * <p/>
 * Saves font metrics, so needs to be recreated each time the typeface or font size changes.
 */
public final class TerminalRenderer {

    final int mTextSize;
    final Typeface mTypeface;
    private final Paint mTextPaint = new Paint();
    private final Paint mBgPaint = new Paint();

    /** The width of a single mono spaced character obtained by {@link Paint#measureText(String)} on a single 'X'. */
    final float mFontWidth;
    /** The {@link Paint#getFontSpacing()}. See http://www.fampennings.nl/maarten/android/08numgrid/font.png */
    final int mFontLineSpacing;
    /** The {@link Paint#ascent()}. See http://www.fampennings.nl/maarten/android/08numgrid/font.png */
    private final int mFontAscent;
    /** The {@link #mFontLineSpacing} + {@link #mFontAscent}. */
    final int mFontLineSpacingAndAscent;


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
    private final TerminalGlyphDrawer mGlyphDrawer = new TerminalGlyphDrawer();

    public TerminalRenderer(int textSize, Typeface typeface) {
        mTextSize = textSize;
        mTypeface = typeface;

        mTextPaint.setTypeface(typeface);
        mTextPaint.setAntiAlias(true);
        mTextPaint.setTextSize(textSize);
        mBgPaint.setAntiAlias(false);
        mBgPaint.setStyle(Paint.Style.FILL);

        mFontLineSpacing = (int) Math.ceil(mTextPaint.getFontSpacing());
        mFontAscent = (int) Math.ceil(mTextPaint.ascent());
        mFontLineSpacingAndAscent = mFontLineSpacing + mFontAscent;
        mFontWidth = mTextPaint.measureText("X");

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
                            cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection);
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
                            cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection);
                    }
                    int cursorColor = insideCursor ? palette[TextStyle.COLOR_INDEX_CURSOR] : 0;
                    boolean invertCursorTextColor = insideCursor && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK;
                    boolean cellReverse = reverseVideo || invertCursorTextColor;
                    if (!drawCustomGlyphCell(canvas, codePoint, palette, heightOffset, column, codePointWcWidth,
                        cursorColor, cursorShape, style, cellReverse, insideSelection)) {
                        drawTextRun(canvas, line, palette, heightOffset, column, codePointWcWidth,
                            currentCharIndex, charsForCodePoint, mFontWidth * codePointWcWidth,
                            cursorColor, cursorShape, style, cellReverse, insideSelection);
                    }
                    column += codePointWcWidth;
                    currentCharIndex = advanceToNextCodePointIndex(line, charsUsedInLine, charsForCodePoint, currentCharIndex);
                    measuredWidthForRun = 0.f;
                    lastRunStyle = 0;
                    lastRunInsideCursor = false;
                    lastRunInsideSelection = false;
                    lastRunStartColumn = column;
                    lastRunStartIndex = currentCharIndex;
                    lastRunFontWidthMismatch = false;
                    continue;
                }

                // Check if the measured text width for this code point is not the same as that expected by wcwidth().
                // This could happen for some fonts which are not truly monospace, or for more exotic characters such as
                // smileys which android font renders as wide.
                // If this is detected, we draw this code point scaled to match what wcwidth() expects.
                final float measuredCodePointWidth = (codePoint < asciiMeasures.length) ? asciiMeasures[codePoint] : mTextPaint.measureText(line,
                    currentCharIndex, charsForCodePoint);
                final boolean fontWidthMismatch = Math.abs(measuredCodePointWidth / mFontWidth - codePointWcWidth) > 0.01;

                if (style != lastRunStyle || insideCursor != lastRunInsideCursor || insideSelection != lastRunInsideSelection || fontWidthMismatch || lastRunFontWidthMismatch) {
                    if (column == 0 || column == lastRunStartColumn) {
                        // Skip first column as there is nothing to draw, just record the current style.
                    } else {
                        final int columnWidthSinceLastRun = column - lastRunStartColumn;
                        final int charsSinceLastRun = currentCharIndex - lastRunStartIndex;
                        int cursorColor = lastRunInsideCursor ? palette[TextStyle.COLOR_INDEX_CURSOR] : 0;
                        boolean invertCursorTextColor = lastRunInsideCursor && cursorShape == TerminalEmulator.TERMINAL_CURSOR_STYLE_BLOCK;
                        drawTextRun(canvas, line, palette, heightOffset, lastRunStartColumn, columnWidthSinceLastRun,
                            lastRunStartIndex, charsSinceLastRun, measuredWidthForRun,
                            cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection);
                    }
                    measuredWidthForRun = 0.f;
                    lastRunStyle = style;
                    lastRunInsideCursor = insideCursor;
                    lastRunInsideSelection = insideSelection;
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
                measuredWidthForRun, cursorColor, cursorShape, lastRunStyle, reverseVideo || invertCursorTextColor, lastRunInsideSelection);
        }
    }

    private static boolean isDarkBackground(int argb) {
        int r = (argb >> 16) & 0xFF;
        int g = (argb >> 8) & 0xFF;
        int b = argb & 0xFF;
        return (r * 299 + g * 587 + b * 114) < 128000;
    }

    private void drawTextRun(Canvas canvas, char[] text, int[] palette, float y, int startColumn, int runWidthColumns,
                             int startCharIndex, int runWidthChars, float mes, int cursor, int cursorStyle,
                             long textStyle, boolean reverseVideo, boolean insideSelection) {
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
            float cursorHeight = mFontLineSpacingAndAscent - mFontAscent;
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
            if (dim && !insideSelection) {
                int red = (0xFF & (foreColor >> 16));
                int green = (0xFF & (foreColor >> 8));
                int blue = (0xFF & foreColor);
                // Dim color handling used by libvte which in turn took it from xterm
                // (https://bug735245.bugzilla-attachments.gnome.org/attachment.cgi?id=284267):
                red = red * 2 / 3;
                green = green * 2 / 3;
                blue = blue * 2 / 3;
                foreColor = 0xFF000000 + (red << 16) + (green << 8) + blue;
            }

            mTextPaint.setFakeBoldText(bold);
            mTextPaint.setUnderlineText(underline);
            mTextPaint.setTextSkewX(italic ? -0.35f : 0.f);
            mTextPaint.setStrikeThruText(strikeThrough);
            mTextPaint.setColor(foreColor);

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
                canvas.drawTextRun(text, startCharIndex, runWidthChars, startCharIndex, runWidthChars, drawX, y - mFontLineSpacingAndAscent, false, mTextPaint);
            } else {
                canvas.drawText(text, startCharIndex, runWidthChars, drawX, y - mFontLineSpacingAndAscent, mTextPaint);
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

        if (dim && !insideSelection) {
            int red = (0xFF & (foreColor >> 16)) * 2 / 3;
            int green = (0xFF & (foreColor >> 8)) * 2 / 3;
            int blue = (0xFF & foreColor) * 2 / 3;
            foreColor = 0xFF000000 + (red << 16) + (green << 8) + blue;
        }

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

    public int getFontLineSpacingAndAscent() {
        return mFontLineSpacingAndAscent;
    }
}
