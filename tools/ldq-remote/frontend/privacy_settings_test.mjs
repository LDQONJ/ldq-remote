import assert from "node:assert/strict";
import test from "node:test";
import mod from "./privacy_settings.js";

test("computeFitRect contain/cover/center/stretch", () => {
  // 16:9 content inside 21:9 ultrawide (3440x1440)
  const containWide = mod.computeFitRect(3440, 1440, 1920, 1080, "contain");
  assert.equal(Math.round(containWide.height), 1440);
  assert.equal(Math.round(containWide.width), 2560);
  assert.equal(Math.round(containWide.x), 440);
  assert.equal(Math.round(containWide.y), 0);

  const coverWide = mod.computeFitRect(3440, 1440, 1920, 1080, "cover");
  assert.equal(Math.round(coverWide.width), 3440);
  assert.equal(Math.round(coverWide.height), 1935);
  assert.ok(coverWide.y < 0);

  const coverTop = mod.computeFitRect(3440, 1440, 1920, 1080, "cover", 0.5, -2);
  assert.equal(coverTop.y, 0);
  const coverBottom = mod.computeFitRect(3440, 1440, 1920, 1080, "cover", 0.5, 5);
  assert.equal(Math.round(coverBottom.y), Math.round(1440 - 1935));

  const dragged = mod.computeCoverOffsetAfterDrag(0.5, 0.5, 120, -1000, 400, 500);
  assert.equal(dragged.coverOffsetX, 0.2);
  assert.equal(dragged.coverOffsetY, 1);

  const center4k = mod.computeFitRect(3840, 2160, 1920, 1080, "center");
  assert.equal(center4k.width, 1920);
  assert.equal(center4k.height, 1080);
  assert.equal(center4k.x, 960);
  assert.equal(center4k.y, 540);

  const stretch = mod.computeFitRect(1080, 1920, 1920, 1080, "stretch");
  assert.deepEqual(stretch, { x: 0, y: 0, width: 1080, height: 1920 });
});

test("PRIVACY_LOGO_SVG omits outer stroke", () => {
  assert.ok(mod.PRIVACY_LOGO_SVG.includes("#0078FF"));
  assert.ok(!mod.PRIVACY_LOGO_SVG.includes("stroke="));
});

test("computeBuiltinLogoLayout matches native DPI scaling", () => {
  const hd = mod.computeBuiltinLogoLayout(2560, 1440, 100);
  assert.equal(hd.logoSize, 120);
  assert.equal(hd.fontPx, 27);
  assert.equal(hd.gap, 24);
  const portrait4k = mod.computeBuiltinLogoLayout(2160, 3840, 225);
  assert.equal(portrait4k.logoSize, 270);
  assert.equal(Math.round(portrait4k.fontPx * 100) / 100, 60.75);
});

test("computePreviewFrameStyle preserves portrait and landscape aspect ratios", () => {
  const portrait = mod.computePreviewFrameStyle(2160, 3840, 440, 180);
  assert.equal(portrait.height, 180);
  assert.equal(portrait.width, 101);
  const landscape = mod.computePreviewFrameStyle(2560, 1440, 440, 180);
  assert.equal(landscape.height, 180);
  assert.equal(landscape.width, 320);
});

test("formatPrivacySummary handles builtin and custom images", () => {
  assert.equal(mod.formatPrivacySummary({ supportsDisplayOff: true, mode: "off", selectedId: "builtin-logo", fitMode: "contain" }), "关闭物理屏");
  assert.equal(mod.formatPrivacySummary({ supportsDisplayOff: false, mode: "off", selectedId: "builtin-logo", fitMode: "contain" }), "黑屏遮罩");
  assert.equal(mod.formatPrivacySummary({ mode: "screensaver", selectedId: "builtin-logo", fitMode: "contain" }), "黑屏 Logo · 等比适应");
  assert.equal(
    mod.formatPrivacySummary({
      mode: "screensaver",
      selectedId: "img-1",
      fitMode: "cover",
      customImages: [{ id: "img-1", name: "星空" }],
    }),
    "星空 · 放大铺满"
  );
  assert.equal(
    mod.formatPrivacySummary({
      mode: "screensaver",
      selectedId: "builtin-logo",
      fitMode: "contain",
      displays: [{ id: "D1" }, { id: "D2" }],
      displayConfigs: {
        D1: { selectedId: "img-1", fitMode: "cover", coverOffsetX: 0.2, coverOffsetY: 0.8 },
        d2: { selectedId: "img-1", fitMode: "contain", coverOffsetX: 0.5, coverOffsetY: 0.5 },
      },
      customImages: [{ id: "img-1", name: "星空" }],
    }),
    "星空 · 按屏设置"
  );
  assert.equal(
    mod.formatPrivacySummary({
      mode: "screensaver",
      selectedId: "builtin-logo",
      fitMode: "contain",
      displays: [{ id: "D1" }, { id: "D2" }],
      displayConfigs: {
        D1: { selectedId: "img-1", fitMode: "cover", coverOffsetX: 0.2, coverOffsetY: 0.8 },
        D2: { selectedId: "builtin-logo", fitMode: "contain", coverOffsetX: 0.5, coverOffsetY: 0.5 },
      },
      customImages: [{ id: "img-1", name: "星空" }],
    }),
    "按屏设置"
  );
});
