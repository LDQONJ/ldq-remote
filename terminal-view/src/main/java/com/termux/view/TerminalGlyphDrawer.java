package com.termux.view;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;

/**
 * Pixel-aligned geometric renderer for Unicode Box Drawing (U+2500..U+257F),
 * Block Elements (U+2580..U+259F), and Braille Patterns (U+2800..U+28FF),
 * matching cross-platform terminal rendering without font-metric gaps or
 * fallback-font dot mismatches.
 */
final class TerminalGlyphDrawer {

    private static final int LINE_NONE = 0;
    private static final int LINE_LIGHT = 1;
    private static final int LINE_HEAVY = 2;
    private static final int LINE_DOUBLE = 3;

    // Standard Unicode 2x4 Braille dot mapping:
    // col 0: bits 0,1,2,6 (rows 0..3)   col 1: bits 3,4,5,7 (rows 0..3)
    private static final int[][] BRAILLE_BITS = {
        {0x01, 0x08},
        {0x02, 0x10},
        {0x04, 0x20},
        {0x40, 0x80},
    };

    private final Paint mSolidPaint = new Paint();
    private final Paint mStrokePaint = new Paint();
    private final Paint mDotPaint = new Paint();
    private final RectF mArcRect = new RectF();

    TerminalGlyphDrawer() {
        mSolidPaint.setAntiAlias(false);
        mSolidPaint.setStyle(Paint.Style.FILL);
        mStrokePaint.setAntiAlias(true);
        mStrokePaint.setStyle(Paint.Style.STROKE);
        mStrokePaint.setStrokeCap(Paint.Cap.BUTT);
        mDotPaint.setAntiAlias(true);
        mDotPaint.setStyle(Paint.Style.FILL);
    }

    static boolean isCustomGlyph(int codePoint) {
        return (codePoint >= 0x2500 && codePoint <= 0x259F)
            || (codePoint >= 0x2800 && codePoint <= 0x28FF);
    }

    /**
     * Draw a Box Drawing, Block Element, or Braille Pattern glyph snapped to pixel bounds
     * [left, top, right, bottom]. Returns false if the code point should fall back to font rendering.
     */
    boolean drawGlyph(Canvas canvas, int codePoint, int left, int top, int right, int bottom, int foreColor) {
        if (right <= left || bottom <= top) return false;
        if (codePoint >= 0x2800 && codePoint <= 0x28FF) {
            return drawBraille(canvas, codePoint, left, top, right, bottom, foreColor);
        }
        if (codePoint >= 0x2580 && codePoint <= 0x259F) {
            return drawBlockElement(canvas, codePoint, left, top, right, bottom, foreColor);
        }
        if (codePoint >= 0x2500 && codePoint <= 0x257F) {
            return drawBoxDrawing(canvas, codePoint, left, top, right, bottom, foreColor);
        }
        return false;
    }

    private boolean drawBraille(Canvas canvas, int cp, int left, int top, int right, int bottom, int color) {
        final int bits = cp - 0x2800;
        if (bits == 0) return true; // U+2800 blank Braille pattern
        final float w = right - left;
        final float h = bottom - top;
        if (w < 2.0f || h < 4.0f) return false;

        // Match Linux term_viewer drawBrailleGlyph: uniform anti-aliased round dots centered
        // in a 2x4 grid with subtle vertical top/bottom inset so adjacent 100%-filled rows
        // (e.g. btop per-core bars) stay distinct.
        final float stepX = w * 0.5f;
        final float padY = h * 0.075f;
        final float stepY = (h - 2.0f * padY) * 0.25f;
        final float r = Math.max(0.8f, Math.min(stepX, stepY) * 0.38f);

        mDotPaint.setColor(color);
        for (int row = 0; row < 4; row++) {
            final float cy = top + padY + (row + 0.5f) * stepY;
            final int[] rowBits = BRAILLE_BITS[row];
            for (int col = 0; col < 2; col++) {
                if ((bits & rowBits[col]) != 0) {
                    final float cx = left + (col + 0.5f) * stepX;
                    canvas.drawCircle(cx, cy, r, mDotPaint);
                }
            }
        }
        return true;
    }

    private boolean drawBlockElement(Canvas canvas, int cp, int left, int top, int right, int bottom, int color) {
        final int w = right - left;
        final int h = bottom - top;
        final int midX = left + Math.round(w * 0.5f);
        final int midY = top + Math.round(h * 0.5f);
        mSolidPaint.setColor(color);

        switch (cp) {
            case 0x2580: // ▀ Upper half block
                canvas.drawRect(left, top, right, midY, mSolidPaint);
                return true;
            case 0x2581: // ▁ Lower 1/8
            case 0x2582: // ▂ Lower 2/8
            case 0x2583: // ▃ Lower 3/8
            case 0x2584: // ▄ Lower 4/8 (lower half)
            case 0x2585: // ▅ Lower 5/8
            case 0x2586: // ▆ Lower 6/8
            case 0x2587: { // ▇ Lower 7/8
                int eighths = cp - 0x2580;
                int blockTop = (eighths == 4) ? midY : (bottom - Math.max(1, Math.round(h * (eighths / 8f))));
                canvas.drawRect(left, blockTop, right, bottom, mSolidPaint);
                return true;
            }
            case 0x2588: // █ Full block
                canvas.drawRect(left, top, right, bottom, mSolidPaint);
                return true;
            case 0x2589: // ▉ Left 7/8
            case 0x258A: // ▊ Left 6/8
            case 0x258B: // ▋ Left 5/8
            case 0x258C: // ▌ Left 4/8 (left half)
            case 0x258D: // ▍ Left 3/8
            case 0x258E: // ▎ Left 2/8
            case 0x258F: { // ▏ Left 1/8
                int eighths = 8 - (cp - 0x2588);
                int blockRight = (eighths == 4) ? midX : (left + Math.max(1, Math.round(w * (eighths / 8f))));
                canvas.drawRect(left, top, blockRight, bottom, mSolidPaint);
                return true;
            }
            case 0x2590: // ▐ Right half block
                canvas.drawRect(midX, top, right, bottom, mSolidPaint);
                return true;
            case 0x2591: // ░ Light shade (25%)
                mSolidPaint.setColor(scaleAlpha(color, 0.25f));
                canvas.drawRect(left, top, right, bottom, mSolidPaint);
                return true;
            case 0x2592: // ▒ Medium shade (50%)
                mSolidPaint.setColor(scaleAlpha(color, 0.50f));
                canvas.drawRect(left, top, right, bottom, mSolidPaint);
                return true;
            case 0x2593: // ▓ Dark shade (75%)
                mSolidPaint.setColor(scaleAlpha(color, 0.75f));
                canvas.drawRect(left, top, right, bottom, mSolidPaint);
                return true;
            case 0x2594: { // ▔ Upper 1/8 block
                int blockBottom = top + Math.max(1, Math.round(h / 8f));
                canvas.drawRect(left, top, right, blockBottom, mSolidPaint);
                return true;
            }
            case 0x2595: { // ▕ Right 1/8 block
                int blockLeft = right - Math.max(1, Math.round(w / 8f));
                canvas.drawRect(blockLeft, top, right, bottom, mSolidPaint);
                return true;
            }
            case 0x2596: // ▖ BL
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, false, false, true, false);
            case 0x2597: // ▗ BR
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, false, false, false, true);
            case 0x2598: // ▘ TL
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, true, false, false, false);
            case 0x2599: // ▙ TL + BL + BR
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, true, false, true, true);
            case 0x259A: // ▚ TL + BR
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, true, false, false, true);
            case 0x259B: // ▛ TL + TR + BL
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, true, true, true, false);
            case 0x259C: // ▜ TL + TR + BR
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, true, true, false, true);
            case 0x259D: // ▝ TR
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, false, true, false, false);
            case 0x259E: // ▞ TR + BL
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, false, true, true, false);
            case 0x259F: // ▟ TR + BL + BR
                return drawQuadrants(canvas, left, top, midX, midY, right, bottom, false, true, true, true);
            default:
                return false;
        }
    }

    private boolean drawQuadrants(Canvas canvas, int left, int top, int midX, int midY, int right, int bottom,
                                  boolean tl, boolean tr, boolean bl, boolean br) {
        if (tl) canvas.drawRect(left, top, midX, midY, mSolidPaint);
        if (tr) canvas.drawRect(midX, top, right, midY, mSolidPaint);
        if (bl) canvas.drawRect(left, midY, midX, bottom, mSolidPaint);
        if (br) canvas.drawRect(midX, midY, right, bottom, mSolidPaint);
        return true;
    }

    private boolean drawBoxDrawing(Canvas canvas, int cp, int left, int top, int right, int bottom, int color) {
        final int w = right - left;
        final int h = bottom - top;
        final int lightW = Math.max(1, Math.min(Math.round(w / 6.5f), Math.round(h / 13.5f)));
        final int heavyW = Math.max(lightW + 1, Math.round(lightW * 2.0f));
        final int doubleGap = Math.max(1, lightW);

        mSolidPaint.setColor(color);
        mStrokePaint.setColor(color);

        // Dashed horizontal / vertical lines
        switch (cp) {
            case 0x2504: drawHorizDashed(canvas, left, top, right, bottom, 3, lightW); return true; // ┄
            case 0x2505: drawHorizDashed(canvas, left, top, right, bottom, 3, heavyW); return true; // ┅
            case 0x2506: drawVertDashed(canvas, left, top, right, bottom, 3, lightW); return true;  // ┆
            case 0x2507: drawVertDashed(canvas, left, top, right, bottom, 3, heavyW); return true;  // ┇
            case 0x2508: drawHorizDashed(canvas, left, top, right, bottom, 4, lightW); return true; // ┈
            case 0x2509: drawHorizDashed(canvas, left, top, right, bottom, 4, heavyW); return true; // ┉
            case 0x250A: drawVertDashed(canvas, left, top, right, bottom, 4, lightW); return true;  // ┊
            case 0x250B: drawVertDashed(canvas, left, top, right, bottom, 4, heavyW); return true;  // ┋
            case 0x254C: drawHorizDashed(canvas, left, top, right, bottom, 2, lightW); return true; // ╌
            case 0x254D: drawHorizDashed(canvas, left, top, right, bottom, 2, heavyW); return true; // ╍
            case 0x254E: drawVertDashed(canvas, left, top, right, bottom, 2, lightW); return true;  // ╎
            case 0x254F: drawVertDashed(canvas, left, top, right, bottom, 2, heavyW); return true;  // ╏
            case 0x256D: return drawArcCorner(canvas, left, top, right, bottom, lightW, true, true);   // ╭
            case 0x256E: return drawArcCorner(canvas, left, top, right, bottom, lightW, false, true);  // ╮
            case 0x256F: return drawArcCorner(canvas, left, top, right, bottom, lightW, false, false); // ╯
            case 0x2570: return drawArcCorner(canvas, left, top, right, bottom, lightW, true, false);  // ╰
            case 0x2571: // ╱
                mStrokePaint.setStrokeWidth(lightW);
                canvas.drawLine(left, bottom, right, top, mStrokePaint);
                return true;
            case 0x2572: // ╲
                mStrokePaint.setStrokeWidth(lightW);
                canvas.drawLine(left, top, right, bottom, mStrokePaint);
                return true;
            case 0x2573: // ╳
                mStrokePaint.setStrokeWidth(lightW);
                canvas.drawLine(left, bottom, right, top, mStrokePaint);
                canvas.drawLine(left, top, right, bottom, mStrokePaint);
                return true;
            default:
                break;
        }

        int spec = boxArmSpec(cp);
        if (spec < 0) return false;
        int armL = (spec >> 6) & 3;
        int armR = (spec >> 4) & 3;
        int armU = (spec >> 2) & 3;
        int armD = spec & 3;

        drawBoxArms(canvas, left, top, right, bottom, lightW, heavyW, doubleGap, armL, armR, armU, armD);
        return true;
    }

    private void drawHorizDashed(Canvas canvas, int left, int top, int right, int bottom, int count, int thick) {
        int yTop = top + (bottom - top - thick) / 2;
        int w = right - left;
        float step = w / (float) count;
        float dash = Math.max(1f, step * 0.6f);
        for (int i = 0; i < count; i++) {
            int x1 = left + Math.round(i * step + (step - dash) * 0.5f);
            int x2 = left + Math.round(i * step + (step + dash) * 0.5f);
            canvas.drawRect(x1, yTop, Math.max(x1 + 1, x2), yTop + thick, mSolidPaint);
        }
    }

    private void drawVertDashed(Canvas canvas, int left, int top, int right, int bottom, int count, int thick) {
        int xLeft = left + (right - left - thick) / 2;
        int h = bottom - top;
        float step = h / (float) count;
        float dash = Math.max(1f, step * 0.6f);
        for (int i = 0; i < count; i++) {
            int y1 = top + Math.round(i * step + (step - dash) * 0.5f);
            int y2 = top + Math.round(i * step + (step + dash) * 0.5f);
            canvas.drawRect(xLeft, y1, xLeft + thick, Math.max(y1 + 1, y2), mSolidPaint);
        }
    }

    private boolean drawArcCorner(Canvas canvas, int left, int top, int right, int bottom, int lightW,
                                  boolean connectRight, boolean connectDown) {
        float cx = left + (right - left - lightW) / 2f + lightW * 0.5f;
        float cy = top + (bottom - top - lightW) / 2f + lightW * 0.5f;
        float radius = Math.max(lightW, Math.min(right - left, bottom - top) * 0.42f);

        mStrokePaint.setStrokeWidth(lightW);
        float arcCx = connectRight ? (cx + radius) : (cx - radius);
        float arcCy = connectDown ? (cy + radius) : (cy - radius);
        mArcRect.set(arcCx - radius, arcCy - radius, arcCx + radius, arcCy + radius);

        float startAngle;
        if (connectRight && connectDown) {
            startAngle = 180f; // ╭
        } else if (!connectRight && connectDown) {
            startAngle = 270f; // ╮
        } else if (!connectRight) {
            startAngle = 0f;   // ╯
        } else {
            startAngle = 90f;  // ╰
        }
        canvas.drawArc(mArcRect, startAngle, 90f, false, mStrokePaint);

        // Straight segments connecting arc ends flush to cell boundaries (non-antialiased solid rects).
        int vx = left + (right - left - lightW) / 2;
        int hy = top + (bottom - top - lightW) / 2;
        if (connectDown) {
            int yStart = Math.round(arcCy);
            if (yStart < bottom) canvas.drawRect(vx, yStart, vx + lightW, bottom, mSolidPaint);
        } else {
            int yEnd = Math.round(arcCy);
            if (top < yEnd) canvas.drawRect(vx, top, vx + lightW, yEnd, mSolidPaint);
        }
        if (connectRight) {
            int xStart = Math.round(arcCx);
            if (xStart < right) canvas.drawRect(xStart, hy, right, hy + lightW, mSolidPaint);
        } else {
            int xEnd = Math.round(arcCx);
            if (left < xEnd) canvas.drawRect(left, hy, xEnd, hy + lightW, mSolidPaint);
        }
        return true;
    }

    private void drawBoxArms(Canvas canvas, int left, int top, int right, int bottom,
                             int lightW, int heavyW, int doubleGap,
                             int armL, int armR, int armU, int armD) {
        final int lx = left + (right - left - lightW) / 2;
        final int rx = lx + lightW;
        final int ty = top + (bottom - top - lightW) / 2;
        final int by = ty + lightW;

        final int hlx = left + (right - left - heavyW) / 2;
        final int hrx = hlx + heavyW;
        final int hty = top + (bottom - top - heavyW) / 2;
        final int hby = hty + heavyW;

        final int dxStep = lightW + doubleGap;
        final int vDoubleL1 = lx - (doubleGap + lightW) / 2;
        final int vDoubleL2 = vDoubleL1 + dxStep;
        final int hDoubleT1 = ty - (doubleGap + lightW) / 2;
        final int hDoubleT2 = hDoubleT1 + dxStep;

        final boolean anyDoubleH = (armL == LINE_DOUBLE || armR == LINE_DOUBLE);
        final boolean anyDoubleV = (armU == LINE_DOUBLE || armD == LINE_DOUBLE);

        // Horizontal arms
        if (armL == LINE_LIGHT || armL == LINE_HEAVY) {
            int y1 = (armL == LINE_HEAVY) ? hty : ty;
            int y2 = (armL == LINE_HEAVY) ? hby : by;
            int xEnd = (armR != LINE_NONE) ? ((armU == LINE_DOUBLE || armD == LINE_DOUBLE) ? vDoubleL2 + lightW : rx) :
                ((armU == LINE_HEAVY || armD == LINE_HEAVY) ? hrx : (anyDoubleV ? vDoubleL2 + lightW : rx));
            if (armR == LINE_NONE && armU == LINE_DOUBLE && armD == LINE_DOUBLE) xEnd = vDoubleL1 + lightW;
            if (armU == LINE_HEAVY || armD == LINE_HEAVY) xEnd = Math.max(xEnd, hrx);
            canvas.drawRect(left, y1, Math.min(right, xEnd), y2, mSolidPaint);
        }
        if (armR == LINE_LIGHT || armR == LINE_HEAVY) {
            int y1 = (armR == LINE_HEAVY) ? hty : ty;
            int y2 = (armR == LINE_HEAVY) ? hby : by;
            int xStart = (armL != LINE_NONE) ? ((armU == LINE_DOUBLE || armD == LINE_DOUBLE) ? vDoubleL1 : lx) :
                ((armU == LINE_HEAVY || armD == LINE_HEAVY) ? hlx : (anyDoubleV ? vDoubleL1 : lx));
            if (armL == LINE_NONE && armU == LINE_DOUBLE && armD == LINE_DOUBLE) xStart = vDoubleL2;
            if (armU == LINE_HEAVY || armD == LINE_HEAVY) xStart = Math.min(xStart, hlx);
            canvas.drawRect(Math.max(left, xStart), y1, right, y2, mSolidPaint);
        }

        // Double horizontal arms
        if (armL == LINE_DOUBLE) {
            int topEnd = rx;
            int botEnd = rx;
            if (armU == LINE_DOUBLE && armD == LINE_DOUBLE) {
                topEnd = vDoubleL1 + lightW;
                botEnd = vDoubleL1 + lightW;
            } else if (armU == LINE_DOUBLE) {
                topEnd = vDoubleL1 + lightW;
                botEnd = (armR == LINE_DOUBLE) ? right : (vDoubleL2 + lightW);
            } else if (armD == LINE_DOUBLE) {
                topEnd = (armR == LINE_DOUBLE) ? right : (vDoubleL2 + lightW);
                botEnd = vDoubleL1 + lightW;
            } else if (armR == LINE_DOUBLE) {
                topEnd = right;
                botEnd = right;
            }
            canvas.drawRect(left, hDoubleT1, Math.min(right, topEnd), hDoubleT1 + lightW, mSolidPaint);
            canvas.drawRect(left, hDoubleT2, Math.min(right, botEnd), hDoubleT2 + lightW, mSolidPaint);
        }
        if (armR == LINE_DOUBLE) {
            int topStart = lx;
            int botStart = lx;
            if (armU == LINE_DOUBLE && armD == LINE_DOUBLE) {
                topStart = vDoubleL2;
                botStart = vDoubleL2;
            } else if (armU == LINE_DOUBLE) {
                topStart = vDoubleL2;
                botStart = (armL == LINE_DOUBLE) ? left : vDoubleL1;
            } else if (armD == LINE_DOUBLE) {
                topStart = (armL == LINE_DOUBLE) ? left : vDoubleL1;
                botStart = vDoubleL2;
            } else if (armL == LINE_DOUBLE) {
                topStart = left;
                botStart = left;
            }
            canvas.drawRect(Math.max(left, topStart), hDoubleT1, right, hDoubleT1 + lightW, mSolidPaint);
            canvas.drawRect(Math.max(left, botStart), hDoubleT2, right, hDoubleT2 + lightW, mSolidPaint);
        }

        // Vertical arms
        if (armU == LINE_LIGHT || armU == LINE_HEAVY) {
            int x1 = (armU == LINE_HEAVY) ? hlx : lx;
            int x2 = (armU == LINE_HEAVY) ? hrx : rx;
            int yEnd = (armD != LINE_NONE) ? (anyDoubleH ? hDoubleT2 + lightW : by) :
                ((armL == LINE_HEAVY || armR == LINE_HEAVY) ? hby : (anyDoubleH ? hDoubleT2 + lightW : by));
            if (armD == LINE_NONE && armL == LINE_DOUBLE && armR == LINE_DOUBLE) yEnd = hDoubleT1 + lightW;
            if (armL == LINE_HEAVY || armR == LINE_HEAVY) yEnd = Math.max(yEnd, hby);
            canvas.drawRect(x1, top, x2, Math.min(bottom, yEnd), mSolidPaint);
        }
        if (armD == LINE_LIGHT || armD == LINE_HEAVY) {
            int x1 = (armD == LINE_HEAVY) ? hlx : lx;
            int x2 = (armD == LINE_HEAVY) ? hrx : rx;
            int yStart = (armU != LINE_NONE) ? (anyDoubleH ? hDoubleT1 : ty) :
                ((armL == LINE_HEAVY || armR == LINE_HEAVY) ? hty : (anyDoubleH ? hDoubleT1 : ty));
            if (armU == LINE_NONE && armL == LINE_DOUBLE && armR == LINE_DOUBLE) yStart = hDoubleT2;
            if (armL == LINE_HEAVY || armR == LINE_HEAVY) yStart = Math.min(yStart, hty);
            canvas.drawRect(x1, Math.max(top, yStart), x2, bottom, mSolidPaint);
        }

        // Double vertical arms
        if (armU == LINE_DOUBLE) {
            int leftEnd = by;
            int rightEnd = by;
            if (armL == LINE_DOUBLE && armR == LINE_DOUBLE) {
                leftEnd = hDoubleT1 + lightW;
                rightEnd = hDoubleT1 + lightW;
            } else if (armL == LINE_DOUBLE) {
                leftEnd = hDoubleT1 + lightW;
                rightEnd = (armD == LINE_DOUBLE) ? bottom : (hDoubleT2 + lightW);
            } else if (armR == LINE_DOUBLE) {
                leftEnd = (armD == LINE_DOUBLE) ? bottom : (hDoubleT2 + lightW);
                rightEnd = hDoubleT1 + lightW;
            } else if (armD == LINE_DOUBLE) {
                leftEnd = bottom;
                rightEnd = bottom;
            }
            canvas.drawRect(vDoubleL1, top, vDoubleL1 + lightW, Math.min(bottom, leftEnd), mSolidPaint);
            canvas.drawRect(vDoubleL2, top, vDoubleL2 + lightW, Math.min(bottom, rightEnd), mSolidPaint);
        }
        if (armD == LINE_DOUBLE) {
            int leftStart = ty;
            int rightStart = ty;
            if (armL == LINE_DOUBLE && armR == LINE_DOUBLE) {
                leftStart = hDoubleT2;
                rightStart = hDoubleT2;
            } else if (armL == LINE_DOUBLE) {
                leftStart = hDoubleT2;
                rightStart = (armU == LINE_DOUBLE) ? top : hDoubleT1;
            } else if (armR == LINE_DOUBLE) {
                leftStart = (armU == LINE_DOUBLE) ? top : hDoubleT1;
                rightStart = hDoubleT2;
            } else if (armU == LINE_DOUBLE) {
                leftStart = top;
                rightStart = top;
            }
            canvas.drawRect(vDoubleL1, Math.max(top, leftStart), vDoubleL1 + lightW, bottom, mSolidPaint);
            canvas.drawRect(vDoubleL2, Math.max(top, rightStart), vDoubleL2 + lightW, bottom, mSolidPaint);
        }
    }

    private static int pack(int l, int r, int u, int d) {
        return (l << 6) | (r << 4) | (u << 2) | d;
    }

    private static int boxArmSpec(int cp) {
        switch (cp) {
            case 0x2500: return pack(1, 1, 0, 0); // ─
            case 0x2501: return pack(2, 2, 0, 0); // ━
            case 0x2502: return pack(0, 0, 1, 1); // │
            case 0x2503: return pack(0, 0, 2, 2); // ┃

            case 0x250C: return pack(0, 1, 0, 1); // ┌
            case 0x250D: return pack(0, 2, 0, 1); // ┍
            case 0x250E: return pack(0, 1, 0, 2); // ┎
            case 0x250F: return pack(0, 2, 0, 2); // ┏

            case 0x2510: return pack(1, 0, 0, 1); // ┐
            case 0x2511: return pack(2, 0, 0, 1); // ┑
            case 0x2512: return pack(1, 0, 0, 2); // ┒
            case 0x2513: return pack(2, 0, 0, 2); // ┓

            case 0x2514: return pack(0, 1, 1, 0); // └
            case 0x2515: return pack(0, 2, 1, 0); // ┕
            case 0x2516: return pack(0, 1, 2, 0); // ┖
            case 0x2517: return pack(0, 2, 2, 0); // ┗

            case 0x2518: return pack(1, 0, 1, 0); // ┘
            case 0x2519: return pack(2, 0, 1, 0); // ┙
            case 0x251A: return pack(1, 0, 2, 0); // ┚
            case 0x251B: return pack(2, 0, 2, 0); // ┛

            case 0x251C: return pack(0, 1, 1, 1); // ├
            case 0x251D: return pack(0, 2, 1, 1); // ┝
            case 0x251E: return pack(0, 1, 2, 1); // ┞
            case 0x251F: return pack(0, 1, 1, 2); // ┟
            case 0x2520: return pack(0, 1, 2, 2); // ┠
            case 0x2521: return pack(0, 2, 2, 1); // ┡
            case 0x2522: return pack(0, 2, 1, 2); // ┢
            case 0x2523: return pack(0, 2, 2, 2); // ┣

            case 0x2524: return pack(1, 0, 1, 1); // ┤
            case 0x2525: return pack(2, 0, 1, 1); // ┥
            case 0x2526: return pack(1, 0, 2, 1); // ┦
            case 0x2527: return pack(1, 0, 1, 2); // ┧
            case 0x2528: return pack(1, 0, 2, 2); // ┨
            case 0x2529: return pack(2, 0, 2, 1); // ┩
            case 0x252A: return pack(2, 0, 1, 2); // ┪
            case 0x252B: return pack(2, 0, 2, 2); // ┫

            case 0x252C: return pack(1, 1, 0, 1); // ┬
            case 0x252D: return pack(2, 1, 0, 1); // ┭
            case 0x252E: return pack(1, 2, 0, 1); // ┮
            case 0x252F: return pack(2, 2, 0, 1); // ┯
            case 0x2530: return pack(1, 1, 0, 2); // ┰
            case 0x2531: return pack(2, 1, 0, 2); // ┱
            case 0x2532: return pack(1, 2, 0, 2); // ┲
            case 0x2533: return pack(2, 2, 0, 2); // ┳

            case 0x2534: return pack(1, 1, 1, 0); // ┴
            case 0x2535: return pack(2, 1, 1, 0); // ┵
            case 0x2536: return pack(1, 2, 1, 0); // ┶
            case 0x2537: return pack(2, 2, 1, 0); // ┷
            case 0x2538: return pack(1, 1, 2, 0); // ┸
            case 0x2539: return pack(2, 1, 2, 0); // ┹
            case 0x253A: return pack(1, 2, 2, 0); // ┺
            case 0x253B: return pack(2, 2, 2, 0); // ┻

            case 0x253C: return pack(1, 1, 1, 1); // ┼
            case 0x253D: return pack(2, 1, 1, 1); // ┽
            case 0x253E: return pack(1, 2, 1, 1); // ┾
            case 0x253F: return pack(2, 2, 1, 1); // ┿
            case 0x2540: return pack(1, 1, 2, 1); // ╀
            case 0x2541: return pack(1, 1, 1, 2); // ╁
            case 0x2542: return pack(1, 1, 2, 2); // ╂
            case 0x2543: return pack(2, 1, 2, 1); // ╃
            case 0x2544: return pack(1, 2, 2, 1); // ╄
            case 0x2545: return pack(2, 1, 1, 2); // ╅
            case 0x2546: return pack(1, 2, 1, 2); // ╆
            case 0x2547: return pack(2, 2, 2, 1); // ╇
            case 0x2548: return pack(2, 2, 1, 2); // ╈
            case 0x2549: return pack(2, 1, 2, 2); // ╉
            case 0x254A: return pack(1, 2, 2, 2); // ╊
            case 0x254B: return pack(2, 2, 2, 2); // ╋

            case 0x2550: return pack(3, 3, 0, 0); // ═
            case 0x2551: return pack(0, 0, 3, 3); // ║
            case 0x2552: return pack(0, 3, 0, 1); // ╒
            case 0x2553: return pack(0, 1, 0, 3); // ╓
            case 0x2554: return pack(0, 3, 0, 3); // ╔
            case 0x2555: return pack(3, 0, 0, 1); // ╕
            case 0x2556: return pack(1, 0, 0, 3); // ╖
            case 0x2557: return pack(3, 0, 0, 3); // ╗
            case 0x2558: return pack(0, 3, 1, 0); // ╘
            case 0x2559: return pack(0, 1, 3, 0); // ╙
            case 0x255A: return pack(0, 3, 3, 0); // ╚
            case 0x255B: return pack(3, 0, 1, 0); // ╛
            case 0x255C: return pack(1, 0, 3, 0); // ╜
            case 0x255D: return pack(3, 0, 3, 0); // ╝
            case 0x255E: return pack(0, 3, 1, 1); // ╞
            case 0x255F: return pack(0, 1, 3, 3); // ╟
            case 0x2560: return pack(0, 3, 3, 3); // ╠
            case 0x2561: return pack(3, 0, 1, 1); // ╡
            case 0x2562: return pack(1, 0, 3, 3); // ╢
            case 0x2563: return pack(3, 0, 3, 3); // ╣
            case 0x2564: return pack(3, 3, 0, 1); // ╤
            case 0x2565: return pack(1, 1, 0, 3); // ╥
            case 0x2566: return pack(3, 3, 0, 3); // ╦
            case 0x2567: return pack(3, 3, 1, 0); // ╧
            case 0x2568: return pack(1, 1, 3, 0); // ╨
            case 0x2569: return pack(3, 3, 3, 0); // ╩
            case 0x256A: return pack(3, 3, 1, 1); // ╪
            case 0x256B: return pack(1, 1, 3, 3); // ╫
            case 0x256C: return pack(3, 3, 3, 3); // ╬

            case 0x2574: return pack(1, 0, 0, 0); // ╴
            case 0x2575: return pack(0, 0, 1, 0); // ╵
            case 0x2576: return pack(0, 1, 0, 0); // ╶
            case 0x2577: return pack(0, 0, 0, 1); // ╷
            case 0x2578: return pack(2, 0, 0, 0); // ╸
            case 0x2579: return pack(0, 0, 2, 0); // ╹
            case 0x257A: return pack(0, 2, 0, 0); // ╺
            case 0x257B: return pack(0, 0, 0, 2); // ╻
            case 0x257C: return pack(1, 2, 0, 0); // ╼
            case 0x257D: return pack(0, 0, 1, 2); // ╽
            case 0x257E: return pack(2, 1, 0, 0); // ╾
            case 0x257F: return pack(0, 0, 2, 1); // ╿
            default: return -1;
        }
    }

    private static int scaleAlpha(int color, float factor) {
        int a = Math.round(((color >>> 24) & 0xFF) * factor);
        return (a << 24) | (color & 0x00FFFFFF);
    }
}
