#include "hud_overlay.hpp"
#include "stream_protocol.hpp"
#include "svg_icons_data.hpp"
#include "window_prefs.hpp"

#include <iphlpapi.h>
#include <d2d1.h>
#include <dwrite.h>
#include <wincodec.h>
#include <wrl/client.h>

#include <algorithm>
#include <array>
#include <cctype>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>

using Microsoft::WRL::ComPtr;
using std::max;
using std::min;

namespace ldq_viewer {

namespace {

inline D2D1_COLOR_F rgba(uint8_t r, uint8_t g, uint8_t b, float a = 1.0f) {
  return D2D1::ColorF(static_cast<float>(r) / 255.0f,
                      static_cast<float>(g) / 255.0f,
                      static_cast<float>(b) / 255.0f,
                      a);
}

struct HudThemeColors {
  D2D1_COLOR_F appBackground;
  D2D1_COLOR_F surfaceElevated;
  D2D1_COLOR_F surfaceSubtle;
  D2D1_COLOR_F hairlineBorder;
  D2D1_COLOR_F borderStrong;
  D2D1_COLOR_F textPrimary;
  D2D1_COLOR_F textSecondary;
  D2D1_COLOR_F textMuted;
  D2D1_COLOR_F accentPrimary;
  D2D1_COLOR_F accentPrimaryHover;
  D2D1_COLOR_F accentOnPrimary;
  D2D1_COLOR_F statusSuccess;
  D2D1_COLOR_F statusWarning;
  D2D1_COLOR_F statusDanger;
  D2D1_COLOR_F panelSurface;
  D2D1_COLOR_F panelBorder;
  D2D1_COLOR_F rowHoverBg;
  D2D1_COLOR_F segHoverBg;
  D2D1_COLOR_F tabHoverBg;
  D2D1_COLOR_F chipHoverBg;
  D2D1_COLOR_F routeHoverBg;
  D2D1_COLOR_F routeActiveBg;
  D2D1_COLOR_F routeActiveBorder;
  D2D1_COLOR_F warnCardBg;
  D2D1_COLOR_F warnCardBorder;
  D2D1_COLOR_F dangerCardBg;
  D2D1_COLOR_F dangerCardBorder;
  D2D1_COLOR_F dangerBtnBg;
  D2D1_COLOR_F dangerBtnHoverBg;
  D2D1_COLOR_F waitConnectingBadgeBg;
  D2D1_COLOR_F waitConnectingBadgeBd;
  D2D1_COLOR_F waitCancelHoverBg;
  D2D1_COLOR_F selectedTileHoverBg;
};

inline const HudThemeColors& darkHudTheme() {
  static const HudThemeColors kDark{
      rgba(10, 10, 12, 1.0f),       // appBackground (#0A0A0C)
      rgba(27, 27, 32, 1.0f),       // surfaceElevated (#1B1B20)
      rgba(23, 23, 27, 1.0f),       // surfaceSubtle (#17171B)
      rgba(39, 39, 46, 1.0f),       // hairlineBorder (#27272E)
      rgba(58, 58, 68, 1.0f),       // borderStrong (#3A3A44)
      rgba(244, 244, 245, 1.0f),    // textPrimary (#F4F4F5)
      rgba(161, 161, 170, 1.0f),    // textSecondary (#A1A1AA)
      rgba(113, 113, 122, 1.0f),    // textMuted (#71717A)
      rgba(250, 250, 250, 1.0f),    // accentPrimary (#FAFAFA)
      rgba(255, 255, 255, 1.0f),    // accentPrimaryHover (#FFFFFF)
      rgba(9, 9, 11, 1.0f),         // accentOnPrimary (#09090B)
      rgba(52, 199, 89, 1.0f),      // statusSuccess (#34C759)
      rgba(245, 158, 11, 1.0f),     // statusWarning (#F59E0B)
      rgba(239, 68, 68, 1.0f),      // statusDanger (#EF4444)
      rgba(17, 17, 22, 0.96f),      // panelSurface (#F5111116)
      rgba(58, 58, 68, 0.72f),      // panelBorder
      rgba(39, 39, 46, 0.35f),      // rowHoverBg
      rgba(39, 39, 46, 0.50f),      // segHoverBg
      rgba(27, 27, 32, 0.40f),      // tabHoverBg
      rgba(38, 38, 46, 1.0f),       // chipHoverBg
      rgba(36, 36, 44, 1.0f),       // routeHoverBg
      rgba(52, 199, 89, 0.14f),     // routeActiveBg
      rgba(52, 199, 89, 0.58f),     // routeActiveBorder
      rgba(245, 158, 11, 0.14f),    // warnCardBg
      rgba(245, 158, 11, 0.55f),    // warnCardBorder
      rgba(239, 68, 68, 0.14f),     // dangerCardBg
      rgba(239, 68, 68, 0.55f),     // dangerCardBorder
      rgba(239, 68, 68, 0.10f),     // dangerBtnBg
      rgba(239, 68, 68, 0.22f),     // dangerBtnHoverBg
      rgba(250, 250, 250, 0.10f),   // waitConnectingBadgeBg
      rgba(250, 250, 250, 0.30f),   // waitConnectingBadgeBd
      rgba(255, 255, 255, 0.08f),   // waitCancelHoverBg
      rgba(250, 250, 250, 0.92f),   // selectedTileHoverBg
  };
  return kDark;
}

inline const HudThemeColors& lightHudTheme() {
  static const HudThemeColors kLight{
      rgba(244, 245, 247, 1.0f),    // appBackground (#F4F5F7)
      rgba(241, 243, 246, 1.0f),    // surfaceElevated (#F1F3F6)
      rgba(248, 249, 251, 1.0f),    // surfaceSubtle (#F8F9FB)
      rgba(226, 229, 235, 1.0f),    // hairlineBorder (#E2E5EB)
      rgba(203, 208, 216, 1.0f),    // borderStrong (#CBD0D8)
      rgba(17, 24, 39, 1.0f),       // textPrimary (#111827)
      rgba(75, 85, 99, 1.0f),       // textSecondary (#4B5563)
      rgba(107, 114, 128, 1.0f),    // textMuted (#6B7280)
      rgba(24, 24, 27, 1.0f),       // accentPrimary (#18181B)
      rgba(39, 39, 42, 1.0f),       // accentPrimaryHover (#27272A)
      rgba(255, 255, 255, 1.0f),    // accentOnPrimary (#FFFFFF)
      rgba(22, 163, 74, 1.0f),      // statusSuccess (#16A34A)
      rgba(217, 119, 6, 1.0f),      // statusWarning (#D97706)
      rgba(220, 38, 38, 1.0f),      // statusDanger (#DC2626)
      rgba(255, 255, 255, 0.97f),   // panelSurface (#F7FFFFFF)
      rgba(203, 208, 216, 0.92f),   // panelBorder
      rgba(15, 23, 42, 0.05f),      // rowHoverBg
      rgba(15, 23, 42, 0.07f),      // segHoverBg
      rgba(15, 23, 42, 0.05f),      // tabHoverBg
      rgba(229, 231, 235, 1.0f),    // chipHoverBg
      rgba(235, 238, 243, 1.0f),    // routeHoverBg
      rgba(22, 163, 74, 0.10f),     // routeActiveBg
      rgba(22, 163, 74, 0.45f),     // routeActiveBorder
      rgba(217, 119, 6, 0.10f),     // warnCardBg
      rgba(217, 119, 6, 0.42f),     // warnCardBorder
      rgba(220, 38, 38, 0.08f),     // dangerCardBg
      rgba(220, 38, 38, 0.42f),     // dangerCardBorder
      rgba(220, 38, 38, 0.08f),     // dangerBtnBg
      rgba(220, 38, 38, 0.16f),     // dangerBtnHoverBg
      rgba(24, 24, 27, 0.07f),      // waitConnectingBadgeBg
      rgba(24, 24, 27, 0.22f),      // waitConnectingBadgeBd
      rgba(229, 231, 235, 1.0f),    // waitCancelHoverBg
      rgba(39, 39, 42, 0.92f),      // selectedTileHoverBg
  };
  return kLight;
}

inline const HudThemeColors& activeHudTheme(bool lightTheme) {
  return lightTheme ? lightHudTheme() : darkHudTheme();
}

COLORREF toColorRef(D2D1_COLOR_F c) {
  auto clampByte = [](float v) -> BYTE {
    int n = static_cast<int>(std::lround(v * 255.0f));
    return static_cast<BYTE>(std::clamp(n, 0, 255));
  };
  return RGB(clampByte(c.r), clampByte(c.g), clampByte(c.b));
}

void applyDialogDwmTheme(HWND hwnd, bool lightTheme) {
  if (!hwnd) return;
  HMODULE dwm = ::LoadLibraryW(L"dwmapi.dll");
  if (!dwm) return;
  using DwmSetWindowAttrFn = HRESULT(WINAPI*)(HWND, DWORD, LPCVOID, DWORD);
  auto fn = reinterpret_cast<DwmSetWindowAttrFn>(::GetProcAddress(dwm, "DwmSetWindowAttribute"));
  if (fn) {
    BOOL dark = lightTheme ? FALSE : TRUE;
    fn(hwnd, 20, &dark, sizeof(dark));
    fn(hwnd, 19, &dark, sizeof(dark));
    const HudThemeColors& th = activeHudTheme(lightTheme);
    DWORD cornerPref = 2;  // DWMWCP_ROUND on Win11+
    fn(hwnd, 33, &cornerPref, sizeof(cornerPref));
    COLORREF borderCol = toColorRef(th.panelBorder);
    fn(hwnd, 34, &borderCol, sizeof(borderCol));
    COLORREF captionCol = toColorRef(th.panelSurface);
    fn(hwnd, 35, &captionCol, sizeof(captionCol));
    COLORREF textCol = toColorRef(th.textPrimary);
    fn(hwnd, 36, &textCol, sizeof(textCol));
  }
  ::FreeLibrary(dwm);
}

// Fixed high-contrast constants for video-stream HUD overlays (capsule, PiP frame, top-left stats).
const D2D1_COLOR_F kOverlayTextPrimary = rgba(244, 244, 245, 1.0f);  // #FFF4F4F5
const D2D1_COLOR_F kOverlaySuccess     = rgba(52, 199, 89, 1.0f);    // #FF34C759
const D2D1_COLOR_F kOverlayWarning     = rgba(245, 158, 11, 1.0f);   // #FFF59E0B
const D2D1_COLOR_F kOverlayDanger      = rgba(239, 68, 68, 1.0f);    // #FFEF4444
const D2D1_COLOR_F kCapsuleFill        = rgba(19, 19, 22, 0.80f);
const D2D1_COLOR_F kCapsuleFillHover   = rgba(27, 27, 32, 0.94f);
const D2D1_COLOR_F kCapsuleBorder      = rgba(255, 255, 255, 0.30f);
const D2D1_COLOR_F kCapsuleBorderHover = rgba(255, 255, 255, 0.55f);
const D2D1_COLOR_F kHudTextFill        = rgba(250, 250, 250, 0.94f);  // #EFFAFAFA
const D2D1_COLOR_F kHudOutline         = rgba(9, 9, 11, 0.54f);      // crisp thin outline
const D2D1_COLOR_F kHudShadowDiag      = rgba(9, 9, 11, 0.16f);

using GetDpiForWindowFn = UINT(WINAPI*)(HWND);

struct D2DContext {
  ComPtr<IWICImagingFactory> wicFactory;
  ComPtr<ID2D1Factory> d2dFactory;
  ComPtr<IDWriteFactory> dwriteFactory;
  ComPtr<IDWriteRenderingParams> crispParams;
  ComPtr<IDWriteRenderingParams> hudThinParams;
  ComPtr<IDWriteRenderingParams> clearTypeParams;
  bool initialized = false;
  bool ok = false;
  int ownerRefs = 0;
  std::wstring preferredUiFont;
  struct CachedSvgIcon {
    ComPtr<ID2D1PathGeometry> strokeGeom;
    ComPtr<ID2D1PathGeometry> fillGeom;
    float strokeWidth = 0.0f;
  };
  std::array<CachedSvgIcon, 32> svgIconCache;
  ComPtr<ID2D1StrokeStyle> roundStrokeStyle;

  void clearSvgCache() {
    for (auto& g : svgIconCache) {
      g.strokeGeom.Reset();
      g.fillGeom.Reset();
      g.strokeWidth = 0.0f;
    }
    roundStrokeStyle.Reset();
  }

  bool init() {
    if (initialized) return ok;
    initialized = true;
    HRESULT hrWic = CoCreateInstance(
        CLSID_WICImagingFactory, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&wicFactory));
    HRESULT hrD2d = D2D1CreateFactory(D2D1_FACTORY_TYPE_SINGLE_THREADED, d2dFactory.GetAddressOf());
    HRESULT hrDw = DWriteCreateFactory(
        DWRITE_FACTORY_TYPE_SHARED,
        __uuidof(IDWriteFactory),
        reinterpret_cast<IUnknown**>(dwriteFactory.GetAddressOf()));
    if (SUCCEEDED(hrWic) && SUCCEEDED(hrD2d) && SUCCEEDED(hrDw) && wicFactory && d2dFactory && dwriteFactory) {
      // Use DEFAULT rendering mode so small Microsoft YaHei UI glyphs retain pixel grid-fitting/hinting
      // instead of NATURAL_SYMMETRIC (which blurs/squashes 11-15px CJK horizontal strokes),
      // and zero enhancedContrast prevents stem thickening in grayscale layered overlays.
      dwriteFactory->CreateCustomRenderingParams(
          1.4f, 0.0f, 0.0f, DWRITE_PIXEL_GEOMETRY_FLAT,
          DWRITE_RENDERING_MODE_DEFAULT, &crispParams);
      // Zero enhancedContrast prevents grayscale stem thickening on light transparent-HUD text.
      dwriteFactory->CreateCustomRenderingParams(
          1.2f, 0.0f, 0.0f, DWRITE_PIXEL_GEOMETRY_FLAT,
          DWRITE_RENDERING_MODE_NATURAL_SYMMETRIC, &hudThinParams);
      dwriteFactory->CreateRenderingParams(&clearTypeParams);
      ok = true;
    }
    return ok;
  }

  void retain() {
    ++ownerRefs;
  }

  void release() {
    if (ownerRefs > 0 && --ownerRefs == 0) {
      clearSvgCache();
      clearTypeParams.Reset();
      hudThinParams.Reset();
      crispParams.Reset();
      dwriteFactory.Reset();
      d2dFactory.Reset();
      wicFactory.Reset();
      initialized = false;
      ok = false;
    }
  }
};

D2DContext& getD2D() {
  static D2DContext ctx;
  return ctx;
}

ComPtr<IDWriteTextFormat> createTextFormat(
    float pxSize,
    DWRITE_FONT_WEIGHT weight,
    bool uiSans = true,
    DWRITE_TEXT_ALIGNMENT hAlign = DWRITE_TEXT_ALIGNMENT_LEADING,
    DWRITE_PARAGRAPH_ALIGNMENT vAlign = DWRITE_PARAGRAPH_ALIGNMENT_CENTER,
    bool noWrap = true) {
  D2DContext& ctx = getD2D();
  if (!ctx.init()) return nullptr;
  std::wstring family = uiSans ? L"Microsoft YaHei UI" : L"Consolas";
  if (uiSans) {
    ComPtr<IDWriteFontCollection> sysFonts;
    UINT32 idx = 0;
    BOOL exists = FALSE;
    if (SUCCEEDED(ctx.dwriteFactory->GetSystemFontCollection(&sysFonts)) && sysFonts) {
      if (!ctx.preferredUiFont.empty() &&
          SUCCEEDED(sysFonts->FindFamilyName(ctx.preferredUiFont.c_str(), &idx, &exists)) &&
          exists) {
        family = ctx.preferredUiFont;
      } else if (FAILED(sysFonts->FindFamilyName(L"Microsoft YaHei UI", &idx, &exists)) || !exists) {
        family = L"Segoe UI";
      }
    } else if (!ctx.preferredUiFont.empty()) {
      family = ctx.preferredUiFont;
    } else {
      family = L"Segoe UI";
    }
  }
  ComPtr<IDWriteTextFormat> fmt;
  HRESULT hr = ctx.dwriteFactory->CreateTextFormat(
      family.c_str(),
      nullptr,
      weight,
      DWRITE_FONT_STYLE_NORMAL,
      DWRITE_FONT_STRETCH_NORMAL,
      pxSize,
      L"zh-CN",
      &fmt);
  if (FAILED(hr) || !fmt) {
    ctx.dwriteFactory->CreateTextFormat(
        L"Segoe UI",
        nullptr,
        weight,
        DWRITE_FONT_STYLE_NORMAL,
        DWRITE_FONT_STRETCH_NORMAL,
        pxSize,
        L"zh-CN",
        &fmt);
  }
  if (!fmt) return nullptr;
  fmt->SetTextAlignment(hAlign);
  fmt->SetParagraphAlignment(vAlign);
  if (noWrap) {
    fmt->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
    DWRITE_TRIMMING trim{DWRITE_TRIMMING_GRANULARITY_CHARACTER, 0, 0};
    ComPtr<IDWriteInlineObject> ellipsis;
    if (SUCCEEDED(ctx.dwriteFactory->CreateEllipsisTrimmingSign(fmt.Get(), &ellipsis)) && ellipsis) {
      fmt->SetTrimming(&trim, ellipsis.Get());
    }
  }
  return fmt;
}

int measureTextPxDWrite(const std::wstring& txt, IDWriteTextFormat* fmt) {
  if (!fmt || txt.empty()) return 0;
  D2DContext& ctx = getD2D();
  if (!ctx.init()) return 0;
  ComPtr<IDWriteTextLayout> layout;
  if (FAILED(ctx.dwriteFactory->CreateTextLayout(
          txt.c_str(), static_cast<UINT32>(txt.size()), fmt, 4096.0f, 512.0f, &layout)) || !layout) {
    return 0;
  }
  DWRITE_TEXT_METRICS tm{};
  if (FAILED(layout->GetMetrics(&tm))) return 0;
  return static_cast<int>(std::ceil(tm.widthIncludingTrailingWhitespace));
}

int measureWrappedTextHeightPxDWrite(const std::wstring& txt, IDWriteTextFormat* fmt, float maxWidth) {
  if (!fmt || txt.empty() || maxWidth <= 1.0f) return 0;
  D2DContext& ctx = getD2D();
  if (!ctx.init()) return 0;
  ComPtr<IDWriteTextLayout> layout;
  if (FAILED(ctx.dwriteFactory->CreateTextLayout(
          txt.c_str(), static_cast<UINT32>(txt.size()), fmt, maxWidth, 512.0f, &layout)) || !layout) {
    return 0;
  }
  DWRITE_TEXT_METRICS tm{};
  if (FAILED(layout->GetMetrics(&tm))) return 0;
  return static_cast<int>(std::ceil(tm.height));
}

ComPtr<IDWriteTextFormat> createNetHudTextFormat(int dpi) {
  // Align with Android TransparentNetworkHud (Monospace Regular/slim, ~1.30x line-height ratio).
  return createTextFormat(
      static_cast<float>(hud_fmt::scalePx96(13, dpi)),
      DWRITE_FONT_WEIGHT_NORMAL,
      /*uiSans=*/false);
}

void computeNetHudMetrics(int dpi, int& padX, int& padY, int& lineH) {
  padX = hud_fmt::scalePx96(3, dpi);
  padY = hud_fmt::scalePx96(2, dpi);
  lineH = hud_fmt::scalePx96(17, dpi);
}

void fillAndStrokeRoundedRect(
    ID2D1RenderTarget* rt,
    D2D1_RECT_F rc,
    float radius,
    D2D1_COLOR_F fill,
    D2D1_COLOR_F border,
    float borderWidth = 1.0f) {
  float w = rc.right - rc.left;
  float h = rc.bottom - rc.top;
  if (w <= 0.5f || h <= 0.5f) return;
  float rr = min(radius, min(w * 0.5f, h * 0.5f));

  if (fill.a > 0.001f) {
    ComPtr<ID2D1SolidColorBrush> br;
    if (SUCCEEDED(rt->CreateSolidColorBrush(fill, &br)) && br) {
      D2D1_ROUNDED_RECT rrc{rc, rr, rr};
      rt->FillRoundedRectangle(&rrc, br.Get());
    }
  }
  const bool sameOpaqueFillAndBorder = (fill.a >= 0.999f && border.a >= 0.999f &&
      std::fabs(fill.r - border.r) < 0.002f &&
      std::fabs(fill.g - border.g) < 0.002f &&
      std::fabs(fill.b - border.b) < 0.002f);
  if (border.a > 0.001f && borderWidth > 0.0f && !sameOpaqueFillAndBorder) {
    ComPtr<ID2D1SolidColorBrush> pen;
    if (SUCCEEDED(rt->CreateSolidColorBrush(border, &pen)) && pen) {
      float inset = borderWidth * 0.5f;
      D2D1_RECT_F brc{rc.left + inset, rc.top + inset, rc.right - inset, rc.bottom - inset};
      float brr = max(0.0f, rr - inset);
      D2D1_ROUNDED_RECT brrc{brc, brr, brr};
      rt->DrawRoundedRectangle(&brrc, pen.Get(), borderWidth);
    }
  }
}

void fillCircle(ID2D1RenderTarget* rt, float x, float y, float diameter, D2D1_COLOR_F fill) {
  float r = diameter * 0.5f;
  D2D1_ELLIPSE el{D2D1::Point2F(x + r, y + r), r, r};
  ComPtr<ID2D1SolidColorBrush> br;
  if (SUCCEEDED(rt->CreateSolidColorBrush(fill, &br)) && br) {
    rt->FillEllipse(&el, br.Get());
  }
}

void drawTextD2D(
    ID2D1RenderTarget* rt,
    const std::wstring& txt,
    D2D1_RECT_F rc,
    IDWriteTextFormat* fmt,
    D2D1_COLOR_F color) {
  if (!rt || !fmt || txt.empty()) return;
  ComPtr<ID2D1SolidColorBrush> br;
  if (SUCCEEDED(rt->CreateSolidColorBrush(color, &br)) && br) {
    D2D1_RECT_F snapped{
        std::floor(rc.left),
        std::floor(rc.top),
        std::ceil(rc.right),
        std::ceil(rc.bottom)};
    rt->DrawText(
        txt.c_str(),
        static_cast<UINT32>(txt.size()),
        fmt,
        snapped,
        br.Get(),
        D2D1_DRAW_TEXT_OPTIONS_CLIP);
  }
}

struct LayeredRenderSurface {
  ComPtr<IWICBitmap> wicBmp;
  ComPtr<ID2D1RenderTarget> rt;
  int width = 0;
  int height = 0;

  bool begin(int w, int h) {
    if (w <= 0 || h <= 0) return false;
    D2DContext& ctx = getD2D();
    if (!ctx.init()) return false;
    if (FAILED(ctx.wicFactory->CreateBitmap(
            static_cast<UINT>(w), static_cast<UINT>(h),
            GUID_WICPixelFormat32bppPBGRA, WICBitmapCacheOnLoad, &wicBmp)) || !wicBmp) {
      return false;
    }
    D2D1_RENDER_TARGET_PROPERTIES props = D2D1::RenderTargetProperties(
        D2D1_RENDER_TARGET_TYPE_DEFAULT,
        D2D1::PixelFormat(DXGI_FORMAT_B8G8R8A8_UNORM, D2D1_ALPHA_MODE_PREMULTIPLIED),
        96.0f, 96.0f);
    if (FAILED(ctx.d2dFactory->CreateWicBitmapRenderTarget(wicBmp.Get(), &props, &rt)) || !rt) {
      return false;
    }
    width = w;
    height = h;
    rt->SetAntialiasMode(D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
    rt->SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_GRAYSCALE);
    if (ctx.crispParams) {
      rt->SetTextRenderingParams(ctx.crispParams.Get());
    }
    rt->BeginDraw();
    rt->Clear(D2D1::ColorF(0, 0.0f));
    return true;
  }

  void commit(HWND hwnd, int winX, int winY, float alpha = 1.0f) {
    if (!hwnd || !rt || !wicBmp) return;
    if (FAILED(rt->EndDraw())) return;
    rt.Reset();

    WICRect lockRc{0, 0, width, height};
    ComPtr<IWICBitmapLock> lock;
    if (FAILED(wicBmp->Lock(&lockRc, WICBitmapLockRead, &lock)) || !lock) return;
    UINT stride = 0;
    UINT bufSize = 0;
    BYTE* src = nullptr;
    if (FAILED(lock->GetStride(&stride)) || FAILED(lock->GetDataPointer(&bufSize, &src)) || !src) return;

    BITMAPINFO bmi{};
    bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    bmi.bmiHeader.biWidth = width;
    bmi.bmiHeader.biHeight = -height;  // top-down
    bmi.bmiHeader.biPlanes = 1;
    bmi.bmiHeader.biBitCount = 32;
    bmi.bmiHeader.biCompression = BI_RGB;

    HDC screenDc = GetDC(nullptr);
    HDC memDc = CreateCompatibleDC(screenDc);
    void* bits = nullptr;
    HBITMAP hbm = CreateDIBSection(screenDc, &bmi, DIB_RGB_COLORS, &bits, nullptr, 0);
    if (hbm && bits) {
      const UINT dstStride = static_cast<UINT>(width) * 4U;
      auto* dst = static_cast<uint8_t*>(bits);
      if (stride == dstStride) {
        std::memcpy(dst, src, static_cast<size_t>(dstStride) * static_cast<size_t>(height));
      } else {
        for (int row = 0; row < height; ++row) {
          std::memcpy(dst + static_cast<size_t>(row) * dstStride,
                      src + static_cast<size_t>(row) * stride,
                      dstStride);
        }
      }
      HGDIOBJ old = SelectObject(memDc, hbm);
      POINT ptDst{winX, winY};
      SIZE szWnd{width, height};
      POINT ptSrc{0, 0};
      const BYTE constAlpha = static_cast<BYTE>(
          std::clamp(std::lround(static_cast<double>(alpha) * 255.0), 0L, 255L));
      BLENDFUNCTION bf{AC_SRC_OVER, 0, constAlpha, AC_SRC_ALPHA};
      UpdateLayeredWindow(hwnd, screenDc, &ptDst, &szWnd, memDc, &ptSrc, 0, &bf, ULW_ALPHA);
      SelectObject(memDc, old);
      DeleteObject(hbm);
    }
    DeleteDC(memDc);
    ReleaseDC(nullptr, screenDc);
  }

  bool commitToBuffer(std::vector<uint8_t>& outBgra) {
    outBgra.clear();
    if (!rt || !wicBmp || width <= 0 || height <= 0) return false;
    if (FAILED(rt->EndDraw())) return false;
    rt.Reset();

    WICRect lockRc{0, 0, width, height};
    ComPtr<IWICBitmapLock> lock;
    if (FAILED(wicBmp->Lock(&lockRc, WICBitmapLockRead, &lock)) || !lock) return false;
    UINT stride = 0;
    UINT bufSize = 0;
    BYTE* src = nullptr;
    if (FAILED(lock->GetStride(&stride)) || FAILED(lock->GetDataPointer(&bufSize, &src)) || !src) return false;

    const UINT dstStride = static_cast<UINT>(width) * 4U;
    outBgra.resize(static_cast<size_t>(dstStride) * static_cast<size_t>(height));
    if (stride == dstStride) {
      std::memcpy(outBgra.data(), src, outBgra.size());
    } else {
      for (int row = 0; row < height; ++row) {
        std::memcpy(outBgra.data() + static_cast<size_t>(row) * dstStride,
                    src + static_cast<size_t>(row) * stride,
                    dstStride);
      }
    }
    return true;
  }
};

std::string queryActiveWindowsNetworkLabel() {
  ULONG bufLen = 16 * 1024;
  std::vector<uint8_t> buf(bufLen);
  auto* addrs = reinterpret_cast<IP_ADAPTER_ADDRESSES*>(buf.data());
  ULONG ret = GetAdaptersAddresses(
      AF_UNSPEC,
      GAA_FLAG_SKIP_ANYCAST | GAA_FLAG_SKIP_MULTICAST | GAA_FLAG_SKIP_DNS_SERVER | GAA_FLAG_INCLUDE_GATEWAYS,
      nullptr,
      addrs,
      &bufLen);
  if (ret == ERROR_BUFFER_OVERFLOW) {
    buf.resize(bufLen);
    addrs = reinterpret_cast<IP_ADAPTER_ADDRESSES*>(buf.data());
    ret = GetAdaptersAddresses(
        AF_UNSPEC,
        GAA_FLAG_SKIP_ANYCAST | GAA_FLAG_SKIP_MULTICAST | GAA_FLAG_SKIP_DNS_SERVER | GAA_FLAG_INCLUDE_GATEWAYS,
        nullptr,
        addrs,
        &bufLen);
  }
  if (ret != NO_ERROR) return "Network";

  bool anyUp = false;
  bool hasWifi = false;
  bool hasEth = false;
  for (auto* p = addrs; p != nullptr; p = p->Next) {
    if (p->IfType == IF_TYPE_SOFTWARE_LOOPBACK || p->IfType == IF_TYPE_TUNNEL) continue;
    if (p->OperStatus != IfOperStatusUp) continue;
    anyUp = true;
    const bool hasGw = (p->FirstGatewayAddress != nullptr);
    if (p->IfType == IF_TYPE_IEEE80211) {
      if (hasGw) return "Wi-Fi";
      hasWifi = true;
    } else if (p->IfType == IF_TYPE_ETHERNET_CSMACD) {
      if (hasGw) return "Ethernet";
      hasEth = true;
    }
  }
  if (hasWifi) return "Wi-Fi";
  if (hasEth) return "Ethernet";
  return anyUp ? "Network" : "Offline";
}

D2D1_RECT_F rectToD2D(const RECT& r, float dy = 0.0f) {
  return D2D1::RectF(
      static_cast<float>(r.left),
      static_cast<float>(r.top) + dy,
      static_cast<float>(r.right),
      static_cast<float>(r.bottom) + dy);
}

enum HeroIconId {
  kIconNone = 0,
  kIconPower = 1,
  kIconFullscreen = 2,
  kIconAudioOn = 3,
  kIconAudioOff = 4,
  kIconRefresh = 5,
  kIconReconnect = 6,
  kIconKey = 7,
  kIconControlPanel = 8,
  kIconNavDisplay = 9,
  kIconNavInput = 10,
  kIconNavSecurity = 11,
  kIconNavNetwork = 12,
  kIconNavFiles = 13,
  kIconNavMore = 14,
  kIconPip = 15,
  kIconRotateScreen = 16,
  kIconViewOnly = 17,
  kIconAndroidNavRecents = 18,
  kIconAndroidNavHome = 19,
  kIconAndroidNavBack = 20,
  kIconNavP2P = 21,
  kIconNavAudio = 22,
  kIconMicOn = 23,
  kIconMicOff = 24,
};

constexpr UINT_PTR kTimerFloatingAutoHide = 41;
constexpr UINT_PTR kTimerFloatingAnim = 42;
constexpr UINT_PTR kTimerPanelAnim = 43;
constexpr UINT_PTR kTimerHeroLongPress = 44;
constexpr UINT_PTR kTimerHeroAutoScroll = 45;
constexpr UINT_PTR kTimerMicLevel = 46;
constexpr UINT_PTR kTimerWaitSpinner = 47;
constexpr UINT_PTR kTimerToastAnim = 48;

bool parseSvgNumber(const char*& p, float& out) {
  while (*p && (std::isspace(static_cast<unsigned char>(*p)) || *p == ',')) {
    ++p;
  }
  if (!*p) return false;
  char* endPtr = nullptr;
  float v = std::strtof(p, &endPtr);
  if (endPtr == p) return false;
  p = endPtr;
  out = v;
  return true;
}

bool parseSvgArcFlag(const char*& p, bool& out) {
  while (*p && (std::isspace(static_cast<unsigned char>(*p)) || *p == ',')) {
    ++p;
  }
  if (*p != '0' && *p != '1') return false;
  out = (*p == '1');
  ++p;
  return true;
}

bool appendSvgPathToSink(const char* d, ID2D1GeometrySink* sink) {
  if (!d || !sink) return false;
  const char* p = d;
  char cmd = 0;
  char prevCmd = 0;
  float cx = 0.0f, cy = 0.0f;
  float sx = 0.0f, sy = 0.0f;
  float prevCp2x = 0.0f, prevCp2y = 0.0f;
  bool figureOpen = false;

  auto closeOpenFigure = [&](D2D1_FIGURE_END endType) {
    if (figureOpen) {
      sink->EndFigure(endType);
      figureOpen = false;
    }
  };

  while (*p) {
    while (*p && (std::isspace(static_cast<unsigned char>(*p)) || *p == ',')) {
      ++p;
    }
    if (!*p) break;

    if (std::isalpha(static_cast<unsigned char>(*p))) {
      cmd = *p++;
    } else {
      if (cmd == 'M') cmd = 'L';
      else if (cmd == 'm') cmd = 'l';
    }

    if (cmd == 'Z' || cmd == 'z') {
      closeOpenFigure(D2D1_FIGURE_END_CLOSED);
      cx = sx;
      cy = sy;
      prevCp2x = cx;
      prevCp2y = cy;
      prevCmd = cmd;
      continue;
    }

    switch (cmd) {
      case 'M':
      case 'm': {
        float x = 0.0f, y = 0.0f;
        if (!parseSvgNumber(p, x) || !parseSvgNumber(p, y)) return false;
        closeOpenFigure(D2D1_FIGURE_END_OPEN);
        if (cmd == 'm') {
          x += cx;
          y += cy;
        }
        cx = sx = x;
        cy = sy = y;
        sink->BeginFigure(D2D1::Point2F(cx, cy), D2D1_FIGURE_BEGIN_FILLED);
        figureOpen = true;
        break;
      }
      case 'L':
      case 'l': {
        float x = 0.0f, y = 0.0f;
        if (!parseSvgNumber(p, x) || !parseSvgNumber(p, y)) return false;
        if (!figureOpen) return false;
        if (cmd == 'l') {
          x += cx;
          y += cy;
        }
        cx = x;
        cy = y;
        sink->AddLine(D2D1::Point2F(cx, cy));
        break;
      }
      case 'H':
      case 'h': {
        float x = 0.0f;
        if (!parseSvgNumber(p, x) || !figureOpen) return false;
        cx = (cmd == 'h') ? (cx + x) : x;
        sink->AddLine(D2D1::Point2F(cx, cy));
        break;
      }
      case 'V':
      case 'v': {
        float y = 0.0f;
        if (!parseSvgNumber(p, y) || !figureOpen) return false;
        cy = (cmd == 'v') ? (cy + y) : y;
        sink->AddLine(D2D1::Point2F(cx, cy));
        break;
      }
      case 'C':
      case 'c': {
        float x1 = 0.0f, y1 = 0.0f, x2 = 0.0f, y2 = 0.0f, x = 0.0f, y = 0.0f;
        if (!parseSvgNumber(p, x1) || !parseSvgNumber(p, y1) ||
            !parseSvgNumber(p, x2) || !parseSvgNumber(p, y2) ||
            !parseSvgNumber(p, x) || !parseSvgNumber(p, y) || !figureOpen) {
          return false;
        }
        if (cmd == 'c') {
          x1 += cx; y1 += cy;
          x2 += cx; y2 += cy;
          x += cx; y += cy;
        }
        sink->AddBezier(D2D1::BezierSegment(
            D2D1::Point2F(x1, y1), D2D1::Point2F(x2, y2), D2D1::Point2F(x, y)));
        prevCp2x = x2;
        prevCp2y = y2;
        cx = x;
        cy = y;
        break;
      }
      case 'S':
      case 's': {
        float x2 = 0.0f, y2 = 0.0f, x = 0.0f, y = 0.0f;
        if (!parseSvgNumber(p, x2) || !parseSvgNumber(p, y2) ||
            !parseSvgNumber(p, x) || !parseSvgNumber(p, y) || !figureOpen) {
          return false;
        }
        float x1 = cx;
        float y1 = cy;
        if (prevCmd == 'C' || prevCmd == 'c' || prevCmd == 'S' || prevCmd == 's') {
          x1 = 2.0f * cx - prevCp2x;
          y1 = 2.0f * cy - prevCp2y;
        }
        if (cmd == 's') {
          x2 += cx; y2 += cy;
          x += cx; y += cy;
        }
        sink->AddBezier(D2D1::BezierSegment(
            D2D1::Point2F(x1, y1), D2D1::Point2F(x2, y2), D2D1::Point2F(x, y)));
        prevCp2x = x2;
        prevCp2y = y2;
        cx = x;
        cy = y;
        break;
      }
      case 'A':
      case 'a': {
        float rx = 0.0f, ry = 0.0f, rot = 0.0f, x = 0.0f, y = 0.0f;
        bool largeArc = false, sweep = false;
        if (!parseSvgNumber(p, rx) || !parseSvgNumber(p, ry) ||
            !parseSvgNumber(p, rot) || !parseSvgArcFlag(p, largeArc) ||
            !parseSvgArcFlag(p, sweep) || !parseSvgNumber(p, x) ||
            !parseSvgNumber(p, y) || !figureOpen) {
          return false;
        }
        if (cmd == 'a') {
          x += cx;
          y += cy;
        }
        if (rx > 0.0f && ry > 0.0f) {
          D2D1_ARC_SEGMENT arc{};
          arc.point = D2D1::Point2F(x, y);
          arc.size = D2D1::SizeF(std::fabs(rx), std::fabs(ry));
          arc.rotationAngle = rot;
          arc.sweepDirection = sweep ? D2D1_SWEEP_DIRECTION_CLOCKWISE : D2D1_SWEEP_DIRECTION_COUNTER_CLOCKWISE;
          arc.arcSize = largeArc ? D2D1_ARC_SIZE_LARGE : D2D1_ARC_SIZE_SMALL;
          sink->AddArc(arc);
        } else {
          sink->AddLine(D2D1::Point2F(x, y));
        }
        cx = x;
        cy = y;
        break;
      }
      default:
        return false;
    }
    prevCmd = cmd;
  }

  closeOpenFigure(D2D1_FIGURE_END_OPEN);
  return true;
}

ComPtr<ID2D1PathGeometry> buildCachedSvgGeometry(const char* const* paths, size_t count) {
  if (!paths || count == 0) return nullptr;
  D2DContext& ctx = getD2D();
  if (!ctx.init() || !ctx.d2dFactory) return nullptr;
  ComPtr<ID2D1PathGeometry> geom;
  if (FAILED(ctx.d2dFactory->CreatePathGeometry(&geom)) || !geom) return nullptr;
  ComPtr<ID2D1GeometrySink> sink;
  if (FAILED(geom->Open(&sink)) || !sink) return nullptr;
  sink->SetFillMode(D2D1_FILL_MODE_WINDING);
  for (size_t i = 0; i < count; ++i) {
    if (!appendSvgPathToSink(paths[i], sink.Get())) {
      sink->Close();
      return nullptr;
    }
  }
  if (FAILED(sink->Close())) return nullptr;
  return geom;
}

const D2DContext::CachedSvgIcon* resolveHeroSvgIcon(int iconId) {
  D2DContext& ctx = getD2D();
  if (iconId <= 0 || static_cast<size_t>(iconId) >= ctx.svgIconCache.size()) return nullptr;
  const SvgStrokeIconSpec* spec = nullptr;
  switch (iconId) {
    case kIconPower: spec = &kSvgIconPower; break;
    case kIconFullscreen: spec = &kSvgIconFullscreen; break;
    case kIconAudioOn: spec = &kSvgIconAudioOn; break;
    case kIconAudioOff: spec = &kSvgIconAudioOff; break;
    case kIconRefresh:
    case kIconReconnect: spec = &kSvgIconRefresh; break;
    case kIconKey: spec = &kSvgIconKeyboard; break;
    case kIconControlPanel: spec = &kSvgIconControlPanel; break;
    case kIconNavDisplay: spec = &kSvgIconNavDisplay; break;
    case kIconNavInput: spec = &kSvgIconNavInput; break;
    case kIconNavSecurity: spec = &kSvgIconNavSecurity; break;
    case kIconNavNetwork: spec = &kSvgIconNavNetwork; break;
    case kIconNavFiles: spec = &kSvgIconNavFiles; break;
    case kIconNavP2P: spec = &kSvgIconNavP2P; break;
    case kIconNavAudio: spec = &kSvgIconNavAudio; break;
    case kIconMicOn: spec = &kSvgIconMicOn; break;
    case kIconMicOff: spec = &kSvgIconMicOff; break;
    case kIconNavMore: spec = &kSvgIconNavMore; break;
    case kIconPip: spec = &kSvgIconPip; break;
    case kIconRotateScreen: spec = &kSvgIconRotateScreen; break;
    case kIconViewOnly: spec = &kSvgIconViewOnly; break;
    case kIconAndroidNavRecents: spec = &kSvgIconAndroidNavRecents; break;
    case kIconAndroidNavHome: spec = &kSvgIconAndroidNavHome; break;
    case kIconAndroidNavBack: spec = &kSvgIconAndroidNavBack; break;
    default: return nullptr;
  }
  auto& cached = ctx.svgIconCache[static_cast<size_t>(iconId)];
  if (!cached.strokeGeom && spec->strokeCount > 0) {
    cached.strokeGeom = buildCachedSvgGeometry(spec->strokePaths, spec->strokeCount);
    cached.fillGeom = buildCachedSvgGeometry(spec->fillPaths, spec->fillCount);
    cached.strokeWidth = spec->strokeWidth;
  }
  if (!ctx.roundStrokeStyle && ctx.d2dFactory) {
    D2D1_STROKE_STYLE_PROPERTIES props{};
    props.startCap = D2D1_CAP_STYLE_ROUND;
    props.endCap = D2D1_CAP_STYLE_ROUND;
    props.lineJoin = D2D1_LINE_JOIN_ROUND;
    ctx.d2dFactory->CreateStrokeStyle(props, nullptr, 0, &ctx.roundStrokeStyle);
  }
  return cached.strokeGeom ? &cached : nullptr;
}

void drawHeroIcon(ID2D1RenderTarget* rt, int iconId, float cx, float cy, float size, D2D1_COLOR_F color) {
  if (!rt || iconId == kIconNone || size <= 1.0f) return;
  ComPtr<ID2D1SolidColorBrush> br;
  if (FAILED(rt->CreateSolidColorBrush(color, &br)) || !br) return;

  const D2DContext::CachedSvgIcon* icon = resolveHeroSvgIcon(iconId);
  if (!icon) return;

  const float s = size / 1024.0f;
  // Subtle optical floor keeps 15px nav-row strokes legible without thickening 20-24px icons.
  const float minGridStroke = (1.18f / size) * 1024.0f;
  const float drawStrokeW = max(icon->strokeWidth, minGridStroke);

  D2D1::Matrix3x2F oldXf{};
  rt->GetTransform(&oldXf);
  rt->SetTransform(
      D2D1::Matrix3x2F::Translation(-512.0f, -512.0f) *
      D2D1::Matrix3x2F::Scale(s, s) *
      D2D1::Matrix3x2F::Translation(cx, cy) *
      oldXf);
  rt->DrawGeometry(icon->strokeGeom.Get(), br.Get(), drawStrokeW, getD2D().roundStrokeStyle.Get());
  if (icon->fillGeom) {
    rt->FillGeometry(icon->fillGeom.Get(), br.Get());
  }
  rt->SetTransform(oldXf);
}

void drawChevron(ID2D1RenderTarget* rt, float cx, float cy, float size, bool down, D2D1_COLOR_F color) {
  if (!rt) return;
  ComPtr<ID2D1SolidColorBrush> br;
  if (FAILED(rt->CreateSolidColorBrush(color, &br)) || !br) return;
  D2DContext& ctx = getD2D();
  if (!ctx.roundStrokeStyle && ctx.d2dFactory) {
    D2D1_STROKE_STYLE_PROPERTIES props{};
    props.startCap = D2D1_CAP_STYLE_ROUND;
    props.endCap = D2D1_CAP_STYLE_ROUND;
    props.lineJoin = D2D1_LINE_JOIN_ROUND;
    ctx.d2dFactory->CreateStrokeStyle(props, nullptr, 0, &ctx.roundStrokeStyle);
  }
  float stroke = max(1.3f, size * 0.14f);
  float half = size * 0.36f;
  if (down) {
    rt->DrawLine({cx - half * 1.15f, cy - half * 0.45f}, {cx, cy + half * 0.55f}, br.Get(), stroke, ctx.roundStrokeStyle.Get());
    rt->DrawLine({cx, cy + half * 0.55f}, {cx + half * 1.15f, cy - half * 0.45f}, br.Get(), stroke, ctx.roundStrokeStyle.Get());
  } else {
    rt->DrawLine({cx - half * 0.45f, cy - half * 1.15f}, {cx + half * 0.55f, cy}, br.Get(), stroke, ctx.roundStrokeStyle.Get());
    rt->DrawLine({cx + half * 0.55f, cy}, {cx - half * 0.45f, cy + half * 1.15f}, br.Get(), stroke, ctx.roundStrokeStyle.Get());
  }
}

void drawSideChevron(ID2D1RenderTarget* rt, float cx, float cy, float size, bool pointingRight, D2D1_COLOR_F color) {
  if (!rt) return;
  ComPtr<ID2D1SolidColorBrush> br;
  if (FAILED(rt->CreateSolidColorBrush(color, &br)) || !br) return;
  ComPtr<ID2D1StrokeStyle> roundStyle;
  if (getD2D().d2dFactory) {
    D2D1_STROKE_STYLE_PROPERTIES props{};
    props.startCap = D2D1_CAP_STYLE_ROUND;
    props.endCap = D2D1_CAP_STYLE_ROUND;
    props.lineJoin = D2D1_LINE_JOIN_ROUND;
    getD2D().d2dFactory->CreateStrokeStyle(props, nullptr, 0, &roundStyle);
  }
  const float stroke = max(1.5f, size * 0.16f);
  const float dx = size * 0.26f;
  const float dy = size * 0.44f;
  const float dir = pointingRight ? 1.0f : -1.0f;
  rt->DrawLine({cx - dir * dx, cy - dy}, {cx + dir * dx, cy}, br.Get(), stroke, roundStyle.Get());
  rt->DrawLine({cx + dir * dx, cy}, {cx - dir * dx, cy + dy}, br.Get(), stroke, roundStyle.Get());
}

void queryMonitorDockAllowance(const MONITORINFO& mi, bool& allowLeft, bool& allowRight) {
  struct Probe {
    RECT cur{};
    bool hasLeft = false;
    bool hasRight = false;
  } probe{mi.rcMonitor};
  EnumDisplayMonitors(
      nullptr, nullptr,
      [](HMONITOR, HDC, LPRECT lprc, LPARAM dwData) -> BOOL {
        auto* p = reinterpret_cast<Probe*>(dwData);
        if (!lprc) return TRUE;
        if (EqualRect(lprc, &p->cur)) return TRUE;
        const LONG overlapY = min(p->cur.bottom, lprc->bottom) - max(p->cur.top, lprc->top);
        if (overlapY <= 8) return TRUE;
        if (std::abs(lprc->right - p->cur.left) <= 8) p->hasLeft = true;
        if (std::abs(lprc->left - p->cur.right) <= 8) p->hasRight = true;
        return TRUE;
      },
      reinterpret_cast<LPARAM>(&probe));
  allowLeft = !probe.hasLeft;
  allowRight = !probe.hasRight;
}

}  // namespace

HudOverlay::~HudOverlay() {
  destroy();
}

bool HudOverlay::ensureD2DResources() {
  return getD2D().init();
}

int HudOverlay::currentDpi() const {
  static auto pGetDpi = reinterpret_cast<GetDpiForWindowFn>(
      GetProcAddress(GetModuleHandleW(L"user32.dll"), "GetDpiForWindow"));
  if (pGetDpi && ownerHwnd_) {
    UINT d = pGetDpi(ownerHwnd_);
    if (d >= 96) return static_cast<int>(d);
  }
  return 96;
}

int64_t HudOverlay::currentElapsedSeconds() const {
  if (telemetry_.startedAtMs > 0) {
    auto nowMs = std::chrono::duration_cast<std::chrono::milliseconds>(
                     std::chrono::system_clock::now().time_since_epoch())
                     .count();
    if (nowMs >= telemetry_.startedAtMs) {
      return (nowMs - telemetry_.startedAtMs) / 1000;
    }
  }
  if (fallbackStartTick_ == 0) return 0;
  ULONGLONG nowTick = GetTickCount64();
  return nowTick >= fallbackStartTick_ ? static_cast<int64_t>((nowTick - fallbackStartTick_) / 1000ULL) : 0;
}

void HudOverlay::refreshNetworkLabelIfNeeded() {
  ULONGLONG now = GetTickCount64();
  if (lastNetCheckTick_ == 0 || now - lastNetCheckTick_ >= 5000ULL) {
    lastNetCheckTick_ = now;
    networkLabel_ = queryActiveWindowsNetworkLabel();
  }
}

bool HudOverlay::create(HWND ownerHwnd, HINSTANCE hInst, HudCallbacks callbacks) {
  if (!d2dRetained_) {
    getD2D().retain();
    d2dRetained_ = true;
  }
  ensureD2DResources();
  ownerHwnd_ = ownerHwnd;
  hInst_ = hInst;
  callbacks_ = std::move(callbacks);
  capsuleFraction_ = loadHudCapsuleFraction(0.5f);
  fallbackStartTick_ = GetTickCount64();
  refreshNetworkLabelIfNeeded();

  WNDCLASSEXW wcNet{};
  wcNet.cbSize = sizeof(wcNet);
  wcNet.lpfnWndProc = netHudWndProc;
  wcNet.hInstance = hInst_;
  wcNet.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wcNet.lpszClassName = L"LDQViewerNetHud";
  RegisterClassExW(&wcNet);

  WNDCLASSEXW wcIme{};
  wcIme.cbSize = sizeof(wcIme);
  wcIme.lpfnWndProc = imePillWndProc;
  wcIme.hInstance = hInst_;
  wcIme.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wcIme.lpszClassName = L"LDQViewerImePill";
  RegisterClassExW(&wcIme);

  WNDCLASSEXW wcCap{};
  wcCap.cbSize = sizeof(wcCap);
  wcCap.lpfnWndProc = capsuleWndProc;
  wcCap.hInstance = hInst_;
  wcCap.hCursor = LoadCursorW(nullptr, IDC_HAND);
  wcCap.lpszClassName = L"LDQViewerCapsule";
  RegisterClassExW(&wcCap);

  WNDCLASSEXW wcImeSwitch{};
  wcImeSwitch.cbSize = sizeof(wcImeSwitch);
  wcImeSwitch.lpfnWndProc = imeSwitchWndProc;
  wcImeSwitch.hInstance = hInst_;
  wcImeSwitch.hCursor = LoadCursorW(nullptr, IDC_HAND);
  wcImeSwitch.lpszClassName = L"LDQViewerImeSwitch";
  RegisterClassExW(&wcImeSwitch);

  WNDCLASSEXW wcMicFloat{};
  wcMicFloat.cbSize = sizeof(wcMicFloat);
  wcMicFloat.lpfnWndProc = micFloatingWndProc;
  wcMicFloat.hInstance = hInst_;
  wcMicFloat.hCursor = LoadCursorW(nullptr, IDC_HAND);
  wcMicFloat.lpszClassName = L"LDQViewerMicFloating";
  RegisterClassExW(&wcMicFloat);

  WNDCLASSEXW wcPanel{};
  wcPanel.cbSize = sizeof(wcPanel);
  wcPanel.lpfnWndProc = panelWndProc;
  wcPanel.hInstance = hInst_;
  wcPanel.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wcPanel.lpszClassName = L"LDQViewerHudPanel";
  RegisterClassExW(&wcPanel);

  WNDCLASSEXW wcWait{};
  wcWait.cbSize = sizeof(wcWait);
  wcWait.lpfnWndProc = waitWndProc;
  wcWait.hInstance = hInst_;
  wcWait.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wcWait.lpszClassName = L"LDQViewerWaitModal";
  RegisterClassExW(&wcWait);

  WNDCLASSEXW wcToast{};
  wcToast.cbSize = sizeof(wcToast);
  wcToast.lpfnWndProc = toastWndProc;
  wcToast.hInstance = hInst_;
  wcToast.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wcToast.lpszClassName = L"LDQViewerToast";
  RegisterClassExW(&wcToast);

  WNDCLASSEXW wcFloat{};
  wcFloat.cbSize = sizeof(wcFloat);
  wcFloat.style = CS_DBLCLKS;
  wcFloat.lpfnWndProc = floatingWndProc;
  wcFloat.hInstance = hInst_;
  wcFloat.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wcFloat.lpszClassName = L"LDQViewerFloatingOverlay";
  RegisterClassExW(&wcFloat);

  netHudHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW | WS_EX_TRANSPARENT,
      L"LDQViewerNetHud",
      L"",
      WS_POPUP,
      0, 0, 180, 190,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!netHudHwnd_) return false;

  imePillHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW | WS_EX_TRANSPARENT,
      L"LDQViewerImePill",
      L"",
      WS_POPUP,
      0, 0, 120, 32,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!imePillHwnd_) return false;

  capsuleHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW,
      L"LDQViewerCapsule",
      L"",
      WS_POPUP,
      0, 0, 80, 32,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!capsuleHwnd_) return false;

  imeSwitchHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW,
      L"LDQViewerImeSwitch",
      L"",
      WS_POPUP,
      0, 0, 40, 40,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!imeSwitchHwnd_) return false;

  micFloatingHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW,
      L"LDQViewerMicFloating",
      L"",
      WS_POPUP,
      0, 0, 40, 40,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!micFloatingHwnd_) return false;

  panelHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_TOOLWINDOW,
      L"LDQViewerHudPanel",
      L"",
      WS_POPUP,
      0, 0, 580, 540,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!panelHwnd_) return false;

  waitHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE,
      L"LDQViewerWaitModal",
      L"",
      WS_POPUP,
      0, 0, 400, 214,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!waitHwnd_) return false;

  toastHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW | WS_EX_TRANSPARENT,
      L"LDQViewerToast",
      L"",
      WS_POPUP,
      0, 0, 220, 44,
      ownerHwnd_,
      nullptr,
      hInst_,
      this);
  if (!toastHwnd_) return false;

  floatingOverlayHwnd_ = CreateWindowExW(
      WS_EX_LAYERED | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE | WS_EX_TOPMOST,
      L"LDQViewerFloatingOverlay",
      L"",
      WS_POPUP,
      0, 0, 360, 220,
      nullptr,
      nullptr,
      hInst_,
      this);
  if (!floatingOverlayHwnd_) return false;

  rebuildLayouts(currentDpi());
  reposition();
  syncVisibility();
  return true;
}

void HudOverlay::destroy() {
  if (floatingOverlayHwnd_) {
    KillTimer(floatingOverlayHwnd_, kTimerFloatingAutoHide);
    KillTimer(floatingOverlayHwnd_, kTimerFloatingAnim);
    DestroyWindow(floatingOverlayHwnd_);
    floatingOverlayHwnd_ = nullptr;
  }
  if (toastHwnd_) {
    KillTimer(toastHwnd_, kTimerToastAnim);
    toastTimerActive_ = false;
    toastActive_ = false;
    toastAlpha_ = 0.0f;
    toastText_.clear();
    DestroyWindow(toastHwnd_);
    toastHwnd_ = nullptr;
  }
  if (waitHwnd_) {
    KillTimer(waitHwnd_, kTimerWaitSpinner);
    waitSpinnerTimerActive_ = false;
    DestroyWindow(waitHwnd_);
    waitHwnd_ = nullptr;
  }
  if (panelHwnd_) {
    KillTimer(panelHwnd_, kTimerPanelAnim);
    KillTimer(panelHwnd_, kTimerHeroLongPress);
    KillTimer(panelHwnd_, kTimerHeroAutoScroll);
    DestroyWindow(panelHwnd_);
    panelHwnd_ = nullptr;
  }
  clearBottomNavSurface(false);
  if (micFloatingHwnd_) {
    KillTimer(micFloatingHwnd_, kTimerMicLevel);
    micLevelTimerActive_ = false;
    DestroyWindow(micFloatingHwnd_);
    micFloatingHwnd_ = nullptr;
  }
  if (imeSwitchHwnd_) {
    DestroyWindow(imeSwitchHwnd_);
    imeSwitchHwnd_ = nullptr;
  }
  if (capsuleHwnd_) {
    DestroyWindow(capsuleHwnd_);
    capsuleHwnd_ = nullptr;
  }
  if (imePillHwnd_) {
    DestroyWindow(imePillHwnd_);
    imePillHwnd_ = nullptr;
  }
  imeCompText_.clear();
  if (netHudHwnd_) {
    DestroyWindow(netHudHwnd_);
    netHudHwnd_ = nullptr;
  }
  if (d2dRetained_) {
    d2dRetained_ = false;
    getD2D().release();
  }
}

void HudOverlay::syncVisibility() {
  const bool waitActive = isWaitModalVisible() && !panelOpen_;
  if (waitActive && isFloating_ && floatingDockEdge_ != stream::FloatingDockEdge::NONE) {
    popOutFloatingFromDock();
  }
  const bool ownerShown = ownerHwnd_ && ownerVisible_ && IsWindowVisible(ownerHwnd_) && !IsIconic(ownerHwnd_);
  if (!ownerShown) {
    stopPanelDockAnimation();
    if (netHudHwnd_) ShowWindow(netHudHwnd_, SW_HIDE);
    if (imePillHwnd_) ShowWindow(imePillHwnd_, SW_HIDE);
    if (capsuleHwnd_) ShowWindow(capsuleHwnd_, SW_HIDE);
    if (imeSwitchHwnd_) ShowWindow(imeSwitchHwnd_, SW_HIDE);
    if (micFloatingHwnd_) ShowWindow(micFloatingHwnd_, SW_HIDE);
    syncMicLevelTimer();
    clearBottomNavSurface(true);
    if (floatingOverlayHwnd_) ShowWindow(floatingOverlayHwnd_, SW_HIDE);
    if (panelHwnd_ && !panelOpen_) ShowWindow(panelHwnd_, SW_HIDE);
    if (waitHwnd_) ShowWindow(waitHwnd_, SW_HIDE);
    if (toastHwnd_) ShowWindow(toastHwnd_, SW_HIDE);
    syncWaitSpinnerTimer();
    syncZOrder(true);
    return;
  }
  const bool showNet = !isFloating_ && showStatsHud_ && isConnected_ && !waitActive;
  if (netHudHwnd_) {
    ShowWindow(netHudHwnd_, showNet ? SW_SHOWNOACTIVATE : SW_HIDE);
  }
  if (capsuleHwnd_) {
    ShowWindow(capsuleHwnd_, (panelOpen_ || isFloating_) ? SW_HIDE : SW_SHOWNOACTIVATE);
  }
  if (imeSwitchHwnd_) {
    ShowWindow(imeSwitchHwnd_, shouldShowImeSwitchButton() ? SW_SHOWNOACTIVATE : SW_HIDE);
  }
  if (micFloatingHwnd_) {
    ShowWindow(micFloatingHwnd_, shouldShowMicFloatingButton() ? SW_SHOWNOACTIVATE : SW_HIDE);
  }
  syncMicLevelTimer();
  syncBottomNavSurface(true);
  if (imePillHwnd_) {
    const bool showIme = !imeCompText_.empty() && !panelOpen_ && !isFloating_ && !waitActive;
    ShowWindow(imePillHwnd_, showIme ? SW_SHOWNOACTIVATE : SW_HIDE);
  }
  if (floatingOverlayHwnd_) {
    ShowWindow(floatingOverlayHwnd_, (isFloating_ && !panelOpen_ && !waitActive) ? SW_SHOWNOACTIVATE : SW_HIDE);
  }
  if (panelHwnd_ && !panelOpen_ && !(panelAnimActive_ && panelAnimClosing_)) {
    ShowWindow(panelHwnd_, SW_HIDE);
  }
  if (waitHwnd_) {
    ShowWindow(waitHwnd_, waitActive ? SW_SHOWNOACTIVATE : SW_HIDE);
  }
  syncWaitSpinnerTimer();
  if (toastHwnd_) {
    const bool showToastNow = toastActive_ && !toastText_.empty() && toastAlpha_ > 0.004f && !isFloating_;
    ShowWindow(toastHwnd_, showToastNow ? SW_SHOWNOACTIVATE : SW_HIDE);
  }
  syncZOrder(true);
}

void HudOverlay::syncZOrder(bool force) {
  if (!ownerHwnd_) return;

  auto isOverlayHwnd = [&](HWND h) -> bool {
    return h && (h == netHudHwnd_ || h == imePillHwnd_ || h == capsuleHwnd_ || h == imeSwitchHwnd_ || h == micFloatingHwnd_ || h == panelHwnd_ || h == waitHwnd_ || h == toastHwnd_ || h == floatingOverlayHwnd_);
  };
  auto isTopmost = [](HWND h) -> bool {
    return h && (GetWindowLongW(h, GWL_EXSTYLE) & WS_EX_TOPMOST) != 0;
  };
  auto isWindowAbove = [](HWND topCandidate, HWND lowerHwnd) -> bool {
    if (!topCandidate || !lowerHwnd || topCandidate == lowerHwnd) return false;
    for (HWND cur = GetWindow(lowerHwnd, GW_HWNDPREV); cur != nullptr; cur = GetWindow(cur, GW_HWNDPREV)) {
      if (cur == topCandidate) return true;
    }
    return false;
  };
  auto findVisibleNonTopmostAboveOwner = [&]() -> HWND {
    for (HWND cur = GetWindow(ownerHwnd_, GW_HWNDPREV); cur != nullptr; cur = GetWindow(cur, GW_HWNDPREV)) {
      if (isOverlayHwnd(cur)) continue;
      if (!IsWindowVisible(cur) || isTopmost(cur)) continue;
      return cur;
    }
    return nullptr;
  };

  auto isViewerForeground = [&]() -> bool {
    if (!ownerVisible_ || !IsWindowVisible(ownerHwnd_) || IsIconic(ownerHwnd_)) {
      return false;
    }
    HWND fg = GetForegroundWindow();
    if (!fg) return false;
    if (fg == ownerHwnd_ || isOverlayHwnd(fg) || IsChild(ownerHwnd_, fg)) {
      return true;
    }
    DWORD fgPid = 0;
    GetWindowThreadProcessId(fg, &fgPid);
    return fgPid != 0 && fgPid == GetCurrentProcessId();
  };

  const bool wantTopmost = isFloating_ || isViewerForeground();
  const HWND aboveNonTop = wantTopmost ? nullptr : findVisibleNonTopmostAboveOwner();

  const bool waitActive = isWaitModalVisible() && !panelOpen_;
  if (!force && topmostApplied_ == wantTopmost) {
    bool healthy = true;
    HWND overlays[9] = {
        (netHudHwnd_ && IsWindowVisible(netHudHwnd_)) ? netHudHwnd_ : nullptr,
        (imePillHwnd_ && IsWindowVisible(imePillHwnd_)) ? imePillHwnd_ : nullptr,
        (capsuleHwnd_ && IsWindowVisible(capsuleHwnd_)) ? capsuleHwnd_ : nullptr,
        (imeSwitchHwnd_ && IsWindowVisible(imeSwitchHwnd_)) ? imeSwitchHwnd_ : nullptr,
        (micFloatingHwnd_ && IsWindowVisible(micFloatingHwnd_)) ? micFloatingHwnd_ : nullptr,
        (floatingOverlayHwnd_ && IsWindowVisible(floatingOverlayHwnd_)) ? floatingOverlayHwnd_ : nullptr,
        (panelHwnd_ && (panelOpen_ || (panelAnimActive_ && panelAnimClosing_)) && IsWindowVisible(panelHwnd_)) ? panelHwnd_ : nullptr,
        (waitHwnd_ && waitActive && IsWindowVisible(waitHwnd_)) ? waitHwnd_ : nullptr,
        (toastHwnd_ && toastActive_ && IsWindowVisible(toastHwnd_)) ? toastHwnd_ : nullptr,
    };
    for (HWND h : overlays) {
      if (!h) continue;
      if (wantTopmost) {
        if (!isTopmost(h) || !isWindowAbove(h, ownerHwnd_)) {
          healthy = false;
          break;
        }
      } else {
        // Placing with HWND_NOTOPMOST alone puts an ex-topmost popup at the top of the non-topmost
        // band (above the newly activated app); ensure each overlay sits strictly below aboveNonTop
        // while staying above ownerHwnd_.
        if (isTopmost(h) || !isWindowAbove(h, ownerHwnd_) ||
            (aboveNonTop && isWindowAbove(h, aboveNonTop))) {
          healthy = false;
          break;
        }
      }
    }
    if (healthy) return;
  }
  topmostApplied_ = wantTopmost;

  const UINT flags = SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | (wantTopmost ? 0u : SWP_NOOWNERZORDER);
  HWND insertAfter = wantTopmost ? HWND_TOPMOST : (aboveNonTop ? aboveNonTop : HWND_NOTOPMOST);
  auto applyZ = [&](HWND h) {
    if (!h || !IsWindowVisible(h)) return;
    SetWindowPos(h, insertAfter, 0, 0, 0, 0, flags);
    if (!wantTopmost && isTopmost(h)) {
      SetWindowPos(h, HWND_NOTOPMOST, 0, 0, 0, 0, flags);
      if (aboveNonTop) {
        SetWindowPos(h, aboveNonTop, 0, 0, 0, 0, flags);
      }
    }
  };
  applyZ(netHudHwnd_);
  applyZ(imePillHwnd_);
  applyZ(capsuleHwnd_);
  applyZ(imeSwitchHwnd_);
  applyZ(micFloatingHwnd_);
  applyZ(floatingOverlayHwnd_);
  if (waitActive) {
    applyZ(waitHwnd_);
  }
  if (panelOpen_ || (panelAnimActive_ && panelAnimClosing_)) {
    applyZ(panelHwnd_);
  }
  if (toastActive_) {
    applyZ(toastHwnd_);
  }
}

void HudOverlay::setOwnerVisible(bool visible) {
  ownerVisible_ = visible;
  if (!visible) closePanel();
  syncVisibility();
}

void HudOverlay::setLightTheme(bool light) {
  cfg_.lightTheme = light;
  if (lightTheme_ == light) return;
  lightTheme_ = light;
  if (panelHwnd_ && (panelOpen_ || panelAnimActive_)) {
    repositionPanel();
  }
  if (waitHwnd_ && isWaitModalVisible() && !panelOpen_) {
    repositionWaitModal();
  }
  if (toastHwnd_ && toastActive_) {
    repositionToast();
  }
  syncBottomNavSurface(true);
}

void HudOverlay::setUiFont(const std::string& family) {
  const std::string next = normalizeViewerFontFamily(family);
  cfg_.uiFont = next;
  getD2D().preferredUiFont = utf8ToWide(next);
  if (uiFont_ == next) return;
  uiFont_ = next;
  if (ownerHwnd_) {
    rebuildLayouts(currentDpi());
    reposition();
  }
}

void HudOverlay::stopPanelDockAnimation() {
  panelAnimActive_ = false;
  panelAnimClosing_ = false;
  panelAnimPadPx_ = 0;
  panelAnimScaleX_ = 1.0f;
  panelAnimScaleY_ = 1.0f;
  panelAnimAlpha_ = 1.0f;
  if (panelHwnd_) {
    KillTimer(panelHwnd_, kTimerPanelAnim);
    LONG_PTR ex = GetWindowLongPtrW(panelHwnd_, GWL_EXSTYLE);
    if (ex & WS_EX_TRANSPARENT) {
      SetWindowLongPtrW(panelHwnd_, GWL_EXSTYLE, ex & ~WS_EX_TRANSPARENT);
    }
  }
}

void HudOverlay::closePanel() {
  const bool wasOpenOrAnim = panelOpen_ || panelAnimActive_;
  if (!wasOpenOrAnim) return;
  stopPanelDockAnimation();
  const bool wasOpen = panelOpen_;
  panelOpen_ = false;
  hoverPanelIdx_ = -1;
  draggingSlider_ = false;
  dragSliderIdx_ = -1;
  cancelHeroTileReorder(true);
  expandResPicker_ = false;
  expandScalePicker_ = false;
  expandLinuxScaleModePicker_ = false;
  if (panelHwnd_) ShowWindow(panelHwnd_, SW_HIDE);
  syncVisibility();
  rebuildLayouts(currentDpi());
  reposition();
  if (wasOpen && callbacks_.onPanelClosed) callbacks_.onPanelClosed();
}

void HudOverlay::closePanelAnimated() {
  if (!panelOpen_) return;
  if (!panelHwnd_ || !IsWindowVisible(panelHwnd_) || isFloating_ || !ownerHwnd_ || IsIconic(ownerHwnd_)) {
    closePanel();
    return;
  }
  panelOpen_ = false;
  hoverPanelIdx_ = -1;
  draggingSlider_ = false;
  dragSliderIdx_ = -1;
  cancelHeroTileReorder(true);
  expandResPicker_ = false;
  expandScalePicker_ = false;
  expandLinuxScaleModePicker_ = false;

  LONG_PTR ex = GetWindowLongPtrW(panelHwnd_, GWL_EXSTYLE);
  if ((ex & WS_EX_TRANSPARENT) == 0) {
    SetWindowLongPtrW(panelHwnd_, GWL_EXSTYLE, ex | WS_EX_TRANSPARENT);
  }
  panelAnimActive_ = true;
  panelAnimClosing_ = true;
  panelAnimStartTick_ = GetTickCount64();
  panelAnimDurationMs_ = 185;
  const auto initFrame = hud_fmt::evaluatePanelDockAnimation(true, 0.0);
  panelAnimScaleX_ = initFrame.scaleX;
  panelAnimScaleY_ = initFrame.scaleY;
  panelAnimAlpha_ = initFrame.alpha;

  syncVisibility();
  rebuildLayouts(currentDpi());
  reposition();
  SetTimer(panelHwnd_, kTimerPanelAnim, 12, nullptr);
  if (callbacks_.onPanelClosed) callbacks_.onPanelClosed();
}

void HudOverlay::openControlPanel() {
  if (panelOpen_) closePanelAnimated();
  else openPanel();
}

void HudOverlay::openPanel() {
  if (!panelHwnd_) return;
  stopPanelDockAnimation();
  panelOpen_ = true;
  activeTab_ = 0;
  expandResPicker_ = false;
  expandScalePicker_ = false;
  expandLinuxScaleModePicker_ = false;
  draggingSlider_ = false;
  dragSliderIdx_ = -1;
  draggingHeroRow_ = false;
  heroDragged_ = false;
  reorderingHeroTile_ = false;
  heroPressedTileKey_.clear();
  heroReorderOffsetX_ = 0;
  panelScrollY_ = 0;
  heroScrollX_ = 0;
  hoverPanelIdx_ = -1;
  panelAnimActive_ = true;
  panelAnimClosing_ = false;
  panelAnimStartTick_ = GetTickCount64();
  panelAnimDurationMs_ = 235;
  const auto initFrame = hud_fmt::evaluatePanelDockAnimation(false, 0.0);
  panelAnimScaleX_ = initFrame.scaleX;
  panelAnimScaleY_ = initFrame.scaleY;
  panelAnimAlpha_ = initFrame.alpha;
  if (callbacks_.onPanelOpened) callbacks_.onPanelOpened();
  syncVisibility();
  rebuildPanelLayout(currentDpi());
  reposition();
  ShowWindow(panelHwnd_, SW_SHOW);
  syncZOrder(true);
  SetForegroundWindow(panelHwnd_);
  SetFocus(panelHwnd_);
  SetTimer(panelHwnd_, kTimerPanelAnim, 12, nullptr);
}

void HudOverlay::applyStreamSettingsRefresh() {
  if (callbacks_.onApplyStreamSettings) {
    callbacks_.onApplyStreamSettings(
        cfg_.streamFps, cfg_.targetBitrateMbps, cfg_.preferHevc,
        cfg_.useVirtualDisplay, cfg_.privacyScreen, cfg_.redirectAudio,
        cfg_.lockOnDisconnect, cfg_.blockHostInput);
  }
  rebuildLayouts(currentDpi());
  reposition();
}

bool HudOverlay::isSliderItem(int idx) const {
  return idx >= 0 && static_cast<size_t>(idx) < panelHits_.size() &&
         panelHits_[static_cast<size_t>(idx)].style == HitItem::Style::SLIDER &&
         panelHits_[static_cast<size_t>(idx)].enabled;
}

int HudOverlay::evaluateSliderValueAt(int idx, int localX) const {
  if (idx < 0 || static_cast<size_t>(idx) >= panelHits_.size()) return 0;
  const auto& item = panelHits_[static_cast<size_t>(idx)];
  int dpi = currentDpi();
  int thumbR = scalePx(7, dpi);
  int trackL = item.rc.left + thumbR;
  int trackR = item.rc.right - thumbR;
  int span = max(1, trackR - trackL);
  float frac = std::clamp(static_cast<float>(localX - trackL) / static_cast<float>(span), 0.0f, 1.0f);
  if (item.action == HitItem::Action::SET_STREAM_BITRATE_SLIDER) {
    return hud_fmt::sliderFracToBitrateMbps(frac);
  }
  if (item.action == HitItem::Action::SET_AUDIO_VOLUME_SLIDER) {
    return std::clamp(static_cast<int>(std::lround(frac * 100.0f)), 0, 100);
  }
  int minVal = 1;
  int maxVal = max(minVal + 1, item.arg2);
  return std::clamp(
      minVal + static_cast<int>(std::lround(frac * static_cast<float>(maxVal - minVal))),
      minVal,
      maxVal);
}

void HudOverlay::startSliderDrag(int idx, POINT pt) {
  if (!isSliderItem(idx) || !panelHwnd_) return;
  draggingSlider_ = true;
  dragSliderIdx_ = idx;
  SetCapture(panelHwnd_);
  updateSliderDrag(pt, false);
}

void HudOverlay::updateSliderDrag(POINT pt, bool finish) {
  if (!draggingSlider_) return;
  int targetIdx = dragSliderIdx_;
  if (!isSliderItem(targetIdx)) {
    for (size_t i = 0; i < panelHits_.size(); ++i) {
      if (panelHits_[i].style == HitItem::Style::SLIDER && panelHits_[i].enabled) {
        targetIdx = static_cast<int>(i);
        break;
      }
    }
  }
  HitItem::Action activeAction = HitItem::Action::NONE;
  if (isSliderItem(targetIdx)) {
    activeAction = panelHits_[static_cast<size_t>(targetIdx)].action;
    int val = evaluateSliderValueAt(targetIdx, pt.x);
    if (activeAction == HitItem::Action::SET_STREAM_BITRATE_SLIDER &&
        cfg_.targetBitrateMbps != val) {
      cfg_.targetBitrateMbps = val;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      dragSliderIdx_ = -1;
      for (size_t i = 0; i < panelHits_.size(); ++i) {
        if (panelHits_[i].style == HitItem::Style::SLIDER &&
            panelHits_[i].action == HitItem::Action::SET_STREAM_BITRATE_SLIDER) {
          dragSliderIdx_ = static_cast<int>(i);
          break;
        }
      }
    } else if (activeAction == HitItem::Action::SET_AUDIO_VOLUME_SLIDER &&
               cfg_.audioVolume != val) {
      cfg_.audioVolume = clampViewerAudioVolume(val);
      if (callbacks_.onSetAudioVolume) {
        callbacks_.onSetAudioVolume(cfg_.audioVolume, false);
      }
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      dragSliderIdx_ = -1;
      for (size_t i = 0; i < panelHits_.size(); ++i) {
        if (panelHits_[i].style == HitItem::Style::SLIDER &&
            panelHits_[i].action == HitItem::Action::SET_AUDIO_VOLUME_SLIDER) {
          dragSliderIdx_ = static_cast<int>(i);
          break;
        }
      }
    }
  }
  if (finish) {
    draggingSlider_ = false;
    dragSliderIdx_ = -1;
    if (GetCapture() == panelHwnd_) {
      ReleaseCapture();
    }
    if (activeAction == HitItem::Action::SET_AUDIO_VOLUME_SLIDER) {
      if (callbacks_.onSetAudioVolume) {
        callbacks_.onSetAudioVolume(clampViewerAudioVolume(cfg_.audioVolume), true);
      }
      rebuildLayouts(currentDpi());
      reposition();
    } else {
      applyStreamSettingsRefresh();
    }
  }
}

bool HudOverlay::clickPanelItemForTest(const std::wstring& exactLabel) {
  return clickPanelItemAtFractionForTest(exactLabel, 0.5f);
}

bool HudOverlay::clickPanelItemAtFractionForTest(const std::wstring& exactLabel, float frac) {
  float f = std::clamp(frac, 0.0f, 1.0f);
  for (const auto& item : panelHits_) {
    if (item.label == exactLabel && item.enabled) {
      int cx = static_cast<int>(item.rc.left) +
               static_cast<int>(std::lround(f * static_cast<float>(std::max<LONG>(0L, item.rc.right - item.rc.left - 1))));
      int cy = (item.rc.top + item.rc.bottom) / 2;
      if (item.horizontalScroll) {
        int vpW = max(1, static_cast<int>(heroViewportRc_.right - heroViewportRc_.left));
        if (cx - heroScrollX_ >= heroViewportRc_.right - 1 || cx - heroScrollX_ < heroViewportRc_.left + 1) {
          heroScrollX_ = std::clamp(cx - (static_cast<int>(heroViewportRc_.left) + vpW / 2), 0, heroMaxScrollX_);
        }
        cx -= heroScrollX_;
      }
      if (item.scrollable) {
        int viewportH = max(1, panelFooterTop_ - panelHeaderBottom_);
        if (cy - panelScrollY_ > panelFooterTop_ - 2 || cy - panelScrollY_ < panelHeaderBottom_ + 2) {
          int maxScroll = max(0, panelContentH_ - panelHeaderBottom_ - viewportH);
          panelScrollY_ = std::clamp(cy - (panelHeaderBottom_ + viewportH / 2), 0, maxScroll);
        }
        cy -= panelScrollY_;
      }
      handlePanelClick(POINT{cx, cy});
      return true;
    }
  }
  return false;
}

void HudOverlay::updateState(
    const ViewerConfig& cfg,
    const ViewerTelemetry& telemetry,
    int actualW,
    int actualH,
    bool isConnected,
    bool isConnecting,
    bool isFullscreen,
    bool isInterceptActive,
    const std::string& statusNotice,
    bool isInterceptTempSuspended,
    bool isAdaptingResolution,
    bool isHostUpdating,
    int hostUpdatingWaitSec,
    bool isReconnecting,
    bool isSessionEnded,
    const std::string& sessionEndedReason,
    bool isFloating,
    bool isViewOnly) {
  const bool wasConnected = isConnected_;
  const std::string prevCfgUiFont = cfg_.uiFont;
  cfg_ = cfg;
  lightTheme_ = cfg.lightTheme;
  const std::string nextFont = normalizeViewerFontFamily(cfg.uiFont);
  if (nextFont != normalizeViewerFontFamily(prevCfgUiFont)) {
    uiFont_ = nextFont;
    getD2D().preferredUiFont = utf8ToWide(uiFont_);
  }
  telemetry_ = telemetry;
  actualW_ = actualW;
  actualH_ = actualH;
  isConnected_ = isConnected;
  isConnecting_ = isConnecting;
  isFullscreen_ = isFullscreen;
  isViewOnly_ = isViewOnly;
  if (cfg_.isAndroidHost()) {
    androidKeepUnlocked_ = cfg_.androidKeepUnlocked;
    androidDimScreen_ = cfg_.androidDimScreen;
    androidBottomNav_ = cfg_.androidBottomNav;
  } else {
    androidKeepUnlocked_ = false;
    androidDimScreen_ = false;
    androidBottomNav_ = false;
  }
  if (isFloating_ != isFloating) {
    isFloating_ = isFloating;
    if (!isFloating_) {
      resetFloatingDockState();
      hideFloatingControlsNow();
    }
  }
  isInterceptActive_ = isInterceptActive;
  isTempSuspended_ = cfg.interceptSystemKeys && isInterceptTempSuspended;
  isAdaptingResolution_ = isAdaptingResolution;
  isSessionEnded_ = isSessionEnded;
  sessionEndedReason_ = sessionEndedReason;
  isHostUpdating_ = !isSessionEnded && isHostUpdating;
  isReconnecting_ = !isSessionEnded && !isHostUpdating && isReconnecting;
  hostUpdatingWaitSec_ = max(0, hostUpdatingWaitSec);
  statusNotice_ = statusNotice;
  refreshNetworkLabelIfNeeded();
  syncNetworkDraftFromConfig(false);

  if ((isSessionEnded_ || isHostUpdating_ || isReconnecting_) && panelOpen_) {
    closePanel();
    return;
  }

  rebuildLayouts(currentDpi());
  reposition();
  syncVisibility();
}

void HudOverlay::updateStreamStats(double fps, double rxMbps, const std::string& codecTag, int64_t retransTotal) {
  streamFpsNow_ = fps;
  streamRxMbps_ = rxMbps;
  if (!codecTag.empty()) {
    streamCodecTag_ = codecTag;
  }
  if (retransTotal >= 0) {
    streamRetransTotal_ = retransTotal;
  }
  if (!netHudHwnd_ && !panelHwnd_) return;
  rebuildLayouts(currentDpi());
  reposition();
}

void HudOverlay::showToast(const std::string& utf8Msg, hud_fmt::HudNoticeTone tone, UINT durationMs) {
  if (utf8Msg.empty()) return;
  toastText_ = utf8ToWide(utf8Msg);
  if (toastText_.empty()) return;
  toastTone_ = tone;
  toastHoldMs_ = std::clamp<ULONGLONG>(durationMs, 1500ULL, 6000ULL);
  toastStartTick_ = GetTickCount64();
  toastActive_ = true;
  toastAlpha_ = 0.08f;
  if (toastHwnd_) {
    if (!toastTimerActive_) {
      SetTimer(toastHwnd_, kTimerToastAnim, 16, nullptr);
      toastTimerActive_ = true;
    }
    repositionToast();
    syncVisibility();
  }
}

void HudOverlay::showToast(const std::string& utf8Msg, UINT durationMs) {
  const auto tone = hud_fmt::classifyStatusNoticeTone(utf8Msg, false, false);
  showToast(utf8Msg, tone, durationMs);
}

void HudOverlay::clearToast() {
  toastActive_ = false;
  toastAlpha_ = 0.0f;
  toastText_.clear();
  if (toastHwnd_) {
    if (toastTimerActive_) {
      KillTimer(toastHwnd_, kTimerToastAnim);
      toastTimerActive_ = false;
    }
    ShowWindow(toastHwnd_, SW_HIDE);
  }
}

void HudOverlay::updateMicrophone(stream::MicState state) {
  if (micState_ == state) return;
  const stream::MicState prev = micState_;
  micState_ = state;
  if (state != stream::MicState::Streaming) {
    micSmoothedLevel_ = 0.0f;
    micLastDrawnLevel_ = 0.0f;
  }
  using stream::MicState;
  if (stream::micEnabled(prev) && !stream::micEnabled(state) && state != MicState::Off && !panelOpen_) {
    const char* errHint = nullptr;
    auto tone = hud_fmt::HudNoticeTone::Warning;
    switch (state) {
      case MicState::NoCable:
        errHint = cfg_.isLinuxHost()
                      ? "远端音频服务不可用（需 PipeWire 或 PulseAudio）"
                      : cfg_.isMacHost()
                            ? "远端需安装虚拟麦克风驱动（可在远端设置中一键安装）"
                            : "远端需安装并启用 VB-CABLE";
        break;
      case MicState::Busy: errHint = "远端虚拟麦克风正被其他会话占用"; break;
      case MicState::DefaultSpeaker: errHint = "请将远端默认播放设备改为实际扬声器"; break;
      case MicState::RemoteError:
        errHint = "请检查远端虚拟音频设备";
        tone = hud_fmt::HudNoticeTone::Danger;
        break;
      case MicState::LocalError:
        errHint = "请检查本机默认麦克风和录音权限";
        tone = hud_fmt::HudNoticeTone::Danger;
        break;
      case MicState::Timeout:
        errHint = "远端未响应，请检查网络和两端版本";
        tone = hud_fmt::HudNoticeTone::Danger;
        break;
      default: break;
    }
    if (errHint) {
      showToast(errHint, tone, 3800);
    }
  }
  rebuildLayouts(currentDpi());
  reposition();
  syncVisibility();
}

void HudOverlay::updateDisplayList(const stream::HostDisplayList& list) {
  displayList_ = list;
  if (!panelHwnd_ || !panelOpen_) return;
  rebuildLayouts(currentDpi());
  reposition();
}

void HudOverlay::updateEncoderList(const stream::HostEncoderList& list) {
  encoderList_ = list;
  hasEncoderList_ = true;
  if (!panelHwnd_ || !panelOpen_) return;
  rebuildLayouts(currentDpi());
  reposition();
}

void HudOverlay::tickElapsed() {
  if (!ownerVisible_) return;
  int64_t sec = currentElapsedSeconds();
  if (sec == lastRenderedElapsedSec_) return;
  lastRenderedElapsedSec_ = sec;
  refreshNetworkLabelIfNeeded();
  int dpi = currentDpi();
  rebuildNetHudLayout(dpi);
  repositionNetHud();
  if (panelOpen_) {
    rebuildPanelLayout(dpi);
    repositionPanel();
  }
  if (isWaitModalVisible() && !panelOpen_) {
    rebuildWaitLayout(dpi);
    repositionWaitModal();
  }
}

void HudOverlay::rebuildLayouts(int dpi) {
  rebuildNetHudLayout(dpi);
  rebuildCapsuleLayout(dpi);
  if (panelOpen_) {
    rebuildPanelLayout(dpi);
  }
  if (isWaitModalVisible() && !panelOpen_) {
    rebuildWaitLayout(dpi);
  }
}

void HudOverlay::rebuildNetHudLayout(int dpi) {
  int64_t sec = currentElapsedSeconds();
  lastRenderedElapsedSec_ = sec;
  netHudLines_ = hud_fmt::buildNetworkHudLines(
      cfg_, telemetry_, actualW_, actualH_, sec, streamFpsNow_, streamRxMbps_, streamCodecTag_, networkLabel_);

  auto fmt = createNetHudTextFormat(dpi);
  int maxW = scalePx(80, dpi);
  for (const auto& line : netHudLines_) {
    maxW = max(maxW, measureTextPxDWrite(line.text, fmt.Get()));
  }

  int padX = 0, padY = 0, lineH = 0;
  computeNetHudMetrics(dpi, padX, padY, lineH);
  netHudW_ = maxW + padX * 2 + scalePx(2, dpi);
  netHudH_ = static_cast<int>(netHudLines_.size()) * lineH + padY * 2;
}

void HudOverlay::rebuildCapsuleLayout(int dpi) {
  const int sz = scalePx(42, dpi);
  capsuleW_ = sz;
  capsuleH_ = sz;
  imeSwitchSize_ = sz;
  orbShadowPad_ = max(2, scalePx(3, dpi));
}

void HudOverlay::rebuildPanelLayout(int dpi) {
  panelHits_.clear();
  panelCards_.clear();
  panelDividers_.clear();
  panelSegTracks_.clear();
  panelTexts_.clear();
  panelStaticRoutes_.clear();
  heroViewportRc_ = {};
  heroMaxScrollX_ = 0;

  int clientW = 1280;
  int clientH = 800;
  if (ownerHwnd_) {
    RECT rc{};
    GetClientRect(ownerHwnd_, &rc);
    if (rc.right > rc.left) clientW = rc.right - rc.left;
    if (rc.bottom > rc.top) clientH = rc.bottom - rc.top;
  }

  int workX = 0, workY = 0, workW = 1920, workH = 1080;
  queryOwnerMonitorWorkRect(workX, workY, workW, workH);
  const bool dockOutside = isPanelDockedOutsideRight(clientW, dpi);
  panelW_ = hud_fmt::computeControlPanelWidth(dockOutside, clientW, workW, dpi);
  int pad = scalePx(12, dpi);
  int contentW = panelW_ - pad * 2;
  bool isStream = (cfg_.sessionProtocol == "DIRECT_STREAM");

  // --- Fixed Compact Header (56dp) ---
  {
    int hy = scalePx(12, dpi);
    int btnW = scalePx(48, dpi);
    int btnH = scalePx(28, dpi);
    HitItem closeBtn{};
    closeBtn.rc = {panelW_ - pad - btnW, hy + scalePx(2, dpi), panelW_ - pad, hy + scalePx(2, dpi) + btnH};
    closeBtn.action = HitItem::Action::CLOSE_PANEL;
    closeBtn.style = HitItem::Style::TEXT_BTN;
    closeBtn.label = L"收起";
    closeBtn.scrollable = false;
    panelHits_.push_back(closeBtn);

    if (activeTab_ != 0) {
      int backW = scalePx(68, dpi);
      HitItem backBtn{};
      backBtn.rc = {pad - scalePx(4, dpi), hy + scalePx(2, dpi), pad - scalePx(4, dpi) + backW, hy + scalePx(2, dpi) + btnH};
      backBtn.action = HitItem::Action::NAV_PAGE;
      backBtn.style = HitItem::Style::BACK_BTN;
      backBtn.arg1 = 0;
      backBtn.label = L"‹ 返回";
      backBtn.scrollable = false;
      panelHits_.push_back(backBtn);

      const wchar_t* pageTitle = L"控制面板";
      if (activeTab_ == 1) pageTitle = L"显示与画质";
      else if (activeTab_ == 2) pageTitle = L"安全与隐私";
      else if (activeTab_ == 3) pageTitle = L"网络与线路";
      else if (activeTab_ == 4) pageTitle = L"更多设置";
      else if (activeTab_ == 5) pageTitle = L"键鼠与触控";
      else if (activeTab_ == 6) pageTitle = L"P2P 设置";
      else if (activeTab_ == 7) pageTitle = L"声音设置";
      PanelText titlePt{};
      titlePt.rc = {pad + backW + scalePx(4, dpi), hy + scalePx(2, dpi), panelW_ - pad - btnW - scalePx(4, dpi), hy + scalePx(2, dpi) + btnH};
      titlePt.text = pageTitle;
      titlePt.fontRole = 0;
      titlePt.colorRole = 0;
      titlePt.alignCenter = true;
      titlePt.scrollable = false;
      panelTexts_.push_back(titlePt);
    }
  }
  panelTitleDividerY_ = scalePx(56, dpi);
  panelHeaderBottom_ = panelTitleDividerY_;

  if (hud_fmt::shouldShowSubpageStatusBanner(activeTab_, statusNotice_, isAdaptingResolution_, isTempSuspended_)) {
    std::wstring wNotice = utf8ToWide(statusNotice_);
    if (!wNotice.empty()) {
      auto fmtNoticeWrap = createTextFormat(
          static_cast<float>(scalePx(12, dpi)),
          DWRITE_FONT_WEIGHT_MEDIUM,
          true,
          DWRITE_TEXT_ALIGNMENT_LEADING,
          DWRITE_PARAGRAPH_ALIGNMENT_CENTER,
          /*noWrap=*/false);
      int padX = scalePx(11, dpi);
      int padY = scalePx(8, dpi);
      int dotSz = scalePx(6, dpi);
      int dotGap = scalePx(7, dpi);
      int textLeft = pad + padX + dotSz + dotGap;
      int textRight = panelW_ - pad - padX;
      float maxTextW = static_cast<float>(max(scalePx(80, dpi), textRight - textLeft));
      int measuredH = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(wNotice, fmtNoticeWrap.Get(), maxTextW));
      int bannerTop = panelTitleDividerY_ + scalePx(8, dpi);
      int bannerBottom = bannerTop + padY * 2 + measuredH;

      const auto noticeTone = hud_fmt::classifyStatusNoticeTone(statusNotice_, isAdaptingResolution_, isTempSuspended_);
      PanelCard::Tone cardTone = PanelCard::Tone::INFO;
      int textColorRole = 0;
      if (noticeTone == hud_fmt::HudNoticeTone::Warning) {
        cardTone = PanelCard::Tone::WARNING;
        textColorRole = 4;
      } else if (noticeTone == hud_fmt::HudNoticeTone::Danger) {
        cardTone = PanelCard::Tone::DANGER;
        textColorRole = 5;
      }

      PanelCard bannerCard{};
      bannerCard.rc = {pad, bannerTop, panelW_ - pad, bannerBottom};
      bannerCard.radius = scalePx(10, dpi);
      bannerCard.elevated = true;
      bannerCard.tone = cardTone;
      bannerCard.scrollable = false;
      bannerCard.accentDot = true;
      panelCards_.push_back(bannerCard);

      PanelText bannerPt{};
      bannerPt.rc = {textLeft, bannerTop + padY, textRight, bannerBottom - padY};
      bannerPt.text = std::move(wNotice);
      bannerPt.fontRole = 1;
      bannerPt.colorRole = textColorRole;
      bannerPt.scrollable = false;
      bannerPt.wrapText = true;
      panelTexts_.push_back(std::move(bannerPt));

      panelHeaderBottom_ = bannerBottom + scalePx(4, dpi);
    }
  }

  // --- Scrollable Content ---
  // Measure chip labels using the selected (SemiBold 12px) weight so toggling
  // selection never shifts chip widths or triggers ellipsis truncation.
  auto fmtChip = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_SEMI_BOLD, true);
  auto fmtTag = createTextFormat(static_cast<float>(scalePx(11, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true);
  auto fmtSubSingle = createTextFormat(static_cast<float>(scalePx(11, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true);
  auto fmtSubWrapPanel = createTextFormat(
      static_cast<float>(scalePx(11, dpi)),
      DWRITE_FONT_WEIGHT_NORMAL,
      true,
      DWRITE_TEXT_ALIGNMENT_LEADING,
      DWRITE_PARAGRAPH_ALIGNMENT_NEAR,
      /*noWrap=*/false);

  auto buildSwitchHitItem = [&](int leftX, int rightX, int y, int minRowH,
                                HitItem::Action action, const wchar_t* label,
                                const wchar_t* subLabel, bool selected, bool enabled = true) -> HitItem {
    HitItem sw{};
    int rowH = minRowH;
    bool wrapSub = false;
    if (subLabel && *subLabel) {
      const int textMaxW = max(scalePx(80, dpi), (rightX - leftX) - scalePx(56, dpi));
      const int singleW = measureTextPxDWrite(subLabel, fmtSubSingle.Get());
      if (singleW > textMaxW - scalePx(2, dpi)) {
        const int subH = max(
            scalePx(18, dpi),
            measureWrappedTextHeightPxDWrite(subLabel, fmtSubWrapPanel.Get(), static_cast<float>(textMaxW)));
        rowH = max(minRowH, scalePx(24, dpi) + subH + scalePx(6, dpi));
        wrapSub = true;
      }
    }
    sw.rc = {leftX, y, rightX, y + rowH};
    sw.action = action;
    sw.style = HitItem::Style::SWITCH_ROW;
    sw.label = label;
    sw.subLabel = subLabel ? subLabel : L"";
    sw.selected = selected;
    sw.enabled = enabled;
    sw.wrapSubLabel = wrapSub;
    return sw;
  };

  int cy = panelHeaderBottom_ + (panelHeaderBottom_ > panelTitleDividerY_ ? scalePx(8, dpi) : scalePx(12, dpi));
  int secTitleH = scalePx(18, dpi);
  int chipH = scalePx(30, dpi);
  int chipGap = scalePx(6, dpi);

  auto addSecTitle = [&](const wchar_t* title) {
    PanelText pt{};
    pt.rc = {pad, cy, panelW_ - pad, cy + secTitleH};
    pt.text = title;
    pt.fontRole = 0;
    pt.colorRole = 1;
    panelTexts_.push_back(pt);
    cy += secTitleH + scalePx(7, dpi);
  };

  auto addAndroidResolutionRow = [&](int cardPadX, int& innerY) {
    const int effSW = (cfg_.hostScreenWidth > 0 && cfg_.hostScreenHeight > 0) ? cfg_.hostScreenWidth : actualW_;
    const int effSH = (cfg_.hostScreenWidth > 0 && cfg_.hostScreenHeight > 0) ? cfg_.hostScreenHeight : actualH_;
    const bool hasKnownScreen = (effSW > 0 && effSH > 0);
    const std::string effMode = stream::resolveEffectiveAndroidOptionMode(cfg_.androidResolutionMode, effSW, effSH);
    wchar_t resVal[96];
    if (effMode == "auto") {
      if (actualW_ > 0 && actualH_ > 0) {
        swprintf_s(resVal, L"%d×%d (自动)", actualW_, actualH_);
      } else {
        swprintf_s(resVal, L"自动 (自适应窗口)");
      }
    } else if (effMode == "native") {
      auto nat = stream::computeAndroidTierDimensions(effSW, effSH, "native");
      if (hasKnownScreen) {
        swprintf_s(resVal, L"%d×%d (原生)", nat.first, nat.second);
      } else {
        swprintf_s(resVal, L"手机原生分辨率");
      }
    } else {
      auto d = stream::computeAndroidTierDimensions(effSW, effSH, effMode);
      if (hasKnownScreen) {
        swprintf_s(resVal, L"%d×%d", d.first, d.second);
      } else {
        swprintf_s(resVal, L"短边×%ls", utf8ToWide(effMode).c_str());
      }
    }

    int navH = scalePx(46, dpi);
    {
      HitItem row{};
      row.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
      row.action = HitItem::Action::TOGGLE_RES_PICKER;
      row.style = HitItem::Style::NAV_ROW;
      row.label = L"分辨率";
      row.subLabel = resVal;
      row.selected = expandResPicker_;
      panelHits_.push_back(row);
      innerY += navH;
    }

    if (expandResPicker_) {
      innerY += scalePx(4, dpi);
      const auto opts = stream::buildAndroidResolutionOptions(effSW, effSH);
      int cx = pad + cardPadX;
      for (const auto& opt : opts) {
        wchar_t labelBuf[64];
        if (opt.mode == "auto") {
          swprintf_s(labelBuf, L"自动");
        } else if (opt.mode == "native") {
          if (hasKnownScreen && opt.width > 0 && opt.height > 0) {
            swprintf_s(labelBuf, L"%d×%d 原生", opt.width, opt.height);
          } else {
            swprintf_s(labelBuf, L"手机原生分辨率");
          }
        } else {
          if (hasKnownScreen && opt.width > 0 && opt.height > 0) {
            swprintf_s(labelBuf, L"%d×%d", opt.width, opt.height);
          } else {
            swprintf_s(labelBuf, L"短边×%ls", utf8ToWide(opt.mode).c_str());
          }
        }
        std::wstring labelW(labelBuf);
        int cw = measureTextPxDWrite(labelW.c_str(), fmtChip.Get()) + scalePx(20, dpi);
        if (cx + cw > panelW_ - pad - cardPadX && cx > pad + cardPadX) {
          cx = pad + cardPadX;
          innerY += chipH + chipGap;
        }
        HitItem item{};
        item.rc = {cx, innerY, cx + cw, innerY + chipH};
        item.action = HitItem::Action::SET_ANDROID_RES;
        item.style = HitItem::Style::CHIP;
        item.str1 = opt.mode;
        item.arg1 = opt.width;
        item.arg2 = opt.height;
        item.label = std::move(labelW);
        item.selected = (effMode == opt.mode);
        panelHits_.push_back(std::move(item));
        cx += cw + chipGap;
      }
      innerY += chipH + scalePx(10, dpi);
    }
  };

  auto addResolutionAndScaleRows = [&](int cardPadX, int& innerY) {
    const stream::HostDisplayInfo* activeDisp = nullptr;
    if (isStream && !cfg_.isAndroidHost() && !displayList_.displays.empty()) {
      const std::string wantId = !displayList_.activeDisplayId.empty()
          ? displayList_.activeDisplayId
          : cfg_.selectedDisplayId;
      for (const auto& d : displayList_.displays) {
        if (d.id == wantId) {
          activeDisp = &d;
          break;
        }
      }
      if (!activeDisp) activeDisp = displayList_.findActive();
    }
    const bool editingPhysical = isStream && !cfg_.isAndroidHost() &&
                                 !(cfg_.useVirtualDisplay && cfg_.privacyScreen) &&
                                 activeDisp != nullptr && !activeDisp->isVirtual;

    int navH = scalePx(46, dpi);
    if (editingPhysical) {
      const auto ov = cfg_.overrideForDisplay(activeDisp->id);
      const int natW = activeDisp->nativeWidth > 0 ? activeDisp->nativeWidth : activeDisp->width;
      const int natH = activeDisp->nativeHeight > 0 ? activeDisp->nativeHeight : activeDisp->height;
      const int natScale = activeDisp->nativeScalePercent > 0 ? activeDisp->nativeScalePercent : activeDisp->scalePercent;
      wchar_t resVal[64];
      if (ov.followWindow) {
        if (actualW_ > 0 && actualH_ > 0) swprintf_s(resVal, L"跟随窗口 (%d×%d)", actualW_, actualH_);
        else wcscpy_s(resVal, L"跟随窗口");
      } else if (ov.width <= 0 || ov.height <= 0) {
        if (natW > 0 && natH > 0) swprintf_s(resVal, L"默认 (%d×%d)", natW, natH);
        else wcscpy_s(resVal, L"默认 (物理屏原生)");
      } else {
        swprintf_s(resVal, L"%d×%d", ov.width, ov.height);
      }
      {
        HitItem row{};
        row.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
        row.action = HitItem::Action::TOGGLE_RES_PICKER;
        row.style = HitItem::Style::NAV_ROW;
        row.label = L"分辨率";
        row.subLabel = resVal;
        row.selected = expandResPicker_;
        panelHits_.push_back(row);
        innerY += navH;
      }

      if (expandResPicker_) {
        innerY += scalePx(4, dpi);
        int cx = pad + cardPadX;
        auto pushPhysResChip = [&](const std::wstring& lbl, int w, int h, bool sel) {
          int cw = measureTextPxDWrite(lbl.c_str(), fmtChip.Get()) + scalePx(20, dpi);
          if (cx + cw > panelW_ - pad - cardPadX && cx > pad + cardPadX) {
            cx = pad + cardPadX;
            innerY += chipH + chipGap;
          }
          HitItem item{};
          item.rc = {cx, innerY, cx + cw, innerY + chipH};
          item.action = HitItem::Action::SET_PHYS_RES;
          item.style = HitItem::Style::CHIP;
          item.arg1 = w;
          item.arg2 = h;
          item.str1 = activeDisp->id;
          item.label = lbl;
          item.selected = sel;
          panelHits_.push_back(item);
          cx += cw + chipGap;
        };
        pushPhysResChip(L"跟随窗口", -1, -1, ov.followWindow);
        wchar_t defLbl[48];
        if (natW > 0 && natH > 0) swprintf_s(defLbl, L"默认 (%d×%d)", natW, natH);
        else wcscpy_s(defLbl, L"默认");
        pushPhysResChip(defLbl, 0, 0, !ov.followWindow && (ov.width <= 0 || ov.height <= 0));
        if (!activeDisp->modes.empty()) {
          for (const auto& m : activeDisp->modes) {
            wchar_t mbuf[32];
            swprintf_s(mbuf, L"%d×%d", m.width, m.height);
            pushPhysResChip(mbuf, m.width, m.height, !ov.followWindow && ov.width == m.width && ov.height == m.height);
          }
        } else {
          struct FallbackRes { const wchar_t* label; int w; int h; };
          static constexpr FallbackRes kFallback[] = {
              {L"3840×2160", 3840, 2160}, {L"2560×1440", 2560, 1440},
              {L"1920×1200", 1920, 1200}, {L"1920×1080", 1920, 1080},
              {L"1280×720", 1280, 720},
          };
          for (const auto& f : kFallback) {
            pushPhysResChip(f.label, f.w, f.h, !ov.followWindow && ov.width == f.w && ov.height == f.h);
          }
        }
        innerY += chipH + scalePx(10, dpi);
      }

      panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});

      wchar_t scVal[32];
      if (ov.scalePercent <= 0) swprintf_s(scVal, L"默认 (%d%%)", natScale);
      else swprintf_s(scVal, L"%d%%", ov.scalePercent);
      {
        HitItem row{};
        row.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
        row.action = HitItem::Action::TOGGLE_SCALE_PICKER;
        row.style = HitItem::Style::NAV_ROW;
        row.label = L"显示缩放";
        row.subLabel = scVal;
        row.selected = expandScalePicker_;
        panelHits_.push_back(row);
        innerY += navH;
      }

      if (expandScalePicker_) {
        innerY += scalePx(4, dpi);
        const int scales[] = {0, 100, 125, 150, 175, 200, 225, 250};
        int cx = pad + cardPadX;
        for (int sc : scales) {
          wchar_t buf[24];
          if (sc == 0) swprintf_s(buf, L"默认 (%d%%)", natScale);
          else swprintf_s(buf, L"%d%%", sc);
          int cw = measureTextPxDWrite(buf, fmtChip.Get()) + scalePx(18, dpi);
          if (cx + cw > panelW_ - pad - cardPadX && cx > pad + cardPadX) {
            cx = pad + cardPadX;
            innerY += chipH + chipGap;
          }
          HitItem item{};
          item.rc = {cx, innerY, cx + cw, innerY + chipH};
          item.action = HitItem::Action::SET_PHYS_SCALE;
          item.style = HitItem::Style::CHIP;
          item.arg1 = sc;
          item.str1 = activeDisp->id;
          item.label = buf;
          item.selected = (ov.scalePercent == sc);
          panelHits_.push_back(item);
          cx += cw + chipGap;
        }
        innerY += chipH + scalePx(8, dpi);
      }
      return;
    }

    wchar_t resVal[64];
    if (cfg_.width == 0 && cfg_.height == 0) {
      swprintf_s(resVal, L"跟随窗口 (%d×%d)", actualW_, actualH_);
    } else {
      swprintf_s(resVal, L"%d×%d", cfg_.width, cfg_.height);
    }
    {
      HitItem row{};
      row.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
      row.action = HitItem::Action::TOGGLE_RES_PICKER;
      row.style = HitItem::Style::NAV_ROW;
      row.label = L"分辨率";
      row.subLabel = resVal;
      row.selected = expandResPicker_;
      panelHits_.push_back(row);
      innerY += navH;
    }

    if (expandResPicker_) {
      innerY += scalePx(4, dpi);
      struct ResPreset { const wchar_t* label; int w; int h; };
      const bool portraitRes = isPortraitMode();
      const ResPreset resList[] = {
          {L"跟随窗口", 0, 0},
          portraitRes ? ResPreset{L"4K 2160×3840", 2160, 3840} : ResPreset{L"4K 3840×2160", 3840, 2160},
          portraitRes ? ResPreset{L"2K 1440×2560", 1440, 2560} : ResPreset{L"2K 2560×1440", 2560, 1440},
          portraitRes ? ResPreset{L"1200×1920", 1200, 1920} : ResPreset{L"1920×1200", 1920, 1200},
          portraitRes ? ResPreset{L"1080×1920", 1080, 1920} : ResPreset{L"1080p", 1920, 1080},
          portraitRes ? ResPreset{L"720×1280", 720, 1280} : ResPreset{L"720p", 1280, 720},
      };
      int cx = pad + cardPadX;
      for (const auto& rp : resList) {
        int cw = measureTextPxDWrite(rp.label, fmtChip.Get()) + scalePx(20, dpi);
        if (cx + cw > panelW_ - pad - cardPadX && cx > pad + cardPadX) {
          cx = pad + cardPadX;
          innerY += chipH + chipGap;
        }
        HitItem item{};
        item.rc = {cx, innerY, cx + cw, innerY + chipH};
        item.action = HitItem::Action::SET_RES;
        item.style = HitItem::Style::CHIP;
        item.arg1 = rp.w;
        item.arg2 = rp.h;
        item.label = rp.label;
        item.selected = (cfg_.width == rp.w && cfg_.height == rp.h);
        panelHits_.push_back(item);
        cx += cw + chipGap;
      }
      innerY += chipH + scalePx(10, dpi);
    }

    panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});

    wchar_t scVal[32];
    if (cfg_.scalePercent <= 0) wcscpy_s(scVal, L"默认 (100%)");
    else swprintf_s(scVal, L"%d%%", cfg_.scalePercent);
    {
      HitItem row{};
      row.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
      row.action = HitItem::Action::TOGGLE_SCALE_PICKER;
      row.style = HitItem::Style::NAV_ROW;
      row.label = L"显示缩放";
      row.subLabel = scVal;
      row.selected = expandScalePicker_;
      panelHits_.push_back(row);
      innerY += navH;
    }

    if (expandScalePicker_) {
      innerY += scalePx(4, dpi);
      const int scales[] = {0, 100, 125, 150, 175, 200, 225, 250};
      int cx = pad + cardPadX;
      for (int sc : scales) {
        wchar_t buf[16];
        if (sc == 0) wcscpy_s(buf, L"默认");
        else swprintf_s(buf, L"%d%%", sc);
        int cw = measureTextPxDWrite(buf, fmtChip.Get()) + scalePx(18, dpi);
        if (cx + cw > panelW_ - pad - cardPadX && cx > pad + cardPadX) {
          cx = pad + cardPadX;
          innerY += chipH + chipGap;
        }
        HitItem item{};
        item.rc = {cx, innerY, cx + cw, innerY + chipH};
        item.action = HitItem::Action::SET_SCALE;
        item.style = HitItem::Style::CHIP;
        item.arg1 = sc;
        item.label = buf;
        item.selected = (cfg_.scalePercent == sc);
        panelHits_.push_back(item);
        cx += cw + chipGap;
      }
      innerY += chipH + scalePx(8, dpi);
    }

    if (isStream && cfg_.isLinuxHost() && cfg_.useVirtualDisplay) {
      panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});
      const std::string normLinuxMode = stream::normalizeLinuxScaleMode(cfg_.linuxScaleMode);
      const wchar_t* modeVal = (normLinuxMode == "fractional") ? L"分数缩放" : L"等比放大";
      {
        HitItem row{};
        row.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
        row.action = HitItem::Action::TOGGLE_LINUX_SCALE_MODE_PICKER;
        row.style = HitItem::Style::NAV_ROW;
        row.label = L"缩放模式";
        row.subLabel = modeVal;
        row.selected = expandLinuxScaleModePicker_;
        panelHits_.push_back(row);
        innerY += navH;
      }

      if (expandLinuxScaleModePicker_) {
        innerY += scalePx(4, dpi);
        const struct { const char* value; const wchar_t* label; } opts[] = {
            {"proportional", L"等比放大"},
            {"fractional", L"分数缩放"},
        };
        int cx = pad + cardPadX;
        for (const auto& opt : opts) {
          int cw = measureTextPxDWrite(opt.label, fmtChip.Get()) + scalePx(20, dpi);
          if (cx + cw > panelW_ - pad - cardPadX && cx > pad + cardPadX) {
            cx = pad + cardPadX;
            innerY += chipH + chipGap;
          }
          HitItem item{};
          item.rc = {cx, innerY, cx + cw, innerY + chipH};
          item.action = HitItem::Action::SET_LINUX_SCALE_MODE;
          item.style = HitItem::Style::CHIP;
          item.str1 = opt.value;
          item.label = opt.label;
          item.selected = (normLinuxMode == opt.value);
          panelHits_.push_back(std::move(item));
          cx += cw + chipGap;
        }
        innerY += chipH + scalePx(6, dpi);
        const wchar_t* hintText = (normLinuxMode == "fractional")
            ? L"保持完整目标分辨率并启用桌面高分屏缩放：适合 200% 原生高分或需要完整物理像素（非整数倍 GPU 占用较高）"
            : L"等比降低虚拟屏渲染分辨率并放大显示：兼容所有应用、GPU 占用更低、文字不模糊";
        const int hintH = scalePx(44, dpi);
        panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + hintH},
                               hintText, 1, 1, false, true});
        innerY += hintH + scalePx(4, dpi);
      }
    }
  };

  if (activeTab_ == 0) {
    // --- PAGE 0: HOME (Quick Hero Tiles + Core Input Card + Category Nav Rows) ---
    {
      if (!heroTileOrderLoaded_) {
        heroTileOrderLoaded_ = true;
        heroTileOrder_ = hud_fmt::mergeHeroTileOrder(hud_fmt::parseHeroTileOrder(loadHudHeroTileOrderRaw()));
      } else {
        heroTileOrder_ = hud_fmt::mergeHeroTileOrder(heroTileOrder_);
      }
      int tileGap = scalePx(6, dpi);
      struct HeroSpec {
        std::string key;
        std::wstring label;
        HitItem::Action action;
        int iconId;
        bool selected;
        bool danger;
      };
      const bool portraitNow = isPortraitMode();
      std::vector<HeroSpec> baseTiles;
      baseTiles.push_back({"disconnect", L"退出远控", HitItem::Action::DISCONNECT, kIconPower, false, true});
      baseTiles.push_back({"fullscreen", isFullscreen_ ? L"退出全屏" : L"全屏模式", HitItem::Action::TOGGLE_FULLSCREEN, kIconFullscreen, isFullscreen_, false});
      if (isStream) {
        baseTiles.push_back({"audio", cfg_.redirectAudio ? L"声音开启" : L"已静音", HitItem::Action::TOGGLE_STREAM_AUDIO,
                             cfg_.redirectAudio ? kIconAudioOn : kIconAudioOff, cfg_.redirectAudio, false});
      } else {
        baseTiles.push_back({"reconnect", L"重新连接", HitItem::Action::RECONNECT_SESSION, kIconReconnect, false, false});
        baseTiles.push_back({"cad", L"Ctrl+Alt+Del", HitItem::Action::SEND_CAD, kIconKey, false, false});
      }
      baseTiles.push_back({"view_only", L"仅观看", HitItem::Action::TOGGLE_VIEW_ONLY, kIconViewOnly, isViewOnly_, false});
      baseTiles.push_back({"floating", isFloating_ ? L"退出小窗" : L"悬浮小窗", HitItem::Action::TOGGLE_FLOATING, kIconPip, isFloating_, false});
      baseTiles.push_back({"rotate", L"旋转屏幕", HitItem::Action::TOGGLE_ORIENTATION, kIconRotateScreen, portraitNow, false});

      std::vector<HeroSpec> tiles;
      tiles.reserve(baseTiles.size());
      for (const auto& k : heroTileOrder_) {
        for (const auto& spec : baseTiles) {
          if (spec.key == k) {
            tiles.push_back(spec);
            break;
          }
        }
      }

      const int totalTiles = static_cast<int>(tiles.size());
      const int minTileW = scalePx(hud_fmt::kHeroTileMinWidthDp, dpi);
      const int tileW = hud_fmt::computePanelQuickTileWidth(contentW, totalTiles, tileGap, minTileW);
      const int tileH = scalePx(64, dpi);
      heroTileWidthPx_ = tileW;
      heroTileGapPx_ = tileGap;
      heroTileCount_ = totalTiles;
      heroViewportRc_ = {pad, cy, pad + contentW, cy + tileH};
      const int totalRowW = totalTiles * tileW + max(0, totalTiles - 1) * tileGap;
      heroMaxScrollX_ = max(0, totalRowW - contentW);
      heroScrollX_ = std::clamp(heroScrollX_, 0, heroMaxScrollX_);
      for (int i = 0; i < totalTiles; ++i) {
        const int tx = pad + i * (tileW + tileGap);
        const int ty = cy;
        HitItem tile{};
        tile.rc = {tx, ty, tx + tileW, ty + tileH};
        tile.action = tiles[static_cast<size_t>(i)].action;
        tile.style = HitItem::Style::HERO_TILE;
        tile.arg2 = tiles[static_cast<size_t>(i)].iconId;
        tile.label = tiles[static_cast<size_t>(i)].label;
        tile.selected = tiles[static_cast<size_t>(i)].selected;
        tile.danger = tiles[static_cast<size_t>(i)].danger;
        tile.horizontalScroll = true;
        tile.tileKey = tiles[static_cast<size_t>(i)].key;
        panelHits_.push_back(tile);
      }
      cy += tileH + scalePx(12, dpi);
    }

    // Quick System/Clipboard Chips Card (aligned with Android HOME action card)
    {
      int cardStart = cy;
      int cardPadX = scalePx(10, dpi);
      int innerY = cy + scalePx(10, dpi);
      int btnH = scalePx(32, dpi);
      int btnGap = scalePx(6, dpi);
      int innerW = contentW - cardPadX * 2;
      const bool isMacHost = cfg_.isMacHost();
      const bool isAndroidHost = cfg_.isAndroidHost();
      if (isStream) {
        if (isAndroidHost) {
          int wTop0 = (innerW - btnGap * 2) / 3;
          int wTop1 = wTop0;
          int wTop2 = innerW - btnGap * 2 - wTop0 - wTop1;
          const int topWidths[3] = {wTop0, wTop1, wTop2};
          const struct { const wchar_t* label; int actionArg; } topChips[3] = {
              {L"返回", stream::SPECIAL_ANDROID_BACK},
              {L"主页", stream::SPECIAL_ANDROID_HOME},
              {L"多任务", stream::SPECIAL_ANDROID_RECENTS},
          };
          int bx = pad + cardPadX;
          for (int i = 0; i < 3; ++i) {
            HitItem btn{};
            btn.rc = {bx, innerY, bx + topWidths[i], innerY + btnH};
            btn.action = HitItem::Action::SEND_SPECIAL_ACTION;
            btn.style = HitItem::Style::ACTION_CHIP;
            btn.arg1 = topChips[i].actionArg;
            btn.label = topChips[i].label;
            btn.enabled = !isViewOnly_;
            panelHits_.push_back(btn);
            bx += topWidths[i] + btnGap;
          }
          innerY += btnH + scalePx(6, dpi);

          int wBot0 = (innerW - btnGap) / 2;
          int wBot1 = innerW - btnGap - wBot0;
          HitItem lockBtn{};
          lockBtn.rc = {pad + cardPadX, innerY, pad + cardPadX + wBot0, innerY + btnH};
          lockBtn.action = HitItem::Action::SEND_SPECIAL_ACTION;
          lockBtn.style = HitItem::Style::ACTION_CHIP;
          lockBtn.arg1 = stream::SPECIAL_ANDROID_LOCK_SCREEN;
          lockBtn.label = L"锁屏";
          lockBtn.enabled = !isViewOnly_;
          panelHits_.push_back(lockBtn);

          HitItem clipBtn{};
          clipBtn.rc = {pad + cardPadX + wBot0 + btnGap, innerY, pad + cardPadX + wBot0 + btnGap + wBot1, innerY + btnH};
          clipBtn.action = HitItem::Action::SYNC_CLIPBOARD;
          clipBtn.style = HitItem::Style::ACTION_CHIP;
          clipBtn.label = L"同步剪贴板";
          panelHits_.push_back(clipBtn);

          innerY += btnH + scalePx(10, dpi);
        } else if (isMacHost) {
          int w0 = (innerW - btnGap) / 2;
          int w1 = (innerW - btnGap) - w0;
          const int widths[2] = {w0, w1};
          const struct { const wchar_t* label; HitItem::Action action; } topChips[2] = {
              {L"Cmd 键", HitItem::Action::SEND_WIN},
              {L"Cmd+Tab", HitItem::Action::SEND_MAC_CMD_TAB},
          };
          int bx = pad + cardPadX;
          for (int i = 0; i < 2; ++i) {
            HitItem btn{};
            btn.rc = {bx, innerY, bx + widths[i], innerY + btnH};
            btn.action = topChips[i].action;
            btn.style = HitItem::Style::ACTION_CHIP;
            btn.label = topChips[i].label;
            btn.enabled = !isViewOnly_;
            panelHits_.push_back(btn);
            bx += widths[i] + btnGap;
          }
          innerY += btnH + scalePx(6, dpi);

          const struct { const wchar_t* label; HitItem::Action action; } botChips[2] = {
              {L"聚焦搜索", HitItem::Action::SEND_MAC_SPOTLIGHT},
              {L"同步剪贴板", HitItem::Action::SYNC_CLIPBOARD},
          };
          bx = pad + cardPadX;
          for (int i = 0; i < 2; ++i) {
            HitItem btn{};
            btn.rc = {bx, innerY, bx + widths[i], innerY + btnH};
            btn.action = botChips[i].action;
            btn.style = HitItem::Style::ACTION_CHIP;
            btn.label = botChips[i].label;
            btn.enabled = (botChips[i].action == HitItem::Action::SYNC_CLIPBOARD) || !isViewOnly_;
            panelHits_.push_back(btn);
            bx += widths[i] + btnGap;
          }
          innerY += btnH + scalePx(10, dpi);
        } else {
          // Weighted single row matching Android HOME action card: Win 键 / Ctrl+Alt+Del / 同步剪贴板
          int w0 = static_cast<int>(std::lround((innerW - btnGap * 2) * (0.90 / 3.20)));
          int w1 = static_cast<int>(std::lround((innerW - btnGap * 2) * (1.25 / 3.20)));
          int w2 = (innerW - btnGap * 2) - w0 - w1;
          const int widths[3] = {w0, w1, w2};
          const struct { const wchar_t* label; HitItem::Action action; } chips[3] = {
              {cfg_.isLinuxHost() ? L"Super 键" : L"Win 键", HitItem::Action::SEND_WIN},
              {L"Ctrl+Alt+Del", HitItem::Action::SEND_CAD},
              {L"同步剪贴板", HitItem::Action::SYNC_CLIPBOARD},
          };
          int bx = pad + cardPadX;
          for (int i = 0; i < 3; ++i) {
            HitItem btn{};
            btn.rc = {bx, innerY, bx + widths[i], innerY + btnH};
            btn.action = chips[i].action;
            btn.style = HitItem::Style::ACTION_CHIP;
            btn.label = chips[i].label;
            btn.enabled = (chips[i].action == HitItem::Action::SYNC_CLIPBOARD) || !isViewOnly_;
            panelHits_.push_back(btn);
            bx += widths[i] + btnGap;
          }
          innerY += btnH + scalePx(10, dpi);
        }
      } else {
        int btnW = (innerW - btnGap) / 2;
        const struct { const wchar_t* label; HitItem::Action action; } chips[2] = {
            {cfg_.isLinuxHost() ? L"Super 键" : L"Win 键", HitItem::Action::SEND_WIN},
            {L"Ctrl+Alt+Del", HitItem::Action::SEND_CAD},
        };
        for (int i = 0; i < 2; ++i) {
          int bx = pad + cardPadX + i * (btnW + btnGap);
          HitItem btn{};
          btn.rc = {bx, innerY, bx + btnW, innerY + btnH};
          btn.action = chips[i].action;
          btn.style = HitItem::Style::ACTION_CHIP;
          btn.label = chips[i].label;
          btn.enabled = !isViewOnly_;
          panelHits_.push_back(btn);
        }
        innerY += btnH + scalePx(10, dpi);
      }

      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }

    if (isStream && cfg_.isAndroidHost()) {
      int cardStart = cy;
      int cardPadX = scalePx(12, dpi);
      int innerY = cy + scalePx(4, dpi);
      int minRowH = scalePx(48, dpi);

      HitItem keepSw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, innerY, minRowH,
          HitItem::Action::TOGGLE_ANDROID_KEEP_UNLOCKED,
          L"保持被控端解锁",
          L"防止被控端自动熄屏锁定",
          androidKeepUnlocked_);
      panelHits_.push_back(keepSw);
      innerY = keepSw.rc.bottom;

      panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});

      HitItem dimSw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, innerY, minRowH,
          HitItem::Action::TOGGLE_ANDROID_DIM_SCREEN,
          L"降低被控端亮度",
          L"将被控端的屏幕显示亮度调到最低",
          androidDimScreen_);
      panelHits_.push_back(dimSw);
      innerY = dimSw.rc.bottom;

      panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});

      HitItem bottomNavSw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, innerY, minRowH,
          HitItem::Action::TOGGLE_ANDROID_BOTTOM_NAV,
          L"底部导航按钮",
          L"在画面底部显示安卓导航按钮",
          androidBottomNav_);
      panelHits_.push_back(bottomNavSw);
      innerY = bottomNavSw.rc.bottom + scalePx(4, dpi);

      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }

    // Category Navigation Rows Card (显示与画质 / 键鼠与触控 / 安全与隐私 / 网络与线路 / [文件传输] / 更多设置)
    {
      int cardStart = cy;
      int cardPadX = scalePx(12, dpi);
      int innerY = cy + scalePx(2, dpi);
      int navH = scalePx(44, dpi);
      int rowIdx = 0;

      struct NavSpec {
        const wchar_t* label;
        HitItem::Action action;
        int page;
        int iconId;
      };
      std::vector<NavSpec> navs;
      navs.reserve(8);
      navs.push_back({L"显示与画质", HitItem::Action::NAV_PAGE, 1, kIconNavDisplay});
      navs.push_back({L"键鼠与触控", HitItem::Action::NAV_PAGE, 5, kIconNavInput});
      navs.push_back({L"安全与隐私", HitItem::Action::NAV_PAGE, 2, kIconNavSecurity});
      navs.push_back({L"网络与线路", HitItem::Action::NAV_PAGE, 3, kIconNavNetwork});
      if (cfg_.transportMode != "DIRECT_TCP") {
        navs.push_back({L"文件传输", HitItem::Action::OPEN_FILE_TRANSFER, 0, kIconNavFiles});
      }
      navs.push_back({L"P2P 设置", HitItem::Action::NAV_PAGE, 6, kIconNavP2P});
      navs.push_back({L"声音设置", HitItem::Action::NAV_PAGE, 7, kIconNavAudio});
      navs.push_back({L"更多设置", HitItem::Action::NAV_PAGE, 4, kIconNavMore});

      for (const auto& spec : navs) {
        if (rowIdx > 0) {
          panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});
        }
        HitItem row{};
        row.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
        row.action = spec.action;
        row.style = HitItem::Style::NAV_ROW;
        row.arg1 = spec.page;
        row.iconId = spec.iconId;
        row.label = spec.label;
        panelHits_.push_back(row);
        innerY += navH;
        ++rowIdx;
      }
      innerY += scalePx(2, dpi);
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }
  } else if (activeTab_ == 1) {
    // --- PAGE 1: 显示与画质 ---
    int cardPadX = scalePx(12, dpi);

    // Virtual Display Toggle (top of Display & Quality for PC / Mac DirectStream hosts)
    if (isStream && !cfg_.isAndroidHost()) {
      int vddStart = cy;
      int vddY = cy + scalePx(4, dpi);
      HitItem sw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, vddY, scalePx(46, dpi),
          HitItem::Action::TOGGLE_STREAM_VDD,
          L"虚拟屏模式",
          cfg_.isLinuxHost() ? L"通过 Mutter RecordVirtual / XRandR 匹配本机分辨率"
                             : L"创建虚拟屏以 1:1 匹配本机分辨率",
          cfg_.useVirtualDisplay);
      panelHits_.push_back(sw);
      vddY = sw.rc.bottom + scalePx(4, dpi);
      panelCards_.push_back({{pad, vddStart, panelW_ - pad, vddY}, scalePx(12, dpi), false});
      cy = vddY + scalePx(12, dpi);
    }

    // Card 0: Display Selector (when streaming a Windows/macOS host with reported displays)
    if (isStream && !cfg_.isAndroidHost() && !displayList_.displays.empty()) {
      addSecTitle(L"显示器");
      int cardStart = cy;
      int innerY = cy + scalePx(10, dpi);
      const std::string activeDispId = !displayList_.activeDisplayId.empty()
          ? displayList_.activeDisplayId
          : cfg_.selectedDisplayId;
      int cx = pad + cardPadX;
      for (const auto& d : displayList_.displays) {
        std::wstring lbl = utf8ToWide(d.name);
        if (d.isPrimary) lbl += L" (主)";
        if (d.width > 0 && d.height > 0) {
          wchar_t szBuf[32];
          swprintf_s(szBuf, L" · %d×%d", d.width, d.height);
          lbl += szBuf;
        }
        int cw = measureTextPxDWrite(lbl.c_str(), fmtChip.Get()) + scalePx(20, dpi);
        int maxRowW = contentW - cardPadX * 2;
        if (cw > maxRowW) cw = maxRowW;
        if (cx + cw > panelW_ - pad - cardPadX && cx > pad + cardPadX) {
          cx = pad + cardPadX;
          innerY += chipH + chipGap;
        }
        HitItem item{};
        item.rc = {cx, innerY, cx + cw, innerY + chipH};
        item.action = HitItem::Action::SELECT_DISPLAY;
        item.style = HitItem::Style::CHIP;
        item.str1 = d.id;
        item.label = lbl;
        item.selected = (d.id == activeDispId) ||
                        (activeDispId.empty() && displayList_.findActive() == &d);
        panelHits_.push_back(item);
        cx += cw + chipGap;
      }
      innerY += chipH + scalePx(10, dpi);
      if (displayList_.displays.size() > 1) {
        panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + scalePx(18, dpi)},
                               L"不同显示器的分辨率及缩放设置相互独立", 1, 1, false});
        innerY += scalePx(22, dpi);
      }
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }

    // Card 1: Collapsible Resolution + Display Scale Rows (5-tier adaptive row for Android hosts)
    if (!cfg_.isAndroidHost()) {
      int cardStart = cy;
      int innerY = cy + scalePx(2, dpi);
      addResolutionAndScaleRows(cardPadX, innerY);
      innerY += scalePx(2, dpi);
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    } else {
      int cardStart = cy;
      int cardPadXLocal = scalePx(12, dpi);
      int innerY = cy + scalePx(2, dpi);
      addAndroidResolutionRow(cardPadXLocal, innerY);
      panelDividers_.push_back({pad + cardPadXLocal, panelW_ - pad - cardPadXLocal, innerY});
      innerY += scalePx(8, dpi);
      panelTexts_.push_back({{pad + cardPadXLocal, innerY, panelW_ - pad - cardPadXLocal, innerY + scalePx(18, dpi)},
                             L"按 Android 被控屏比例等比计算，横竖屏切换自动适配", 1, 1, false});
      innerY += scalePx(24, dpi);
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }

    // Card 2: Stream FPS / Bitrate (Chips + Slider) / Codec Controls
    if (isStream) {
      addSecTitle(L"帧率与码率");
      int cardStart = cy;
      int innerY = cy + scalePx(10, dpi);
      int segH = scalePx(34, dpi);
      int innerPad = scalePx(3, dpi);
      int gap = scalePx(3, dpi);
      int trackW = contentW - cardPadX * 2;

      auto addSegGroup = [&](const wchar_t* title, const std::vector<std::wstring>& labels,
                             const std::vector<int>& args, int selectedArg, HitItem::Action action) {
        if (title) {
          panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + scalePx(18, dpi)}, title, 1, 1, false});
          innerY += scalePx(22, dpi);
        }

        RECT trackRc{pad + cardPadX, innerY, pad + cardPadX + trackW, innerY + segH};
        panelSegTracks_.push_back(trackRc);

        int count = static_cast<int>(labels.size());
        int cellW = (trackW - innerPad * 2 - gap * (count - 1)) / max(1, count);
        for (int i = 0; i < count; ++i) {
          int x1 = trackRc.left + innerPad + i * (cellW + gap);
          int x2 = (i == count - 1) ? (trackRc.right - innerPad) : (x1 + cellW);
          HitItem seg{};
          seg.rc = {x1, trackRc.top + innerPad, x2, trackRc.bottom - innerPad};
          seg.action = action;
          seg.style = HitItem::Style::SEG_ITEM;
          seg.arg1 = args[static_cast<size_t>(i)];
          seg.label = labels[static_cast<size_t>(i)];
          seg.selected = (seg.arg1 == selectedArg);
          panelHits_.push_back(seg);
        }
        innerY += segH + scalePx(12, dpi);
      };

      addSegGroup(
          nullptr,
          {L"30 fps", L"60 fps", L"90 fps", L"120 fps"},
          {30, 60, 90, 120},
          cfg_.streamFps,
          HitItem::Action::SET_STREAM_FPS);

      // Bitrate Header ("目标码率" left + "自动" / "XX Mbps" mono right)
      {
        wchar_t brVal[32];
        if (cfg_.targetBitrateMbps <= 0) wcscpy_s(brVal, L"自动");
        else swprintf_s(brVal, L"%d Mbps", cfg_.targetBitrateMbps);
        panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX - scalePx(76, dpi), innerY + scalePx(18, dpi)}, L"目标码率", 1, 0, false});
        panelTexts_.push_back({{panelW_ - pad - cardPadX - scalePx(84, dpi), innerY, panelW_ - pad - cardPadX, innerY + scalePx(18, dpi)}, brVal, 4, 1, true});
        innerY += scalePx(24, dpi);

        // Synced with Android BITRATE_PRESETS_MBPS = {0, 2, 5, 15, 30, 60, 120, 200}
        const struct { const wchar_t* label; int mbps; } kBrPresets[8] = {
            {L"自动", 0}, {L"2M", 2}, {L"5M", 5}, {L"15M", 15}, {L"30M", 30}, {L"60M", 60}, {L"120M", 120}, {L"200M", 200},
        };
        int bx = pad + cardPadX;
        for (const auto& bp : kBrPresets) {
          int cw = measureTextPxDWrite(bp.label, fmtChip.Get()) + scalePx(18, dpi);
          if (bx + cw > panelW_ - pad - cardPadX && bx > pad + cardPadX) {
            bx = pad + cardPadX;
            innerY += chipH + chipGap;
          }
          HitItem chip{};
          chip.rc = {bx, innerY, bx + cw, innerY + chipH};
          chip.action = HitItem::Action::SET_STREAM_BITRATE;
          chip.style = HitItem::Style::CHIP;
          chip.arg1 = bp.mbps;
          chip.label = bp.label;
          chip.selected = (cfg_.targetBitrateMbps == bp.mbps);
          panelHits_.push_back(chip);
          bx += cw + chipGap;
        }
        innerY += chipH + scalePx(6, dpi);

        int sliderH = scalePx(24, dpi);
        HitItem slider{};
        slider.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + sliderH};
        slider.action = HitItem::Action::SET_STREAM_BITRATE_SLIDER;
        slider.style = HitItem::Style::SLIDER;
        slider.arg1 = std::clamp(cfg_.targetBitrateMbps, 1, hud_fmt::kMaxStreamBitrateMbps);
        slider.arg2 = hud_fmt::kMaxStreamBitrateMbps;
        slider.label = L"目标码率滑块";
        panelHits_.push_back(slider);
        innerY += sliderH + scalePx(10, dpi);
      }

      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);

      // Card 2b: Stream Codec Settings (Codec Format + Encoder Device)
      addSecTitle(L"串流编码设置");
      cardStart = cy;
      innerY = cy + scalePx(10, dpi);

      addSegGroup(
          L"编码格式",
          {L"HEVC 优先", L"H.264"},
          {1, 0},
          cfg_.preferHevc ? 1 : 0,
          HitItem::Action::SET_STREAM_CODEC);

      const bool supportsHostEncoderSelect = !cfg_.isMacHost() && !cfg_.isAndroidHost();
      if (supportsHostEncoderSelect) {
        panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});
        innerY += scalePx(10, dpi);
        panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + scalePx(18, dpi)},
                               L"编码设备", 1, 0, false});
        innerY += scalePx(24, dpi);

        struct EncChipOpt {
          std::string id;
          std::wstring label;
          bool enabled = true;
        };
        std::vector<EncChipOpt> hwOpts;
        bool encDetected = false;
        if (hasEncoderList_) {
          encDetected = encoderList_.detected;
          for (const auto& h : encoderList_.hardwareEncoders) {
            std::string rawLbl = !h.adapterName.empty() ? h.adapterName : (!h.encoderName.empty() ? h.encoderName : h.id);
            hwOpts.push_back({h.id, utf8ToWide(rawLbl), true});
          }
        } else if (cfg_.hostVideoEncoders.detected) {
          encDetected = true;
          for (const auto& h : cfg_.hostVideoEncoders.hardwareEncoders) {
            std::string rawLbl = !h.adapterName.empty() ? h.adapterName : (!h.encoderName.empty() ? h.encoderName : h.id);
            hwOpts.push_back({h.id, utf8ToWide(rawLbl), true});
          }
        }

        std::string curPref = normalizeViewerVideoEncoder(cfg_.videoEncoder);
        if (encDetected && hwOpts.empty()) {
          curPref = "cpu";
        } else if (encDetected && hwOpts.size() == 1 && curPref == hwOpts[0].id) {
          curPref = "";
        }

        std::vector<EncChipOpt> chips;
        if (encDetected && hwOpts.empty()) {
          chips.push_back({"", L"显卡优先（无可用显卡）", false});
          chips.push_back({"cpu", L"CPU 软件编码", true});
        } else if (encDetected && hwOpts.size() == 1) {
          chips.push_back({"", L"显卡优先 (" + hwOpts[0].label + L")", true});
          chips.push_back({"cpu", L"CPU 软件编码", true});
        } else if (encDetected && hwOpts.size() >= 2) {
          chips.push_back({"", L"显卡编码优先 (自动)", true});
          for (const auto& hw : hwOpts) {
            chips.push_back(hw);
          }
          chips.push_back({"cpu", L"CPU 软件编码", true});
        } else {
          chips.push_back({"", L"显卡编码优先", true});
          chips.push_back({"cpu", L"CPU 软件编码", true});
        }

        int ex = pad + cardPadX;
        const int maxRight = panelW_ - pad - cardPadX;
        for (const auto& chOpt : chips) {
          int cw = measureTextPxDWrite(chOpt.label.c_str(), fmtChip.Get()) + scalePx(18, dpi);
          cw = std::min(cw, contentW - cardPadX * 2);
          if (ex + cw > maxRight && ex > pad + cardPadX) {
            ex = pad + cardPadX;
            innerY += chipH + chipGap;
          }
          HitItem chip{};
          chip.rc = {ex, innerY, ex + cw, innerY + chipH};
          chip.action = HitItem::Action::SET_VIDEO_ENCODER;
          chip.style = HitItem::Style::CHIP;
          chip.str1 = chOpt.id;
          chip.label = chOpt.label;
          chip.enabled = chOpt.enabled;
          chip.selected = chOpt.enabled && (curPref == chOpt.id);
          panelHits_.push_back(chip);
          ex += cw + chipGap;
        }
        innerY += chipH + scalePx(6, dpi);

        std::wstring encSub;
        if (encDetected && hwOpts.empty()) {
          encSub = L"未检测到可用硬件编码器，当前使用 CPU 软件编码";
        } else if (hasEncoderList_ && !encoderList_.activeEncoderName.empty()) {
          encSub = L"当前生效: " + utf8ToWide(encoderList_.activeEncoderName);
          if (!encoderList_.activeCodec.empty()) {
            encSub += L" (" + utf8ToWide(encoderList_.activeCodec) + L")";
          }
        } else if (curPref == "cpu") {
          encSub = L"强制使用 CPU 软件编码";
        } else if (curPref.rfind("gpu:", 0) == 0) {
          encSub = L"指定目标显卡硬件编码，跨卡自动高速直传";
        } else {
          encSub = L"优先使用屏幕所在显卡硬件编码，不可用时自动回退 CPU";
        }
        const int encSubH = scalePx(34, dpi);
        panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + encSubH},
                               encSub, 1, 1, false, true});
        innerY += encSubH + scalePx(2, dpi);
      }

      innerY -= scalePx(2, dpi);
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }
  } else if (activeTab_ == 2) {
    // --- PAGE 2: 安全与隐私 (隐私与锁屏 + Windows RDP 登录凭据) ---
    syncNetworkDraftFromConfig(false);
    addSecTitle(L"隐私与锁屏");
    int cardStart = cy;
    int cardPadX = scalePx(12, dpi);
    int innerY = cy + scalePx(6, dpi);
    int minRowH = scalePx(48, dpi);
    int rowIdx = 0;

    auto addSwitchRow = [&](const wchar_t* title, const wchar_t* sub, HitItem::Action act, bool checked, bool enabled = true) {
      if (rowIdx > 0) {
        panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});
      }
      HitItem sw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, innerY, minRowH,
          act, title, sub, checked, enabled);
      panelHits_.push_back(sw);
      innerY = sw.rc.bottom;
      ++rowIdx;
    };

    addSwitchRow(
        L"连接前验证",
        L"新建连接（远控、终端、双向文件传输、独立端口映射）前验证锁屏密码 / PIN / Windows Hello",
        HitItem::Action::TOGGLE_REQUIRE_AUTH,
        cfg_.requireAuthBeforeConnect);

    const bool isMacHost = cfg_.isMacHost();
    const bool isLinuxHost = cfg_.isLinuxHost();
    const bool isAndroidHost = cfg_.isAndroidHost();
    if (isAndroidHost) {
      innerY += scalePx(6, dpi);
      std::wstring msg = L"控制权限与指点模式由 Android 被控端统一管理";
      int msgW = max(scalePx(80, dpi), contentW - cardPadX * 2);
      int msgH = max(scalePx(20, dpi), measureWrappedTextHeightPxDWrite(msg, fmtSubWrapPanel.Get(), static_cast<float>(msgW)));
      panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + msgH},
                             msg, 2, 2, false, false, true, true});
      innerY += msgH + scalePx(8, dpi);
    } else if (isStream) {
      const wchar_t* privSub = cfg_.useVirtualDisplay
          ? (isMacHost ? L"连接时黑色遮罩覆盖 Mac 物理屏幕并锁住光标，断开自动恢复"
                       : (isLinuxHost ? L"Linux 隐私屏将在后续版本支持"
                                      : L"连接时熄灭电脑物理显示器，断开自动恢复"))
          : L"需先开启「虚拟屏模式」后可用";
      addSwitchRow(
          L"隐私屏模式",
          privSub,
          HitItem::Action::TOGGLE_STREAM_PRIVACY,
          cfg_.useVirtualDisplay && cfg_.privacyScreen,
          cfg_.useVirtualDisplay);
      addSwitchRow(
          L"断开连接后自动锁屏",
          isMacHost ? L"退出远控后恢复屏幕并锁定 Mac"
                    : (isLinuxHost ? L"退出远控后锁定 Linux 会话"
                                   : L"退出远控后恢复屏幕并锁定 Windows"),
          HitItem::Action::TOGGLE_STREAM_LOCK,
          cfg_.lockOnDisconnect);
      innerY += scalePx(6, dpi);
    } else {
      innerY += scalePx(6, dpi);
      std::wstring msg = L"当前为传统 RDP 模式，隐私屏与自动锁屏仅串流模式可用";
      int msgW = max(scalePx(80, dpi), contentW - cardPadX * 2);
      int msgH = max(scalePx(20, dpi), measureWrappedTextHeightPxDWrite(msg, fmtSubWrapPanel.Get(), static_cast<float>(msgW)));
      panelTexts_.push_back({{pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + msgH},
                             msg, 2, 2, false, false, true, true});
      innerY += msgH + scalePx(8, dpi);

      if (!cfg_.isStreamOnlyHost()) {
        const int inLeft = pad + cardPadX;
        const int inRight = panelW_ - pad - cardPadX;
        panelDividers_.push_back({inLeft, inRight, innerY});
        innerY += scalePx(10, dpi);
        int boxTop = innerY;
        int btnW = scalePx(76, dpi);
        int btnH = scalePx(28, dpi);
        std::string credSummary = draftUsername_.empty() ? "未设置用户名" : draftUsername_;
        if (!draftDomain_.empty()) credSummary += " (" + draftDomain_ + ")";
        credSummary += draftHasPassword_ ? " · 密码已填" : " · 密码未填";
        panelTexts_.push_back({{inLeft + scalePx(10, dpi), boxTop + scalePx(6, dpi), inRight - btnW - scalePx(16, dpi), boxTop + scalePx(22, dpi)},
                               L"Windows RDP 登录凭据", 2, 2, false});
        panelTexts_.push_back({{inLeft + scalePx(10, dpi), boxTop + scalePx(23, dpi), inRight - btnW - scalePx(16, dpi), boxTop + scalePx(41, dpi)},
                               utf8ToWide(credSummary), 1, 0, false});
        HitItem credBtn{};
        credBtn.rc = {inRight - scalePx(10, dpi) - btnW, boxTop + scalePx(10, dpi), inRight - scalePx(10, dpi), boxTop + scalePx(10, dpi) + btnH};
        credBtn.action = HitItem::Action::EDIT_NETWORK_TEXT_PARAMS;
        credBtn.style = HitItem::Style::ACTION_CHIP;
        credBtn.arg1 = 1;
        credBtn.label = L"编辑凭据";
        panelHits_.push_back(credBtn);
        int boxBottom = boxTop + scalePx(48, dpi);
        panelCards_.push_back({{inLeft, boxTop, inRight, boxBottom}, scalePx(9, dpi), true});
        innerY = boxBottom + scalePx(8, dpi);

        if (draftUsername_.empty() || !draftHasPassword_) {
          std::wstring warnTxt = L"切换或连接 RDP 模式前请先填写用户名和登录密码";
          int wh = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(warnTxt, fmtSubWrapPanel.Get(), static_cast<float>(msgW)));
          panelTexts_.push_back({{inLeft, innerY, inRight, innerY + wh}, warnTxt, 2, 4, false, false, true, true});
          innerY += wh + scalePx(8, dpi);
        }

        if (hasPendingNetworkChanges()) {
          panelDividers_.push_back({inLeft, inRight, innerY + scalePx(2, dpi)});
          innerY += scalePx(10, dpi);
          std::wstring blocker = currentNetworkBlockerMessage();
          if (!blocker.empty()) {
            int bh = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(blocker, fmtSubWrapPanel.Get(), static_cast<float>(msgW)));
            panelTexts_.push_back({{inLeft, innerY, inRight, innerY + bh}, blocker, 2, 4, false, false, true, true});
            innerY += bh + scalePx(8, dpi);
          }
          int bGap = scalePx(8, dpi);
          int wReset = (msgW - bGap) * 4 / 11;
          int fBtnH = scalePx(34, dpi);

          HitItem rstBtn{};
          rstBtn.rc = {inLeft, innerY, inLeft + wReset, innerY + fBtnH};
          rstBtn.action = HitItem::Action::RESET_NETWORK_DRAFT;
          rstBtn.style = HitItem::Style::ACTION_CHIP;
          rstBtn.label = L"还原";
          panelHits_.push_back(rstBtn);

          HitItem appBtn{};
          appBtn.rc = {inLeft + wReset + bGap, innerY, inRight, innerY + fBtnH};
          appBtn.action = HitItem::Action::APPLY_NETWORK_DRAFT;
          appBtn.style = HitItem::Style::PRIMARY_BTN;
          appBtn.label = L"应用并重连";
          appBtn.enabled = blocker.empty();
          panelHits_.push_back(appBtn);

          innerY += fBtnH + scalePx(8, dpi);
        }
      }
    }

    panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
    cy = innerY + scalePx(12, dpi);
  } else if (activeTab_ == 3) {
    // --- PAGE 3: 网络与线路 ---
    syncNetworkDraftFromConfig(false);
    QuickTransportSwitch quick = hud_fmt::resolveQuickTransportSwitch(cfg_, telemetry_);
    {
      int actGap = scalePx(8, dpi);
      int halfW = (contentW - actGap) / 2;
      int actH = scalePx(34, dpi);

      HitItem swItem{};
      swItem.rc = {pad, cy, pad + halfW, cy + actH};
      swItem.action = HitItem::Action::SWITCH_ROUTE;
      swItem.style = HitItem::Style::ACTION_CHIP;
      swItem.label = quick.label;
      swItem.str1 = quick.targetKind;
      swItem.str2 = quick.targetAddr;
      swItem.arg1 = quick.relayDisabled ? 1 : 0;
      panelHits_.push_back(swItem);

      HitItem reItem{};
      reItem.rc = {pad + halfW + actGap, cy, panelW_ - pad, cy + actH};
      reItem.action = HitItem::Action::RECONNECT_SESSION;
      reItem.style = HitItem::Style::ACTION_CHIP;
      reItem.label = L"重新连接";
      panelHits_.push_back(reItem);

      cy += actH + scalePx(12, dpi);
    }

    addSecTitle(L"实时连接状态");
    int cols = 2;
    int tileGap = scalePx(8, dpi);
    int tileW = (contentW - tileGap) / cols;
    int tileH = scalePx(62, dpi);
    int rows = 3;

    struct MetricSpec {
      std::wstring label;
      std::wstring value;
      std::wstring detail;
      int valColorRole = 0;
    };
    std::string rttStr = (telemetry_.rttMs >= 0.0)
        ? ([&]() { char b[32]; std::snprintf(b, sizeof(b), "%.1f ms", telemetry_.rttMs); return std::string(b); }())
        : "--";
    std::string minRttStr = (telemetry_.minRttMs >= 0.0)
        ? ([&]() { char b[32]; std::snprintf(b, sizeof(b), "最小 %.1f ms", telemetry_.minRttMs); return std::string(b); }())
        : "最小 --";
    std::string jitterLossVal = [&]() {
      char b[48];
      if (telemetry_.rttMs >= 0.0) {
        std::snprintf(b, sizeof(b), "%.2f%% · ±%.1f ms", telemetry_.lossPct, telemetry_.jitterMs);
      } else {
        std::snprintf(b, sizeof(b), "%.2f%% · --", telemetry_.lossPct);
      }
      return std::string(b);
    }();
    uint64_t effRxBps = hud_fmt::resolveEffectiveRxBytesPerSec(cfg_, telemetry_, streamRxMbps_);
    std::string rxRate = hud_fmt::formatBitrateSpaced(effRxBps);
    std::string txRate = hud_fmt::formatBitrateSpaced(telemetry_.txBytesPerSec);
    std::string rxTot = "累计 " + hud_fmt::formatBytesTotal(telemetry_.totalRxBytes);
    std::string txTot = "累计 " + hud_fmt::formatBytesTotal(telemetry_.totalTxBytes);
    std::string codecLbl = isStream
        ? (streamCodecTag_.empty() ? (cfg_.preferHevc ? "HEVC" : "H264") : streamCodecTag_)
        : "RDP";
    std::string fpsVal = isStream
        ? ([&]() { char b[32]; std::snprintf(b, sizeof(b), "%.0f fps", streamFpsNow_ > 0.5 ? streamFpsNow_ : static_cast<double>(cfg_.streamFps)); return std::string(b); }())
        : "RDP 桌面";
    std::string resDetail = [&]() {
      char b[64];
      std::snprintf(b, sizeof(b), "%d×%d · %s", actualW_, actualH_, codecLbl.c_str());
      return std::string(b);
    }();
    std::string durNet = hud_fmt::formatElapsedHms(currentElapsedSeconds()) + " · " + networkLabel_;
    std::string activeClean = hud_fmt::formatRouteAddrForDisplay(telemetry_.activeAddr);
    std::string hostClean = hud_fmt::formatRouteAddrForDisplay(cfg_.host);
    std::string peerDet = !activeClean.empty()
        ? activeClean
        : (telemetry_.modeLabel.empty() ? hostClean : telemetry_.modeLabel);

    std::wstring retransDet = hud_fmt::formatRetransDetail(isStream ? streamRetransTotal_ : telemetry_.retransTotal, telemetry_);
    MetricSpec metrics[6] = {
        {L"网络延迟", utf8ToWide(rttStr), utf8ToWide(minRttStr), telemetry_.rttMs > kHudRttAlertThresholdMs ? 5 : 0},
        {L"抖动丢包", utf8ToWide(jitterLossVal), retransDet, telemetry_.lossPct > kHudLossAlertThresholdPercent ? 5 : 0},
        {L"实时下载", utf8ToWide(rxRate), utf8ToWide(rxTot), 0},
        {L"实时上行", utf8ToWide(txRate), utf8ToWide(txTot), 0},
        {L"远控参数", utf8ToWide(fpsVal), utf8ToWide(resDetail), 0},
        {L"连接信息", utf8ToWide(durNet), utf8ToWide(peerDet), 0},
    };

    for (int idx = 0; idx < 6; ++idx) {
      int r = idx / cols;
      int c = idx % cols;
      int tx = pad + c * (tileW + tileGap);
      int ty = cy + r * (tileH + tileGap);
      panelCards_.push_back({{tx, ty, tx + tileW, ty + tileH}, scalePx(10, dpi), true});

      int inPadX = scalePx(10, dpi);
      panelTexts_.push_back({{tx + inPadX, ty + scalePx(6, dpi), tx + tileW - inPadX, ty + scalePx(21, dpi)}, metrics[idx].label, 3, 2, false});
      panelTexts_.push_back({{tx + inPadX, ty + scalePx(21, dpi), tx + tileW - inPadX, ty + scalePx(41, dpi)}, metrics[idx].value, 4, metrics[idx].valColorRole, false});
      panelTexts_.push_back({{tx + inPadX, ty + scalePx(42, dpi), tx + tileW - inPadX, ty + tileH - scalePx(4, dpi)}, metrics[idx].detail, 5, 1, false});
    }
    cy += rows * tileH + max(0, rows - 1) * tileGap + scalePx(10, dpi);

    std::vector<RouteItem> displayRoutes = hud_fmt::filterMonitorRoutesForDisplay(telemetry_.routes);
    if (!displayRoutes.empty()) {
      int cardStart = cy;
      int inPadX = scalePx(10, dpi);
      int inY = cy + scalePx(8, dpi);
      int reachCount = 0;
      for (const auto& rt : displayRoutes) {
        if (rt.reachable) ++reachCount;
      }
      panelTexts_.push_back({{pad + inPadX, inY, panelW_ - pad - scalePx(80, dpi), inY + scalePx(18, dpi)}, L"线路质量监测", 3, 2, false});
      wchar_t reachBuf[32];
      swprintf_s(reachBuf, L"%d 条可达", reachCount);
      panelTexts_.push_back({{panelW_ - pad - scalePx(90, dpi), inY, panelW_ - pad - inPadX, inY + scalePx(18, dpi)}, reachBuf, 3, 1, true});
      inY += scalePx(24, dpi);

      int rx = pad + inPadX;
      int rowW = contentW - inPadX * 2;
      int rH = scalePx(28, dpi);
      int rGap = scalePx(6, dpi);
      int maxRoutes = min<int>(static_cast<int>(displayRoutes.size()), 8);
      for (int i = 0; i < maxRoutes; ++i) {
        const auto& rt = displayRoutes[static_cast<size_t>(i)];
        std::string title = rt.label.empty() ? rt.kind : rt.label;
        std::string displayNode = hud_fmt::formatRouteNodeDisplay(rt);
        if (!displayNode.empty()) {
          title += " · " + displayNode;
        }
        char mBuf[48];
        if (rt.reachable) {
          if (rt.lossPct >= 0.1) std::snprintf(mBuf, sizeof(mBuf), "%.0fms · %.1f%%", rt.rttMs, rt.lossPct);
          else std::snprintf(mBuf, sizeof(mBuf), "%.0fms", rt.rttMs);
        } else {
          std::snprintf(mBuf, sizeof(mBuf), "不可达");
        }
        std::wstring wTitle = utf8ToWide(title);
        std::wstring wMet = utf8ToWide(mBuf);
        RECT rcRow{rx, inY, rx + rowW, inY + rH};
        if (rt.reachable && !rt.current) {
          HitItem hit{};
          hit.rc = rcRow;
          hit.action = HitItem::Action::SWITCH_ROUTE;
          hit.style = HitItem::Style::ROUTE_CHIP;
          hit.str1 = rt.kind;
          hit.str2 = rt.addr;
          hit.arg1 = 0;
          hit.label = wTitle;
          hit.subLabel = wMet;
          hit.selected = false;
          hit.enabled = true;
          panelHits_.push_back(hit);
        } else {
          panelStaticRoutes_.push_back({rcRow, wTitle, wMet, rt.current, rt.reachable});
        }
        inY += rH + rGap;
      }
      inY += (maxRoutes > 0) ? (scalePx(10, dpi) - rGap) : scalePx(10, dpi);
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, inY}, scalePx(10, dpi), true});
      cy = inY + scalePx(12, dpi);
    }

    // --- 协议与通道参数 (Collapsible section above TCP 端口映射, aligned with Android) ---
    {
      int cardStart = cy;
      int cardPadX = scalePx(12, dpi);
      int innerY = cy + scalePx(4, dpi);
      int navH = scalePx(38, dpi);
      size_t protoCardIdx = panelCards_.size();
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      std::wstring protoSummary =
          hud_fmt::formatProtocolShortLabel(draftProtocol_) + L" · " +
          hud_fmt::formatTransportShortLabel(draftTransportMode_);
      HitItem nav{};
      nav.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + navH};
      nav.action = HitItem::Action::TOGGLE_PROTOCOL_CONFIG_SECTION;
      nav.style = HitItem::Style::NAV_ROW;
      nav.label = L"协议与通道参数";
      nav.subLabel = protoSummary;
      nav.selected = expandProtocolConfig_;
      panelHits_.push_back(nav);
      innerY += navH;

      if (expandProtocolConfig_) {
        panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY + scalePx(2, dpi)});
        innerY += scalePx(10, dpi);
        const int inLeft = pad + cardPadX;
        const int inRight = panelW_ - pad - cardPadX;
        const int innerW = inRight - inLeft;
        const bool isStreamOnlyHost = cfg_.isStreamOnlyHost();
        auto fmtSubWrap = createTextFormat(
            static_cast<float>(scalePx(11, dpi)),
            DWRITE_FONT_WEIGHT_NORMAL,
            true,
            DWRITE_TEXT_ALIGNMENT_LEADING,
            DWRITE_PARAGRAPH_ALIGNMENT_CENTER,
            false);

        if (!isStreamOnlyHost) {
          int segH = scalePx(34, dpi);
          int innerPad = scalePx(3, dpi);
          int sGap = scalePx(3, dpi);
          RECT trackRc{inLeft, innerY, inRight, innerY + segH};
          panelSegTracks_.push_back(trackRc);
          const struct { const wchar_t* label; int arg; const char* code; } protoOpts[2] = {
              {L"RDP", 0, "RDP"},
              {L"串流模式", 1, "DIRECT_STREAM"},
          };
          int cellW = (innerW - innerPad * 2 - sGap) / 2;
          for (int i = 0; i < 2; ++i) {
            int x1 = trackRc.left + innerPad + i * (cellW + sGap);
            int x2 = (i == 1) ? (trackRc.right - innerPad) : (x1 + cellW);
            HitItem seg{};
            seg.rc = {x1, trackRc.top + innerPad, x2, trackRc.bottom - innerPad};
            seg.action = HitItem::Action::SET_DRAFT_PROTOCOL;
            seg.style = HitItem::Style::SEG_ITEM;
            seg.arg1 = protoOpts[i].arg;
            seg.label = protoOpts[i].label;
            seg.selected = (draftProtocol_ == protoOpts[i].code);
            panelHits_.push_back(seg);
          }
          innerY += segH + scalePx(10, dpi);

          if (draftProtocol_ == "RDP" && (draftUsername_.empty() || !draftHasPassword_)) {
            std::wstring warnTxt = L"切换为 RDP 模式前请前往「安全与隐私」填写用户名和登录密码";
            int wh = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(warnTxt, fmtSubWrap.Get(), static_cast<float>(innerW)));
            panelTexts_.push_back({{inLeft, innerY, inRight, innerY + wh}, warnTxt, 2, 4, false, false, true, true});
            innerY += wh + scalePx(8, dpi);
          }
        } else {
          const wchar_t* protoText = cfg_.isAndroidHost() ? L"会话协议：低延迟视频串流（Android）"
                                   : (cfg_.isLinuxHost() ? L"会话协议：低延迟视频串流（Linux 原生）"
                                                         : L"会话协议：低延迟视频串流（macOS 原生）");
          panelTexts_.push_back({{inLeft, innerY, inRight, innerY + scalePx(20, dpi)},
                                 protoText, 2, 2, false});
          innerY += scalePx(24, dpi);
        }

        // Transport mode selector chips
        {
          struct ModeSpec { const char* code; const wchar_t* label; };
          std::vector<ModeSpec> modes;
          modes.push_back({"P2P_FIRST", L"UDP P2P"});
          modes.push_back({"RELAY_ONLY", L"服务器中继"});
          if (draftProtocol_ == "RDP") {
            modes.push_back({"DIRECT_TCP", L"RDP 直连"});
          }
          int mx = inLeft;
          for (const auto& m : modes) {
            int cw = measureTextPxDWrite(m.label, fmtChip.Get()) + scalePx(20, dpi);
            if (mx + cw > inRight && mx > inLeft) {
              mx = inLeft;
              innerY += chipH + chipGap;
            }
            HitItem chip{};
            chip.rc = {mx, innerY, mx + cw, innerY + chipH};
            chip.action = HitItem::Action::SET_DRAFT_TRANSPORT;
            chip.style = HitItem::Style::CHIP;
            chip.str1 = m.code;
            chip.label = m.label;
            chip.selected = (draftTransportMode_ == m.code);
            panelHits_.push_back(chip);
            mx += cw + chipGap;
          }
          innerY += chipH + scalePx(10, dpi);
        }

        if (draftTransportMode_ == "P2P_FIRST") {
          HitItem swAuto{};
          swAuto.rc = {inLeft, innerY, inRight, innerY + scalePx(44, dpi)};
          swAuto.action = HitItem::Action::TOGGLE_AUTO_SWITCH_RELAY;
          swAuto.style = HitItem::Style::SWITCH_ROW;
          swAuto.label = L"卡顿时自动切中继";
          swAuto.subLabel = L"关闭后锁定 P2P 直连";
          swAuto.selected = cfg_.autoSwitchRelay;
          panelHits_.push_back(swAuto);
          innerY += scalePx(46, dpi) + scalePx(4, dpi);
        }

        if (draftTransportMode_ != "DIRECT_TCP") {
          panelTexts_.push_back({{inLeft, innerY, inRight, innerY + scalePx(18, dpi)}, L"中转节点", 1, 1, false});
          innerY += scalePx(19, dpi);
          std::wstring poolSub = (draftTransportMode_ == "P2P_FIRST")
              ? L"可全不选以仅局域网直连（需已配对）"
              : L"中继模式需至少选择一个节点";
          panelTexts_.push_back({{inLeft, innerY, inRight, innerY + scalePx(16, dpi)}, poolSub, 2, 2, false});
          innerY += scalePx(22, dpi);

          if (cfg_.relayPool.empty()) {
            int empTop = innerY;
            std::wstring empTxt = L"暂未配置中转节点，可在桌面端「设置」中添加";
            int eh = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(empTxt, fmtSubWrap.Get(), static_cast<float>(innerW - scalePx(20, dpi))));
            int empBot = empTop + scalePx(16, dpi) + eh;
            panelCards_.push_back({{inLeft, empTop, inRight, empBot}, scalePx(9, dpi), true});
            panelTexts_.push_back({{inLeft + scalePx(10, dpi), empTop + scalePx(8, dpi), inRight - scalePx(10, dpi), empBot - scalePx(8, dpi)},
                                   empTxt, 2, 2, false, false, true, true});
            innerY = empBot + scalePx(8, dpi);
          } else {
            int rx = inLeft;
            int rChipH = scalePx(30, dpi);
            int rGap = scalePx(8, dpi);
            for (const auto& entry : cfg_.relayPool) {
              bool sel = (std::find(draftRelayPoolIds_.begin(), draftRelayPoolIds_.end(), entry.id) != draftRelayPoolIds_.end());
              std::wstring wName = utf8ToWide(entry.name.empty() ? entry.addr : entry.name);
              const int chromeW = scalePx(9, dpi) + scalePx(12, dpi) + scalePx(4, dpi) + scalePx(9, dpi);
              int cw = chromeW + measureTextPxDWrite(wName, fmtChip.Get()) + scalePx(2, dpi);
              if (rx + cw > inRight && rx > inLeft) {
                rx = inLeft;
                innerY += rChipH + rGap;
              }
              HitItem rChip{};
              rChip.rc = {rx, innerY, min(inRight, rx + cw), innerY + rChipH};
              rChip.action = HitItem::Action::TOGGLE_RELAY_POOL_NODE;
              rChip.style = HitItem::Style::RELAY_POOL_CHIP;
              rChip.str1 = entry.id;
              rChip.label = wName;
              rChip.selected = sel;
              panelHits_.push_back(rChip);
              rx += cw + rGap;
            }
            innerY += rChipH + scalePx(8, dpi);
          }

          if (draftRelayPoolIds_.empty() && cfg_.tunnelServer.empty()) {
            std::wstring hint;
            int colorRole = 1;
            if (draftTransportMode_ == "RELAY_ONLY") {
              hint = L"当前为「中继模式」，请至少选择一个中转节点";
              colorRole = 4;
            } else if (cfg_.hasTunnelToken) {
              hint = L"未选中转节点：将作为「仅局域网」直连应用";
            } else {
              hint = L"未配对主机需至少选择一个中转节点";
              colorRole = 4;
            }
            int hh = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(hint, fmtSubWrap.Get(), static_cast<float>(innerW)));
            panelTexts_.push_back({{inLeft, innerY, inRight, innerY + hh}, hint, 2, colorRole, false, false, true, true});
            innerY += hh + scalePx(8, dpi);
          }
        } else {
          // DIRECT_TCP target host + port box
          int boxTop = innerY;
          int btnW = scalePx(76, dpi);
          int btnH = scalePx(28, dpi);
          std::wstring dispTarget = draftHost_.empty()
              ? L"未填写主机地址"
              : utf8ToWide(draftHost_ + ":" + std::to_string(draftPort_ > 0 ? draftPort_ : 3389));
          panelTexts_.push_back({{inLeft + scalePx(10, dpi), boxTop + scalePx(6, dpi), inRight - btnW - scalePx(16, dpi), boxTop + scalePx(20, dpi)},
                                 L"被控设备 IP / 域名 · RDP 端口", 2, 2, false});
          panelTexts_.push_back({{inLeft + scalePx(10, dpi), boxTop + scalePx(21, dpi), inRight - btnW - scalePx(16, dpi), boxTop + scalePx(40, dpi)},
                                 dispTarget, 4, 0, false});
          HitItem hostBtn{};
          hostBtn.rc = {inRight - scalePx(10, dpi) - btnW, boxTop + scalePx(10, dpi), inRight - scalePx(10, dpi), boxTop + scalePx(10, dpi) + btnH};
          hostBtn.action = HitItem::Action::EDIT_NETWORK_TEXT_PARAMS;
          hostBtn.style = HitItem::Style::ACTION_CHIP;
          hostBtn.arg1 = 2;
          hostBtn.label = L"修改目标";
          panelHits_.push_back(hostBtn);
          int boxBottom = boxTop + scalePx(46, dpi);
          panelCards_.push_back({{inLeft, boxTop, inRight, boxBottom}, scalePx(9, dpi), true});
          innerY = boxBottom + scalePx(6, dpi);
        }

        if (hasPendingNetworkChanges()) {
          panelDividers_.push_back({inLeft, inRight, innerY + scalePx(4, dpi)});
          innerY += scalePx(12, dpi);
          std::wstring blocker = currentNetworkBlockerMessage();
          if (!blocker.empty()) {
            int bh = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(blocker, fmtSubWrap.Get(), static_cast<float>(innerW)));
            panelTexts_.push_back({{inLeft, innerY, inRight, innerY + bh}, blocker, 2, 4, false, false, true, true});
            innerY += bh + scalePx(8, dpi);
          }
          int bGap = scalePx(8, dpi);
          int wReset = (innerW - bGap) * 4 / 11;
          int fBtnH = scalePx(34, dpi);

          HitItem rstBtn{};
          rstBtn.rc = {inLeft, innerY, inLeft + wReset, innerY + fBtnH};
          rstBtn.action = HitItem::Action::RESET_NETWORK_DRAFT;
          rstBtn.style = HitItem::Style::ACTION_CHIP;
          rstBtn.label = L"还原";
          panelHits_.push_back(rstBtn);

          HitItem appBtn{};
          appBtn.rc = {inLeft + wReset + bGap, innerY, inRight, innerY + fBtnH};
          appBtn.action = HitItem::Action::APPLY_NETWORK_DRAFT;
          appBtn.style = HitItem::Style::PRIMARY_BTN;
          appBtn.label = L"应用并重连";
          appBtn.enabled = blocker.empty();
          panelHits_.push_back(appBtn);

          innerY += fBtnH + scalePx(4, dpi);
        }
      }

      innerY += scalePx(4, dpi);
      panelCards_[protoCardIdx].rc.bottom = innerY;
      cy = innerY + scalePx(12, dpi);
    }

    // --- TCP Port Forwarding (Collapsible bottom section of 网络与线路) ---
    {
      int cardStart = cy;
      int cardPadX = scalePx(10, dpi);
      int inY = cy + scalePx(6, dpi);
      int navH = scalePx(38, dpi);

      size_t outerCardIdx = panelCards_.size();
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, inY}, scalePx(10, dpi), true});

      int totalRules = static_cast<int>(cfg_.portForwards.size());
      int enabledRules = 0;
      int activeRules = 0;
      for (const auto& r : cfg_.portForwards) {
        if (r.enabled) ++enabledRules;
      }
      for (const auto& st : telemetry_.portForwardStatuses) {
        if (st.active) ++activeRules;
      }
      wchar_t pfSub[64];
      if (expandPortForward_) {
        swprintf_s(pfSub, L"已配置 %d 条 · 收起", totalRules);
      } else if (totalRules == 0) {
        wcscpy_s(pfSub, L"未配置 · 点击展开");
      } else {
        swprintf_s(pfSub, L"运行 %d/%d 条 · 点击展开", activeRules, enabledRules);
      }

      HitItem nav{};
      nav.rc = {pad + cardPadX, inY, panelW_ - pad - cardPadX, inY + navH};
      nav.action = HitItem::Action::TOGGLE_PORT_FORWARD_SECTION;
      nav.style = HitItem::Style::NAV_ROW;
      nav.label = L"TCP 端口映射";
      nav.subLabel = pfSub;
      nav.selected = expandPortForward_;
      panelHits_.push_back(nav);
      inY += navH;

      if (expandPortForward_) {
        panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, inY + scalePx(2, dpi)});
        inY += scalePx(10, dpi);
        if (cfg_.transportMode == "DIRECT_TCP") {
          panelTexts_.push_back({
              {pad + cardPadX, inY, panelW_ - pad - cardPadX, inY + scalePx(36, dpi)},
              L"直连 TCP 模式未使用加密隧道，暂不支持双向端口映射。",
              2, 2, false, false, true, true});
          inY += scalePx(36, dpi);
        } else {
          int addW = scalePx(84, dpi);
          int addH = scalePx(26, dpi);
          panelTexts_.push_back({
              {pad + cardPadX, inY, panelW_ - pad - cardPadX - addW - scalePx(8, dpi), inY + addH},
              L"仅绑定 127.0.0.1，修改实时热生效",
              2, 2, false, false, true, false});
          HitItem addBtn{};
          addBtn.rc = {panelW_ - pad - cardPadX - addW, inY, panelW_ - pad - cardPadX, inY + addH};
          addBtn.action = HitItem::Action::ADD_PORT_FORWARD_RULE;
          addBtn.style = HitItem::Style::ACTION_CHIP;
          addBtn.label = L"+ 新增规则";
          panelHits_.push_back(addBtn);
          inY += addH + scalePx(8, dpi);

          if (telemetry_.reverseForwardUnsupported) {
            panelTexts_.push_back({
                {pad + cardPadX, inY, panelW_ - pad - cardPadX, inY + scalePx(34, dpi)},
                L"提示：被控端版本较旧，暂不支持反向端口映射（正向仍可用）。",
                2, 4, false, false, true, true});
            inY += scalePx(36, dpi);
          }

          if (cfg_.portForwards.empty()) {
            panelTexts_.push_back({
                {pad + cardPadX, inY, panelW_ - pad - cardPadX, inY + scalePx(34, dpi)},
                L"暂无映射规则，点击右上角「+ 新增规则」添加正向或反向端口映射。",
                2, 2, false, false, true, true});
            inY += scalePx(34, dpi);
          } else {
            for (size_t ri = 0; ri < cfg_.portForwards.size(); ++ri) {
              const auto& r = cfg_.portForwards[ri];
              const PortForwardStatus* stPtr = nullptr;
              for (const auto& st : telemetry_.portForwardStatuses) {
                if (st.ruleId == r.id) {
                  stPtr = &st;
                  break;
                }
              }
              bool isRev = (r.direction == "reverse");
              std::wstring dirTag = isRev ? L"[反向] " : L"[正向] ";
              std::wstring rTitle = dirTag + (!r.name.empty() ? utf8ToWide(r.name) : (L"规则 " + std::to_wstring(ri + 1)));
              std::string rHost = r.remoteHost.empty() ? "127.0.0.1" : r.remoteHost;
              std::string lHost = r.localHost.empty() ? "127.0.0.1" : r.localHost;
              char subBuf[192];
              if (isRev) {
                std::snprintf(subBuf, sizeof(subBuf), "被控端 127.0.0.1:%d -> 控制端 %s:%d",
                              r.remotePort, lHost.c_str(), r.localPort);
              } else {
                std::snprintf(subBuf, sizeof(subBuf), "控制端 127.0.0.1:%d -> 被控端 %s:%d",
                              r.localPort, rHost.c_str(), r.remotePort);
              }

              int ruleStart = inY;
              int rPadX = scalePx(8, dpi);
              int rLeft = pad + cardPadX;
              int rRight = panelW_ - pad - cardPadX;
              inY += scalePx(4, dpi);

              int swH = scalePx(42, dpi);
              HitItem sw{};
              sw.rc = {rLeft + rPadX, inY, rRight - rPadX, inY + swH};
              sw.action = HitItem::Action::TOGGLE_PORT_FORWARD_RULE;
              sw.style = HitItem::Style::SWITCH_ROW;
              sw.str1 = r.id;
              sw.label = rTitle;
              sw.subLabel = utf8ToWide(subBuf);
              sw.selected = r.enabled;
              panelHits_.push_back(sw);
              inY += swH + scalePx(2, dpi);

              int actH = scalePx(24, dpi);
              int chipW = scalePx(44, dpi);
              int chipGap = scalePx(6, dpi);
              int rightBtnsW = chipW * 2 + chipGap;

              std::wstring stText;
              int stColor = 2;
              if (!r.enabled) {
                stText = L"已停用";
                stColor = 2;
              } else if (stPtr && !stPtr->error.empty()) {
                stText = utf8ToWide(stPtr->error);
                stColor = 5;
              } else if (stPtr && stPtr->active) {
                std::string txStr = hud_fmt::formatBytesTotal(stPtr->bytesTx);
                std::string rxStr = hud_fmt::formatBytesTotal(stPtr->bytesRx);
                char stBuf[160];
                std::snprintf(stBuf, sizeof(stBuf), "运行中 · %d连接 · ↑%s ↓%s",
                              stPtr->activeConns, txStr.c_str(), rxStr.c_str());
                stText = utf8ToWide(stBuf);
                stColor = 3;
              } else {
                stText = L"正在同步映射...";
                stColor = 4;
              }

              panelTexts_.push_back({
                  {rLeft + rPadX, inY, rRight - rPadX - rightBtnsW - scalePx(6, dpi), inY + actH},
                  stText, 2, stColor, false, false, true, false});

              HitItem editBtn{};
              editBtn.rc = {rRight - rPadX - rightBtnsW, inY, rRight - rPadX - chipW - chipGap, inY + actH};
              editBtn.action = HitItem::Action::EDIT_PORT_FORWARD_RULE;
              editBtn.style = HitItem::Style::ACTION_CHIP;
              editBtn.str1 = r.id;
              editBtn.label = L"编辑";
              panelHits_.push_back(editBtn);

              HitItem delBtn{};
              delBtn.rc = {rRight - rPadX - chipW, inY, rRight - rPadX, inY + actH};
              delBtn.action = HitItem::Action::DELETE_PORT_FORWARD_RULE;
              delBtn.style = HitItem::Style::ACTION_CHIP;
              delBtn.str1 = r.id;
              delBtn.label = L"删除";
              panelHits_.push_back(delBtn);

              inY += actH + scalePx(8, dpi);
              panelCards_.push_back({{rLeft, ruleStart, rRight, inY}, scalePx(8, dpi), false, PanelCard::Tone::DEFAULT, true, false});
              if (ri + 1 < cfg_.portForwards.size()) {
                inY += scalePx(6, dpi);
              }
            }
          }
        }
      }
      inY += scalePx(8, dpi);
      panelCards_[outerCardIdx].rc.bottom = inY;
      cy = inY + scalePx(12, dpi);
    }
  } else if (activeTab_ == 5) {
    // --- PAGE 5: 键鼠与触控 ---
    addSecTitle(L"外设与快捷键");
    int cardStart = cy;
    int cardPadX = scalePx(12, dpi);
    int innerY = cy + scalePx(6, dpi);
    int rowH = scalePx(50, dpi);

    const bool isMacHost = cfg_.isMacHost();
    const bool isLinuxHost = cfg_.isLinuxHost();
    const bool isAndroidHost = cfg_.isAndroidHost();
    const wchar_t* intSub = cfg_.interceptSystemKeys
        ? (isTempSuspended_
               ? L"已按 Ctrl+Alt 暂停 · 点击画面或再按 Ctrl+Alt 恢复"
               : (isInterceptActive_
                      ? L"生效中 · 获焦拦截全部非锁定快捷键，Ctrl+Alt 暂停"
                      : L"获焦自动拦截全部快捷键，失焦自动放行"))
        : (isMacHost
               ? L"仅发送普通按键，Cmd / 全局快捷键留在本机"
               : (isLinuxHost
                      ? L"仅发送普通按键，Super / Alt+Tab / 全局快捷键留在本机"
                      : (isAndroidHost
                             ? L"仅发送普通按键，系统快捷键留在本机"
                             : L"仅发送普通按键，Win / Alt+Tab / 全局快捷键留在本机")));

    HitItem sw = buildSwitchHitItem(
        pad + cardPadX, panelW_ - pad - cardPadX, innerY, rowH,
        HitItem::Action::TOGGLE_INTERCEPT,
        L"全键盘按键拦截",
        intSub,
        cfg_.interceptSystemKeys);
    panelHits_.push_back(sw);
    innerY = sw.rc.bottom + scalePx(6, dpi);

    if (isTempSuspended_) {
      panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});
      innerY += scalePx(8, dpi);
      int btnH = scalePx(34, dpi);
      HitItem resBtn{};
      resBtn.rc = {pad + cardPadX, innerY, panelW_ - pad - cardPadX, innerY + btnH};
      resBtn.action = HitItem::Action::RESUME_TEMP_INTERCEPT;
      resBtn.style = HitItem::Style::ACTION_CHIP;
      resBtn.label = L"恢复全键盘拦截";
      panelHits_.push_back(resBtn);
      innerY += btnH + scalePx(10, dpi);
    }

    panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
    cy = innerY + scalePx(12, dpi);
  } else if (activeTab_ == 6) {
    // --- PAGE 6: P2P 设置 ---
    int cardStart = cy;
    int cardPadX = scalePx(12, dpi);
    int inLeft = pad + cardPadX;
    int inRight = panelW_ - pad - cardPadX;
    int innerW = max(scalePx(80, dpi), inRight - inLeft);
    int innerY = cy + scalePx(10, dpi);

    if (cfg_.transportMode != "P2P_FIRST") {
      std::wstring notice = L"当前传输模式非「UDP P2P」，以下 P2P 策略仅在「P2P 直连」模式下生效。";
      int nh = max(scalePx(18, dpi), measureWrappedTextHeightPxDWrite(notice, fmtSubWrapPanel.Get(), static_cast<float>(innerW)));
      panelTexts_.push_back({{inLeft, innerY, inRight, innerY + nh}, notice, 2, 4, false, false, true, true});
      innerY += nh + scalePx(10, dpi);
    }

    const std::string rawPrewarm = cfg_.idlePrewarmMode.empty() ? "lan" : cfg_.idlePrewarmMode;
    const std::string curPrewarm = (rawPrewarm == "light") ? "lan" : rawPrewarm;
    const std::string rawStrength = cfg_.punchStrength.empty()
        ? (cfg_.aggressivePunch ? "auto" : "gentle")
        : cfg_.punchStrength;
    const std::string curStrength = (rawStrength == "standard") ? "gentle" : rawStrength;

    {
      panelTexts_.push_back({{inLeft, innerY, inRight, innerY + scalePx(18, dpi)}, L"预热策略", 1, 1, false});
      innerY += scalePx(24, dpi);

      struct OptSpec { const char* val; const wchar_t* label; const wchar_t* desc; };
      const OptSpec opts[] = {
          {"off", L"关闭", L"关闭：未远控时不建立后台长连接或预打洞，用到时再建立连接或打洞"},
          {"lan", L"仅局域网", L"仅局域网：在局域网或虚拟局域网内自动建立后台长连接，不在公网建立新连接或预打洞"},
          {"full", L"完整", L"完整：自动建立后台长连接或预打洞"},
      };
      int mx = inLeft;
      for (const auto& o : opts) {
        int cw = measureTextPxDWrite(o.label, fmtChip.Get()) + scalePx(20, dpi);
        if (mx + cw > inRight && mx > inLeft) {
          mx = inLeft;
          innerY += chipH + chipGap;
        }
        HitItem chip{};
        chip.rc = {mx, innerY, mx + cw, innerY + chipH};
        chip.action = HitItem::Action::SET_IDLE_PREWARM_MODE;
        chip.style = HitItem::Style::CHIP;
        chip.str1 = o.val;
        chip.label = o.label;
        chip.selected = (curPrewarm == o.val);
        panelHits_.push_back(chip);
        mx += cw + chipGap;
      }
      innerY += chipH + scalePx(8, dpi);
      for (const auto& o : opts) {
        int dh = max(scalePx(16, dpi), measureWrappedTextHeightPxDWrite(o.desc, fmtSubWrapPanel.Get(), static_cast<float>(innerW)));
        panelTexts_.push_back({{inLeft, innerY, inRight, innerY + dh}, o.desc, 2, (curPrewarm == o.val) ? 0 : 2, false, false, true, true});
        innerY += dh + scalePx(4, dpi);
      }
      innerY += scalePx(6, dpi);
    }

    panelDividers_.push_back({inLeft, inRight, innerY});
    innerY += scalePx(10, dpi);

    {
      panelTexts_.push_back({{inLeft, innerY, inRight, innerY + scalePx(18, dpi)}, L"打洞能力", 1, 1, false});
      innerY += scalePx(24, dpi);

      struct OptSpec { const char* val; const wchar_t* label; const wchar_t* desc; };
      const OptSpec opts[] = {
          {"auto", L"自动", L"自动：公网 IPv6 优先，蜂窝流量禁用强力打洞，否则自动强力打洞"},
          {"gentle", L"温和", L"温和：低速率小范围发包打洞，不自动升级强力打洞"},
          {"aggressive", L"强力", L"强力：先尝试温和打洞，失败后自动升级为强力打洞"},
      };
      int mx = inLeft;
      for (const auto& o : opts) {
        int cw = measureTextPxDWrite(o.label, fmtChip.Get()) + scalePx(20, dpi);
        if (mx + cw > inRight && mx > inLeft) {
          mx = inLeft;
          innerY += chipH + chipGap;
        }
        HitItem chip{};
        chip.rc = {mx, innerY, mx + cw, innerY + chipH};
        chip.action = HitItem::Action::SET_PUNCH_STRENGTH;
        chip.style = HitItem::Style::CHIP;
        chip.str1 = o.val;
        chip.label = o.label;
        chip.selected = (curStrength == o.val);
        panelHits_.push_back(chip);
        mx += cw + chipGap;
      }
      innerY += chipH + scalePx(8, dpi);
      for (const auto& o : opts) {
        int dh = max(scalePx(16, dpi), measureWrappedTextHeightPxDWrite(o.desc, fmtSubWrapPanel.Get(), static_cast<float>(innerW)));
        panelTexts_.push_back({{inLeft, innerY, inRight, innerY + dh}, o.desc, 2, (curStrength == o.val) ? 0 : 2, false, false, true, true});
        innerY += dh + scalePx(4, dpi);
      }
      innerY += scalePx(4, dpi);
    }

    panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
    cy = innerY + scalePx(12, dpi);
  } else if (activeTab_ == 7) {
    // --- PAGE 7: 声音设置 (音频重定向 + 播放音量 + 失焦时静音 + 麦克风重定向 & 编码) ---
    int cardPadX = scalePx(12, dpi);
    int rowH = scalePx(48, dpi);

    // Card 1: Remote Audio Playback
    {
      int cardStart = cy;
      int innerY = cy + scalePx(6, dpi);
      const int volPct = clampViewerAudioVolume(cfg_.audioVolume);
      const bool audioOn = cfg_.redirectAudio;

      {
        HitItem sw = buildSwitchHitItem(
            pad + cardPadX, panelW_ - pad - cardPadX, innerY, rowH,
            HitItem::Action::TOGGLE_STREAM_AUDIO,
            L"音频重定向",
            isStream ? L"开启时被控端静音，音频转发到本机播放" : L"传统 RDP 模式暂不支持会话内切换",
            audioOn,
            isStream);
        panelHits_.push_back(sw);
        innerY = sw.rc.bottom;
      }

      // Playback volume slider directly under 音频重定向
      {
        innerY += scalePx(4, dpi);
        wchar_t volTxt[16];
        swprintf_s(volTxt, L"%d%%", volPct);
        const int inL = pad + cardPadX;
        const int inR = panelW_ - pad - cardPadX;
        panelTexts_.push_back({{inL, innerY, inR - scalePx(52, dpi), innerY + scalePx(18, dpi)},
                               L"播放音量", 1, audioOn ? 1 : 2, false});
        panelTexts_.push_back({{inR - scalePx(56, dpi), innerY, inR, innerY + scalePx(18, dpi)},
                               volTxt, 4, audioOn ? 1 : 2, true});
        innerY += scalePx(22, dpi);

        int sliderH = scalePx(24, dpi);
        HitItem slider{};
        slider.rc = {inL, innerY, inR, innerY + sliderH};
        slider.action = HitItem::Action::SET_AUDIO_VOLUME_SLIDER;
        slider.style = HitItem::Style::SLIDER;
        slider.arg1 = volPct;
        slider.arg2 = 100;
        slider.enabled = audioOn;
        slider.label = L"播放音量滑块";
        panelHits_.push_back(slider);
        innerY += sliderH + scalePx(10, dpi);
      }

      panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});

      {
        const bool audioEnabled = !isStream || cfg_.redirectAudio;
        HitItem sw = buildSwitchHitItem(
            pad + cardPadX, panelW_ - pad - cardPadX, innerY, rowH,
            HitItem::Action::TOGGLE_MUTE_WHEN_UNFOCUSED,
            L"失焦时静音",
            audioEnabled
                ? L"切到其他窗口时自动静音此远控窗口"
                : L"开启音频重定向后生效；切出窗口时自动静音",
            cfg_.muteWhenUnfocused,
            true);
        panelHits_.push_back(sw);
        innerY = sw.rc.bottom;
      }

      innerY += scalePx(6, dpi);
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }

    // Card 2: Microphone Redirection & Codec (Windows, Linux & macOS hosts)
    if (cfg_.supportsStreamMicrophone()) {
      int cardStart = cy;
      int innerY = cy + scalePx(6, dpi);
      const int inL = pad + cardPadX;
      const int inR = panelW_ - pad - cardPadX;

      using stream::MicState;
      const bool linuxHost = cfg_.isLinuxHost();
      const bool macHost = cfg_.isMacHost();
      const wchar_t* hint = L"本机麦克风传到远端，仅本次会话";
      if (!isStream) {
        hint = L"请在设备的声音设置中修改后重新连接";
      } else if (isViewOnly_ || isFloating_) {
        hint = L"请先退出仅观看或悬浮小窗";
      } else {
        switch (micState_) {
          case MicState::Waiting: hint = L"正在确认远端设备，可关闭取消"; break;
          case MicState::Ready: hint = L"正在打开本机麦克风"; break;
          case MicState::Streaming:
            hint = (linuxHost || macHost) ? L"传输中，远端应用请选择 LDQ Remote Microphone"
                                          : L"传输中，远端应用请选择 CABLE Output";
            break;
          case MicState::NoCable:
            hint = linuxHost
                       ? L"远端音频服务不可用（需 PipeWire 或 PulseAudio）"
                       : macHost
                             ? L"远端需安装虚拟麦克风驱动（可在远端设置中一键安装）"
                             : L"远端需安装并启用 VB-CABLE";
            break;
          case MicState::Busy: hint = L"远端虚拟麦克风正被其他会话占用"; break;
          case MicState::DefaultSpeaker: hint = L"请将远端默认播放设备改为实际扬声器"; break;
          case MicState::RemoteError: hint = L"请检查远端虚拟音频设备"; break;
          case MicState::LocalError: hint = L"请检查本机默认麦克风和录音权限"; break;
          case MicState::Timeout: hint = L"远端未响应，请检查网络和两端版本"; break;
          default: break;
        }
      }
      HitItem sw = buildSwitchHitItem(
          inL, inR, innerY, rowH,
          HitItem::Action::TOGGLE_MICROPHONE, L"麦克风重定向", hint,
          isStream ? stream::micEnabled(micState_) : cfg_.redirectMicrophone,
          isStream && isConnected_ && !isViewOnly_ && !isFloating_);
      panelHits_.push_back(sw);
      innerY = sw.rc.bottom;

      if (isStream) {
        panelDividers_.push_back({inL, inR, innerY});
        {
          HitItem flSw = buildSwitchHitItem(
              inL, inR, innerY, rowH,
              HitItem::Action::TOGGLE_SHOW_MIC_FLOATING,
              L"显示麦克风悬浮按钮",
              L"在界面右侧显示快捷开关与实时环形音量指示",
              cfg_.showMicFloatingButton,
              true);
          panelHits_.push_back(flSw);
          innerY = flSw.rc.bottom;
        }

        panelDividers_.push_back({inL, inR, innerY});
        innerY += scalePx(10, dpi);
        const std::string curMicCodec = normalizeViewerMicrophoneCodec(cfg_.microphoneCodec);
        panelTexts_.push_back({{inL, innerY, inR, innerY + scalePx(18, dpi)}, L"麦克风编码", 1, 1, false});
        innerY += scalePx(22, dpi);

        int segH = scalePx(32, dpi);
        int trackPad = scalePx(3, dpi);
        RECT trackRc{inL, innerY, inR, innerY + segH};
        panelSegTracks_.push_back(trackRc);
        int itemW = (inR - inL - trackPad * 2) / 2;
        const struct { const char* val; const wchar_t* label; } codecOpts[2] = {
            {"pcm", L"PCM"},
            {"opus", L"Opus"},
        };
        for (int i = 0; i < 2; ++i) {
          int x0 = inL + trackPad + i * itemW;
          int x1 = (i == 1) ? (inR - trackPad) : (x0 + itemW);
          HitItem seg{};
          seg.rc = {x0, innerY + trackPad, x1, innerY + segH - trackPad};
          seg.action = HitItem::Action::SET_MICROPHONE_CODEC;
          seg.style = HitItem::Style::SEG_ITEM;
          seg.str1 = codecOpts[i].val;
          seg.label = codecOpts[i].label;
          seg.selected = (curMicCodec == codecOpts[i].val);
          panelHits_.push_back(seg);
        }
        innerY += segH + scalePx(6, dpi);

        const wchar_t* codecDesc = (curMicCodec == "opus")
            ? L"Opus 压缩，带宽占用低，适合弱网环境"
            : L"PCM 原声，延迟更低音质更高，带宽占用略高";
        int descH = max(scalePx(16, dpi),
                        measureWrappedTextHeightPxDWrite(codecDesc, fmtSubWrapPanel.Get(), static_cast<float>(inR - inL)));
        panelTexts_.push_back({{inL, innerY, inR, innerY + descH}, codecDesc, 2, 2, false, false, true, true});
        innerY += descH + scalePx(6, dpi);
      }

      innerY += scalePx(4, dpi);
      panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
      cy = innerY + scalePx(12, dpi);
    }
  } else {
    // --- PAGE 4: 更多设置 ---
    int cardStart = cy;
    int cardPadX = scalePx(12, dpi);
    int innerY = cy + scalePx(6, dpi);
    int rowH = scalePx(48, dpi);

    {
      HitItem sw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, innerY, rowH,
          HitItem::Action::TOGGLE_STATS_HUD,
          L"左上角状态监控",
          L"显示时长、帧率、带宽与网络延迟",
          showStatsHud_);
      panelHits_.push_back(sw);
      innerY = sw.rc.bottom;
    }

    panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});

    {
      HitItem sw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, innerY, rowH,
          HitItem::Action::TOGGLE_REDIRECT_CLIPBOARD,
          L"剪贴板同步",
          isStream ? L"允许本机与被控端双向同步剪贴板" : L"传统 RDP 模式暂不支持实时切换（请在连接前设置）",
          isStream && cfg_.redirectClipboard,
          isStream);
      panelHits_.push_back(sw);
      innerY = sw.rc.bottom;
    }

    panelDividers_.push_back({pad + cardPadX, panelW_ - pad - cardPadX, innerY});

    {
      HitItem sw = buildSwitchHitItem(
          pad + cardPadX, panelW_ - pad - cardPadX, innerY, rowH,
          HitItem::Action::TOGGLE_STREAM_BLOCK_INPUT,
          L"阻止被控端输入",
          isStream ? L"开启后远控时不响应被控端物理键鼠输入" : L"传统 RDP 模式暂不支持此功能",
          isStream && cfg_.blockHostInput,
          isStream);
      panelHits_.push_back(sw);
      innerY = sw.rc.bottom;
    }

    innerY += scalePx(6, dpi);
    panelCards_.push_back({{pad, cardStart, panelW_ - pad, innerY}, scalePx(12, dpi), false});
    cy = innerY + scalePx(12, dpi);
  }

  panelContentH_ = cy;
  int maxPanelH = dockOutside
      ? max(scalePx(260, dpi), workH - scalePx(20, dpi))
      : max(scalePx(260, dpi), clientH - scalePx(20, dpi));
  panelH_ = min(panelContentH_, maxPanelH);
  panelFooterTop_ = panelH_;

  int viewportH = max(1, panelFooterTop_ - panelHeaderBottom_);
  int maxScroll = max(0, panelContentH_ - panelHeaderBottom_ - viewportH);
  panelScrollY_ = std::clamp(panelScrollY_, 0, maxScroll);
}

bool HudOverlay::queryOwnerClientScreenRect(int& x, int& y, int& w, int& h) const {
  if (!ownerHwnd_ || IsIconic(ownerHwnd_)) return false;
  RECT clientRc{};
  GetClientRect(ownerHwnd_, &clientRc);
  POINT topLeft{clientRc.left, clientRc.top};
  ClientToScreen(ownerHwnd_, &topLeft);
  int cw = clientRc.right - clientRc.left;
  int ch = clientRc.bottom - clientRc.top;
  if (cw <= 0 || ch <= 0) return false;
  x = topLeft.x;
  y = topLeft.y;
  w = cw;
  h = ch;
  return true;
}

bool HudOverlay::queryOwnerMonitorWorkRect(int& x, int& y, int& w, int& h) const {
  RECT workRc{0, 0, GetSystemMetrics(SM_CXSCREEN), GetSystemMetrics(SM_CYSCREEN)};
  if (ownerHwnd_) {
    HMONITOR hMon = MonitorFromWindow(ownerHwnd_, MONITOR_DEFAULTTONEAREST);
    MONITORINFO mi{sizeof(mi)};
    if (GetMonitorInfoW(hMon, &mi)) {
      workRc = mi.rcWork;
    }
  }
  x = static_cast<int>(workRc.left);
  y = static_cast<int>(workRc.top);
  w = max(320, static_cast<int>(workRc.right - workRc.left));
  h = max(240, static_cast<int>(workRc.bottom - workRc.top));
  return true;
}

bool HudOverlay::queryOwnerVisibleFrameRect(int& left, int& top, int& right, int& bottom) const {
  if (!ownerHwnd_ || IsIconic(ownerHwnd_)) return false;
  RECT rc{};
  bool got = false;
  HMODULE dwm = ::GetModuleHandleW(L"dwmapi.dll");
  bool loadedHere = false;
  if (!dwm) {
    dwm = ::LoadLibraryW(L"dwmapi.dll");
    loadedHere = (dwm != nullptr);
  }
  if (dwm) {
    using DwmGetWindowAttrFn = HRESULT(WINAPI*)(HWND, DWORD, PVOID, DWORD);
    auto fn = reinterpret_cast<DwmGetWindowAttrFn>(::GetProcAddress(dwm, "DwmGetWindowAttribute"));
    if (fn && SUCCEEDED(fn(ownerHwnd_, 9 /*DWMWA_EXTENDED_FRAME_BOUNDS*/, &rc, sizeof(rc))) &&
        rc.right > rc.left && rc.bottom > rc.top) {
      got = true;
    }
    if (loadedHere) ::FreeLibrary(dwm);
  }
  if (!got) {
    if (!GetWindowRect(ownerHwnd_, &rc) || rc.right <= rc.left || rc.bottom <= rc.top) {
      return false;
    }
  }
  left = static_cast<int>(rc.left);
  top = static_cast<int>(rc.top);
  right = static_cast<int>(rc.right);
  bottom = static_cast<int>(rc.bottom);
  return true;
}

bool HudOverlay::isPanelDockedOutsideRight(int clientW, int dpi) const {
  const int desiredW = scalePx(hud_fmt::kDefaultControlPanelWidthDp, dpi);
  return hud_fmt::shouldDockControlPanelOutsideRight(
      cfg_.isAndroidHost(), isFullscreen_, isFloating_, clientW, desiredW, dpi);
}

void HudOverlay::repositionNetHud() {
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!netHudHwnd_ || !(showStatsHud_ && (isConnected_ || isConnecting_))) return;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  HudRect netRc = hud_fmt::computeTopLeftHudRect(cx, cy, cw, ch, netHudW_, netHudH_, currentDpi());
  renderNetHud(netRc.x, netRc.y);
}

void HudOverlay::repositionCapsule() {
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!capsuleHwnd_ || panelOpen_) return;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  const int dpi = currentDpi();
  HudRect capRc = hud_fmt::computeRightCapsuleRect(cx, cy, cw, ch, capsuleW_, capsuleH_, capsuleFraction_, dpi);
  renderCapsule(capRc.x - orbShadowPad_, capRc.y - orbShadowPad_);
  repositionImeSwitchButton();
  repositionMicFloatingButton();
}

void HudOverlay::repositionImeSwitchButton() {
  if (!imeSwitchHwnd_ || !shouldShowImeSwitchButton()) return;
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  const int dpi = currentDpi();
  HudRect capRc = hud_fmt::computeRightCapsuleRect(cx, cy, cw, ch, capsuleW_, capsuleH_, capsuleFraction_, dpi);
  HudRect btnRc = hud_fmt::computeRightImeSwitchButtonRect(cx, cy, cw, ch, capRc, imeSwitchSize_, dpi);
  renderImeSwitchButton(btnRc.x - orbShadowPad_, btnRc.y - orbShadowPad_);
}

void HudOverlay::repositionMicFloatingButton() {
  if (!micFloatingHwnd_ || !shouldShowMicFloatingButton()) return;
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  const int dpi = currentDpi();
  HudRect capRc = hud_fmt::computeRightCapsuleRect(cx, cy, cw, ch, capsuleW_, capsuleH_, capsuleFraction_, dpi);
  HudRect btnRc = hud_fmt::computeRightImeSwitchButtonRect(cx, cy, cw, ch, capRc, imeSwitchSize_, dpi);
  renderMicFloatingButton(btnRc.x - orbShadowPad_, btnRc.y - orbShadowPad_);
}

bool HudOverlay::queryBottomNavClientRect(RECT& outRc) const {
  if (!ownerHwnd_ || !shouldShowBottomNavBar()) return false;
  RECT cr{};
  if (!GetClientRect(ownerHwnd_, &cr)) return false;
  const int cw = static_cast<int>(cr.right - cr.left);
  const int ch = static_cast<int>(cr.bottom - cr.top);
  if (cw <= 0 || ch <= 0) return false;
  const int dpi = currentDpi();
  const int navH = hud_fmt::computeAndroidBottomNavBarHeightPx(dpi);
  stream::AspectFitRect fit{};
  if (callbacks_.onGetVideoFitRect) {
    fit = callbacks_.onGetVideoFitRect();
  } else {
    const int availH = max(1, ch - navH);
    fit = stream::computeAspectFitRect(cw, availH, max(1, actualW_), max(1, actualH_));
  }
  if (fit.w <= 0 || fit.h <= 0) return false;
  const int topY = fit.y + fit.h;
  const int rawBottom = topY + navH;
  const int bottomY = (rawBottom >= ch - 2) ? ch : min(ch, rawBottom);
  if (bottomY <= topY) return false;
  outRc = RECT{fit.x, topY, fit.x + fit.w, bottomY};
  return true;
}

void HudOverlay::clearBottomNavSurface(bool repaint) {
  hoverBottomNavIdx_ = -1;
  pressedBottomNavIdx_ = -1;
  bottomNavDragging_ = false;
  bottomNavCancelledClick_ = false;
  bottomNavHandedOff_ = false;
  if (lastBottomNavW_ == 0 && lastBottomNavH_ == 0) return;
  lastBottomNavW_ = 0;
  lastBottomNavH_ = 0;
  lastBottomNavHover_ = -1;
  lastBottomNavPress_ = -1;
  if (callbacks_.onUpdateBottomNavSurface) {
    callbacks_.onUpdateBottomNavSurface(nullptr, 0, 0, repaint);
  }
}

void HudOverlay::prepareBottomNavForSize(int width, int height, bool repaint) {
  if (!shouldShowBottomNavBar() || width <= 0 || height <= 0) {
    clearBottomNavSurface(repaint);
    return;
  }
  if (lastBottomNavW_ == width &&
      lastBottomNavH_ == height &&
      lastBottomNavLight_ == lightTheme_ &&
      lastBottomNavViewOnly_ == isViewOnly_ &&
      lastBottomNavHover_ == hoverBottomNavIdx_ &&
      lastBottomNavPress_ == pressedBottomNavIdx_) {
    return;
  }
  const int dpi = currentDpi();
  LayeredRenderSurface surface;
  if (!surface.begin(width, height)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();

  const float wf = static_cast<float>(width);
  const float hf = static_cast<float>(height);
  const D2D1_COLOR_F bgColor = lightTheme_ ? rgba(248, 249, 251, 1.0f) : rgba(22, 24, 30, 1.0f);
  const D2D1_COLOR_F borderColor = lightTheme_ ? rgba(226, 229, 235, 1.0f) : rgba(255, 255, 255, 0.12f);
  ComPtr<ID2D1SolidColorBrush> bgBrush;
  if (SUCCEEDED(rt->CreateSolidColorBrush(bgColor, &bgBrush)) && bgBrush) {
    rt->FillRectangle(D2D1::RectF(0.0f, 0.0f, wf, hf), bgBrush.Get());
  }
  const float borderH = max(1.0f, static_cast<float>(scalePx(1, dpi)));
  ComPtr<ID2D1SolidColorBrush> borderBrush;
  if (SUCCEEDED(rt->CreateSolidColorBrush(borderColor, &borderBrush)) && borderBrush) {
    rt->FillRectangle(D2D1::RectF(0.0f, 0.0f, wf, borderH), borderBrush.Get());
  }

  const int icons[3] = {kIconAndroidNavRecents, kIconAndroidNavHome, kIconAndroidNavBack};
  const float padX = static_cast<float>(scalePx(8, dpi));
  const float padY = static_cast<float>(scalePx(4, dpi));
  const float rad = static_cast<float>(scalePx(10, dpi));
  const float baseIconSz = static_cast<float>(scalePx(18, dpi));
  const float tabW = wf / 3.0f;

  for (int i = 0; i < 3; ++i) {
    const float x0 = tabW * static_cast<float>(i);
    const float x1 = (i == 2) ? wf : (tabW * static_cast<float>(i + 1));
    const bool isPressed = (!isViewOnly_ && pressedBottomNavIdx_ == i);
    const bool isHovered = (!isViewOnly_ && !isPressed && hoverBottomNavIdx_ == i);
    if (isPressed || isHovered) {
      D2D1_RECT_F pillRc{x0 + padX, padY, max(x0 + padX + 2.0f, x1 - padX), max(padY + 2.0f, hf - padY)};
      if (pillRc.right > pillRc.left && pillRc.bottom > pillRc.top) {
        const D2D1_COLOR_F hiColor = lightTheme_
            ? rgba(15, 23, 42, isPressed ? 0.12f : 0.06f)
            : rgba(255, 255, 255, isPressed ? 0.14f : 0.08f);
        ComPtr<ID2D1SolidColorBrush> hiBrush;
        if (SUCCEEDED(rt->CreateSolidColorBrush(hiColor, &hiBrush)) && hiBrush) {
          rt->FillRoundedRectangle(D2D1::RoundedRect(pillRc, rad, rad), hiBrush.Get());
        }
      }
    }
    const D2D1_COLOR_F iconColor = lightTheme_
        ? (isViewOnly_
            ? rgba(17, 24, 39, 0.32f)
            : (isPressed ? rgba(9, 9, 11, 1.0f) : rgba(17, 24, 39, 0.86f)))
        : (isViewOnly_
            ? rgba(229, 231, 235, 0.36f)
            : (isPressed ? rgba(255, 255, 255, 1.0f) : rgba(229, 231, 235, 0.90f)));
    const float iconSz = isPressed ? (baseIconSz * 0.88f) : baseIconSz;
    drawHeroIcon(rt, icons[i], (x0 + x1) * 0.5f, hf * 0.5f, iconSz, iconColor);
  }

  std::vector<uint8_t> bgra;
  if (!surface.commitToBuffer(bgra)) return;
  lastBottomNavW_ = width;
  lastBottomNavH_ = height;
  lastBottomNavLight_ = lightTheme_;
  lastBottomNavViewOnly_ = isViewOnly_;
  lastBottomNavHover_ = hoverBottomNavIdx_;
  lastBottomNavPress_ = pressedBottomNavIdx_;
  if (callbacks_.onUpdateBottomNavSurface) {
    callbacks_.onUpdateBottomNavSurface(bgra.data(), width, height, repaint);
  }
}

void HudOverlay::syncBottomNavSurface(bool repaint) {
  if (!shouldShowBottomNavBar()) {
    clearBottomNavSurface(repaint);
    return;
  }
  RECT navRc{};
  if (!queryBottomNavClientRect(navRc)) return;
  prepareBottomNavForSize(
      max(1, static_cast<int>(navRc.right - navRc.left)),
      max(1, static_cast<int>(navRc.bottom - navRc.top)),
      repaint);
}

void HudOverlay::repositionPanel() {
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!panelHwnd_ || (!panelOpen_ && !(panelAnimActive_ && panelAnimClosing_))) return;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  const int dpi = currentDpi();
  int workX = 0, workY = 0, workW = 1920, workH = 1080;
  queryOwnerMonitorWorkRect(workX, workY, workW, workH);
  const bool dockOutside = isPanelDockedOutsideRight(cw, dpi);
  if (panelOpen_) {
    const int expectedW = hud_fmt::computeControlPanelWidth(dockOutside, cw, workW, dpi);
    const int expectedMaxH = dockOutside
        ? max(scalePx(260, dpi), workH - scalePx(20, dpi))
        : max(scalePx(260, dpi), ch - scalePx(20, dpi));
    const int expectedH = min(panelContentH_, expectedMaxH);
    if (expectedW != panelW_ || expectedH != panelH_) {
      rebuildPanelLayout(dpi);
    }
  }
  HudRect capRc = hud_fmt::computeRightCapsuleRect(
      cx, cy, cw, ch, capsuleW_, capsuleH_, capsuleFraction_, dpi);
  HudRect panRc{};
  if (dockOutside) {
    int fL = cx, fT = cy, fR = cx + cw, fB = cy + ch;
    queryOwnerVisibleFrameRect(fL, fT, fR, fB);
    panRc = hud_fmt::computeRightDockedPanelRect(
        fR, cy, ch, workX, workY, workW, workH, panelW_, panelH_, capsuleH_, capsuleFraction_, dpi);
  } else {
    panRc = hud_fmt::computeAnchoredRightPanelRect(
        cx, cy, cw, ch, panelW_, panelH_, capsuleH_, capsuleFraction_, dpi);
  }
  const int anchorLocalX = hud_fmt::computePanelAnchorLocalX(
      panRc.x, panelW_, capRc.x, capRc.w, dpi);
  const int capCenterY = capRc.y + capsuleH_ / 2;
  const int anchorLocalY = std::clamp(
      capCenterY - panRc.y,
      scalePx(16, dpi),
      max(scalePx(16, dpi), panelH_ - scalePx(16, dpi)));
  renderPanel(panRc.x, panRc.y, anchorLocalX, anchorLocalY);
}

void HudOverlay::rebuildWaitLayout(int dpi) {
  int clientW = 1280;
  if (ownerHwnd_) {
    RECT rc{};
    GetClientRect(ownerHwnd_, &rc);
    if (rc.right > rc.left) clientW = rc.right - rc.left;
  }
  const int maxAllowedW = max(scalePx(280, dpi), clientW - scalePx(32, dpi));
  waitW_ = min(scalePx(380, dpi), maxAllowedW);
  waitH_ = scalePx(214, dpi);
  const int pad = scalePx(20, dpi);
  const int btnW = scalePx(96, dpi);
  const int btnH = scalePx(36, dpi);
  const int gap = scalePx(8, dpi);
  const int btnY = waitH_ - pad - btnH;
  if (isWaitPrimaryButtonVisible()) {
    waitRetryRc_ = {waitW_ - pad - btnW, btnY, waitW_ - pad, btnY + btnH};
    waitExitRc_ = {waitRetryRc_.left - gap - btnW, btnY, waitRetryRc_.left - gap, btnY + btnH};
  } else {
    waitRetryRc_ = {};
    waitExitRc_ = {waitW_ - pad - btnW, btnY, waitW_ - pad, btnY + btnH};
  }
}

void HudOverlay::repositionWaitModal() {
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!waitHwnd_ || !isWaitModalVisible() || panelOpen_) return;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  int wx = cx + max(0, (cw - waitW_) / 2);
  int wy = cy + max(0, (ch - waitH_) / 2);
  renderWaitModal(wx, wy);
}

int HudOverlay::hitTestWaitModal(POINT pt) const {
  if (PtInRect(&waitExitRc_, pt)) return 0;
  if (waitRetryRc_.right > waitRetryRc_.left && PtInRect(&waitRetryRc_, pt)) return 1;
  return -1;
}

void HudOverlay::reposition() {
  syncBottomNavSurface(true);
  repositionNetHud();
  repositionImePill();
  repositionCapsule();
  repositionPanel();
  repositionWaitModal();
  repositionToast();
  repositionFloatingOverlay();
}

void HudOverlay::setRemoteImeShown(bool shown) {
  if (remoteImeShown_ == shown) return;
  remoteImeShown_ = shown;
  if (!imeSwitchHwnd_) return;
  if (shouldShowImeSwitchButton()) {
    repositionImeSwitchButton();
  }
  syncVisibility();
}

void HudOverlay::setImeComposition(
    const std::wstring& text,
    int cursorPos,
    int anchorClientX,
    int anchorClientY) {
  imeCompText_ = text;
  imeCursorPos_ = std::clamp(cursorPos, 0, static_cast<int>(imeCompText_.size()));
  imePillClientX_ = anchorClientX;
  imePillClientY_ = anchorClientY;
  if (!imePillHwnd_) return;
  if (imeCompText_.empty()) {
    ShowWindow(imePillHwnd_, SW_HIDE);
    return;
  }
  const bool ownerShown = ownerHwnd_ && ownerVisible_ && IsWindowVisible(ownerHwnd_) && !IsIconic(ownerHwnd_);
  const bool canShow = ownerShown && !panelOpen_ && !isFloating_ && !isWaitModalVisible();
  if (!canShow) {
    ShowWindow(imePillHwnd_, SW_HIDE);
    return;
  }
  repositionImePill();
  ShowWindow(imePillHwnd_, SW_SHOWNOACTIVATE);
  syncZOrder(false);
}

void HudOverlay::repositionImePill() {
  if (!imePillHwnd_ || imeCompText_.empty() || panelOpen_ || isFloating_ || isWaitModalVisible()) return;
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  const int dpi = currentDpi();
  auto fmt = createTextFormat(static_cast<float>(scalePx(14, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true);
  if (!fmt) return;
  const int padLeft = scalePx(14, dpi);
  const int padRight = scalePx(12, dpi);
  const int measuredTextW = measureTextPxDWrite(imeCompText_, fmt.Get());
  const int maxW = max(scalePx(80, dpi), cw - scalePx(20, dpi));
  imePillW_ = std::clamp(measuredTextW + padLeft + padRight + scalePx(4, dpi), scalePx(52, dpi), maxW);
  imePillH_ = scalePx(32, dpi);

  const int margin = scalePx(8, dpi);
  const int localX = std::clamp(imePillClientX_, margin, max(margin, cw - imePillW_ - margin));
  const int localY = std::clamp(imePillClientY_, margin, max(margin, ch - imePillH_ - margin));
  renderImePill(cx + localX, cy + localY);
}

void HudOverlay::updateFloatingOverlayHitRects(int w, int h, int dpi) {
  floatingW_ = w;
  floatingH_ = h;
  const int margin = scalePx(12, dpi);
  const int gap = scalePx(10, dpi);
  const int desiredBtn = std::clamp(min(scalePx(38, dpi), h / 4), scalePx(28, dpi), scalePx(38, dpi));
  const int maxRowW = max(24, w - margin * 2 - gap * 2);
  const int btnSz = min(desiredBtn, max(scalePx(22, dpi), maxRowW / 3));
  floatingCloseRc_ = {margin, margin, margin + btnSz, margin + btnSz};
  floatingRestoreRc_ = {max(margin, w - margin - btnSz), margin, max(margin + btnSz, w - margin), margin + btnSz};
  if (cfg_.sessionProtocol == "DIRECT_STREAM") {
    floatingMuteRc_ = {
        floatingRestoreRc_.left - gap - btnSz,
        margin,
        floatingRestoreRc_.left - gap,
        margin + btnSz};
  } else {
    floatingMuteRc_ = {};
  }
}

int HudOverlay::hitTestFloatingButton(POINT pt) const {
  if (!floatingControlsVisible_ || floatingDockEdge_ != stream::FloatingDockEdge::NONE) return -1;
  if (PtInRect(&floatingCloseRc_, pt)) return 0;
  if (floatingMuteRc_.right > floatingMuteRc_.left && PtInRect(&floatingMuteRc_, pt)) return 1;
  if (PtInRect(&floatingRestoreRc_, pt)) return 2;
  return -1;
}

LRESULT HudOverlay::hitTestFloatingBorder(POINT pt, int w, int h, int dpi) const {
  if (floatingDockEdge_ != stream::FloatingDockEdge::NONE) return HTCLIENT;
  const int edge = scalePx(8, dpi);
  const bool left = pt.x >= 0 && pt.x < edge;
  const bool right = pt.x >= max(0, w - edge) && pt.x < w;
  const bool top = pt.y >= 0 && pt.y < edge;
  const bool bottom = pt.y >= max(0, h - edge) && pt.y < h;
  if (top && left) return HTTOPLEFT;
  if (top && right) return HTTOPRIGHT;
  if (bottom && left) return HTBOTTOMLEFT;
  if (bottom && right) return HTBOTTOMRIGHT;
  if (left) return HTLEFT;
  if (right) return HTRIGHT;
  if (top) return HTTOP;
  if (bottom) return HTBOTTOM;
  return HTCLIENT;
}

void HudOverlay::resetFloatingDockState() {
  stopFloatingDockAnimation();
  floatingDockEdge_ = stream::FloatingDockEdge::NONE;
  floatingDragDockHint_ = stream::FloatingDockEdge::NONE;
  floatingEdgeHandleAlpha_ = 0.0f;
  floatingDockTabHover_ = false;
  floatingOwnerHiddenForDock_ = false;
  floatingVelCount_ = 0;
}

void HudOverlay::pushFloatingVelSample(int screenX, ULONGLONG nowTick) {
  if (floatingVelCount_ > 0 && floatingVelSamples_[floatingVelCount_ - 1].tick == nowTick) {
    floatingVelSamples_[floatingVelCount_ - 1].x = screenX;
    return;
  }
  constexpr int kCap = static_cast<int>(sizeof(floatingVelSamples_) / sizeof(floatingVelSamples_[0]));
  if (floatingVelCount_ < kCap) {
    floatingVelSamples_[floatingVelCount_++] = {screenX, nowTick};
  } else {
    for (int i = 1; i < kCap; ++i) {
      floatingVelSamples_[i - 1] = floatingVelSamples_[i];
    }
    floatingVelSamples_[kCap - 1] = {screenX, nowTick};
  }
}

float HudOverlay::computeFloatingVelocityX(int curScreenX, ULONGLONG nowTick) const {
  if (floatingVelCount_ <= 0) return 0.0f;
  int refIdx = 0;
  for (int i = floatingVelCount_ - 1; i >= 0; --i) {
    if (nowTick >= floatingVelSamples_[i].tick && (nowTick - floatingVelSamples_[i].tick) <= 120ULL) {
      refIdx = i;
    } else if (nowTick - floatingVelSamples_[i].tick > 120ULL) {
      break;
    }
  }
  const ULONGLONG dtMs = (nowTick > floatingVelSamples_[refIdx].tick)
      ? (nowTick - floatingVelSamples_[refIdx].tick)
      : 0ULL;
  if (dtMs < 8ULL) return 0.0f;
  return static_cast<float>(curScreenX - floatingVelSamples_[refIdx].x) * 1000.0f / static_cast<float>(dtMs);
}

void HudOverlay::updateFloatingDragEdgeHint(
    int curX,
    int winW,
    int workX,
    int workW,
    const RECT& monRc,
    int curScreenX,
    int totalDx,
    int dpi,
    bool allowLeftDock,
    bool allowRightDock) {
  const int overlapThreshold = static_cast<int>(std::lround(winW * 0.20));
  const int bezelTol = scalePx(6, dpi);
  const int minBezelDrag = scalePx(18, dpi);
  const bool bezelLeft = allowLeftDock && (curScreenX <= monRc.left + bezelTol) && (totalDx <= -minBezelDrag);
  const bool bezelRight = allowRightDock && (curScreenX >= monRc.right - bezelTol) && (totalDx >= minBezelDrag);

  stream::FloatingDockEdge nextHint = stream::FloatingDockEdge::NONE;
  float nextAlpha = 0.0f;
  if (allowLeftDock && (curX <= workX - overlapThreshold || bezelLeft)) {
    nextHint = stream::FloatingDockEdge::LEFT;
    nextAlpha = 0.78f;
  } else if (allowRightDock && ((curX + winW) >= (workX + workW + overlapThreshold) || bezelRight)) {
    nextHint = stream::FloatingDockEdge::RIGHT;
    nextAlpha = 0.78f;
  } else if (floatingDockEdge_ != stream::FloatingDockEdge::NONE) {
    nextHint = floatingDockEdge_;
    nextAlpha = 0.45f;
  }
  if (nextHint != floatingDragDockHint_ || std::abs(nextAlpha - floatingEdgeHandleAlpha_) > 0.01f) {
    floatingDragDockHint_ = nextHint;
    floatingEdgeHandleAlpha_ = nextAlpha;
    repositionFloatingOverlay();
  }
}

void HudOverlay::settleFloatingAfterDrag(float velocityX, POINT curScreen, int totalDx) {
  if (!ownerHwnd_) return;
  RECT wr{};
  if (!GetWindowRect(ownerHwnd_, &wr)) return;
  const int ow = max(1, static_cast<int>(wr.right - wr.left));
  const int oh = max(1, static_cast<int>(wr.bottom - wr.top));
  const POINT probe{(wr.left + wr.right) / 2, (wr.top + wr.bottom) / 2};
  HMONITOR hm = MonitorFromPoint(probe, MONITOR_DEFAULTTONEAREST);
  MONITORINFO mi{sizeof(mi)};
  if (!GetMonitorInfoW(hm, &mi)) return;

  bool allowLeftDock = true;
  bool allowRightDock = true;
  queryMonitorDockAllowance(mi, allowLeftDock, allowRightDock);

  const int dpi = currentDpi();
  const int workX = mi.rcWork.left;
  const int workY = mi.rcWork.top;
  const int workW = max(320, static_cast<int>(mi.rcWork.right - mi.rcWork.left));
  const int workH = max(240, static_cast<int>(mi.rcWork.bottom - mi.rcWork.top));
  const int peekW = stream::computeFloatingDockPeekWidthPx(dpi);
  const int margin = scalePx(12, dpi);

  const stream::FloatingDockEdge prevDock = floatingDockEdge_;
  stream::FloatingDockDecision decision = stream::decideFloatingReleaseTarget(
      wr.left, wr.top, velocityX, prevDock,
      ow, oh, workX, workY, workW, workH, peekW, margin, dpi, allowLeftDock, allowRightDock);

  if (prevDock == stream::FloatingDockEdge::NONE && decision.dockEdge == stream::FloatingDockEdge::NONE) {
    const int bezelTol = scalePx(6, dpi);
    const int minBezelDrag = scalePx(18, dpi);
    if (allowLeftDock && curScreen.x <= mi.rcMonitor.left + bezelTol && totalDx <= -minBezelDrag) {
      decision.dockEdge = stream::FloatingDockEdge::LEFT;
      decision.targetX = stream::computeFloatingDockedX(stream::FloatingDockEdge::LEFT, ow, workX, workW, peekW);
    } else if (allowRightDock && curScreen.x >= mi.rcMonitor.right - bezelTol && totalDx >= minBezelDrag) {
      decision.dockEdge = stream::FloatingDockEdge::RIGHT;
      decision.targetX = stream::computeFloatingDockedX(stream::FloatingDockEdge::RIGHT, ow, workX, workW, peekW);
    }
  }

  floatingDockEdge_ = decision.dockEdge;
  floatingDragDockHint_ = decision.dockEdge;
  floatingDockTabHover_ = false;
  floatingOwnerHiddenForDock_ = false;
  floatingEdgeHandleAlpha_ = (decision.dockEdge != stream::FloatingDockEdge::NONE) ? 1.0f : 0.0f;
  int targetW = ow;
  int targetH = oh;
  int targetX = decision.targetX;
  int targetY = decision.targetY;
  const int midY = (wr.top + wr.bottom) / 2;
  if (decision.dockEdge != stream::FloatingDockEdge::NONE) {
    if (prevDock == stream::FloatingDockEdge::NONE) {
      floatingUndockedW_ = ow;
      floatingUndockedH_ = oh;
    }
    floatingUndockedCenterY_ = midY;
    stream::computeFloatingDockedWindowSize(
        workW, workH, dpi, floatingUndockedW_, floatingUndockedH_, peekW, targetW, targetH);
    targetX = stream::computeFloatingDockedX(decision.dockEdge, targetW, workX, workW, peekW);
    const int minY = workY + margin;
    const int maxY = max(minY, workY + workH - targetH - margin);
    targetY = std::clamp(midY - targetH / 2, minY, maxY);
    floatingControlsVisible_ = false;
    floatingHoverBtn_ = -1;
    if (floatingOverlayHwnd_) {
      KillTimer(floatingOverlayHwnd_, kTimerFloatingAutoHide);
    }
  } else if (prevDock != stream::FloatingDockEdge::NONE) {
    targetW = max(1, floatingUndockedW_);
    targetH = max(1, floatingUndockedH_);
    const int minX = workX + margin;
    const int maxX = max(minX, workX + workW - targetW - margin);
    const int minY = workY + margin;
    const int maxY = max(minY, workY + workH - targetH - margin);
    targetX = std::clamp(decision.targetX, minX, maxX);
    targetY = std::clamp(midY - targetH / 2, minY, maxY);
  }
  const bool poppingOut = (prevDock != stream::FloatingDockEdge::NONE && decision.dockEdge == stream::FloatingDockEdge::NONE);
  repositionFloatingOverlay();
  startFloatingDockAnimation(targetX, targetY, targetW, targetH, poppingOut);
}

void HudOverlay::popOutFloatingFromDock() {
  if (!ownerHwnd_ || floatingDockEdge_ == stream::FloatingDockEdge::NONE) return;
  const stream::FloatingDockEdge prevEdge = floatingDockEdge_;
  RECT wr{};
  if (!GetWindowRect(ownerHwnd_, &wr)) return;
  const int ow = max(1, floatingUndockedW_ > 0 ? floatingUndockedW_ : static_cast<int>(wr.right - wr.left));
  const int oh = max(1, floatingUndockedH_ > 0 ? floatingUndockedH_ : static_cast<int>(wr.bottom - wr.top));
  const int midY = (wr.top + wr.bottom) / 2;
  HMONITOR hm = MonitorFromWindow(ownerHwnd_, MONITOR_DEFAULTTONEAREST);
  MONITORINFO mi{sizeof(mi)};
  if (!GetMonitorInfoW(hm, &mi)) return;

  const int dpi = currentDpi();
  const int workX = mi.rcWork.left;
  const int margin = scalePx(12, dpi);
  const int minY = mi.rcWork.top + margin;
  const int maxY = max(minY, static_cast<int>(mi.rcWork.bottom) - oh - margin);
  const int targetY = std::clamp(midY - oh / 2, minY, maxY);
  const int targetX = (prevEdge == stream::FloatingDockEdge::RIGHT)
      ? max(workX + margin, static_cast<int>(mi.rcWork.right) - ow - margin)
      : (workX + margin);

  floatingOwnerHiddenForDock_ = false;
  floatingDockEdge_ = stream::FloatingDockEdge::NONE;
  floatingDragDockHint_ = stream::FloatingDockEdge::NONE;
  floatingEdgeHandleAlpha_ = 0.0f;
  floatingDockTabHover_ = false;
  repositionFloatingOverlay();
  startFloatingDockAnimation(targetX, targetY, ow, oh, true);
}

void HudOverlay::startFloatingDockAnimation(int targetX, int targetY, int targetW, int targetH, bool poppingOut) {
  if (!ownerHwnd_ || !floatingOverlayHwnd_) return;
  RECT wr{};
  if (!GetWindowRect(ownerHwnd_, &wr)) return;
  const int curW = max(1, static_cast<int>(wr.right - wr.left));
  const int curH = max(1, static_cast<int>(wr.bottom - wr.top));
  stopFloatingDockAnimation();
  if (wr.left == targetX && wr.top == targetY && curW == targetW && curH == targetH) {
    repositionFloatingOverlay();
    return;
  }
  floatingDockAnimActive_ = true;
  floatingAnimStartX_ = wr.left;
  floatingAnimStartY_ = wr.top;
  floatingAnimStartW_ = curW;
  floatingAnimStartH_ = curH;
  floatingAnimTargetX_ = targetX;
  floatingAnimTargetY_ = targetY;
  floatingAnimTargetW_ = max(1, targetW);
  floatingAnimTargetH_ = max(1, targetH);
  floatingAnimStartTick_ = GetTickCount64();
  floatingAnimDurationMs_ = poppingOut ? 300 : 260;
  floatingAnimSpringPop_ = poppingOut;
  SetTimer(floatingOverlayHwnd_, kTimerFloatingAnim, 15, nullptr);
}

void HudOverlay::stopFloatingDockAnimation() {
  floatingDockAnimActive_ = false;
  if (floatingOverlayHwnd_) {
    KillTimer(floatingOverlayHwnd_, kTimerFloatingAnim);
  }
}

void HudOverlay::scheduleFloatingControlsAutoHide() {
  if (floatingOverlayHwnd_) {
    SetTimer(floatingOverlayHwnd_, kTimerFloatingAutoHide, 3000, nullptr);
  }
}

void HudOverlay::hideFloatingControlsNow() {
  if (floatingOverlayHwnd_) {
    KillTimer(floatingOverlayHwnd_, kTimerFloatingAutoHide);
  }
  const bool changed = floatingControlsVisible_ || (floatingHoverBtn_ != -1);
  floatingControlsVisible_ = false;
  floatingHoverBtn_ = -1;
  if (changed && isFloating_) {
    repositionFloatingOverlay();
  }
}

void HudOverlay::repositionFloatingOverlay() {
  if (!floatingOverlayHwnd_ || !isFloating_ || panelOpen_ || isWaitModalVisible()) return;
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  updateFloatingOverlayHitRects(cw, ch, currentDpi());
  renderFloatingOverlay(cx, cy);
}

static void drawDockedEdgeTab(
    ID2D1RenderTarget* rt,
    const D2D1_RECT_F& rc,
    float outerRadius,
    bool attachedLeft,
    D2D1_COLOR_F fillCol,
    D2D1_COLOR_F borderCol,
    float strokeW) {
  auto* factory = getD2D().d2dFactory.Get();
  if (!factory || !rt) return;
  const float w = rc.right - rc.left;
  const float h = rc.bottom - rc.top;
  const float r = std::clamp(outerRadius, 0.0f, min(w, h * 0.5f));
  ComPtr<ID2D1PathGeometry> geo;
  ComPtr<ID2D1GeometrySink> sink;
  if (FAILED(factory->CreatePathGeometry(&geo)) || !geo || FAILED(geo->Open(&sink)) || !sink) return;
  const float half = strokeW * 0.5f;
  const float l = rc.left + (attachedLeft ? 0.0f : half);
  const float ri = rc.right - (attachedLeft ? half : 0.0f);
  const float t = rc.top + half;
  const float b = rc.bottom - half;
  if (attachedLeft) {
    sink->BeginFigure({l, t}, D2D1_FIGURE_BEGIN_FILLED);
    sink->AddLine({ri - r, t});
    sink->AddArc({{ri, t + r}, {r, r}, 0.0f, D2D1_SWEEP_DIRECTION_CLOCKWISE, D2D1_ARC_SIZE_SMALL});
    sink->AddLine({ri, b - r});
    sink->AddArc({{ri - r, b}, {r, r}, 0.0f, D2D1_SWEEP_DIRECTION_CLOCKWISE, D2D1_ARC_SIZE_SMALL});
    sink->AddLine({l, b});
    sink->EndFigure(D2D1_FIGURE_END_CLOSED);
  } else {
    sink->BeginFigure({ri, t}, D2D1_FIGURE_BEGIN_FILLED);
    sink->AddLine({l + r, t});
    sink->AddArc({{l, t + r}, {r, r}, 0.0f, D2D1_SWEEP_DIRECTION_COUNTER_CLOCKWISE, D2D1_ARC_SIZE_SMALL});
    sink->AddLine({l, b - r});
    sink->AddArc({{l + r, b}, {r, r}, 0.0f, D2D1_SWEEP_DIRECTION_COUNTER_CLOCKWISE, D2D1_ARC_SIZE_SMALL});
    sink->AddLine({ri, b});
    sink->EndFigure(D2D1_FIGURE_END_CLOSED);
  }
  sink->Close();

  ComPtr<ID2D1SolidColorBrush> fillBr;
  if (SUCCEEDED(rt->CreateSolidColorBrush(fillCol, &fillBr)) && fillBr) {
    rt->FillGeometry(geo.Get(), fillBr.Get());
  }
  ComPtr<ID2D1SolidColorBrush> strokeBr;
  if (SUCCEEDED(rt->CreateSolidColorBrush(borderCol, &strokeBr)) && strokeBr) {
    rt->DrawGeometry(geo.Get(), strokeBr.Get(), strokeW);
  }
}

void HudOverlay::renderFloatingOverlay(int winX, int winY) {
  if (!floatingOverlayHwnd_ || floatingW_ <= 0 || floatingH_ <= 0) return;
  const int dpi = currentDpi();
  LayeredRenderSurface surface;
  if (!surface.begin(floatingW_, floatingH_)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();

  const float w = static_cast<float>(floatingW_);
  const float h = static_cast<float>(floatingH_);
  const float radius = static_cast<float>(scalePx(10, dpi));
  const D2D1_RECT_F box{0.0f, 0.0f, w, h};
  const bool dockedState = (floatingDockEdge_ != stream::FloatingDockEdge::NONE);
  const bool showControls = floatingControlsVisible_ && !dockedState;
  const D2D1_COLOR_F scrimFill = dockedState
      ? rgba(0, 0, 0, 0.42f)
      : (showControls ? rgba(0, 0, 0, 0.36f)
                      : ((floatingDragDockHint_ != stream::FloatingDockEdge::NONE) ? rgba(0, 0, 0, 0.26f)
                                                                                   : rgba(0, 0, 0, 0.004f)));
  const D2D1_COLOR_F frameBorder = (showControls || dockedState || floatingDragDockHint_ != stream::FloatingDockEdge::NONE)
      ? rgba(255, 255, 255, 0.30f)
      : rgba(255, 255, 255, 0.18f);
  fillAndStrokeRoundedRect(rt, box, radius, scrimFill, frameBorder, max(1.0f, static_cast<float>(scalePx(1, dpi))));

  if (showControls) {
    auto drawCircleBtn = [&](const RECT& rc, int idx, bool danger) {
      if (rc.right <= rc.left || rc.bottom <= rc.top) return;
      const bool hover = (floatingHoverBtn_ == idx);
      const D2D1_COLOR_F fill = danger
          ? (hover ? rgba(239, 68, 68, 0.78f) : rgba(10, 10, 12, 0.50f))
          : (hover ? rgba(36, 36, 42, 0.84f) : rgba(10, 10, 12, 0.50f));
      const D2D1_COLOR_F bd = hover ? rgba(255, 255, 255, 0.52f) : rgba(255, 255, 255, 0.24f);
      D2D1_RECT_F rcf{
          static_cast<float>(rc.left), static_cast<float>(rc.top),
          static_cast<float>(rc.right), static_cast<float>(rc.bottom)};
      fillAndStrokeRoundedRect(rt, rcf, (rcf.bottom - rcf.top) * 0.5f, fill, bd, max(1.0f, static_cast<float>(scalePx(1, dpi))));
    };

    // 1. Top-left Close / Disconnect button (matches Android FloatingSessionOverlay)
    drawCircleBtn(floatingCloseRc_, 0, true);
    {
      ComPtr<ID2D1SolidColorBrush> br;
      ComPtr<ID2D1StrokeStyle> roundStyle;
      if (SUCCEEDED(rt->CreateSolidColorBrush(kOverlayTextPrimary, &br)) && br) {
        if (getD2D().d2dFactory) {
          D2D1_STROKE_STYLE_PROPERTIES props{};
          props.startCap = D2D1_CAP_STYLE_ROUND;
          props.endCap = D2D1_CAP_STYLE_ROUND;
          getD2D().d2dFactory->CreateStrokeStyle(props, nullptr, 0, &roundStyle);
        }
        const float btnW = static_cast<float>(floatingCloseRc_.right - floatingCloseRc_.left);
        const float cx = (floatingCloseRc_.left + floatingCloseRc_.right) * 0.5f;
        const float cy = (floatingCloseRc_.top + floatingCloseRc_.bottom) * 0.5f;
        const float arm = btnW * 0.22f;
        const float sw = max(2.0f, btnW * 0.065f);
        rt->DrawLine({cx - arm, cy - arm}, {cx + arm, cy + arm}, br.Get(), sw, roundStyle.Get());
        rt->DrawLine({cx + arm, cy - arm}, {cx - arm, cy + arm}, br.Get(), sw, roundStyle.Get());
      }
    }

    // 2. Top-right Mute toggle (DirectStream) + Restore window
    if (floatingMuteRc_.right > floatingMuteRc_.left) {
      drawCircleBtn(floatingMuteRc_, 1, false);
      const float mcx = (floatingMuteRc_.left + floatingMuteRc_.right) * 0.5f;
      const float mcy = (floatingMuteRc_.top + floatingMuteRc_.bottom) * 0.5f;
      const float msz = static_cast<float>(floatingMuteRc_.right - floatingMuteRc_.left) * 0.54f;
      drawHeroIcon(rt, cfg_.redirectAudio ? kIconAudioOn : kIconAudioOff, mcx, mcy, msz, kOverlayTextPrimary);
    }

    drawCircleBtn(floatingRestoreRc_, 2, false);
    {
      ComPtr<ID2D1SolidColorBrush> br;
      ComPtr<ID2D1StrokeStyle> roundStyle;
      if (SUCCEEDED(rt->CreateSolidColorBrush(kOverlayTextPrimary, &br)) && br) {
        if (getD2D().d2dFactory) {
          D2D1_STROKE_STYLE_PROPERTIES props{};
          props.startCap = D2D1_CAP_STYLE_ROUND;
          props.endCap = D2D1_CAP_STYLE_ROUND;
          props.lineJoin = D2D1_LINE_JOIN_ROUND;
          getD2D().d2dFactory->CreateStrokeStyle(props, nullptr, 0, &roundStyle);
        }
        // Matches Android FloatingSessionOverlay::createFullscreenDrawable()
        const float rcx = (floatingRestoreRc_.left + floatingRestoreRc_.right) * 0.5f;
        const float rcy = (floatingRestoreRc_.top + floatingRestoreRc_.bottom) * 0.5f;
        const float s = static_cast<float>(floatingRestoreRc_.right - floatingRestoreRc_.left) * 0.62f;
        const float x0 = rcx - s * 0.5f;
        const float y0 = rcy - s * 0.5f;
        const float sw = max(1.6f, s * 0.09f);
        D2D1_ROUNDED_RECT outerRr{
            {x0 + s * 0.14f, y0 + s * 0.20f, x0 + s * 0.86f, y0 + s * 0.74f},
            s * 0.08f, s * 0.08f};
        rt->DrawRoundedRectangle(&outerRr, br.Get(), sw, roundStyle.Get());
        D2D1_ROUNDED_RECT pipRr{
            {x0 + s * 0.50f, y0 + s * 0.46f, x0 + s * 0.90f, y0 + s * 0.84f},
            s * 0.07f, s * 0.07f};
        rt->FillRoundedRectangle(&pipRr, br.Get());
        rt->DrawLine({x0 + s * 0.27f, y0 + s * 0.33f}, {x0 + s * 0.45f, y0 + s * 0.50f}, br.Get(), sw, roundStyle.Get());
        rt->DrawLine({x0 + s * 0.27f, y0 + s * 0.33f}, {x0 + s * 0.40f, y0 + s * 0.33f}, br.Get(), sw, roundStyle.Get());
        rt->DrawLine({x0 + s * 0.27f, y0 + s * 0.33f}, {x0 + s * 0.27f, y0 + s * 0.46f}, br.Get(), sw, roundStyle.Get());
      }
    }

    // 3. Bottom-left Host Label with subtle drop shadow (scaled cleanly for tablet/high-DPI)
    std::wstring hostName = utf8ToWide(!cfg_.profileName.empty() ? cfg_.profileName : cfg_.host);
    if (!hostName.empty()) {
      const int fontPx = std::clamp(min(scalePx(17, dpi), floatingH_ / 8), scalePx(13, dpi), scalePx(20, dpi));
      auto fmtHost = createTextFormat(static_cast<float>(fontPx), DWRITE_FONT_WEIGHT_SEMI_BOLD, true);
      const float padX = static_cast<float>(scalePx(14, dpi));
      const float padB = static_cast<float>(scalePx(11, dpi));
      const float lblH = max(static_cast<float>(scalePx(24, dpi)), static_cast<float>(fontPx) * 1.45f);
      const float shadowDy = max(1.0f, static_cast<float>(scalePx(1, dpi)));
      D2D1_RECT_F shadowRc{padX, h - padB - lblH + shadowDy, max(padX + 24.0f, w - padX), h - padB + shadowDy};
      D2D1_RECT_F textRc{padX, h - padB - lblH, max(padX + 24.0f, w - padX), h - padB};
      drawTextD2D(rt, hostName, shadowRc, fmtHost.Get(), rgba(0, 0, 0, 0.82f));
      drawTextD2D(rt, hostName, textRc, fmtHost.Get(), kOverlayTextPrimary);
    }
  }

  // 4. Sleek exposed pill handle centered vertically inside the 28dp docked video sliver
  const stream::FloatingDockEdge activeEdge =
      (floatingDragDockHint_ != stream::FloatingDockEdge::NONE) ? floatingDragDockHint_ : floatingDockEdge_;
  const float handleAlpha =
      (floatingDragDockHint_ != stream::FloatingDockEdge::NONE)
          ? floatingEdgeHandleAlpha_
          : ((floatingDockEdge_ != stream::FloatingDockEdge::NONE) ? 1.0f : 0.0f);
  if (activeEdge != stream::FloatingDockEdge::NONE && handleAlpha > 0.01f) {
    const float pillW = static_cast<float>(scalePx(18, dpi));
    const float pillH = static_cast<float>(
        std::clamp(scalePx(56, dpi), scalePx(28, dpi), max(scalePx(28, dpi), floatingH_ - scalePx(16, dpi))));
    const float pillInset = static_cast<float>(scalePx(5, dpi));
    const float pillY = (h - pillH) * 0.5f;
    const bool attachedLeft = (activeEdge == stream::FloatingDockEdge::LEFT);
    const float pillX = attachedLeft
        ? max(0.0f, w - pillInset - pillW)
        : min(max(0.0f, w - pillW), pillInset);
    D2D1_RECT_F pillRc{pillX, pillY, pillX + pillW, pillY + pillH};
    const bool hot = dockedState && floatingDockTabHover_;
    fillAndStrokeRoundedRect(
        rt, pillRc, pillW * 0.5f,
        hot ? rgba(34, 36, 44, 0.92f * handleAlpha) : rgba(16, 16, 20, 0.78f * handleAlpha),
        hot ? rgba(255, 255, 255, 0.50f * handleAlpha) : rgba(255, 255, 255, 0.30f * handleAlpha),
        max(1.0f, static_cast<float>(scalePx(1, dpi))));
    drawSideChevron(
        rt,
        (pillRc.left + pillRc.right) * 0.5f,
        (pillRc.top + pillRc.bottom) * 0.5f,
        static_cast<float>(scalePx(11, dpi)),
        attachedLeft,
        rgba(255, 255, 255, 0.95f * handleAlpha));
  }

  surface.commit(floatingOverlayHwnd_, winX, winY);
}

void HudOverlay::renderNetHud(int winX, int winY) {
  if (!netHudHwnd_ || netHudW_ <= 0 || netHudH_ <= 0) return;
  int dpi = currentDpi();
  LayeredRenderSurface surface;
  if (!surface.begin(netHudW_, netHudH_)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();
  if (getD2D().hudThinParams) {
    rt->SetTextRenderingParams(getD2D().hudThinParams.Get());
  }

  auto fmt = createNetHudTextFormat(dpi);
  if (!fmt) return;

  ComPtr<ID2D1SolidColorBrush> brOutline, brDiag, brNormal, brAlert, brWarn;
  rt->CreateSolidColorBrush(kHudOutline, &brOutline);
  rt->CreateSolidColorBrush(kHudShadowDiag, &brDiag);
  rt->CreateSolidColorBrush(kHudTextFill, &brNormal);
  rt->CreateSolidColorBrush(kOverlayDanger, &brAlert);
  rt->CreateSolidColorBrush(kOverlayWarning, &brWarn);

  int padXInt = 0, padYInt = 0, lineHInt = 0;
  computeNetHudMetrics(dpi, padXInt, padYInt, lineHInt);
  float padX = static_cast<float>(padXInt);
  float padY = static_cast<float>(padYInt);
  float lineH = static_cast<float>(lineHInt);
  float maxW = static_cast<float>(netHudW_) - padX * 2.0f;

  static const float kCardOffsets[4][2] = {{-0.7f, 0.0f}, {0.7f, 0.0f}, {0.0f, -0.7f}, {0.0f, 0.7f}};
  static const float kDiagOffsets[4][2] = {{-0.7f, -0.7f}, {0.7f, -0.7f}, {-0.7f, 0.7f}, {0.7f, 0.7f}};

  for (size_t i = 0; i < netHudLines_.size(); ++i) {
    const auto& line = netHudLines_[i];
    if (line.text.empty()) continue;
    float ly = std::floor(padY + static_cast<float>(i) * lineH);
    D2D1_RECT_F baseRc{padX, ly, padX + maxW, ly + lineH};

    if (brDiag) {
      for (const auto& off : kDiagOffsets) {
        D2D1_RECT_F r{baseRc.left + off[0], baseRc.top + off[1], baseRc.right + off[0], baseRc.bottom + off[1]};
        rt->DrawText(line.text.c_str(), static_cast<UINT32>(line.text.size()), fmt.Get(), r, brDiag.Get());
      }
    }
    if (brOutline) {
      for (const auto& off : kCardOffsets) {
        D2D1_RECT_F r{baseRc.left + off[0], baseRc.top + off[1], baseRc.right + off[0], baseRc.bottom + off[1]};
        rt->DrawText(line.text.c_str(), static_cast<UINT32>(line.text.size()), fmt.Get(), r, brOutline.Get());
      }
    }
    ID2D1SolidColorBrush* fg = line.isAlert ? brAlert.Get() : (line.isWarning ? brWarn.Get() : brNormal.Get());
    if (fg) {
      rt->DrawText(line.text.c_str(), static_cast<UINT32>(line.text.size()), fmt.Get(), baseRc, fg);
    }
  }

  surface.commit(netHudHwnd_, winX, winY);
}

void HudOverlay::renderImePill(int winX, int winY) {
  if (!imePillHwnd_ || imeCompText_.empty() || imePillW_ <= 0 || imePillH_ <= 0) return;
  const int dpi = currentDpi();
  LayeredRenderSurface surface;
  if (!surface.begin(imePillW_, imePillH_)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();

  D2D1_RECT_F box{0.0f, 0.0f, static_cast<float>(imePillW_), static_cast<float>(imePillH_)};
  const float radius = static_cast<float>(scalePx(8, dpi));
  fillAndStrokeRoundedRect(
      rt,
      box,
      radius,
      rgba(24, 26, 33, 0.94f),
      rgba(255, 255, 255, 0.18f),
      1.0f);

  const float accentW = static_cast<float>(max(2, scalePx(3, dpi)));
  const float accentH = static_cast<float>(scalePx(14, dpi));
  const float accentX = static_cast<float>(scalePx(7, dpi));
  const float accentY = (static_cast<float>(imePillH_) - accentH) * 0.5f;
  fillAndStrokeRoundedRect(
      rt,
      D2D1::RectF(accentX, accentY, accentX + accentW, accentY + accentH),
      accentW * 0.5f,
      rgba(59, 130, 246, 1.0f),
      rgba(59, 130, 246, 0.0f),
      0.0f);

  const float padLeft = static_cast<float>(scalePx(14, dpi));
  const float padRight = static_cast<float>(scalePx(12, dpi));
  const float textW = max(1.0f, static_cast<float>(imePillW_) - padLeft - padRight);
  const float pillHf = static_cast<float>(imePillH_);
  auto fmt = createTextFormat(static_cast<float>(scalePx(14, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true);
  if (fmt && getD2D().dwriteFactory) {
    ComPtr<IDWriteTextLayout> layout;
    HRESULT hrL = getD2D().dwriteFactory->CreateTextLayout(
        imeCompText_.c_str(),
        static_cast<UINT32>(imeCompText_.size()),
        fmt.Get(),
        textW,
        pillHf,
        &layout);
    if (SUCCEEDED(hrL) && layout) {
      ComPtr<ID2D1SolidColorBrush> brText;
      if (SUCCEEDED(rt->CreateSolidColorBrush(rgba(248, 250, 252, 1.0f), &brText)) && brText) {
        rt->DrawTextLayout(D2D1::Point2F(padLeft, 0.0f), layout.Get(), brText.Get(), D2D1_DRAW_TEXT_OPTIONS_CLIP);
      }

      const float underlineY = pillHf - static_cast<float>(scalePx(5, dpi));
      ComPtr<ID2D1SolidColorBrush> brLine;
      if (SUCCEEDED(rt->CreateSolidColorBrush(rgba(96, 165, 250, 0.45f), &brLine)) && brLine) {
        rt->DrawLine(
            D2D1::Point2F(padLeft, underlineY),
            D2D1::Point2F(static_cast<float>(imePillW_) - padRight, underlineY),
            brLine.Get(),
            max(1.0f, static_cast<float>(scalePx(1, dpi))));
      }

      const UINT32 safeCursor = static_cast<UINT32>(std::clamp(imeCursorPos_, 0, static_cast<int>(imeCompText_.size())));
      FLOAT cxHit = 0.0f;
      FLOAT cyHit = 0.0f;
      DWRITE_HIT_TEST_METRICS htMetrics{};
      if (SUCCEEDED(layout->HitTestTextPosition(safeCursor, FALSE, &cxHit, &cyHit, &htMetrics))) {
        const float caretX = std::clamp(padLeft + cxHit, padLeft, static_cast<float>(imePillW_) - padRight);
        const float caretH = static_cast<float>(scalePx(16, dpi));
        const float caretTop = max(3.0f, (pillHf - caretH) * 0.5f);
        const float caretW = max(1.5f, static_cast<float>(scalePx(1, dpi)) * 1.5f);
        ComPtr<ID2D1SolidColorBrush> brCaret;
        if (SUCCEEDED(rt->CreateSolidColorBrush(rgba(96, 165, 250, 0.95f), &brCaret)) && brCaret) {
          rt->FillRectangle(D2D1::RectF(caretX, caretTop, caretX + caretW, caretTop + caretH), brCaret.Get());
        }
      }
    }
  }

  surface.commit(imePillHwnd_, winX, winY);
}

void HudOverlay::renderRightOrbButton(
    HWND targetHwnd,
    int winX,
    int winY,
    int visualSz,
    int shadowPad,
    int iconId,
    bool hovered,
    int stateTone) {
  if (!targetHwnd || visualSz <= 0) return;
  const int dpi = currentDpi();
  const int winSz = visualSz + shadowPad * 2;
  LayeredRenderSurface surface;
  if (!surface.begin(winSz, winSz)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();

  const float cx = static_cast<float>(winSz) * 0.5f;
  const float cy = static_cast<float>(winSz) * 0.5f;
  const float rVisual = static_cast<float>(visualSz) * 0.5f;
  const float rOuter = rVisual + static_cast<float>(shadowPad);

  // Soft circular drop shadow matching Android's radial halo (Color(0x36000000) -> Transparent).
  if (shadowPad > 0) {
    const float rimStop = std::clamp((rVisual - 0.5f) / max(1.0f, rOuter), 0.1f, 0.95f);
    D2D1_GRADIENT_STOP stops[3] = {
        {0.0f, rgba(0, 0, 0, 0.0f)},
        {rimStop, rgba(0, 0, 0, 0.21f)},
        {1.0f, rgba(0, 0, 0, 0.0f)},
    };
    ComPtr<ID2D1GradientStopCollection> stopCol;
    if (SUCCEEDED(rt->CreateGradientStopCollection(stops, 3, &stopCol)) && stopCol) {
      ComPtr<ID2D1RadialGradientBrush> shadowBrush;
      D2D1_RADIAL_GRADIENT_BRUSH_PROPERTIES props = D2D1::RadialGradientBrushProperties(
          D2D1::Point2F(cx, cy), D2D1::Point2F(0.0f, 0.0f), rOuter, rOuter);
      if (SUCCEEDED(rt->CreateRadialGradientBrush(props, stopCol.Get(), &shadowBrush)) && shadowBrush) {
        rt->FillEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rOuter, rOuter), shadowBrush.Get());
      }
    }
  }

  const D2D1_COLOR_F bg = hovered ? rgba(76, 76, 86, 0.82f) : rgba(60, 60, 68, 0.58f);
  D2D1_COLOR_F bd = hovered ? rgba(255, 255, 255, 0.44f) : rgba(255, 255, 255, 0.26f);
  D2D1_COLOR_F iconColor = kOverlayTextPrimary;
  if (stateTone == 2) {
    bd = hovered ? rgba(239, 68, 68, 0.92f) : rgba(239, 68, 68, 0.75f);
    iconColor = kOverlayDanger;
  } else if (stateTone == 1) {
    bd = hovered ? rgba(245, 158, 11, 0.90f) : rgba(245, 158, 11, 0.72f);
    iconColor = kOverlayWarning;
  }

  const float rFill = max(1.0f, rVisual - 0.5f);
  ComPtr<ID2D1SolidColorBrush> bgBrush;
  if (SUCCEEDED(rt->CreateSolidColorBrush(bg, &bgBrush)) && bgBrush) {
    rt->FillEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rFill, rFill), bgBrush.Get());
  }
  ComPtr<ID2D1SolidColorBrush> bdBrush;
  if (SUCCEEDED(rt->CreateSolidColorBrush(bd, &bdBrush)) && bdBrush) {
    rt->DrawEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rFill, rFill), bdBrush.Get(), 1.0f);
  }
  drawHeroIcon(rt, iconId, cx, cy, static_cast<float>(scalePx(21, dpi)), iconColor);
  surface.commit(targetHwnd, winX, winY);
}

void HudOverlay::renderImeSwitchButton(int winX, int winY) {
  renderRightOrbButton(imeSwitchHwnd_, winX, winY, imeSwitchSize_, orbShadowPad_, kIconKey, hoverImeSwitch_, 0);
}

void HudOverlay::syncMicLevelTimer() {
  if (!micFloatingHwnd_) return;
  const bool ownerShown = ownerHwnd_ && ownerVisible_ && IsWindowVisible(ownerHwnd_) && !IsIconic(ownerHwnd_);
  const bool needTimer = ownerShown && shouldShowMicFloatingButton() &&
                         micState_ == stream::MicState::Streaming;
  if (needTimer) {
    if (!micLevelTimerActive_) {
      SetTimer(micFloatingHwnd_, kTimerMicLevel, 50, nullptr);
      micLevelTimerActive_ = true;
    }
  } else {
    if (micLevelTimerActive_) {
      KillTimer(micFloatingHwnd_, kTimerMicLevel);
      micLevelTimerActive_ = false;
    }
    if (micState_ != stream::MicState::Streaming) {
      micSmoothedLevel_ = 0.0f;
      micLastDrawnLevel_ = 0.0f;
    }
  }
}

void HudOverlay::tickMicLevelAnimation() {
  if (!shouldShowMicFloatingButton() || micState_ != stream::MicState::Streaming) {
    syncMicLevelTimer();
    return;
  }
  const float raw = callbacks_.onQueryMicLevel ? callbacks_.onQueryMicLevel() : 0.0f;
  const float target = std::clamp(raw, 0.0f, 1.0f);
  const float alpha = (target > micSmoothedLevel_) ? 0.65f : 0.25f;
  micSmoothedLevel_ += (target - micSmoothedLevel_) * alpha;
  if (micSmoothedLevel_ < 0.015f && target < 0.015f) {
    micSmoothedLevel_ = 0.0f;
  }
  if (std::fabs(micSmoothedLevel_ - micLastDrawnLevel_) >= 0.008f ||
      (micSmoothedLevel_ == 0.0f && micLastDrawnLevel_ > 0.0f)) {
    micLastDrawnLevel_ = micSmoothedLevel_;
    repositionMicFloatingButton();
  }
}

void HudOverlay::renderMicFloatingButton(int winX, int winY) {
  if (!micFloatingHwnd_ || imeSwitchSize_ <= 0) return;
  const int sz = imeSwitchSize_;
  const int winSz = sz + orbShadowPad_ * 2;
  const int dpi = currentDpi();
  LayeredRenderSurface surface;
  if (!surface.begin(winSz, winSz)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();

  const float cx = static_cast<float>(winSz) * 0.5f;
  const float cy = static_cast<float>(winSz) * 0.5f;
  const float rVisual = static_cast<float>(sz) * 0.5f;
  const float rOuter = rVisual + static_cast<float>(orbShadowPad_);
  const float ringStroke = max(2.2f, static_cast<float>(scalePx(24, dpi)) * 0.10f);
  const float rFill = max(1.0f, rVisual - 0.5f);
  const float rRing = max(1.0f, rVisual - ringStroke * 0.5f);

  if (orbShadowPad_ > 0) {
    const float rimStop = std::clamp((rVisual - 0.5f) / max(1.0f, rOuter), 0.1f, 0.95f);
    D2D1_GRADIENT_STOP stops[3] = {
        {0.0f, rgba(0, 0, 0, 0.0f)},
        {rimStop, rgba(0, 0, 0, 0.21f)},
        {1.0f, rgba(0, 0, 0, 0.0f)},
    };
    ComPtr<ID2D1GradientStopCollection> stopCol;
    if (SUCCEEDED(rt->CreateGradientStopCollection(stops, 3, &stopCol)) && stopCol) {
      ComPtr<ID2D1RadialGradientBrush> shadowBrush;
      D2D1_RADIAL_GRADIENT_BRUSH_PROPERTIES props = D2D1::RadialGradientBrushProperties(
          D2D1::Point2F(cx, cy), D2D1::Point2F(0.0f, 0.0f), rOuter, rOuter);
      if (SUCCEEDED(rt->CreateRadialGradientBrush(props, stopCol.Get(), &shadowBrush)) && shadowBrush) {
        rt->FillEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rOuter, rOuter), shadowBrush.Get());
      }
    }
  }

  const bool streaming = (micState_ == stream::MicState::Streaming);
  const bool waiting = (micState_ == stream::MicState::Waiting || micState_ == stream::MicState::Ready);
  const D2D1_COLOR_F bg = hoverMicFloating_ ? rgba(76, 76, 86, 0.82f) : rgba(60, 60, 68, 0.58f);
  const D2D1_COLOR_F bd = streaming
      ? (hoverMicFloating_ ? rgba(255, 255, 255, 0.34f) : rgba(255, 255, 255, 0.20f))
      : (hoverMicFloating_ ? rgba(255, 255, 255, 0.44f) : rgba(255, 255, 255, 0.26f));

  ComPtr<ID2D1SolidColorBrush> bgBrush;
  if (SUCCEEDED(rt->CreateSolidColorBrush(bg, &bgBrush)) && bgBrush) {
    rt->FillEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rFill, rFill), bgBrush.Get());
  }
  ComPtr<ID2D1SolidColorBrush> bdBrush;
  if (SUCCEEDED(rt->CreateSolidColorBrush(bd, &bdBrush)) && bdBrush) {
    rt->DrawEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rRing, rRing), bdBrush.Get(), 1.0f);
  }

  const float level = streaming ? std::clamp(micSmoothedLevel_, 0.0f, 1.0f) : 0.0f;
  if (streaming && level > 0.004f) {
    D2DContext& ctx = getD2D();
    if (!ctx.roundStrokeStyle && ctx.d2dFactory) {
      D2D1_STROKE_STYLE_PROPERTIES props{};
      props.startCap = D2D1_CAP_STYLE_ROUND;
      props.endCap = D2D1_CAP_STYLE_ROUND;
      props.lineJoin = D2D1_LINE_JOIN_ROUND;
      ctx.d2dFactory->CreateStrokeStyle(props, nullptr, 0, &ctx.roundStrokeStyle);
    }
    ComPtr<ID2D1SolidColorBrush> ringBrush;
    if (SUCCEEDED(rt->CreateSolidColorBrush(kOverlaySuccess, &ringBrush)) && ringBrush) {
      if (level >= 0.995f) {
        rt->DrawEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rRing, rRing), ringBrush.Get(), ringStroke);
      } else if (ctx.d2dFactory) {
        constexpr float kPi = 3.14159265358979323846f;
        const float sweep = level * 2.0f * kPi;
        const float endAngle = kPi * 0.5f + sweep;
        const D2D1_POINT_2F startPt = D2D1::Point2F(cx, cy + rRing);
        const D2D1_POINT_2F endPt = D2D1::Point2F(cx + rRing * std::cos(endAngle), cy + rRing * std::sin(endAngle));
        ComPtr<ID2D1PathGeometry> arcGeom;
        if (SUCCEEDED(ctx.d2dFactory->CreatePathGeometry(&arcGeom)) && arcGeom) {
          ComPtr<ID2D1GeometrySink> sink;
          if (SUCCEEDED(arcGeom->Open(&sink)) && sink) {
            sink->BeginFigure(startPt, D2D1_FIGURE_BEGIN_HOLLOW);
            D2D1_ARC_SEGMENT seg{};
            seg.point = endPt;
            seg.size = D2D1::SizeF(rRing, rRing);
            seg.rotationAngle = 0.0f;
            seg.sweepDirection = D2D1_SWEEP_DIRECTION_CLOCKWISE;
            seg.arcSize = (sweep > kPi) ? D2D1_ARC_SIZE_LARGE : D2D1_ARC_SIZE_SMALL;
            sink->AddArc(seg);
            sink->EndFigure(D2D1_FIGURE_END_OPEN);
            if (SUCCEEDED(sink->Close())) {
              rt->DrawGeometry(arcGeom.Get(), ringBrush.Get(), ringStroke, ctx.roundStrokeStyle.Get());
            }
          }
        }
      }
    }
  }

  const int iconId = (streaming || waiting) ? kIconMicOn : kIconMicOff;
  const D2D1_COLOR_F iconColor = streaming
      ? kOverlaySuccess
      : (waiting ? kOverlayWarning : kOverlayTextPrimary);
  drawHeroIcon(rt, iconId, cx, cy, static_cast<float>(scalePx(21, dpi)), iconColor);

  surface.commit(micFloatingHwnd_, winX, winY);
}

void HudOverlay::renderCapsule(int winX, int winY) {
  if (!capsuleHwnd_ || capsuleW_ <= 0 || capsuleH_ <= 0) return;
  const int stateTone = isControlOrbAlertState() ? 2 : (isControlOrbWarningState() ? 1 : 0);
  renderRightOrbButton(capsuleHwnd_, winX, winY, capsuleW_, orbShadowPad_, kIconControlPanel, hoverCapsule_, stateTone);
}

void HudOverlay::repositionToast() {
  if (!toastHwnd_ || !toastActive_ || toastText_.empty() || isFloating_) return;
  int cx = 0, cy = 0, cw = 0, ch = 0;
  if (!queryOwnerClientScreenRect(cx, cy, cw, ch)) return;
  const int dpi = currentDpi();
  const int shadowPad = scalePx(8, dpi);
  const int padX = scalePx(16, dpi);
  const int padY = scalePx(9, dpi);
  const int dotSz = scalePx(7, dpi);
  const int dotGap = scalePx(8, dpi);
  const int maxPillW = min(scalePx(460, dpi), max(scalePx(140, dpi), cw - scalePx(32, dpi)));
  const int maxTextW = max(scalePx(60, dpi), maxPillW - padX * 2 - dotSz - dotGap);

  auto fmt = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true,
                              DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false);
  float measuredW = static_cast<float>(scalePx(80, dpi));
  float measuredH = static_cast<float>(scalePx(17, dpi));
  if (fmt && getD2D().dwriteFactory) {
    fmt->SetWordWrapping(DWRITE_WORD_WRAPPING_WRAP);
    const float maxTextH = static_cast<float>(scalePx(38, dpi));
    ComPtr<IDWriteTextLayout> layout;
    if (SUCCEEDED(getD2D().dwriteFactory->CreateTextLayout(
            toastText_.c_str(), static_cast<UINT32>(toastText_.size()), fmt.Get(),
            static_cast<float>(maxTextW), maxTextH, &layout)) && layout) {
      DWRITE_TEXT_METRICS tm{};
      if (SUCCEEDED(layout->GetMetrics(&tm))) {
        measuredW = min(static_cast<float>(maxTextW), ceilf(tm.widthIncludingTrailingWhitespace));
        measuredH = min(maxTextH, max(static_cast<float>(scalePx(17, dpi)), ceilf(tm.height)));
      }
    }
  }

  const int pillW = min(maxPillW, padX * 2 + dotSz + dotGap + static_cast<int>(ceilf(measuredW)) + scalePx(2, dpi));
  const int pillH = max(scalePx(34, dpi), padY * 2 + static_cast<int>(ceilf(measuredH)));
  toastW_ = pillW + shadowPad * 2;
  toastH_ = pillH + shadowPad * 2;

  const int navReserve = shouldShowBottomNavBar() ? hud_fmt::computeAndroidBottomNavBarHeightPx(dpi) : 0;
  const int bottomMargin = scalePx(28, dpi) + navReserve;
  const int pillX = cx + max(0, (cw - pillW) / 2);
  const int pillY = max(cy + scalePx(12, dpi), cy + ch - bottomMargin - pillH);
  renderToast(pillX - shadowPad, pillY - shadowPad);
}

void HudOverlay::renderToast(int winX, int winY) {
  if (!toastHwnd_ || !toastActive_ || toastText_.empty() || toastW_ <= 0 || toastH_ <= 0) return;
  const float a = std::clamp(toastAlpha_, 0.0f, 1.0f);
  if (a <= 0.004f) return;
  const int dpi = currentDpi();
  LayeredRenderSurface surface;
  if (!surface.begin(toastW_, toastH_)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();
  const HudThemeColors& th = activeHudTheme(lightTheme_);

  const float shadowPad = static_cast<float>(scalePx(8, dpi));
  const float pillW = static_cast<float>(toastW_) - shadowPad * 2.0f;
  const float pillH = static_cast<float>(toastH_) - shadowPad * 2.0f;
  const float radius = min(pillH * 0.5f, static_cast<float>(scalePx(22, dpi)));
  D2D1_RECT_F pillRc{shadowPad, shadowPad, shadowPad + pillW, shadowPad + pillH};

  // Soft 3-layer drop shadow matching Android shadowElevation = 8dp.
  const float shadowOffsets[3] = {5.0f, 3.0f, 1.5f};
  const float shadowAlphas[3] = {0.06f, 0.09f, 0.12f};
  for (int i = 0; i < 3; ++i) {
    const float spread = static_cast<float>(scalePx(static_cast<int>(shadowOffsets[i]), dpi));
    const float dy = static_cast<float>(scalePx(2, dpi));
    D2D1_RECT_F sRc{pillRc.left - spread * 0.45f, pillRc.top + dy - spread * 0.25f,
                    pillRc.right + spread * 0.45f, pillRc.bottom + dy + spread * 0.55f};
    ComPtr<ID2D1SolidColorBrush> sBr;
    if (SUCCEEDED(rt->CreateSolidColorBrush(rgba(0, 0, 0, shadowAlphas[i] * a), &sBr)) && sBr) {
      rt->FillRoundedRectangle(D2D1::RoundedRect(sRc, radius + spread * 0.35f, radius + spread * 0.35f), sBr.Get());
    }
  }

  D2D1_COLOR_F bg = lightTheme_ ? rgba(255, 255, 255, 0.92f * a) : rgba(19, 19, 22, 0.92f * a);
  D2D1_COLOR_F bd = lightTheme_ ? rgba(203, 208, 216, 0.70f * a) : rgba(58, 58, 68, 0.70f * a);
  D2D1_COLOR_F dotCol = lightTheme_ ? rgba(39, 39, 42, a) : rgba(228, 228, 231, a);
  if (toastTone_ == hud_fmt::HudNoticeTone::Warning) {
    dotCol = D2D1::ColorF(th.statusWarning.r, th.statusWarning.g, th.statusWarning.b, a);
    bd = D2D1::ColorF(th.statusWarning.r, th.statusWarning.g, th.statusWarning.b, 0.48f * a);
  } else if (toastTone_ == hud_fmt::HudNoticeTone::Danger) {
    dotCol = D2D1::ColorF(th.statusDanger.r, th.statusDanger.g, th.statusDanger.b, a);
    bd = D2D1::ColorF(th.statusDanger.r, th.statusDanger.g, th.statusDanger.b, 0.48f * a);
  }
  fillAndStrokeRoundedRect(rt, pillRc, radius, bg, bd, 1.0f);

  const float padX = static_cast<float>(scalePx(16, dpi));
  const float padY = static_cast<float>(scalePx(9, dpi));
  const float dotSz = static_cast<float>(scalePx(7, dpi));
  const float dotGap = static_cast<float>(scalePx(8, dpi));
  fillCircle(rt, pillRc.left + padX, pillRc.top + (pillH - dotSz) * 0.5f, dotSz, dotCol);

  auto fmt = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true,
                              DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false);
  if (fmt && getD2D().dwriteFactory) {
    fmt->SetWordWrapping(DWRITE_WORD_WRAPPING_WRAP);
    const float txtL = pillRc.left + padX + dotSz + dotGap;
    const float txtW = max(10.0f, pillRc.right - padX - txtL);
    const float txtH = max(10.0f, pillH - padY * 2.0f + static_cast<float>(scalePx(4, dpi)));
    ComPtr<IDWriteTextLayout> layout;
    if (SUCCEEDED(getD2D().dwriteFactory->CreateTextLayout(
            toastText_.c_str(), static_cast<UINT32>(toastText_.size()), fmt.Get(), txtW, txtH, &layout)) && layout) {
      ComPtr<IDWriteInlineObject> ellipsisSign;
      if (SUCCEEDED(getD2D().dwriteFactory->CreateEllipsisTrimmingSign(fmt.Get(), &ellipsisSign)) && ellipsisSign) {
        DWRITE_TRIMMING trim{DWRITE_TRIMMING_GRANULARITY_CHARACTER, 0, 0};
        layout->SetTrimming(&trim, ellipsisSign.Get());
      }
      D2D1_COLOR_F txtCol = D2D1::ColorF(th.textPrimary.r, th.textPrimary.g, th.textPrimary.b, a);
      ComPtr<ID2D1SolidColorBrush> tBr;
      if (SUCCEEDED(rt->CreateSolidColorBrush(txtCol, &tBr)) && tBr) {
        rt->DrawTextLayout(
            D2D1::Point2F(txtL, pillRc.top + (pillH - txtH) * 0.5f),
            layout.Get(), tBr.Get(), D2D1_DRAW_TEXT_OPTIONS_CLIP);
      }
    }
  }
  surface.commit(toastHwnd_, winX, winY);
}

void HudOverlay::tickToastAnimation() {
  if (!toastActive_ || toastText_.empty()) {
    clearToast();
    return;
  }
  const ULONGLONG now = GetTickCount64();
  const ULONGLONG elapsed = (now >= toastStartTick_) ? (now - toastStartTick_) : 0ULL;
  constexpr ULONGLONG kFadeInMs = 140ULL;
  constexpr ULONGLONG kFadeOutMs = 180ULL;
  const ULONGLONG fadeOutStart = kFadeInMs + toastHoldMs_;
  const ULONGLONG totalMs = fadeOutStart + kFadeOutMs;

  if (elapsed >= totalMs) {
    clearToast();
    return;
  }
  float nextAlpha = 1.0f;
  if (elapsed < kFadeInMs) {
    nextAlpha = max(0.08f, static_cast<float>(elapsed) / static_cast<float>(kFadeInMs));
  } else if (elapsed > fadeOutStart) {
    nextAlpha = 1.0f - static_cast<float>(elapsed - fadeOutStart) / static_cast<float>(kFadeOutMs);
  }
  nextAlpha = std::clamp(nextAlpha, 0.0f, 1.0f);
  if (std::fabs(nextAlpha - toastAlpha_) >= 0.01f) {
    toastAlpha_ = nextAlpha;
    repositionToast();
    if (toastHwnd_ && !IsWindowVisible(toastHwnd_) && !isFloating_) {
      syncVisibility();
    }
  }
}

void HudOverlay::syncWaitSpinnerTimer() {
  if (!waitHwnd_) return;
  const bool ownerShown = ownerHwnd_ && ownerVisible_ && IsWindowVisible(ownerHwnd_) && !IsIconic(ownerHwnd_);
  const bool need = ownerShown && isWaitModalVisible() && !panelOpen_ && !isSessionEnded_;
  if (need) {
    if (!waitSpinnerTimerActive_) {
      SetTimer(waitHwnd_, kTimerWaitSpinner, 33, nullptr);
      waitSpinnerTimerActive_ = true;
    }
  } else if (waitSpinnerTimerActive_) {
    KillTimer(waitHwnd_, kTimerWaitSpinner);
    waitSpinnerTimerActive_ = false;
  }
}

void HudOverlay::tickWaitSpinner() {
  if (!isWaitModalVisible() || panelOpen_ || isSessionEnded_) {
    syncWaitSpinnerTimer();
    return;
  }
  waitSpinnerPhase_ += 0.17f;
  if (waitSpinnerPhase_ > 6.2831853f) waitSpinnerPhase_ -= 6.2831853f;
  repositionWaitModal();
}

LRESULT CALLBACK HudOverlay::toastWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  HudOverlay* self = reinterpret_cast<HudOverlay*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<HudOverlay*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      return TRUE;
    }
    case WM_TIMER:
      if (self && wp == kTimerToastAnim) {
        self->tickToastAnimation();
        return 0;
      }
      break;
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    case WM_NCHITTEST:
      return HTTRANSPARENT;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return DefWindowProcW(hwnd, msg, wp, lp);
}

void HudOverlay::renderPanel(int winX, int winY, int anchorLocalX, int anchorLocalY) {
  if (!panelHwnd_ || panelW_ <= 0 || panelH_ <= 0) return;
  int dpi = currentDpi();
  const int padPx = panelAnimActive_ ? scalePx(18, dpi) : 0;
  panelAnimPadPx_ = padPx;
  LayeredRenderSurface surface;
  if (!surface.begin(panelW_ + padPx * 2, panelH_ + padPx * 2)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();
  if (panelAnimActive_) {
    rt->SetTransform(
        D2D1::Matrix3x2F::Scale(
            panelAnimScaleX_,
            panelAnimScaleY_,
            D2D1::Point2F(static_cast<float>(anchorLocalX), static_cast<float>(anchorLocalY))) *
        D2D1::Matrix3x2F::Translation(static_cast<float>(padPx), static_cast<float>(padPx)));
  }

  const HudThemeColors& th = activeHudTheme(lightTheme_);

  fillAndStrokeRoundedRect(
      rt,
      D2D1::RectF(0.0f, 0.0f, static_cast<float>(panelW_), static_cast<float>(panelH_)),
      static_cast<float>(scalePx(18, dpi)),
      th.panelSurface,
      th.panelBorder,
      1.0f);

  auto fTitle = createTextFormat(static_cast<float>(scalePx(15, dpi)), DWRITE_FONT_WEIGHT_SEMI_BOLD, true);
  auto fSec = createTextFormat(static_cast<float>(scalePx(13, dpi)), DWRITE_FONT_WEIGHT_SEMI_BOLD, true);
  auto fBody = createTextFormat(static_cast<float>(scalePx(13, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true);
  auto fSub = createTextFormat(static_cast<float>(scalePx(11, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true);
  auto fMetricVal = createTextFormat(static_cast<float>(scalePx(14, dpi)), DWRITE_FONT_WEIGHT_SEMI_BOLD, true);
  auto fTag = createTextFormat(static_cast<float>(scalePx(11, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true);
  auto fChip = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true);
  auto fChipBold = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_SEMI_BOLD, true);

  auto fTagRight = createTextFormat(static_cast<float>(scalePx(11, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true, DWRITE_TEXT_ALIGNMENT_TRAILING);
  auto fSecCentered = createTextFormat(static_cast<float>(scalePx(13, dpi)), DWRITE_FONT_WEIGHT_SEMI_BOLD, true, DWRITE_TEXT_ALIGNMENT_CENTER);
  auto fBodyCentered = createTextFormat(static_cast<float>(scalePx(13, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true, DWRITE_TEXT_ALIGNMENT_CENTER);
  auto fChipCentered = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true, DWRITE_TEXT_ALIGNMENT_CENTER);
  auto fChipBoldCentered = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_SEMI_BOLD, true, DWRITE_TEXT_ALIGNMENT_CENTER);
  auto fTagCentered = createTextFormat(static_cast<float>(scalePx(11, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true, DWRITE_TEXT_ALIGNMENT_CENTER);
  auto fSubWrap = createTextFormat(
      static_cast<float>(scalePx(11, dpi)),
      DWRITE_FONT_WEIGHT_NORMAL,
      true,
      DWRITE_TEXT_ALIGNMENT_LEADING,
      DWRITE_PARAGRAPH_ALIGNMENT_NEAR,
      /*noWrap=*/false);
  auto fSubRight = createTextFormat(static_cast<float>(scalePx(11, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true, DWRITE_TEXT_ALIGNMENT_TRAILING);
  auto fMonoRight = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, false, DWRITE_TEXT_ALIGNMENT_TRAILING);
  auto fBodyRight = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true, DWRITE_TEXT_ALIGNMENT_TRAILING);
  auto fBodyWrap = createTextFormat(
      static_cast<float>(scalePx(12, dpi)),
      DWRITE_FONT_WEIGHT_MEDIUM,
      true,
      DWRITE_TEXT_ALIGNMENT_LEADING,
      DWRITE_PARAGRAPH_ALIGNMENT_CENTER,
      /*noWrap=*/false);

  int pad = scalePx(12, dpi);
  auto roleFont = [&](int r, bool alignRight, bool alignCenter, bool wrapText = false) -> IDWriteTextFormat* {
    if (wrapText) return (r == 2 || r == 3 || r == 5) ? fSubWrap.Get() : fBodyWrap.Get();
    if (alignCenter && r == 0) return fSecCentered.Get();
    if (alignRight && r == 4) return fMonoRight.Get();
    if (alignRight && (r == 2 || r == 3 || r == 5)) return fSubRight.Get();
    switch (r) {
      case 0: return fSec.Get();
      case 1: return fBody.Get();
      case 2: case 3: case 5: return fSub.Get();
      case 4: return fMetricVal.Get();
      case 6: return fTag.Get();
      default: return fBody.Get();
    }
  };
  auto roleColor = [&](int r) -> D2D1_COLOR_F {
    switch (r) {
      case 1: return th.textSecondary;
      case 2: return th.textMuted;
      case 3: return th.statusSuccess;
      case 4: return th.statusWarning;
      case 5: return th.statusDanger;
      default: return th.textPrimary;
    }
  };
  auto drawPanelCard = [&](const PanelCard& card, float dy) {
    D2D1_RECT_F rc = rectToD2D(card.rc, dy);
    D2D1_COLOR_F fill = card.elevated ? th.surfaceElevated : th.surfaceSubtle;
    D2D1_COLOR_F border = th.hairlineBorder;
    D2D1_COLOR_F dotColor = th.accentPrimary;
    switch (card.tone) {
      case PanelCard::Tone::INFO:
        fill = th.surfaceElevated;
        border = th.borderStrong;
        dotColor = th.accentPrimary;
        break;
      case PanelCard::Tone::WARNING:
        fill = th.warnCardBg;
        border = th.warnCardBorder;
        dotColor = th.statusWarning;
        break;
      case PanelCard::Tone::DANGER:
        fill = th.dangerCardBg;
        border = th.dangerCardBorder;
        dotColor = th.statusDanger;
        break;
      case PanelCard::Tone::DEFAULT:
      default:
        break;
    }
    fillAndStrokeRoundedRect(rt, rc, static_cast<float>(card.radius), fill, border, 1.0f);
    if (card.accentDot) {
      float dotSz = static_cast<float>(scalePx(6, dpi));
      float dotX = rc.left + static_cast<float>(scalePx(11, dpi));
      float dotY = rc.top + ((rc.bottom - rc.top) - dotSz) * 0.5f;
      fillCircle(rt, dotX, dotY, dotSz, dotColor);
    }
  };

  // --- Fixed Compact Header ---
  if (activeTab_ == 0) {
    int hy = scalePx(11, dpi);
    float dotSz = static_cast<float>(scalePx(8, dpi));
    fillCircle(rt, static_cast<float>(pad), static_cast<float>(hy + scalePx(6, dpi)), dotSz,
               isConnected_ ? th.statusSuccess : th.statusWarning);

    std::string hostTitle = cfg_.profileName.empty() ? cfg_.host : cfg_.profileName;
    std::wstring wHost = hostTitle.empty() ? L"控制面板" : utf8ToWide(hostTitle);
    const bool isStream = (cfg_.sessionProtocol == "DIRECT_STREAM");
    std::string protoBadge = isStream
        ? (streamCodecTag_.empty()
               ? (cfg_.preferHevc ? "HEVC" : "H.264")
               : (streamCodecTag_ == "H264" ? "H.264" : streamCodecTag_))
        : "RDP";
    std::wstring wProto = utf8ToWide(protoBadge);
    const bool showMicTag = (micState_ == stream::MicState::Streaming);
    const std::wstring wMicTag = L"麦克风开启";
    int badgeW = measureTextPxDWrite(wProto, fTag.Get()) + scalePx(14, dpi);
    int micTagW = showMicTag ? (measureTextPxDWrite(wMicTag, fTag.Get()) + scalePx(14, dpi)) : 0;
    int extraTagsW = badgeW + (showMicTag ? (scalePx(5, dpi) + micTagW) : 0);

    float tx = static_cast<float>(pad) + dotSz + static_cast<float>(scalePx(8, dpi));
    float maxTitleRight = static_cast<float>(panelW_ - pad - scalePx(56, dpi) - extraTagsW - scalePx(8, dpi));
    int titleMeasW = measureTextPxDWrite(wHost, fTitle.Get());
    float titleRight = min(maxTitleRight, tx + static_cast<float>(titleMeasW + scalePx(4, dpi)));
    drawTextD2D(rt, wHost,
                D2D1::RectF(tx, static_cast<float>(hy), max(tx + 20.0f, titleRight), static_cast<float>(hy + scalePx(20, dpi))),
                fTitle.Get(), th.textPrimary);

    float badgeX = max(tx + 20.0f, titleRight) + static_cast<float>(scalePx(6, dpi));
    float badgeY = static_cast<float>(hy + scalePx(1, dpi));
    D2D1_RECT_F badgeRc{badgeX, badgeY, badgeX + static_cast<float>(badgeW), badgeY + static_cast<float>(scalePx(18, dpi))};
    fillAndStrokeRoundedRect(rt, badgeRc, static_cast<float>(scalePx(6, dpi)), th.surfaceElevated, th.hairlineBorder, 1.0f);
    drawTextD2D(rt, wProto, badgeRc, fTagCentered.Get(), th.textSecondary);
    if (showMicTag) {
      float micX = badgeRc.right + static_cast<float>(scalePx(5, dpi));
      D2D1_RECT_F micRc{micX, badgeY, micX + static_cast<float>(micTagW), badgeY + static_cast<float>(scalePx(18, dpi))};
      fillAndStrokeRoundedRect(rt, micRc, static_cast<float>(scalePx(6, dpi)), th.surfaceElevated, th.hairlineBorder, 1.0f);
      drawTextD2D(rt, wMicTag, micRc, fTagCentered.Get(), th.statusWarning);
    }

    std::wstring subLine;
    D2D1_COLOR_F subColor = th.textSecondary;
    if (!statusNotice_.empty()) {
      subLine = utf8ToWide(statusNotice_);
      auto tone = hud_fmt::classifyStatusNoticeTone(statusNotice_, isAdaptingResolution_, isTempSuspended_);
      if (tone == hud_fmt::HudNoticeTone::Warning) {
        subColor = th.statusWarning;
      } else if (tone == hud_fmt::HudNoticeTone::Danger) {
        subColor = th.statusDanger;
      }
    } else {
      std::string modeTxt = telemetry_.modeLabel.empty() ? hud_fmt::resolveHudTransportModeLabel(cfg_, telemetry_) : telemetry_.modeLabel;
      char resBuf[32];
      std::snprintf(resBuf, sizeof(resBuf), "%d×%d", actualW_, actualH_);
      subLine = utf8ToWide(modeTxt + " · " + resBuf);
      if (isTempSuspended_) {
        subLine += L" · 拦截暂停";
        subColor = th.statusWarning;
      } else if (isAdaptingResolution_) {
        subColor = th.statusWarning;
      }
    }
    drawTextD2D(
        rt,
        subLine,
        D2D1::RectF(tx, static_cast<float>(hy + scalePx(21, dpi)),
                    static_cast<float>(panelW_ - pad - scalePx(56, dpi)), static_cast<float>(hy + scalePx(38, dpi))),
        fSub.Get(),
        subColor);
  }

  // Pixel-aligned hairline divider below fixed header
  {
    ComPtr<ID2D1SolidColorBrush> divBr;
    if (SUCCEEDED(rt->CreateSolidColorBrush(th.hairlineBorder, &divBr)) && divBr) {
      float hyLine = static_cast<float>(panelTitleDividerY_) + 0.5f;
      rt->DrawLine(D2D1::Point2F(0.0f, hyLine), D2D1::Point2F(static_cast<float>(panelW_), hyLine), divBr.Get(), 1.0f);
    }
  }

  auto drawHitItem = [&](size_t idx, float dy) {
    const auto& item = panelHits_[idx];
    bool hover = (static_cast<int>(idx) == hoverPanelIdx_);
    D2D1_RECT_F rc = rectToD2D(item.rc, dy);
    bool pushedHeroClip = false;
    if (item.horizontalScroll) {
      D2D1_RECT_F heroClip{
          static_cast<float>(heroViewportRc_.left),
          max(static_cast<float>(panelHeaderBottom_ + 1), static_cast<float>(heroViewportRc_.top) + dy),
          static_cast<float>(heroViewportRc_.right),
          min(static_cast<float>(panelFooterTop_), static_cast<float>(heroViewportRc_.bottom) + dy)};
      if (heroClip.bottom <= heroClip.top || heroClip.right <= heroClip.left) {
        return;
      }
      rt->PushAxisAlignedClip(heroClip, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
      pushedHeroClip = true;
      rc.left -= static_cast<float>(heroScrollX_);
      rc.right -= static_cast<float>(heroScrollX_);
    }

    switch (item.style) {
      case HitItem::Style::TEXT_BTN:
        if (hover) {
          fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), th.surfaceElevated, th.hairlineBorder, 1.0f);
        }
        drawTextD2D(rt, item.label, rc, fBodyCentered.Get(), hover ? th.textPrimary : th.textSecondary);
        break;
      case HitItem::Style::BACK_BTN:
        if (hover) {
          fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), th.surfaceElevated, th.hairlineBorder, 1.0f);
        }
        {
          ComPtr<ID2D1SolidColorBrush> cbr;
          if (SUCCEEDED(rt->CreateSolidColorBrush(hover ? th.textPrimary : th.textSecondary, &cbr)) && cbr) {
            float cx = rc.left + static_cast<float>(scalePx(12, dpi));
            float cy = (rc.top + rc.bottom) * 0.5f;
            float h = static_cast<float>(scalePx(4, dpi));
            rt->DrawLine({cx + h * 0.5f, cy - h}, {cx - h * 0.5f, cy}, cbr.Get(), 1.5f);
            rt->DrawLine({cx - h * 0.5f, cy}, {cx + h * 0.5f, cy + h}, cbr.Get(), 1.5f);
          }
          drawTextD2D(rt, L"返回",
                      D2D1::RectF(rc.left + static_cast<float>(scalePx(20, dpi)), rc.top, rc.right, rc.bottom),
                      fBody.Get(), hover ? th.textPrimary : th.textSecondary);
        }
        break;
      case HitItem::Style::HERO_TILE: {
        const bool isDraggingThis = reorderingHeroTile_ && !heroPressedTileKey_.empty() &&
                                    item.tileKey == heroPressedTileKey_;
        if (isDraggingThis) {
          rc.left += static_cast<float>(heroReorderOffsetX_);
          rc.right += static_cast<float>(heroReorderOffsetX_);
        }
        D2D1_COLOR_F bg = th.surfaceSubtle;
        D2D1_COLOR_F bd = th.hairlineBorder;
        D2D1_COLOR_F fg = th.textSecondary;
        if (item.danger) {
          bg = hover ? th.dangerBtnHoverBg : th.dangerBtnBg;
          bd = isDraggingThis ? rgba(59, 130, 246, 1.0f) : th.dangerCardBorder;
          fg = th.statusDanger;
        } else if (item.selected) {
          bg = hover ? th.selectedTileHoverBg : th.accentPrimary;
          bd = isDraggingThis ? rgba(59, 130, 246, 1.0f) : th.accentPrimary;
          fg = th.accentOnPrimary;
        } else if (isDraggingThis) {
          bg = th.surfaceElevated;
          bd = rgba(59, 130, 246, 1.0f);
          fg = th.textPrimary;
        } else if (hover) {
          bg = th.surfaceElevated;
          bd = th.borderStrong;
          fg = th.textPrimary;
        }
        if (isDraggingThis) {
          D2D1_RECT_F shadowRc{rc.left, rc.top + static_cast<float>(scalePx(2, dpi)),
                               rc.right, rc.bottom + static_cast<float>(scalePx(2, dpi))};
          fillAndStrokeRoundedRect(rt, shadowRc, static_cast<float>(scalePx(11, dpi)),
                                   rgba(0, 0, 0, lightTheme_ ? 0.16f : 0.36f), rgba(0, 0, 0, 0.0f), 0.0f);
        }
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(11, dpi)), bg, bd,
                                 isDraggingThis ? 1.8f : 1.0f);
        float iconSz = static_cast<float>(scalePx(20, dpi));
        float gap = static_cast<float>(scalePx(3, dpi));
        float lblH = static_cast<float>(scalePx(14, dpi));
        float totalH = iconSz + gap + lblH;
        float blockTop = (rc.top + rc.bottom - totalH) * 0.5f;
        float iconCx = (rc.left + rc.right) * 0.5f;
        float iconCy = blockTop + iconSz * 0.5f;
        drawHeroIcon(rt, item.arg2, iconCx, iconCy, iconSz, fg);
        D2D1_RECT_F lblRc{rc.left + static_cast<float>(scalePx(4, dpi)), blockTop + iconSz + gap,
                          rc.right - static_cast<float>(scalePx(4, dpi)), blockTop + totalH};
        drawTextD2D(rt, item.label, lblRc, fTagCentered.Get(), fg);
        if (pushedHeroClip) {
          rt->PopAxisAlignedClip();
          pushedHeroClip = false;
        }
        break;
      }
      case HitItem::Style::NAV_ROW: {
        if (hover) {
          fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), th.rowHoverBg, rgba(0, 0, 0, 0.0f), 0.0f);
        }
        float chevCx = rc.right - static_cast<float>(scalePx(8, dpi));
        float chevCy = (rc.top + rc.bottom) * 0.5f;
        drawChevron(rt, chevCx, chevCy, static_cast<float>(scalePx(10, dpi)), item.selected, th.textMuted);

        float valRight = chevCx - static_cast<float>(scalePx(10, dpi));
        float titleLeft = rc.left + static_cast<float>(scalePx(2, dpi));
        if (item.iconId != kIconNone) {
          float iconSz = static_cast<float>(scalePx(15, dpi));
          float iconCx = titleLeft + iconSz * 0.5f;
          float iconCy = (rc.top + rc.bottom) * 0.5f;
          drawHeroIcon(rt, item.iconId, iconCx, iconCy, iconSz, hover ? th.textPrimary : th.textSecondary);
          titleLeft += iconSz + static_cast<float>(scalePx(8, dpi));
        }
        float titleRight = item.subLabel.empty()
                               ? valRight
                               : (rc.left + (rc.right - rc.left) * 0.42f);
        drawTextD2D(rt, item.label,
                    D2D1::RectF(titleLeft, rc.top, titleRight, rc.bottom),
                    fBody.Get(), th.textPrimary);
        if (!item.subLabel.empty()) {
          drawTextD2D(rt, item.subLabel,
                      D2D1::RectF(titleRight + static_cast<float>(scalePx(6, dpi)), rc.top, valRight, rc.bottom),
                      fSubRight.Get(), hover ? th.textPrimary : th.textSecondary);
        }
        break;
      }
      case HitItem::Style::SEG_ITEM: {
        D2D1_COLOR_F fill = item.selected ? th.accentPrimary : (hover ? th.segHoverBg : rgba(0, 0, 0, 0.0f));
        D2D1_COLOR_F fg = item.selected ? th.accentOnPrimary : (hover ? th.textPrimary : th.textSecondary);
        D2D1_COLOR_F border = item.selected ? th.accentPrimary : rgba(0, 0, 0, 0.0f);
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(7, dpi)), fill, border, 1.0f);
        drawTextD2D(rt, item.label, rc, item.selected ? fSecCentered.Get() : fBodyCentered.Get(), fg);
        break;
      }
      case HitItem::Style::SLIDER: {
        float thumbD = static_cast<float>(scalePx(14, dpi));
        float thumbR = thumbD * 0.5f;
        float trackH = static_cast<float>(scalePx(4, dpi));
        float midY = (rc.top + rc.bottom) * 0.5f;
        float trackL = rc.left + thumbR;
        float trackR = rc.right - thumbR;
        float span = max(1.0f, trackR - trackL);
        float frac = 0.0f;
        if (item.action == HitItem::Action::SET_STREAM_BITRATE_SLIDER) {
          frac = hud_fmt::bitrateMbpsToSliderFrac(item.arg1);
        } else if (item.action == HitItem::Action::SET_AUDIO_VOLUME_SLIDER) {
          frac = std::clamp(static_cast<float>(item.arg1) / 100.0f, 0.0f, 1.0f);
        } else {
          int minVal = 1;
          int maxVal = max(minVal + 1, item.arg2);
          frac = std::clamp(
              static_cast<float>(item.arg1 - minVal) / static_cast<float>(maxVal - minVal),
              0.0f, 1.0f);
        }
        float thumbX = trackL + frac * span;
        D2D1_COLOR_F activeCol = item.enabled ? th.accentPrimary : th.textMuted;
        D2D1_COLOR_F thumbCol = item.enabled
            ? ((hover || draggingSlider_) ? th.accentPrimaryHover : th.accentPrimary)
            : th.textMuted;

        D2D1_RECT_F bgTrack{trackL, midY - trackH * 0.5f, trackR, midY + trackH * 0.5f};
        fillAndStrokeRoundedRect(rt, bgTrack, trackH * 0.5f, th.appBackground, th.hairlineBorder, 1.0f);
        if (thumbX > trackL + 1.0f) {
          D2D1_RECT_F fgTrack{trackL, midY - trackH * 0.5f, thumbX, midY + trackH * 0.5f};
          fillAndStrokeRoundedRect(rt, fgTrack, trackH * 0.5f, activeCol, rgba(0, 0, 0, 0.0f), 0.0f);
        }
        fillCircle(rt, thumbX - thumbR, midY - thumbR, thumbD, thumbCol);
        break;
      }
      case HitItem::Style::TAB: {
        D2D1_COLOR_F fill = item.selected ? th.surfaceElevated : (hover ? th.tabHoverBg : rgba(0, 0, 0, 0.0f));
        D2D1_COLOR_F border = item.selected ? th.borderStrong : rgba(0, 0, 0, 0.0f);
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(7, dpi)), fill, border, 1.0f);
        drawTextD2D(rt, item.label, rc, item.selected ? fSecCentered.Get() : fBodyCentered.Get(),
                    item.selected ? th.textPrimary : th.textSecondary);
        break;
      }
      case HitItem::Style::ACTION_CHIP: {
        D2D1_COLOR_F fill = item.enabled ? (hover ? th.chipHoverBg : th.surfaceElevated) : th.surfaceSubtle;
        D2D1_COLOR_F bd = item.enabled ? (hover ? th.textSecondary : th.hairlineBorder) : th.hairlineBorder;
        D2D1_COLOR_F fg = item.enabled ? th.textPrimary : th.textMuted;
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), fill, bd, 1.0f);
        drawTextD2D(rt, item.label, rc, fTagCentered.Get(), fg);
        break;
      }
      case HitItem::Style::DANGER_BTN: {
        D2D1_COLOR_F fill = hover ? th.dangerBtnHoverBg : th.dangerBtnBg;
        D2D1_COLOR_F bd = th.dangerCardBorder;
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(10, dpi)), fill, bd, 1.0f);
        drawTextD2D(rt, item.label, rc, fSecCentered.Get(), th.statusDanger);
        break;
      }
      case HitItem::Style::PRIMARY_BTN: {
        D2D1_COLOR_F bg = item.enabled ? (hover ? th.accentPrimaryHover : th.accentPrimary) : th.surfaceElevated;
        D2D1_COLOR_F bd = item.enabled ? th.accentPrimary : th.hairlineBorder;
        D2D1_COLOR_F fg = item.enabled ? th.accentOnPrimary : th.textMuted;
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(10, dpi)), bg, bd, 1.0f);
        drawTextD2D(rt, item.label, rc, fSecCentered.Get(), fg);
        break;
      }
      case HitItem::Style::RELAY_POOL_CHIP: {
        D2D1_COLOR_F bg = item.selected ? th.surfaceElevated : (hover ? th.surfaceElevated : th.appBackground);
        D2D1_COLOR_F bd = item.selected ? th.accentPrimary : (hover ? th.borderStrong : th.hairlineBorder);
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(9, dpi)), bg, bd, 1.0f);
        std::wstring prefix = item.selected ? L"✓" : L"+";
        float px = rc.left + static_cast<float>(scalePx(9, dpi));
        float pw = static_cast<float>(scalePx(12, dpi));
        drawTextD2D(rt, prefix, D2D1::RectF(px, rc.top, px + pw, rc.bottom),
                    item.selected ? fChipBoldCentered.Get() : fChipCentered.Get(),
                    item.selected ? th.statusSuccess : th.textMuted);
        D2D1_RECT_F txtRc{px + pw + static_cast<float>(scalePx(4, dpi)), rc.top,
                          rc.right - static_cast<float>(scalePx(9, dpi)), rc.bottom};
        drawTextD2D(rt, item.label, txtRc, item.selected ? fChipBold.Get() : fChip.Get(),
                    item.selected ? th.textPrimary : th.textSecondary);
        break;
      }
      case HitItem::Style::CHIP: {
        D2D1_COLOR_F bg = item.selected ? th.accentPrimary : (hover ? th.surfaceElevated : th.appBackground);
        D2D1_COLOR_F fg = item.selected ? th.accentOnPrimary : (hover ? th.textPrimary : th.textSecondary);
        D2D1_COLOR_F bd = item.selected ? th.accentPrimary : (hover ? th.borderStrong : th.hairlineBorder);
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), bg, bd, 1.0f);
        drawTextD2D(rt, item.label, rc, item.selected ? fChipBoldCentered.Get() : fChipCentered.Get(), fg);
        break;
      }
      case HitItem::Style::ROUTE_CHIP: {
        D2D1_COLOR_F bg = hover ? th.routeHoverBg : th.surfaceSubtle;
        D2D1_COLOR_F bd = hover ? th.borderStrong : th.hairlineBorder;
        fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), bg, bd, 1.0f);
        float dSz = static_cast<float>(scalePx(6, dpi));
        float dX = rc.left + static_cast<float>(scalePx(9, dpi));
        float dY = rc.top + ((rc.bottom - rc.top) - dSz) * 0.5f;
        fillCircle(rt, dX, dY, dSz, th.textMuted);
        float rightPad = static_cast<float>(scalePx(9, dpi));
        int rightW = measureTextPxDWrite(item.subLabel, fTag.Get());
        float metLeft = max(dX + dSz + static_cast<float>(scalePx(12, dpi)),
                            rc.right - rightPad - static_cast<float>(rightW) - static_cast<float>(scalePx(4, dpi)));
        D2D1_RECT_F tRc{dX + dSz + static_cast<float>(scalePx(6, dpi)), rc.top,
                        metLeft - static_cast<float>(scalePx(6, dpi)), rc.bottom};
        drawTextD2D(rt, item.label, tRc, fTag.Get(), hover ? th.textPrimary : th.textSecondary);
        D2D1_RECT_F mRc{metLeft, rc.top, rc.right - rightPad, rc.bottom};
        drawTextD2D(rt, item.subLabel, mRc, fTagRight.Get(), hover ? th.textPrimary : th.textMuted);
        break;
      }
      case HitItem::Style::SWITCH_ROW: {
        if (hover && item.enabled) {
          fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), th.rowHoverBg, rgba(0, 0, 0, 0.0f), 0.0f);
        }
        float swW = static_cast<float>(scalePx(40, dpi));
        float swH = static_cast<float>(scalePx(22, dpi));
        float swX = rc.right - swW - static_cast<float>(scalePx(2, dpi));
        float swY = rc.top + ((rc.bottom - rc.top) - swH) * 0.5f;
        float textRight = swX - static_cast<float>(scalePx(12, dpi));

        drawTextD2D(rt, item.label,
                    D2D1::RectF(rc.left + static_cast<float>(scalePx(2, dpi)), rc.top + static_cast<float>(scalePx(4, dpi)),
                                textRight, rc.top + static_cast<float>(scalePx(24, dpi))),
                    fBody.Get(), item.enabled ? th.textPrimary : th.textMuted);
        if (!item.subLabel.empty()) {
          bool tallSub = item.wrapSubLabel || (rc.bottom - rc.top) > static_cast<float>(scalePx(54, dpi));
          drawTextD2D(rt, item.subLabel,
                      D2D1::RectF(rc.left + static_cast<float>(scalePx(2, dpi)), rc.top + static_cast<float>(scalePx(24, dpi)),
                                  textRight, rc.bottom - static_cast<float>(scalePx(3, dpi))),
                      tallSub ? fSubWrap.Get() : fSub.Get(), th.textMuted);
        }
        D2D1_COLOR_F trBg = item.enabled ? (item.selected ? th.accentPrimary : th.appBackground) : th.surfaceElevated;
        D2D1_COLOR_F trBd = item.enabled ? (item.selected ? th.accentPrimary : th.borderStrong) : th.hairlineBorder;
        fillAndStrokeRoundedRect(rt, D2D1::RectF(swX, swY, swX + swW, swY + swH), swH * 0.5f, trBg, trBd, 1.0f);

        float thumbD = static_cast<float>(scalePx(14, dpi));
        float thumbY = swY + (swH - thumbD) * 0.5f;
        float thumbX = item.selected ? (swX + swW - thumbD - static_cast<float>(scalePx(4, dpi))) : (swX + static_cast<float>(scalePx(4, dpi)));
        D2D1_COLOR_F thumbColor = item.enabled ? (item.selected ? th.accentOnPrimary : th.textSecondary) : th.textMuted;
        fillCircle(rt, thumbX, thumbY, thumbD, thumbColor);
        break;
      }
    }
  };

  // --- Scrollable Content Region ---
  {
    rt->PushAxisAlignedClip(
        D2D1::RectF(0.0f, static_cast<float>(panelHeaderBottom_ + 1),
                    static_cast<float>(panelW_), static_cast<float>(panelFooterTop_)),
        D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
    float dy = static_cast<float>(-panelScrollY_);

    for (const auto& card : panelCards_) {
      if (card.scrollable) {
        drawPanelCard(card, dy);
      }
    }

    for (const auto& tr : panelSegTracks_) {
      fillAndStrokeRoundedRect(
          rt,
          rectToD2D(tr, dy),
          static_cast<float>(scalePx(9, dpi)),
          th.appBackground,
          th.hairlineBorder,
          1.0f);
    }

    if (!panelDividers_.empty()) {
      ComPtr<ID2D1SolidColorBrush> dBr;
      if (SUCCEEDED(rt->CreateSolidColorBrush(th.hairlineBorder, &dBr)) && dBr) {
        for (const auto& dv : panelDividers_) {
          float ly = std::floor(static_cast<float>(dv.y) + dy) + 0.5f;
          rt->DrawLine(D2D1::Point2F(static_cast<float>(dv.x1), ly),
                       D2D1::Point2F(static_cast<float>(dv.x2), ly), dBr.Get(), 1.0f);
        }
      }
    }

    for (const auto& pt : panelTexts_) {
      if (!pt.scrollable) continue;
      D2D1_RECT_F tr = rectToD2D(pt.rc, dy);
      if (pt.fontRole == 6) {
        float dotSz = static_cast<float>(scalePx(7, dpi));
        fillCircle(rt, tr.left - static_cast<float>(scalePx(14, dpi)), tr.top + ((tr.bottom - tr.top) - dotSz) * 0.5f,
                   dotSz, th.statusSuccess);
      }
      drawTextD2D(rt, pt.text, tr, roleFont(pt.fontRole, pt.alignRight, pt.alignCenter, pt.wrapText), roleColor(pt.colorRole));
    }

    for (const auto& sr : panelStaticRoutes_) {
      D2D1_RECT_F rc = rectToD2D(sr.rc, dy);
      D2D1_COLOR_F bg = sr.active ? th.routeActiveBg : th.surfaceSubtle;
      D2D1_COLOR_F bd = sr.active ? th.routeActiveBorder : th.hairlineBorder;
      fillAndStrokeRoundedRect(rt, rc, static_cast<float>(scalePx(8, dpi)), bg, bd, 1.0f);

      float dSz = static_cast<float>(scalePx(6, dpi));
      float dX = rc.left + static_cast<float>(scalePx(9, dpi));
      float dY = rc.top + ((rc.bottom - rc.top) - dSz) * 0.5f;
      fillCircle(rt, dX, dY, dSz, sr.active ? th.statusSuccess : (sr.reachable ? th.textMuted : th.statusDanger));

      std::wstring rightTxt = sr.metrics + (sr.active ? L"  当前" : L"");
      float rightPad = static_cast<float>(scalePx(9, dpi));
      int rightW = measureTextPxDWrite(rightTxt, fTag.Get());
      float metLeft = max(dX + dSz + static_cast<float>(scalePx(12, dpi)),
                          rc.right - rightPad - static_cast<float>(rightW) - static_cast<float>(scalePx(4, dpi)));
      D2D1_RECT_F tRc{dX + dSz + static_cast<float>(scalePx(6, dpi)), rc.top,
                      metLeft - static_cast<float>(scalePx(6, dpi)), rc.bottom};
      drawTextD2D(rt, sr.title, tRc, fTag.Get(), sr.active ? th.textPrimary : th.textMuted);
      D2D1_RECT_F mRc{metLeft, rc.top, rc.right - rightPad, rc.bottom};
      drawTextD2D(rt, rightTxt, mRc, fTagRight.Get(), sr.active ? th.statusSuccess : th.textMuted);
    }

    int draggingHeroIdx = -1;
    for (size_t i = 0; i < panelHits_.size(); ++i) {
      if (!panelHits_[i].scrollable) continue;
      if (reorderingHeroTile_ && panelHits_[i].style == HitItem::Style::HERO_TILE &&
          !heroPressedTileKey_.empty() && panelHits_[i].tileKey == heroPressedTileKey_) {
        draggingHeroIdx = static_cast<int>(i);
        continue;
      }
      drawHitItem(i, dy);
    }
    if (draggingHeroIdx >= 0) {
      drawHitItem(static_cast<size_t>(draggingHeroIdx), dy);
    }
    if (activeTab_ == 0 && heroMaxScrollX_ > 0) {
      float vpW = static_cast<float>(max(1L, heroViewportRc_.right - heroViewportRc_.left));
      float totalW = vpW + static_cast<float>(heroMaxScrollX_);
      float indW = static_cast<float>(scalePx(44, dpi));
      float indH = static_cast<float>(scalePx(2, dpi));
      float indX = static_cast<float>(heroViewportRc_.left) + (vpW - indW) * 0.5f;
      float indY = static_cast<float>(heroViewportRc_.bottom) + dy + static_cast<float>(scalePx(5, dpi));
      fillAndStrokeRoundedRect(
          rt,
          D2D1::RectF(indX, indY, indX + indW, indY + indH),
          indH * 0.5f,
          th.hairlineBorder,
          rgba(0, 0, 0, 0.0f),
          0.0f);
      float thumbW = max(static_cast<float>(scalePx(14, dpi)), indW * (vpW / totalW));
      float frac = static_cast<float>(heroScrollX_) / static_cast<float>(max(1, heroMaxScrollX_));
      float thumbX = indX + (indW - thumbW) * frac;
      fillAndStrokeRoundedRect(
          rt,
          D2D1::RectF(thumbX, indY, thumbX + thumbW, indY + indH),
          indH * 0.5f,
          th.textMuted,
          rgba(0, 0, 0, 0.0f),
          0.0f);
    }
    rt->PopAxisAlignedClip();

    int viewportH = max(1, panelFooterTop_ - panelHeaderBottom_);
    int scrollableSpan = max(0, panelContentH_ - panelHeaderBottom_ - viewportH);
    if (scrollableSpan > 0) {
      int totalSpan = max(1, panelContentH_ - panelHeaderBottom_);
      float trackX = static_cast<float>(panelW_ - scalePx(6, dpi));
      float thumbH = max(static_cast<float>(scalePx(24, dpi)),
                         static_cast<float>(viewportH) * (static_cast<float>(viewportH) / static_cast<float>(totalSpan)));
      float maxThumbTravel = max(1.0f, static_cast<float>(viewportH) - thumbH - static_cast<float>(scalePx(8, dpi)));
      float thumbY = static_cast<float>(panelHeaderBottom_ + scalePx(4, dpi)) +
                     maxThumbTravel * (static_cast<float>(panelScrollY_) / static_cast<float>(scrollableSpan));
      fillAndStrokeRoundedRect(rt, D2D1::RectF(trackX, thumbY, trackX + static_cast<float>(scalePx(3, dpi)), thumbY + thumbH),
                               2.0f, th.borderStrong, rgba(0, 0, 0, 0.0f), 0.0f);
    }
  }

  for (const auto& card : panelCards_) {
    if (!card.scrollable) {
      drawPanelCard(card, 0.0f);
    }
  }

  for (const auto& pt : panelTexts_) {
    if (!pt.scrollable) {
      D2D1_RECT_F tr = rectToD2D(pt.rc, 0.0f);
      drawTextD2D(rt, pt.text, tr, roleFont(pt.fontRole, pt.alignRight, pt.alignCenter, pt.wrapText), roleColor(pt.colorRole));
    }
  }

  for (size_t i = 0; i < panelHits_.size(); ++i) {
    if (!panelHits_[i].scrollable) {
      drawHitItem(i, 0.0f);
    }
  }

  surface.commit(
      panelHwnd_,
      winX - padPx,
      winY - padPx,
      panelAnimActive_ ? panelAnimAlpha_ : 1.0f);
}

int HudOverlay::hitTestPanel(POINT pt) const {
  for (size_t i = 0; i < panelHits_.size(); ++i) {
    if (!panelHits_[i].scrollable && PtInRect(&panelHits_[i].rc, pt)) {
      return static_cast<int>(i);
    }
  }
  if (pt.y > panelHeaderBottom_ && pt.y < panelFooterTop_) {
    POINT scrolled{pt.x, pt.y + panelScrollY_};
    for (size_t i = 0; i < panelHits_.size(); ++i) {
      const auto& item = panelHits_[i];
      if (!item.scrollable) continue;
      if (item.horizontalScroll) {
        if (pt.x < heroViewportRc_.left || pt.x >= heroViewportRc_.right) continue;
        POINT hPt{pt.x + heroScrollX_, scrolled.y};
        if (PtInRect(&item.rc, hPt)) return static_cast<int>(i);
      } else if (PtInRect(&item.rc, scrolled)) {
        return static_cast<int>(i);
      }
    }
  }
  return -1;
}

bool HudOverlay::isPointInHeroRow(POINT pt) const {
  if (activeTab_ != 0 || heroMaxScrollX_ <= 0) return false;
  if (pt.y <= panelHeaderBottom_ || pt.y >= panelFooterTop_) return false;
  POINT scrolled{pt.x, pt.y + panelScrollY_};
  return PtInRect(&heroViewportRc_, scrolled) != FALSE;
}

bool HudOverlay::isPointInHeroArea(POINT pt) const {
  if (activeTab_ != 0) return false;
  if (pt.y <= panelHeaderBottom_ || pt.y >= panelFooterTop_) return false;
  POINT scrolled{pt.x, pt.y + panelScrollY_};
  return PtInRect(&heroViewportRc_, scrolled) != FALSE;
}

std::string HudOverlay::hitTestHeroTileKey(POINT pt) const {
  const int idx = hitTestPanel(pt);
  if (idx < 0 || static_cast<size_t>(idx) >= panelHits_.size()) return {};
  const auto& item = panelHits_[static_cast<size_t>(idx)];
  if (item.style != HitItem::Style::HERO_TILE) return {};
  return item.tileKey;
}

void HudOverlay::updateHeroTileReorder(int clientX) {
  if (!reorderingHeroTile_ || heroPressedTileKey_.empty()) return;
  heroLastClientX_ = clientX;
  heroReorderOffsetX_ = clientX - heroReorderAnchorX_;

  std::vector<std::string> visibleKeys;
  visibleKeys.reserve(static_cast<size_t>(max(0, heroTileCount_)));
  int curIdx = -1;
  for (const auto& item : panelHits_) {
    if (item.style == HitItem::Style::HERO_TILE && !item.tileKey.empty()) {
      if (item.tileKey == heroPressedTileKey_) {
        curIdx = static_cast<int>(visibleKeys.size());
      }
      visibleKeys.push_back(item.tileKey);
    }
  }
  const int targetIdx = hud_fmt::computeHeroTileSwapTargetIndex(
      curIdx, heroTileWidthPx_, heroTileGapPx_, heroReorderOffsetX_, static_cast<int>(visibleKeys.size()));
  if (curIdx >= 0 && targetIdx != curIdx && targetIdx >= 0 &&
      static_cast<size_t>(targetIdx) < visibleKeys.size()) {
    const std::string targetKey = visibleKeys[static_cast<size_t>(targetIdx)];
    heroTileOrder_ = hud_fmt::reorderHeroFullOrderByVisibleSwap(heroTileOrder_, heroPressedTileKey_, targetKey);
    heroReorderAnchorX_ += (targetIdx - curIdx) * (heroTileWidthPx_ + heroTileGapPx_);
    heroReorderOffsetX_ = clientX - heroReorderAnchorX_;
    rebuildPanelLayout(currentDpi());
  }
  repositionPanel();
}

void HudOverlay::finishHeroTileReorder() {
  if (panelHwnd_) {
    KillTimer(panelHwnd_, kTimerHeroLongPress);
    KillTimer(panelHwnd_, kTimerHeroAutoScroll);
  }
  const bool wasReordering = reorderingHeroTile_;
  const bool changed = wasReordering && (heroTileOrder_ != heroReorderStartOrder_);
  draggingHeroRow_ = false;
  heroDragged_ = false;
  reorderingHeroTile_ = false;
  heroPressedTileKey_.clear();
  heroReorderOffsetX_ = 0;
  heroReorderStartOrder_.clear();
  if (changed) {
    saveHudHeroTileOrderRaw(hud_fmt::formatHeroTileOrder(heroTileOrder_));
  }
  if (wasReordering) {
    rebuildPanelLayout(currentDpi());
    repositionPanel();
  }
}

void HudOverlay::cancelHeroTileReorder(bool restoreOrder) {
  if (panelHwnd_) {
    KillTimer(panelHwnd_, kTimerHeroLongPress);
    KillTimer(panelHwnd_, kTimerHeroAutoScroll);
  }
  const bool wasReordering = reorderingHeroTile_;
  if (wasReordering && restoreOrder && !heroReorderStartOrder_.empty()) {
    heroTileOrder_ = heroReorderStartOrder_;
  }
  draggingHeroRow_ = false;
  heroDragged_ = false;
  reorderingHeroTile_ = false;
  heroPressedTileKey_.clear();
  heroReorderOffsetX_ = 0;
  heroReorderStartOrder_.clear();
  if (wasReordering && panelHwnd_) {
    rebuildPanelLayout(currentDpi());
    repositionPanel();
  }
}

void HudOverlay::scrollHeroRowBy(int deltaX) {
  if (heroMaxScrollX_ <= 0 || deltaX == 0) return;
  const int next = std::clamp(heroScrollX_ + deltaX, 0, heroMaxScrollX_);
  if (next != heroScrollX_) {
    heroScrollX_ = next;
    hoverPanelIdx_ = -1;
    repositionPanel();
  }
}

void HudOverlay::handlePanelClick(POINT pt) {
  int idx = hitTestPanel(pt);
  if (idx < 0) return;
  const HitItem item = panelHits_[static_cast<size_t>(idx)];
  if (!item.enabled) return;

  switch (item.action) {
    case HitItem::Action::CLOSE_PANEL:
      closePanelAnimated();
      return;
    case HitItem::Action::SELECT_TAB:
    case HitItem::Action::NAV_PAGE:
      if (activeTab_ != item.arg1) {
        activeTab_ = std::clamp(item.arg1, 0, kMaxHudTab);
        panelScrollY_ = 0;
        heroScrollX_ = 0;
        hoverPanelIdx_ = -1;
        draggingSlider_ = false;
        dragSliderIdx_ = -1;
        cancelHeroTileReorder(true);
        expandResPicker_ = false;
        expandScalePicker_ = false;
        expandLinuxScaleModePicker_ = false;
        expandProtocolConfig_ = false;
        rebuildPanelLayout(currentDpi());
        repositionPanel();
      }
      return;
    case HitItem::Action::TOGGLE_RES_PICKER:
      expandResPicker_ = !expandResPicker_;
      if (expandResPicker_) {
        expandScalePicker_ = false;
        expandLinuxScaleModePicker_ = false;
      }
      hoverPanelIdx_ = -1;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::TOGGLE_SCALE_PICKER:
      expandScalePicker_ = !expandScalePicker_;
      if (expandScalePicker_) {
        expandResPicker_ = false;
        expandLinuxScaleModePicker_ = false;
      }
      hoverPanelIdx_ = -1;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::TOGGLE_LINUX_SCALE_MODE_PICKER:
      expandLinuxScaleModePicker_ = !expandLinuxScaleModePicker_;
      if (expandLinuxScaleModePicker_) {
        expandResPicker_ = false;
        expandScalePicker_ = false;
      }
      hoverPanelIdx_ = -1;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::SEND_CAD:
      closePanelAnimated();
      if (callbacks_.onSendCtrlAltDel) callbacks_.onSendCtrlAltDel();
      return;
    case HitItem::Action::SEND_WIN:
      closePanelAnimated();
      if (callbacks_.onSendWinKey) callbacks_.onSendWinKey();
      return;
    case HitItem::Action::SEND_MAC_CMD_TAB:
      closePanelAnimated();
      if (callbacks_.onSendMacCmdTab) callbacks_.onSendMacCmdTab();
      return;
    case HitItem::Action::SEND_MAC_SPOTLIGHT:
      closePanelAnimated();
      if (callbacks_.onSendMacSpotlight) callbacks_.onSendMacSpotlight();
      return;
    case HitItem::Action::SEND_SPECIAL_ACTION:
      if (callbacks_.onSendSpecialAction) callbacks_.onSendSpecialAction(static_cast<uint8_t>(item.arg1));
      return;
    case HitItem::Action::TOGGLE_ANDROID_KEEP_UNLOCKED:
      androidKeepUnlocked_ = !androidKeepUnlocked_;
      cfg_.androidKeepUnlocked = androidKeepUnlocked_;
      if (callbacks_.onSendSpecialAction) {
        callbacks_.onSendSpecialAction(
            androidKeepUnlocked_ ? stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON
                                 : stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF);
      }
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::TOGGLE_ANDROID_DIM_SCREEN:
      androidDimScreen_ = !androidDimScreen_;
      cfg_.androidDimScreen = androidDimScreen_;
      if (callbacks_.onSendSpecialAction) {
        callbacks_.onSendSpecialAction(
            androidDimScreen_ ? stream::SPECIAL_ANDROID_DIM_SCREEN_ON
                              : stream::SPECIAL_ANDROID_DIM_SCREEN_OFF);
      }
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::TOGGLE_ANDROID_BOTTOM_NAV:
      androidBottomNav_ = !androidBottomNav_;
      cfg_.androidBottomNav = androidBottomNav_;
      // Flip switch state immediately before window resize / swapchain repaint.
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      if (callbacks_.onToggleAndroidBottomNav) {
        callbacks_.onToggleAndroidBottomNav(androidBottomNav_);
      }
      syncBottomNavSurface(true);
      return;
    case HitItem::Action::TOGGLE_FULLSCREEN:
      closePanel();
      if (callbacks_.onToggleFullscreen) callbacks_.onToggleFullscreen();
      return;
    case HitItem::Action::TOGGLE_VIEW_ONLY:
      isViewOnly_ = !isViewOnly_;
      if (callbacks_.onToggleViewOnly) callbacks_.onToggleViewOnly();
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::TOGGLE_FLOATING:
      if (callbacks_.onToggleFloating) callbacks_.onToggleFloating();
      return;
    case HitItem::Action::TOGGLE_ORIENTATION:
      closePanel();
      if (callbacks_.onToggleOrientation) callbacks_.onToggleOrientation();
      return;
    case HitItem::Action::SYNC_CLIPBOARD:
      closePanel();
      if (callbacks_.onSyncClipboard) callbacks_.onSyncClipboard();
      return;
    case HitItem::Action::RECONNECT_SESSION:
      closePanel();
      if (callbacks_.onReconnectSession) callbacks_.onReconnectSession();
      return;
    case HitItem::Action::DISCONNECT:
      closePanel();
      if (callbacks_.onDisconnect) callbacks_.onDisconnect();
      return;
    case HitItem::Action::SET_RES:
      cfg_.width = item.arg1;
      cfg_.height = item.arg2;
      expandResPicker_ = false;
      if (callbacks_.onApplyDisplay) callbacks_.onApplyDisplay(cfg_.width, cfg_.height, cfg_.scalePercent);
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::SET_ANDROID_RES:
      cfg_.androidResolutionMode = item.str1;
      cfg_.width = item.arg1;
      cfg_.height = item.arg2;
      expandResPicker_ = false;
      if (callbacks_.onApplyAndroidResolution) callbacks_.onApplyAndroidResolution(cfg_.androidResolutionMode);
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::SET_SCALE:
      cfg_.scalePercent = item.arg1;
      expandScalePicker_ = false;
      if (callbacks_.onApplyDisplay) callbacks_.onApplyDisplay(cfg_.width, cfg_.height, cfg_.scalePercent);
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::SET_LINUX_SCALE_MODE:
      cfg_.linuxScaleMode = stream::normalizeLinuxScaleMode(item.str1);
      expandLinuxScaleModePicker_ = false;
      if (callbacks_.onApplyLinuxScaleMode) callbacks_.onApplyLinuxScaleMode(cfg_.linuxScaleMode);
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::SELECT_DISPLAY:
      if (!item.str1.empty()) {
        cfg_.selectedDisplayId = item.str1;
        displayList_.activeDisplayId = item.str1;
        expandResPicker_ = false;
        expandScalePicker_ = false;
        expandLinuxScaleModePicker_ = false;
        if (callbacks_.onSelectDisplay) callbacks_.onSelectDisplay(item.str1);
        rebuildLayouts(currentDpi());
        reposition();
      }
      return;
    case HitItem::Action::SET_PHYS_RES: {
      if (!item.str1.empty()) {
        auto curOv = cfg_.overrideForDisplay(item.str1);
        const bool follow = (item.arg1 < 0 || item.arg2 < 0);
        cfg_.setDisplayOverride(item.str1, follow ? 0 : item.arg1, follow ? 0 : item.arg2, curOv.scalePercent, follow);
        expandResPicker_ = false;
        if (callbacks_.onApplyPhysicalDisplay) {
          callbacks_.onApplyPhysicalDisplay(item.str1, follow ? -1 : item.arg1, follow ? -1 : item.arg2, curOv.scalePercent);
        }
        rebuildLayouts(currentDpi());
        reposition();
      }
      return;
    }
    case HitItem::Action::SET_PHYS_SCALE: {
      if (!item.str1.empty()) {
        auto curOv = cfg_.overrideForDisplay(item.str1);
        cfg_.setDisplayOverride(item.str1, curOv.width, curOv.height, item.arg1, curOv.followWindow);
        expandScalePicker_ = false;
        if (callbacks_.onApplyPhysicalDisplay) {
          callbacks_.onApplyPhysicalDisplay(
              item.str1,
              curOv.followWindow ? -1 : curOv.width,
              curOv.followWindow ? -1 : curOv.height,
              item.arg1);
        }
        rebuildLayouts(currentDpi());
        reposition();
      }
      return;
    }
    case HitItem::Action::SET_STREAM_FPS:
      cfg_.streamFps = item.arg1;
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::SET_STREAM_BITRATE:
      cfg_.targetBitrateMbps = item.arg1;
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::SET_STREAM_BITRATE_SLIDER:
      cfg_.targetBitrateMbps = evaluateSliderValueAt(idx, pt.x);
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::SET_STREAM_CODEC:
      cfg_.preferHevc = (item.arg1 != 0);
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::SET_VIDEO_ENCODER: {
      cfg_.videoEncoder = normalizeViewerVideoEncoder(item.str1);
      if (callbacks_.onApplyVideoEncoder) {
        callbacks_.onApplyVideoEncoder(cfg_.videoEncoder);
      }
      rebuildLayouts(currentDpi());
      reposition();
      return;
    }
    case HitItem::Action::TOGGLE_STREAM_VDD:
      cfg_.useVirtualDisplay = !cfg_.useVirtualDisplay;
      if (!cfg_.useVirtualDisplay) cfg_.privacyScreen = false;
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::TOGGLE_STREAM_PRIVACY:
      if (!cfg_.useVirtualDisplay) cfg_.useVirtualDisplay = true;
      cfg_.privacyScreen = !cfg_.privacyScreen;
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::TOGGLE_MICROPHONE:
      if (callbacks_.onToggleMicrophone) callbacks_.onToggleMicrophone(!stream::micEnabled(micState_));
      return;
    case HitItem::Action::SET_MICROPHONE_CODEC:
      cfg_.microphoneCodec = normalizeViewerMicrophoneCodec(item.str1);
      if (callbacks_.onSetMicrophoneCodec) {
        callbacks_.onSetMicrophoneCodec(cfg_.microphoneCodec);
      }
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::TOGGLE_SHOW_MIC_FLOATING:
      cfg_.showMicFloatingButton = !cfg_.showMicFloatingButton;
      if (callbacks_.onToggleShowMicFloating) {
        callbacks_.onToggleShowMicFloating(cfg_.showMicFloatingButton);
      }
      rebuildLayouts(currentDpi());
      reposition();
      syncVisibility();
      return;
    case HitItem::Action::TOGGLE_STREAM_AUDIO:
      cfg_.redirectAudio = !cfg_.redirectAudio;
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::SET_AUDIO_VOLUME_SLIDER:
      cfg_.audioVolume = clampViewerAudioVolume(evaluateSliderValueAt(idx, pt.x));
      if (callbacks_.onSetAudioVolume) {
        callbacks_.onSetAudioVolume(cfg_.audioVolume, true);
      }
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::TOGGLE_MUTE_WHEN_UNFOCUSED:
      cfg_.muteWhenUnfocused = !cfg_.muteWhenUnfocused;
      if (callbacks_.onToggleMuteWhenUnfocused) {
        callbacks_.onToggleMuteWhenUnfocused(cfg_.muteWhenUnfocused);
      }
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::TOGGLE_REDIRECT_CLIPBOARD:
      cfg_.redirectClipboard = !cfg_.redirectClipboard;
      if (callbacks_.onToggleRedirectClipboard) {
        callbacks_.onToggleRedirectClipboard(cfg_.redirectClipboard);
      }
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::TOGGLE_STREAM_LOCK:
      cfg_.lockOnDisconnect = !cfg_.lockOnDisconnect;
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::TOGGLE_REQUIRE_AUTH:
      if (callbacks_.onToggleRequireAuth) {
        callbacks_.onToggleRequireAuth(!cfg_.requireAuthBeforeConnect);
      }
      return;
    case HitItem::Action::TOGGLE_STREAM_BLOCK_INPUT:
      cfg_.blockHostInput = !cfg_.blockHostInput;
      applyStreamSettingsRefresh();
      return;
    case HitItem::Action::SWITCH_ROUTE:
      if (item.arg1 == 0) {
        closePanelAnimated();
      }
      if (callbacks_.onSwitchRoute) callbacks_.onSwitchRoute(item.str1, item.str2);
      return;
    case HitItem::Action::TOGGLE_INTERCEPT:
      cfg_.interceptSystemKeys = !cfg_.interceptSystemKeys;
      isTempSuspended_ = false;
      if (callbacks_.onToggleIntercept) callbacks_.onToggleIntercept(cfg_.interceptSystemKeys);
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::RESUME_TEMP_INTERCEPT:
      isTempSuspended_ = false;
      closePanelAnimated();
      if (callbacks_.onResumeTempIntercept) callbacks_.onResumeTempIntercept();
      rebuildLayouts(currentDpi());
      reposition();
      return;
    case HitItem::Action::TOGGLE_STATS_HUD:
      showStatsHud_ = !showStatsHud_;
      rebuildLayouts(currentDpi());
      reposition();
      syncVisibility();
      return;
    case HitItem::Action::OPEN_FILE_TRANSFER:
      closePanelAnimated();
      if (callbacks_.onOpenFileTransfer) callbacks_.onOpenFileTransfer();
      return;
    case HitItem::Action::TOGGLE_PROTOCOL_CONFIG_SECTION:
      expandProtocolConfig_ = !expandProtocolConfig_;
      hoverPanelIdx_ = -1;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::SET_DRAFT_PROTOCOL:
      draftProtocol_ = (item.arg1 == 0) ? "RDP" : "DIRECT_STREAM";
      if (draftProtocol_ == "DIRECT_STREAM" && draftTransportMode_ == "DIRECT_TCP") {
        draftTransportMode_ = "P2P_FIRST";
      }
      networkDraftDirty_ = true;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::SET_DRAFT_TRANSPORT:
      draftTransportMode_ = item.str1;
      networkDraftDirty_ = true;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::TOGGLE_AUTO_SWITCH_RELAY: {
      cfg_.autoSwitchRelay = !cfg_.autoSwitchRelay;
      DesktopControlClient::NetworkConfigUpdate upd{};
      upd.hasAutoSwitchRelay = true;
      upd.autoSwitchRelay = cfg_.autoSwitchRelay;
      upd.reconnectNow = false;
      if (callbacks_.onApplyNetworkConfig) callbacks_.onApplyNetworkConfig(upd);
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    }
    case HitItem::Action::SET_IDLE_PREWARM_MODE: {
      cfg_.idlePrewarmMode = item.str1;
      DesktopControlClient::NetworkConfigUpdate upd{};
      upd.hasIdlePrewarmMode = true;
      upd.idlePrewarmMode = cfg_.idlePrewarmMode;
      upd.reconnectNow = false;
      if (callbacks_.onApplyNetworkConfig) callbacks_.onApplyNetworkConfig(upd);
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    }
    case HitItem::Action::SET_PUNCH_STRENGTH: {
      cfg_.punchStrength = item.str1;
      cfg_.aggressivePunch = (cfg_.punchStrength != "gentle");
      DesktopControlClient::NetworkConfigUpdate upd{};
      upd.hasPunchStrength = true;
      upd.punchStrength = cfg_.punchStrength;
      upd.hasAggressivePunch = true;
      upd.aggressivePunch = cfg_.aggressivePunch;
      upd.reconnectNow = false;
      if (callbacks_.onApplyNetworkConfig) callbacks_.onApplyNetworkConfig(upd);
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    }
    case HitItem::Action::TOGGLE_RELAY_POOL_NODE: {
      auto it = std::find(draftRelayPoolIds_.begin(), draftRelayPoolIds_.end(), item.str1);
      if (it != draftRelayPoolIds_.end()) {
        draftRelayPoolIds_.erase(it);
      } else {
        draftRelayPoolIds_.push_back(item.str1);
      }
      networkDraftDirty_ = true;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    }
    case HitItem::Action::EDIT_NETWORK_TEXT_PARAMS:
      openNetworkParamsEditDialog(item.arg1);
      return;
    case HitItem::Action::RESET_NETWORK_DRAFT:
      networkDraftDirty_ = false;
      syncNetworkDraftFromConfig(true);
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::APPLY_NETWORK_DRAFT: {
      if (!currentNetworkBlockerMessage().empty()) return;
      DesktopControlClient::NetworkConfigUpdate upd{};
      upd.hasSessionProtocol = true;
      upd.sessionProtocol = draftProtocol_;
      upd.hasTransportMode = true;
      upd.transportMode = draftTransportMode_;
      upd.hasAutoSwitchRelay = true;
      upd.autoSwitchRelay = cfg_.autoSwitchRelay;
      upd.hasAggressivePunch = true;
      upd.aggressivePunch = cfg_.aggressivePunch;
      if (!cfg_.idlePrewarmMode.empty()) {
        upd.hasIdlePrewarmMode = true;
        upd.idlePrewarmMode = cfg_.idlePrewarmMode;
      }
      if (!cfg_.punchStrength.empty()) {
        upd.hasPunchStrength = true;
        upd.punchStrength = cfg_.punchStrength;
      }
      if (draftTransportMode_ != "DIRECT_TCP") {
        upd.hasRelayPoolIds = true;
        upd.relayPoolIds = draftRelayPoolIds_;
      } else {
        upd.hasHost = true;
        upd.host = draftHost_;
        upd.port = draftPort_ > 0 ? draftPort_ : 3389;
      }
      if (draftProtocol_ == "RDP") {
        upd.hasUsername = true;
        upd.username = draftUsername_;
        upd.hasDomain = true;
        upd.domain = draftDomain_;
        if (!draftPassword_.empty()) {
          upd.hasPassword = true;
          upd.password = draftPassword_;
        }
      }
      upd.reconnectNow = true;
      networkDraftDirty_ = false;
      closePanel();
      if (callbacks_.onApplyNetworkConfig) callbacks_.onApplyNetworkConfig(upd);
      return;
    }
    case HitItem::Action::TOGGLE_PORT_FORWARD_SECTION:
      expandPortForward_ = !expandPortForward_;
      hoverPanelIdx_ = -1;
      rebuildPanelLayout(currentDpi());
      repositionPanel();
      return;
    case HitItem::Action::ADD_PORT_FORWARD_RULE:
      openPortForwardRuleDialog(nullptr);
      return;
    case HitItem::Action::EDIT_PORT_FORWARD_RULE:
      for (const auto& r : cfg_.portForwards) {
        if (r.id == item.str1) {
          PortForwardRule copy = r;
          openPortForwardRuleDialog(&copy);
          return;
        }
      }
      return;
    case HitItem::Action::TOGGLE_PORT_FORWARD_RULE: {
      auto nextRules = cfg_.portForwards;
      bool changed = false;
      for (auto& r : nextRules) {
        if (r.id == item.str1) {
          r.enabled = !r.enabled;
          changed = true;
          break;
        }
      }
      if (changed) {
        std::string errMsg;
        if (!validatePortForwardRules(nextRules, errMsg)) {
          showToast(errMsg, hud_fmt::HudNoticeTone::Danger, 3800);
          return;
        }
        cfg_.portForwards = normalizePortForwardRules(std::move(nextRules));
        if (callbacks_.onApplyPortForwards) callbacks_.onApplyPortForwards(cfg_.portForwards);
        rebuildLayouts(currentDpi());
        reposition();
      }
      return;
    }
    case HitItem::Action::DELETE_PORT_FORWARD_RULE: {
      auto nextRules = cfg_.portForwards;
      size_t oldN = nextRules.size();
      nextRules.erase(
          std::remove_if(nextRules.begin(), nextRules.end(), [&](const PortForwardRule& r) { return r.id == item.str1; }),
          nextRules.end());
      if (nextRules.size() != oldN) {
        cfg_.portForwards = normalizePortForwardRules(std::move(nextRules));
        if (callbacks_.onApplyPortForwards) callbacks_.onApplyPortForwards(cfg_.portForwards);
        rebuildLayouts(currentDpi());
        reposition();
      }
      return;
    }
    default:
      return;
  }
}

LRESULT CALLBACK HudOverlay::netHudWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    case WM_NCHITTEST:
      return HTTRANSPARENT;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
}

LRESULT CALLBACK HudOverlay::imePillWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    case WM_NCHITTEST:
      return HTTRANSPARENT;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
}

void HudOverlay::updateRightRailDragDeltaY(int dy) {
  if (!ownerHwnd_) return;
  RECT ownerRc{};
  GetClientRect(ownerHwnd_, &ownerRc);
  int ch = ownerRc.bottom - ownerRc.top;
  int marginV = scalePx(8, currentDpi());
  int travel = max(1, ch - capsuleH_ - marginV * 2);
  capsuleFraction_ = std::clamp(
      capsuleFraction_ + static_cast<float>(dy) / static_cast<float>(travel),
      0.0f, 1.0f);
  repositionCapsule();
}

LRESULT CALLBACK HudOverlay::capsuleWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  HudOverlay* self = reinterpret_cast<HudOverlay*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<HudOverlay*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      return TRUE;
    }
    case WM_MOUSEMOVE:
      if (self) {
        if (self->draggingCapsule_) {
          POINT cur{};
          GetCursorPos(&cur);
          int dy = cur.y - self->capsuleDragStartScreen_.y;
          int thresh = self->scalePx(5, self->currentDpi());
          if (!self->capsuleMoved_ && std::abs(dy) > thresh) {
            self->capsuleMoved_ = true;
          }
          if (self->capsuleMoved_) {
            self->capsuleDragStartScreen_ = cur;
            self->updateRightRailDragDeltaY(dy);
          }
          return 0;
        }
        if (!self->hoverCapsule_) {
          self->hoverCapsule_ = true;
          self->repositionCapsule();
        }
        TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
        TrackMouseEvent(&tme);
      }
      return 0;
    case WM_MOUSELEAVE:
      if (self && self->hoverCapsule_) {
        self->hoverCapsule_ = false;
        self->repositionCapsule();
      }
      return 0;
    case WM_LBUTTONDOWN:
      if (self) {
        self->draggingCapsule_ = true;
        self->capsuleMoved_ = false;
        GetCursorPos(&self->capsuleDragStartScreen_);
        SetCapture(hwnd);
      }
      return 0;
    case WM_LBUTTONUP:
      if (self && self->draggingCapsule_) {
        bool didDrag = self->capsuleMoved_;
        self->draggingCapsule_ = false;
        self->capsuleMoved_ = false;
        ReleaseCapture();
        if (didDrag) {
          saveHudCapsuleFraction(self->capsuleFraction_);
        } else {
          POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
          RECT rc{};
          GetClientRect(hwnd, &rc);
          if (PtInRect(&rc, pt)) {
            self->openControlPanel();
          }
        }
      }
      return 0;
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
}

LRESULT CALLBACK HudOverlay::imeSwitchWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  HudOverlay* self = reinterpret_cast<HudOverlay*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<HudOverlay*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      return TRUE;
    }
    case WM_MOUSEMOVE:
      if (self) {
        if (self->draggingImeSwitch_) {
          POINT cur{};
          GetCursorPos(&cur);
          int dy = cur.y - self->imeSwitchDragStartScreen_.y;
          int thresh = self->scalePx(5, self->currentDpi());
          if (!self->imeSwitchMoved_ && std::abs(dy) > thresh) {
            self->imeSwitchMoved_ = true;
          }
          if (self->imeSwitchMoved_) {
            self->imeSwitchDragStartScreen_ = cur;
            self->updateRightRailDragDeltaY(dy);
          }
          return 0;
        }
        if (!self->hoverImeSwitch_) {
          self->hoverImeSwitch_ = true;
          self->repositionImeSwitchButton();
        }
        TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
        TrackMouseEvent(&tme);
      }
      return 0;
    case WM_MOUSELEAVE:
      if (self && self->hoverImeSwitch_) {
        self->hoverImeSwitch_ = false;
        self->repositionImeSwitchButton();
      }
      return 0;
    case WM_LBUTTONDOWN:
      if (self) {
        self->draggingImeSwitch_ = true;
        self->imeSwitchMoved_ = false;
        GetCursorPos(&self->imeSwitchDragStartScreen_);
        SetCapture(hwnd);
      }
      return 0;
    case WM_LBUTTONUP:
      if (self && self->draggingImeSwitch_) {
        bool didDrag = self->imeSwitchMoved_;
        self->draggingImeSwitch_ = false;
        self->imeSwitchMoved_ = false;
        ReleaseCapture();
        if (didDrag) {
          saveHudCapsuleFraction(self->capsuleFraction_);
        } else {
          POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
          RECT rc{};
          GetClientRect(hwnd, &rc);
          if (PtInRect(&rc, pt) && self->callbacks_.onSendSpecialAction) {
            self->callbacks_.onSendSpecialAction(stream::SPECIAL_ANDROID_SWITCH_IME);
          }
        }
      }
      return 0;
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
}

LRESULT CALLBACK HudOverlay::micFloatingWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  HudOverlay* self = reinterpret_cast<HudOverlay*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<HudOverlay*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      return TRUE;
    }
    case WM_TIMER:
      if (self && wp == kTimerMicLevel) {
        self->tickMicLevelAnimation();
        return 0;
      }
      break;
    case WM_MOUSEMOVE:
      if (self) {
        if (self->draggingMicFloating_) {
          POINT cur{};
          GetCursorPos(&cur);
          int dy = cur.y - self->micFloatingDragStartScreen_.y;
          int thresh = self->scalePx(5, self->currentDpi());
          if (!self->micFloatingMoved_ && std::abs(dy) > thresh) {
            self->micFloatingMoved_ = true;
          }
          if (self->micFloatingMoved_) {
            self->micFloatingDragStartScreen_ = cur;
            self->updateRightRailDragDeltaY(dy);
          }
          return 0;
        }
        if (!self->hoverMicFloating_) {
          self->hoverMicFloating_ = true;
          self->repositionMicFloatingButton();
        }
        TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
        TrackMouseEvent(&tme);
      }
      return 0;
    case WM_MOUSELEAVE:
      if (self && self->hoverMicFloating_) {
        self->hoverMicFloating_ = false;
        self->repositionMicFloatingButton();
      }
      return 0;
    case WM_LBUTTONDOWN:
      if (self) {
        self->draggingMicFloating_ = true;
        self->micFloatingMoved_ = false;
        GetCursorPos(&self->micFloatingDragStartScreen_);
        SetCapture(hwnd);
      }
      return 0;
    case WM_LBUTTONUP:
      if (self && self->draggingMicFloating_) {
        bool didDrag = self->micFloatingMoved_;
        self->draggingMicFloating_ = false;
        self->micFloatingMoved_ = false;
        ReleaseCapture();
        if (didDrag) {
          saveHudCapsuleFraction(self->capsuleFraction_);
        } else {
          POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
          RECT rc{};
          GetClientRect(hwnd, &rc);
          if (PtInRect(&rc, pt) && self->callbacks_.onToggleMicrophone) {
            self->callbacks_.onToggleMicrophone(!stream::micEnabled(self->micState_));
          }
        }
      }
      return 0;
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return DefWindowProcW(hwnd, msg, wp, lp);
}

bool HudOverlay::handleBottomNavMouseMessage(
    HWND hwnd,
    UINT msg,
    WPARAM wp,
    LPARAM lp,
    LRESULT& outLres) {
  if (!hwnd || (!shouldShowBottomNavBar() && !bottomNavDragging_)) {
    return false;
  }

  if (msg == WM_CAPTURECHANGED) {
    if (bottomNavDragging_) {
      const bool wasHandedOff = bottomNavHandedOff_;
      const POINT downPt = bottomNavDownPt_;
      bottomNavDragging_ = false;
      bottomNavHandedOff_ = false;
      bottomNavCancelledClick_ = false;
      pressedBottomNavIdx_ = -1;
      if (wasHandedOff && callbacks_.onBottomNavSwipeEvent) {
        callbacks_.onBottomNavSwipeEvent(3, downPt.x, downPt.y, downPt.x, downPt.y);
      }
      syncBottomNavSurface(true);
    }
    return false;
  }

  RECT navRc{};
  const bool hasNavRc = queryBottomNavClientRect(navRc);

  if (msg == WM_SETCURSOR) {
    if (hasNavRc && LOWORD(lp) == HTCLIENT) {
      POINT pt{};
      GetCursorPos(&pt);
      ScreenToClient(hwnd, &pt);
      if (PtInRect(&navRc, pt) || bottomNavDragging_) {
        ::SetCursor(::LoadCursorW(nullptr, isViewOnly_ ? IDC_ARROW : IDC_HAND));
        outLres = TRUE;
        return true;
      }
    }
    return false;
  }

  if (msg == WM_MOUSELEAVE) {
    if (!bottomNavDragging_ && hoverBottomNavIdx_ != -1) {
      hoverBottomNavIdx_ = -1;
      syncBottomNavSurface(true);
    }
    return false;
  }

  const int clientX = static_cast<short>(LOWORD(lp));
  const int clientY = static_cast<short>(HIWORD(lp));
  const POINT pt{clientX, clientY};
  const bool inside = hasNavRc && PtInRect(&navRc, pt);
  const int barW = hasNavRc ? max(1, static_cast<int>(navRc.right - navRc.left)) : 1;
  const int barH = hasNavRc ? max(1, static_cast<int>(navRc.bottom - navRc.top)) : 1;
  const int relX = hasNavRc ? (clientX - navRc.left) : clientX;
  const int relY = hasNavRc ? (clientY - navRc.top) : clientY;

  switch (msg) {
    case WM_MOUSEMOVE:
      if (bottomNavDragging_) {
        if (!isViewOnly_) {
          if (!bottomNavHandedOff_) {
            if (relY < 0) {
              pressedBottomNavIdx_ = -1;
              bottomNavCancelledClick_ = true;
              bottomNavHandedOff_ = true;
              if (callbacks_.onBottomNavSwipeEvent) {
                callbacks_.onBottomNavSwipeEvent(
                    0, bottomNavDownPt_.x, bottomNavDownPt_.y,
                    bottomNavDownPt_.x, bottomNavDownPt_.y);
                callbacks_.onBottomNavSwipeEvent(
                    1, bottomNavDownPt_.x, bottomNavDownPt_.y, relX, relY);
              }
              syncBottomNavSurface(true);
            } else {
              const int downIdx = hud_fmt::resolveAndroidBottomNavTabIndex(
                  static_cast<double>(bottomNavDownPt_.x), static_cast<double>(barW));
              const int curIdx = hud_fmt::resolveAndroidBottomNavTabIndex(
                  static_cast<double>(relX), static_cast<double>(barW));
              const int slop = scalePx(8, currentDpi());
              if (curIdx != downIdx || relY > barH || std::abs(relX - bottomNavDownPt_.x) > slop) {
                if (pressedBottomNavIdx_ != -1) {
                  pressedBottomNavIdx_ = -1;
                  syncBottomNavSurface(true);
                }
                bottomNavCancelledClick_ = true;
              }
            }
          } else if (callbacks_.onBottomNavSwipeEvent) {
            callbacks_.onBottomNavSwipeEvent(
                1, bottomNavDownPt_.x, bottomNavDownPt_.y, relX, relY);
          }
        }
        outLres = 0;
        return true;
      }
      if (inside) {
        const int nextHover = isViewOnly_
            ? -1
            : hud_fmt::resolveAndroidBottomNavTabIndex(static_cast<double>(relX), static_cast<double>(barW));
        if (nextHover != hoverBottomNavIdx_) {
          hoverBottomNavIdx_ = nextHover;
          syncBottomNavSurface(true);
        }
        if (!isViewOnly_) {
          ::SetCursor(::LoadCursorW(nullptr, IDC_HAND));
        }
        TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
        TrackMouseEvent(&tme);
        outLres = 0;
        return true;
      }
      if (hoverBottomNavIdx_ != -1) {
        hoverBottomNavIdx_ = -1;
        syncBottomNavSurface(true);
      }
      return false;

    case WM_LBUTTONDOWN:
    case WM_LBUTTONDBLCLK:
      if (inside) {
        if (!isViewOnly_) {
          bottomNavDragging_ = true;
          bottomNavCancelledClick_ = false;
          bottomNavHandedOff_ = false;
          bottomNavDownPt_ = {relX, relY};
          pressedBottomNavIdx_ = hud_fmt::resolveAndroidBottomNavTabIndex(
              static_cast<double>(relX), static_cast<double>(barW));
          hoverBottomNavIdx_ = pressedBottomNavIdx_;
          SetCapture(hwnd);
          syncBottomNavSurface(true);
        }
        outLres = 0;
        return true;
      }
      return false;

    case WM_LBUTTONUP:
      if (bottomNavDragging_) {
        const bool wasHandedOff = bottomNavHandedOff_;
        const bool wasCancelled = bottomNavCancelledClick_;
        const POINT downPt = bottomNavDownPt_;
        bottomNavDragging_ = false;
        bottomNavHandedOff_ = false;
        bottomNavCancelledClick_ = false;
        pressedBottomNavIdx_ = -1;
        if (GetCapture() == hwnd) {
          ReleaseCapture();
        }
        if (wasHandedOff) {
          if (callbacks_.onBottomNavSwipeEvent) {
            callbacks_.onBottomNavSwipeEvent(2, downPt.x, downPt.y, relX, relY);
          }
        } else if (!wasCancelled && !isViewOnly_) {
          const int downIdx = hud_fmt::resolveAndroidBottomNavTabIndex(
              static_cast<double>(downPt.x), static_cast<double>(barW));
          const int curIdx = hud_fmt::resolveAndroidBottomNavTabIndex(
              static_cast<double>(relX), static_cast<double>(barW));
          const double dist = std::hypot(static_cast<double>(relX - downPt.x), static_cast<double>(relY - downPt.y));
          const double maxSlop = static_cast<double>(scalePx(12, currentDpi()));
          if (relY >= 0 && relY <= barH && curIdx == downIdx && dist <= maxSlop && callbacks_.onSendSpecialAction) {
            callbacks_.onSendSpecialAction(hud_fmt::androidBottomNavActionForTab(downIdx));
          }
        }
        hoverBottomNavIdx_ = (!isViewOnly_ && inside)
            ? hud_fmt::resolveAndroidBottomNavTabIndex(static_cast<double>(relX), static_cast<double>(barW))
            : -1;
        syncBottomNavSurface(true);
        outLres = 0;
        return true;
      }
      if (inside) {
        outLres = 0;
        return true;
      }
      return false;

    case WM_RBUTTONDOWN:
    case WM_RBUTTONDBLCLK:
    case WM_RBUTTONUP:
    case WM_MBUTTONDOWN:
    case WM_MBUTTONDBLCLK:
    case WM_MBUTTONUP:
    case WM_XBUTTONDOWN:
    case WM_XBUTTONUP:
      if (inside) {
        outLres = 0;
        return true;
      }
      return false;

    default:
      return false;
  }
}

LRESULT CALLBACK HudOverlay::panelWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  HudOverlay* self = reinterpret_cast<HudOverlay*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<HudOverlay*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      return TRUE;
    }
    case WM_MOUSEMOVE:
      if (self && !self->panelAnimClosing_) {
        POINT pt{static_cast<short>(LOWORD(lp)) - self->panelAnimPadPx_,
                 static_cast<short>(HIWORD(lp)) - self->panelAnimPadPx_};
        if (self->draggingSlider_) {
          self->updateSliderDrag(pt, false);
          return 0;
        }
        if (self->draggingHeroRow_) {
          self->heroLastClientX_ = pt.x;
          if (self->reorderingHeroTile_) {
            self->updateHeroTileReorder(pt.x);
            return 0;
          }
          const int dx = pt.x - self->heroDragStartClientX_;
          const int dy = pt.y - self->heroDragStartClientY_;
          const int slop = self->scalePx(5, self->currentDpi());
          if (!self->heroDragged_ && (std::abs(dx) >= slop || std::abs(dy) >= slop)) {
            KillTimer(hwnd, kTimerHeroLongPress);
            if (self->heroMaxScrollX_ > 0 && std::abs(dx) >= slop) {
              self->heroDragged_ = true;
              self->hoverPanelIdx_ = -1;
            }
          }
          if (self->heroDragged_) {
            const int next = std::clamp(self->heroDragStartScrollX_ - dx, 0, self->heroMaxScrollX_);
            self->heroScrollX_ = next;
            self->repositionPanel();
          }
          return 0;
        }
        int hit = self->hitTestPanel(pt);
        if (hit != self->hoverPanelIdx_) {
          self->hoverPanelIdx_ = hit;
          self->repositionPanel();
        }
        TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
        TrackMouseEvent(&tme);
      }
      return 0;
    case WM_MOUSELEAVE:
      if (self && !self->draggingSlider_ && !self->draggingHeroRow_ && self->hoverPanelIdx_ != -1) {
        self->hoverPanelIdx_ = -1;
        self->repositionPanel();
      }
      return 0;
    case WM_MOUSEWHEEL:
      if (self) {
        short delta = GET_WHEEL_DELTA_WPARAM(wp);
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        ScreenToClient(hwnd, &pt);
        pt.x -= self->panelAnimPadPx_;
        pt.y -= self->panelAnimPadPx_;
        const int step = self->scalePx(40, self->currentDpi());
        if (self->isPointInHeroRow(pt) && delta != 0) {
          int deltaPx = static_cast<int>(std::lround(-static_cast<double>(delta) * step / WHEEL_DELTA));
          if (deltaPx == 0) deltaPx = (delta > 0) ? -1 : 1;
          self->scrollHeroRowBy(deltaPx);
          return 0;
        }
        int viewportH = max(1, self->panelFooterTop_ - self->panelHeaderBottom_);
        int maxScroll = max(0, self->panelContentH_ - self->panelHeaderBottom_ - viewportH);
        if (maxScroll > 0) {
          int next = std::clamp(self->panelScrollY_ - (delta / WHEEL_DELTA) * step, 0, maxScroll);
          if (next != self->panelScrollY_) {
            self->panelScrollY_ = next;
            self->hoverPanelIdx_ = -1;
            self->repositionPanel();
          }
        }
      }
      return 0;
    case 0x020E:  // WM_MOUSEHWHEEL
      if (self && self->activeTab_ == 0 && self->heroMaxScrollX_ > 0) {
        short delta = GET_WHEEL_DELTA_WPARAM(wp);
        if (delta != 0) {
          const int step = self->scalePx(40, self->currentDpi());
          int deltaPx = static_cast<int>(std::lround(static_cast<double>(delta) * step / WHEEL_DELTA));
          if (deltaPx == 0) deltaPx = (delta > 0) ? 1 : -1;
          self->scrollHeroRowBy(deltaPx);
        }
      }
      return 0;
    case WM_TIMER:
      if (self && wp == kTimerHeroLongPress) {
        KillTimer(hwnd, kTimerHeroLongPress);
        if (self->draggingHeroRow_ && !self->heroDragged_ && !self->reorderingHeroTile_ &&
            !self->heroPressedTileKey_.empty() && self->heroTileCount_ > 1) {
          self->reorderingHeroTile_ = true;
          self->hoverPanelIdx_ = -1;
          self->heroReorderAnchorX_ = self->heroLastClientX_;
          self->heroReorderOffsetX_ = 0;
          SetTimer(hwnd, kTimerHeroAutoScroll, 16, nullptr);
          self->repositionPanel();
        }
        return 0;
      }
      if (self && wp == kTimerHeroAutoScroll) {
        if (!self->reorderingHeroTile_) {
          KillTimer(hwnd, kTimerHeroAutoScroll);
          return 0;
        }
        if (self->heroMaxScrollX_ > 0) {
          const int dpi = self->currentDpi();
          const int delta = hud_fmt::computeHeroTileAutoScrollDeltaPx(
              self->heroLastClientX_,
              static_cast<int>(self->heroViewportRc_.left),
              static_cast<int>(self->heroViewportRc_.right),
              self->scalePx(36, dpi),
              self->scalePx(10, dpi));
          if (delta != 0) {
            const int nextScroll = std::clamp(self->heroScrollX_ + delta, 0, self->heroMaxScrollX_);
            const int consumed = nextScroll - self->heroScrollX_;
            if (consumed != 0) {
              self->heroScrollX_ = nextScroll;
              self->heroReorderAnchorX_ -= consumed;
              self->updateHeroTileReorder(self->heroLastClientX_);
            }
          }
        }
        return 0;
      }
      if (self && wp == kTimerPanelAnim) {
        if (!self->panelAnimActive_) {
          KillTimer(hwnd, kTimerPanelAnim);
          return 0;
        }
        const ULONGLONG now = GetTickCount64();
        const double dur = static_cast<double>(max(1, self->panelAnimDurationMs_));
        const double t = std::clamp(static_cast<double>(now - self->panelAnimStartTick_) / dur, 0.0, 1.0);
        const auto frame = hud_fmt::evaluatePanelDockAnimation(self->panelAnimClosing_, t);
        self->panelAnimScaleX_ = frame.scaleX;
        self->panelAnimScaleY_ = frame.scaleY;
        self->panelAnimAlpha_ = frame.alpha;
        if (t >= 1.0) {
          KillTimer(hwnd, kTimerPanelAnim);
          const bool wasClosing = self->panelAnimClosing_;
          self->panelAnimActive_ = false;
          self->panelAnimClosing_ = false;
          self->panelAnimPadPx_ = 0;
          self->panelAnimScaleX_ = 1.0f;
          self->panelAnimScaleY_ = 1.0f;
          self->panelAnimAlpha_ = 1.0f;
          LONG_PTR ex = GetWindowLongPtrW(hwnd, GWL_EXSTYLE);
          if (ex & WS_EX_TRANSPARENT) {
            SetWindowLongPtrW(hwnd, GWL_EXSTYLE, ex & ~WS_EX_TRANSPARENT);
          }
          if (wasClosing) {
            ShowWindow(hwnd, SW_HIDE);
            self->syncZOrder();
          } else {
            self->repositionPanel();
          }
        } else {
          self->repositionPanel();
        }
        return 0;
      }
      break;
    case WM_LBUTTONDOWN:
      if (self && !self->panelAnimClosing_) {
        POINT pt{static_cast<short>(LOWORD(lp)) - self->panelAnimPadPx_,
                 static_cast<short>(HIWORD(lp)) - self->panelAnimPadPx_};
        if (self->isPointInHeroArea(pt)) {
          const std::string tileKey = self->hitTestHeroTileKey(pt);
          if (self->heroMaxScrollX_ > 0 || !tileKey.empty()) {
            self->draggingHeroRow_ = true;
            self->heroDragged_ = false;
            self->reorderingHeroTile_ = false;
            self->heroDragStartClientX_ = pt.x;
            self->heroDragStartClientY_ = pt.y;
            self->heroLastClientX_ = pt.x;
            self->heroDragStartScrollX_ = self->heroScrollX_;
            self->heroPressedTileKey_ = tileKey;
            self->heroReorderStartOrder_ = self->heroTileOrder_;
            self->heroReorderOffsetX_ = 0;
            SetCapture(hwnd);
            if (!tileKey.empty() && self->heroTileCount_ > 1) {
              SetTimer(hwnd, kTimerHeroLongPress, 300, nullptr);
            }
            return 0;
          }
        }
        int hit = self->hitTestPanel(pt);
        if (self->isSliderItem(hit)) {
          self->startSliderDrag(hit, pt);
          return 0;
        }
        self->handlePanelClick(pt);
      }
      return 0;
    case WM_LBUTTONUP:
      if (self && self->draggingHeroRow_) {
        POINT pt{static_cast<short>(LOWORD(lp)) - self->panelAnimPadPx_,
                 static_cast<short>(HIWORD(lp)) - self->panelAnimPadPx_};
        if (self->reorderingHeroTile_) {
          self->finishHeroTileReorder();
          ReleaseCapture();
          return 0;
        }
        KillTimer(hwnd, kTimerHeroLongPress);
        KillTimer(hwnd, kTimerHeroAutoScroll);
        const bool wasDragged = self->heroDragged_;
        self->draggingHeroRow_ = false;
        self->heroDragged_ = false;
        self->heroPressedTileKey_.clear();
        self->heroReorderStartOrder_.clear();
        ReleaseCapture();
        if (!wasDragged) {
          self->handlePanelClick(pt);
        }
        return 0;
      }
      if (self && self->draggingSlider_) {
        POINT pt{static_cast<short>(LOWORD(lp)) - self->panelAnimPadPx_,
                 static_cast<short>(HIWORD(lp)) - self->panelAnimPadPx_};
        self->updateSliderDrag(pt, true);
      }
      return 0;
    case WM_CAPTURECHANGED:
      if (self && self->draggingHeroRow_) {
        self->cancelHeroTileReorder(true);
      }
      if (self && self->draggingSlider_) {
        self->draggingSlider_ = false;
        self->dragSliderIdx_ = -1;
        self->applyStreamSettingsRefresh();
      }
      return 0;
    case WM_KEYDOWN:
      if (wp == VK_ESCAPE && self && self->panelOpen_) {
        if (self->reorderingHeroTile_) {
          self->cancelHeroTileReorder(true);
          if (GetCapture() == hwnd) ReleaseCapture();
          return 0;
        }
        if (self->activeTab_ != 0) {
          self->activeTab_ = 0;
          self->panelScrollY_ = 0;
          self->heroScrollX_ = 0;
          self->hoverPanelIdx_ = -1;
          self->expandResPicker_ = false;
          self->expandScalePicker_ = false;
          self->expandLinuxScaleModePicker_ = false;
          self->rebuildPanelLayout(self->currentDpi());
          self->repositionPanel();
        } else {
          self->closePanelAnimated();
        }
        return 0;
      }
      break;
    case WM_ACTIVATE:
      if (LOWORD(wp) == WA_INACTIVE && self && self->panelOpen_ && !self->modalDialogOpen_) {
        self->closePanelAnimated();
      }
      return 0;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return DefWindowProcW(hwnd, msg, wp, lp);
}

namespace {

enum class PfHitAction {
  NONE = 0,
  DIR_FORWARD,
  DIR_REVERSE,
  CANCEL_BTN,
  SAVE_BTN,
};

struct PfHitRect {
  RECT rc{};
  PfHitAction action = PfHitAction::NONE;
  bool enabled = true;
};

struct PfEditMeta {
  WNDPROC origProc = nullptr;
  std::wstring placeholder;
  COLORREF mutedColor = RGB(113, 113, 122);
  HFONT font = nullptr;
  HBITMAP caretBmp = nullptr;
  int leftMargin = 2;
  int placeholderGap = 4;
};

HBITMAP createPaddedCaretBitmap(int widthPx, int totalHeightPx, int padTopPx, int barHeightPx) {
  int w = max(1, widthPx);
  int h = max(2, totalHeightPx);
  int stride = ((w + 15) / 16) * 2;  // 1bpp monochrome DDB rows are WORD-aligned
  std::vector<BYTE> bits(static_cast<size_t>(stride * h), 0x00);
  int y0 = std::clamp(padTopPx, 0, h - 1);
  int y1 = std::clamp(padTopPx + max(1, barHeightPx), y0 + 1, h);
  for (int y = y0; y < y1; ++y) {
    BYTE* row = &bits[static_cast<size_t>(y * stride)];
    for (int x = 0; x < w; ++x) {
      row[x >> 3] |= static_cast<BYTE>(0x80 >> (x & 7));
    }
  }
  return ::CreateBitmap(w, h, 1, 1, bits.data());
}

LRESULT CALLBACK pfEditSubclassProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  auto* meta = reinterpret_cast<PfEditMeta*>(::GetPropW(hwnd, L"LdqPfEditMeta"));
  if (!meta || !meta->origProc) {
    return ::DefWindowProcW(hwnd, msg, wp, lp);
  }
  if (msg == WM_NCDESTROY) {
    WNDPROC orig = meta->origProc;
    ::RemovePropW(hwnd, L"LdqPfEditMeta");
    delete meta;
    return ::CallWindowProcW(orig, hwnd, msg, wp, lp);
  }
  if (msg == WM_KEYDOWN) {
    if (wp == VK_RETURN) {
      ::PostMessageW(::GetParent(hwnd), WM_COMMAND, MAKEWPARAM(IDOK, 0), reinterpret_cast<LPARAM>(hwnd));
      return 0;
    }
    if (wp == VK_ESCAPE) {
      ::PostMessageW(::GetParent(hwnd), WM_COMMAND, MAKEWPARAM(IDCANCEL, 0), reinterpret_cast<LPARAM>(hwnd));
      return 0;
    }
  }
  if (msg == WM_CHAR && (wp == L'\r' || wp == 0x1B)) {
    return 0;
  }
  LRESULT res = ::CallWindowProcW(meta->origProc, hwnd, msg, wp, lp);
  if (msg == WM_SETFOCUS && meta->caretBmp) {
    ::HideCaret(hwnd);
    ::CreateCaret(hwnd, meta->caretBmp, 0, 0);
    ::ShowCaret(hwnd);
  }
  if (msg == WM_PAINT && ::GetWindowTextLengthW(hwnd) == 0 && !meta->placeholder.empty()) {
    bool focused = (::GetFocus() == hwnd);
    if (focused) ::HideCaret(hwnd);
    HDC hdc = ::GetDC(hwnd);
    if (hdc) {
      RECT rc{};
      ::GetClientRect(hwnd, &rc);
      DWORD m = static_cast<DWORD>(::SendMessageW(hwnd, EM_GETMARGINS, 0, 0));
      int lm = max<int>(meta->leftMargin, static_cast<int>(LOWORD(m)));
      rc.left += lm + (focused ? meta->placeholderGap : 0);
      HFONT oldF = meta->font ? static_cast<HFONT>(::SelectObject(hdc, meta->font)) : nullptr;
      int oldBk = ::SetBkMode(hdc, TRANSPARENT);
      COLORREF oldFg = ::SetTextColor(hdc, meta->mutedColor);
      ::DrawTextW(hdc, meta->placeholder.c_str(), -1, &rc, DT_LEFT | DT_VCENTER | DT_SINGLELINE | DT_NOPREFIX);
      ::SetTextColor(hdc, oldFg);
      ::SetBkMode(hdc, oldBk);
      if (oldF) ::SelectObject(hdc, oldF);
      ::ReleaseDC(hwnd, hdc);
    }
    if (focused) ::ShowCaret(hwnd);
  }
  return res;
}

void attachPfEditMeta(
    HWND hwnd,
    const wchar_t* placeholder,
    COLORREF mutedColor,
    HFONT font,
    HBITMAP caretBmp,
    int leftMargin,
    int placeholderGap) {
  if (!hwnd) return;
  ::SendMessageW(hwnd, EM_SETMARGINS, EC_LEFTMARGIN | EC_RIGHTMARGIN,
                 MAKELPARAM(static_cast<WORD>(leftMargin), static_cast<WORD>(leftMargin)));
  auto* meta = new PfEditMeta();
  meta->placeholder = placeholder ? placeholder : L"";
  meta->mutedColor = mutedColor;
  meta->font = font;
  meta->caretBmp = caretBmp;
  meta->leftMargin = leftMargin;
  meta->placeholderGap = placeholderGap;
  meta->origProc = reinterpret_cast<WNDPROC>(
      ::SetWindowLongPtrW(hwnd, GWLP_WNDPROC, reinterpret_cast<LONG_PTR>(pfEditSubclassProc)));
  ::SetPropW(hwnd, L"LdqPfEditMeta", reinterpret_cast<HANDLE>(meta));
}

struct PortForwardDlgState {
  bool done = false;
  bool accepted = false;
  bool isEdit = false;
  bool lightTheme = false;
  bool reverseUnsupported = false;
  bool isReverse = false;
  int dpi = 96;
  int hoverHitIdx = -1;
  bool pressedBtn = false;
  int pressedHitIdx = -1;
  int clientW = 420;
  int clientH = 420;
  int editTextH = 16;

  std::string ruleId;
  bool ruleEnabled = true;
  std::vector<PortForwardRule> existingRules;
  PortForwardRule result;

  HWND edName = nullptr;
  HWND edLocalPort = nullptr;
  HWND edRemotePort = nullptr;
  HWND edHost = nullptr;
  HWND focusedEdit = nullptr;

  HFONT font = nullptr;
  HBRUSH editBgBrush = nullptr;
  COLORREF editBgColorRef = RGB(10, 10, 12);
  COLORREF editTextColorRef = RGB(244, 244, 245);
  COLORREF editMutedColorRef = RGB(113, 113, 122);

  ComPtr<ID2D1HwndRenderTarget> rt;
  std::wstring errorMsg;

  RECT rcCard{};
  RECT rcHeaderTitle{};
  RECT rcHeaderSub{};
  int dividerY = 0;
  RECT rcDirLabel{};
  RECT rcSegTrack{};
  RECT rcRevWarn{};
  RECT rcNameLabel{};
  RECT rcNameBox{};
  RECT rcLocalPortLabel{};
  RECT rcRemotePortLabel{};
  RECT rcLocalPortBox{};
  RECT rcArrow{};
  RECT rcRemotePortBox{};
  RECT rcHostLabel{};
  RECT rcHostBox{};
  RECT rcPreviewBox{};
  RECT rcErrorBox{};
  std::vector<PfHitRect> hits;
};

constexpr int kIdPfNameEdit = 302;
constexpr int kIdPfLocalPortEdit = 303;
constexpr int kIdPfRemotePortEdit = 304;
constexpr int kIdPfHostEdit = 305;

std::string trimCopy(std::string s) {
  auto isWs = [](unsigned char c) { return c == ' ' || c == '\t' || c == '\r' || c == '\n'; };
  while (!s.empty() && isWs(static_cast<unsigned char>(s.front()))) s.erase(s.begin());
  while (!s.empty() && isWs(static_cast<unsigned char>(s.back()))) s.pop_back();
  return s;
}

std::string readControlUtf8(HWND hwnd) {
  if (!hwnd) return {};
  int len = GetWindowTextLengthW(hwnd);
  if (len <= 0) return {};
  std::wstring buf(static_cast<size_t>(len + 1), L'\0');
  GetWindowTextW(hwnd, &buf[0], len + 1);
  buf.resize(static_cast<size_t>(len));
  return trimCopy(wideToUtf8(buf));
}

void layoutPortForwardDialog(HWND dlg, PortForwardDlgState* st, bool repositionEdits, bool allowResizeWindow) {
  if (!st) return;
  auto sc = [&](int px) { return hud_fmt::scalePx96(px, st->dpi); };
  const int W = sc(420);
  const int padX = sc(16);
  const int cardPadX = sc(12);
  const int cardPadY = sc(12);
  int y = sc(14);

  st->rcHeaderTitle = {padX, y, W - padX, y + sc(22)};
  y += sc(23);
  st->rcHeaderSub = {padX, y, W - padX, y + sc(17)};
  y += sc(22);
  st->dividerY = y;
  y += sc(10);

  const int cardLeft = padX;
  const int cardRight = W - padX;
  const int inX = cardLeft + cardPadX;
  const int inW = (cardRight - cardLeft) - cardPadX * 2;
  const int boxH = sc(34);
  const int lblH = sc(16);

  int cardTop = y;
  int inY = cardTop + cardPadY;

  st->rcDirLabel = {inX, inY, inX + inW, inY + lblH};
  inY += lblH + sc(5);

  const int segH = sc(34);
  const int segInset = sc(3);
  const int segGap = sc(3);
  st->rcSegTrack = {inX, inY, inX + inW, inY + segH};
  int segW = (inW - segInset * 2 - segGap) / 2;
  RECT rcFwd{inX + segInset, inY + segInset, inX + segInset + segW, inY + segH - segInset};
  RECT rcRev{rcFwd.right + segGap, inY + segInset, inX + inW - segInset, inY + segH - segInset};
  inY += segH + sc(10);

  if (st->reverseUnsupported) {
    st->rcRevWarn = {inX, inY, inX + inW, inY + sc(18)};
    inY += sc(18) + sc(8);
  } else {
    st->rcRevWarn = {};
  }

  st->rcNameLabel = {inX, inY, inX + inW, inY + lblH};
  inY += lblH + sc(5);
  st->rcNameBox = {inX, inY, inX + inW, inY + boxH};
  inY += boxH + sc(10);

  const int arrowGap = sc(6);
  const int arrowW = sc(18);
  const int portW = (inW - arrowGap * 2 - arrowW) / 2;
  const int rightPortX = inX + inW - portW;

  st->rcLocalPortLabel = {inX, inY, inX + portW, inY + lblH};
  st->rcRemotePortLabel = {rightPortX, inY, rightPortX + portW, inY + lblH};
  inY += lblH + sc(5);

  st->rcLocalPortBox = {inX, inY, inX + portW, inY + boxH};
  st->rcArrow = {inX + portW + arrowGap, inY, rightPortX - arrowGap, inY + boxH};
  st->rcRemotePortBox = {rightPortX, inY, rightPortX + portW, inY + boxH};
  inY += boxH + sc(10);

  st->rcHostLabel = {inX, inY, inX + inW, inY + lblH};
  inY += lblH + sc(5);
  st->rcHostBox = {inX, inY, inX + inW, inY + boxH};
  inY += boxH + sc(10);

  st->rcPreviewBox = {inX, inY, inX + inW, inY + sc(46)};
  inY += sc(46) + cardPadY;
  st->rcCard = {cardLeft, cardTop, cardRight, inY};
  y = inY;

  if (!st->errorMsg.empty()) {
    y += sc(10);
    st->rcErrorBox = {padX, y, W - padX, y + sc(36)};
    y += sc(36);
  } else {
    st->rcErrorBox = {};
  }

  y += sc(12);
  const int btnH = sc(34);
  const int saveW = sc(96);
  const int cancelW = sc(78);
  RECT rcSave{W - padX - saveW, y, W - padX, y + btnH};
  RECT rcCancel{rcSave.left - sc(8) - cancelW, y, rcSave.left - sc(8), y + btnH};
  y += btnH + sc(14);

  st->hits.clear();
  st->hits.push_back({rcFwd, PfHitAction::DIR_FORWARD, true});
  st->hits.push_back({rcRev, PfHitAction::DIR_REVERSE, st->isEdit || !st->reverseUnsupported});
  st->hits.push_back({rcCancel, PfHitAction::CANCEL_BTN, true});
  st->hits.push_back({rcSave, PfHitAction::SAVE_BTN, true});

  st->clientW = W;
  st->clientH = y;

  if (allowResizeWindow && dlg) {
    RECT curCli{};
    ::GetClientRect(dlg, &curCli);
    if ((curCli.right - curCli.left) != st->clientW || (curCli.bottom - curCli.top) != st->clientH) {
      RECT adj{0, 0, st->clientW, st->clientH};
      DWORD style = static_cast<DWORD>(::GetWindowLongPtrW(dlg, GWL_STYLE));
      DWORD exStyle = static_cast<DWORD>(::GetWindowLongPtrW(dlg, GWL_EXSTYLE));
      ::AdjustWindowRectEx(&adj, style, FALSE, exStyle);
      ::SetWindowPos(dlg, nullptr, 0, 0, adj.right - adj.left, adj.bottom - adj.top,
                     SWP_NOMOVE | SWP_NOZORDER | SWP_NOACTIVATE);
    }
  }

  if (repositionEdits) {
    auto placeEdit = [&](HWND ed, const RECT& box) {
      if (!ed) return;
      int padEditX = sc(10);
      int boxW = static_cast<int>(box.right - box.left);
      int boxH = static_cast<int>(box.bottom - box.top);
      int editH = min<int>(boxH - sc(4), max<int>(sc(14), st->editTextH + sc(2)));
      int editY = static_cast<int>(box.top) + (boxH - editH) / 2;
      ::MoveWindow(ed, static_cast<int>(box.left) + padEditX, editY, max<int>(sc(20), boxW - padEditX * 2), editH, TRUE);
    };
    placeEdit(st->edName, st->rcNameBox);
    placeEdit(st->edLocalPort, st->rcLocalPortBox);
    placeEdit(st->edRemotePort, st->rcRemotePortBox);
    placeEdit(st->edHost, st->rcHostBox);
  }
}

void renderPortForwardDialog(HWND hwnd, PortForwardDlgState* st) {
  if (!st) return;
  D2DContext& d2d = getD2D();
  if (!d2d.init()) return;

  RECT cli{};
  ::GetClientRect(hwnd, &cli);
  int cw = max(1, static_cast<int>(cli.right - cli.left));
  int ch = max(1, static_cast<int>(cli.bottom - cli.top));

  if (!st->rt) {
    D2D1_RENDER_TARGET_PROPERTIES props = D2D1::RenderTargetProperties(
        D2D1_RENDER_TARGET_TYPE_DEFAULT,
        D2D1::PixelFormat(DXGI_FORMAT_B8G8R8A8_UNORM, D2D1_ALPHA_MODE_IGNORE),
        96.0f,
        96.0f);
    D2D1_HWND_RENDER_TARGET_PROPERTIES hprops =
        D2D1::HwndRenderTargetProperties(hwnd, D2D1::SizeU(static_cast<UINT32>(cw), static_cast<UINT32>(ch)));
    if (FAILED(d2d.d2dFactory->CreateHwndRenderTarget(props, hprops, &st->rt)) || !st->rt) {
      return;
    }
    st->rt->SetAntialiasMode(D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
    st->rt->SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_CLEARTYPE);
    if (d2d.clearTypeParams) {
      st->rt->SetTextRenderingParams(d2d.clearTypeParams.Get());
    } else if (d2d.crispParams) {
      st->rt->SetTextRenderingParams(d2d.crispParams.Get());
    }
  } else {
    D2D1_SIZE_U sz = st->rt->GetPixelSize();
    if (static_cast<int>(sz.width) != cw || static_cast<int>(sz.height) != ch) {
      st->rt->Resize(D2D1::SizeU(static_cast<UINT32>(cw), static_cast<UINT32>(ch)));
    }
  }

  ID2D1RenderTarget* rt = st->rt.Get();
  const HudThemeColors& th = activeHudTheme(st->lightTheme);
  auto scF = [&](int px) { return static_cast<float>(hud_fmt::scalePx96(px, st->dpi)); };
  auto rcF = [](const RECT& r) {
    return D2D1::RectF(static_cast<float>(r.left), static_cast<float>(r.top),
                       static_cast<float>(r.right), static_cast<float>(r.bottom));
  };

  auto fTitle = createTextFormat(scF(15), DWRITE_FONT_WEIGHT_SEMI_BOLD);
  auto fLabel = createTextFormat(scF(12), DWRITE_FONT_WEIGHT_MEDIUM);
  auto fSub = createTextFormat(scF(11), DWRITE_FONT_WEIGHT_NORMAL);
  auto fWrapSub = createTextFormat(scF(11), DWRITE_FONT_WEIGHT_NORMAL, true,
                                   DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false);
  auto fBtnBold = createTextFormat(scF(12), DWRITE_FONT_WEIGHT_SEMI_BOLD, true,
                                   DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  auto fBtnReg = createTextFormat(scF(12), DWRITE_FONT_WEIGHT_MEDIUM, true,
                                  DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  auto fArrow = createTextFormat(scF(14), DWRITE_FONT_WEIGHT_SEMI_BOLD, true,
                                 DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  rt->BeginDraw();
  D2D1_COLOR_F bgOpaque = th.panelSurface;
  bgOpaque.a = 1.0f;
  rt->Clear(bgOpaque);

  drawTextD2D(rt, st->isEdit ? L"编辑 TCP 端口映射规则" : L"新增 TCP 端口映射规则",
              rcF(st->rcHeaderTitle), fTitle.Get(), th.textPrimary);
  drawTextD2D(rt, L"仅绑定 127.0.0.1 回环地址 · 保存后实时热生效",
              rcF(st->rcHeaderSub), fSub.Get(), th.textMuted);

  {
    ComPtr<ID2D1SolidColorBrush> divBr;
    if (SUCCEEDED(rt->CreateSolidColorBrush(th.hairlineBorder, &divBr)) && divBr) {
      float dy = std::floor(static_cast<float>(st->dividerY)) + 0.5f;
      rt->DrawLine(D2D1::Point2F(0.0f, dy), D2D1::Point2F(static_cast<float>(cw), dy), divBr.Get(), 1.0f);
    }
  }

  const float baseStroke = (st->dpi >= 120) ? max(1.0f, static_cast<float>(st->dpi) / 96.0f * 0.75f) : 1.0f;
  const float focusStroke = max(1.25f, static_cast<float>(st->dpi) / 96.0f);
  const D2D1_COLOR_F focusBorderColor = st->lightTheme ? rgba(113, 113, 122, 0.95f) : rgba(161, 161, 170, 0.85f);

  fillAndStrokeRoundedRect(rt, rcF(st->rcCard), scF(11), th.surfaceSubtle, th.hairlineBorder, baseStroke);

  drawTextD2D(rt, L"映射方向", rcF(st->rcDirLabel), fLabel.Get(), th.textSecondary);
  fillAndStrokeRoundedRect(rt, rcF(st->rcSegTrack), scF(9), th.appBackground, th.hairlineBorder, baseStroke);

  for (size_t i = 0; i < st->hits.size(); ++i) {
    const auto& h = st->hits[i];
    bool hover = (static_cast<int>(i) == st->hoverHitIdx);
    D2D1_RECT_F hr = rcF(h.rc);
    if (h.action == PfHitAction::DIR_FORWARD || h.action == PfHitAction::DIR_REVERSE) {
      bool sel = (h.action == PfHitAction::DIR_REVERSE) ? st->isReverse : !st->isReverse;
      D2D1_COLOR_F fill = sel ? th.accentPrimary : ((hover && h.enabled) ? th.segHoverBg : rgba(0, 0, 0, 0.0f));
      D2D1_COLOR_F fg = sel ? th.accentOnPrimary : (!h.enabled ? th.textMuted : (hover ? th.textPrimary : th.textSecondary));
      D2D1_COLOR_F bd = sel ? th.accentPrimary : rgba(0, 0, 0, 0.0f);
      fillAndStrokeRoundedRect(rt, hr, scF(7), fill, bd, baseStroke);
      const wchar_t* segTxt = (h.action == PfHitAction::DIR_REVERSE) ? L"反向（远端 → 本地）" : L"正向（本地 → 远端）";
      drawTextD2D(rt, segTxt, hr, sel ? fBtnBold.Get() : fBtnReg.Get(), fg);
    } else if (h.action == PfHitAction::CANCEL_BTN) {
      D2D1_COLOR_F fill = hover ? th.chipHoverBg : th.surfaceElevated;
      D2D1_COLOR_F bd = hover ? th.textSecondary : th.hairlineBorder;
      fillAndStrokeRoundedRect(rt, hr, scF(8), fill, bd, baseStroke);
      drawTextD2D(rt, L"取消", hr, fBtnReg.Get(), th.textPrimary);
    } else if (h.action == PfHitAction::SAVE_BTN) {
      D2D1_COLOR_F fill = hover ? th.accentPrimaryHover : th.accentPrimary;
      fillAndStrokeRoundedRect(rt, hr, scF(8), fill, fill, baseStroke);
      drawTextD2D(rt, L"保存规则", hr, fBtnBold.Get(), th.accentOnPrimary);
    }
  }

  if (st->reverseUnsupported) {
    drawTextD2D(rt, L"提示：被控端版本较旧，仅支持正向映射（控制端 → 被控端）",
                rcF(st->rcRevWarn), fSub.Get(), th.statusWarning);
  }

  auto drawInputBox = [&](const RECT& rc, HWND ed) {
    bool foc = (ed != nullptr && st->focusedEdit == ed);
    fillAndStrokeRoundedRect(
        rt, rcF(rc), scF(8), th.appBackground,
        foc ? focusBorderColor : th.hairlineBorder,
        foc ? focusStroke : baseStroke);
  };

  drawTextD2D(rt, L"规则名称（可选）", rcF(st->rcNameLabel), fLabel.Get(), th.textSecondary);
  drawInputBox(st->rcNameBox, st->edName);

  drawTextD2D(rt, st->isReverse ? L"控制端端口（目标）" : L"控制端端口（监听）",
              rcF(st->rcLocalPortLabel), fLabel.Get(), th.textSecondary);
  drawTextD2D(rt, st->isReverse ? L"被控端端口（监听）" : L"被控端端口（目标）",
              rcF(st->rcRemotePortLabel), fLabel.Get(), th.textSecondary);
  drawInputBox(st->rcLocalPortBox, st->edLocalPort);
  drawTextD2D(rt, st->isReverse ? L"←" : L"→", rcF(st->rcArrow), fArrow.Get(), th.textMuted);
  drawInputBox(st->rcRemotePortBox, st->edRemotePort);

  drawTextD2D(rt, st->isReverse ? L"控制端目标地址（通常 127.0.0.1）" : L"被控端目标地址（通常 127.0.0.1）",
              rcF(st->rcHostLabel), fLabel.Get(), th.textSecondary);
  drawInputBox(st->rcHostBox, st->edHost);

  fillAndStrokeRoundedRect(rt, rcF(st->rcPreviewBox), scF(8), th.surfaceElevated, th.hairlineBorder, baseStroke);
  std::string lpStr = readControlUtf8(st->edLocalPort);
  std::string rpStr = readControlUtf8(st->edRemotePort);
  std::string hostStr = readControlUtf8(st->edHost);
  if (lpStr.empty()) lpStr = "控制端端口";
  if (rpStr.empty()) rpStr = "被控端端口";
  if (hostStr.empty()) hostStr = "127.0.0.1";
  std::string previewUtf8 = st->isReverse
      ? ("被控端监听 127.0.0.1:" + rpStr + "  →  转发至 本机 " + hostStr + ":" + lpStr)
      : ("控制端监听 127.0.0.1:" + lpStr + "  →  转发至 被控端 " + hostStr + ":" + rpStr);
  RECT pvInner{
      st->rcPreviewBox.left + hud_fmt::scalePx96(10, st->dpi),
      st->rcPreviewBox.top + hud_fmt::scalePx96(4, st->dpi),
      st->rcPreviewBox.right - hud_fmt::scalePx96(10, st->dpi),
      st->rcPreviewBox.bottom - hud_fmt::scalePx96(4, st->dpi)};
  drawTextD2D(rt, utf8ToWide(previewUtf8), rcF(pvInner), fWrapSub.Get(), th.textSecondary);

  if (!st->errorMsg.empty()) {
    fillAndStrokeRoundedRect(rt, rcF(st->rcErrorBox), scF(8), th.dangerCardBg, th.dangerCardBorder, baseStroke);
    RECT errInner{
        st->rcErrorBox.left + hud_fmt::scalePx96(10, st->dpi),
        st->rcErrorBox.top + hud_fmt::scalePx96(3, st->dpi),
        st->rcErrorBox.right - hud_fmt::scalePx96(10, st->dpi),
        st->rcErrorBox.bottom - hud_fmt::scalePx96(3, st->dpi)};
    drawTextD2D(rt, st->errorMsg, rcF(errInner), fWrapSub.Get(), th.statusDanger);
  }

  HRESULT hrEnd = rt->EndDraw();
  if (hrEnd == D2DERR_RECREATE_TARGET) {
    st->rt.Reset();
  }
}

void submitPortForwardDialog(HWND hwnd, PortForwardDlgState* st) {
  if (!st) return;
  if (st->isReverse && st->reverseUnsupported && !st->isEdit) {
    st->errorMsg = L"当前被控端版本暂不支持反向端口映射";
    layoutPortForwardDialog(hwnd, st, false, true);
    ::InvalidateRect(hwnd, nullptr, FALSE);
    return;
  }

  std::string name = readControlUtf8(st->edName);
  std::string lpStr = readControlUtf8(st->edLocalPort);
  std::string rpStr = readControlUtf8(st->edRemotePort);
  std::string targetHost = readControlUtf8(st->edHost);
  if (targetHost.empty()) targetHost = "127.0.0.1";

  int localP = lpStr.empty() ? 0 : std::atoi(lpStr.c_str());
  int remoteP = rpStr.empty() ? 0 : std::atoi(rpStr.c_str());
  if (localP < 1 || localP > 65535 || remoteP < 1 || remoteP > 65535) {
    st->errorMsg = L"请填写 1 ~ 65535 之间的有效端口号";
    layoutPortForwardDialog(hwnd, st, false, true);
    ::InvalidateRect(hwnd, nullptr, FALSE);
    return;
  }

  PortForwardRule rule{};
  rule.id = st->ruleId;
  if (rule.id.empty()) {
    char idBuf[48];
    std::snprintf(idBuf, sizeof(idBuf), "pf-%llu-%zu",
                  static_cast<unsigned long long>(::GetTickCount64()), st->existingRules.size() + 1);
    rule.id = idBuf;
  }
  rule.name = name;
  rule.direction = st->isReverse ? "reverse" : "forward";
  rule.enabled = st->isEdit ? st->ruleEnabled : true;
  rule.localPort = localP;
  rule.remotePort = remoteP;
  if (st->isReverse) {
    rule.localHost = targetHost;
    rule.remoteHost = "127.0.0.1";
  } else {
    rule.remoteHost = targetHost;
    rule.localHost = "127.0.0.1";
  }

  std::vector<PortForwardRule> cand = st->existingRules;
  bool updated = false;
  if (st->isEdit) {
    for (auto& ex : cand) {
      if (ex.id == rule.id) {
        ex = rule;
        updated = true;
        break;
      }
    }
  }
  if (!updated) {
    cand.push_back(rule);
  }
  std::string errMsg;
  if (!validatePortForwardRules(cand, errMsg)) {
    st->errorMsg = utf8ToWide(errMsg);
    layoutPortForwardDialog(hwnd, st, false, true);
    ::InvalidateRect(hwnd, nullptr, FALSE);
    return;
  }
  st->result = rule;
  st->accepted = true;
  st->done = true;
}

int hitTestPfDialog(const PortForwardDlgState* st, POINT pt) {
  if (!st) return -1;
  for (size_t i = 0; i < st->hits.size(); ++i) {
    if (::PtInRect(&st->hits[i].rc, pt)) {
      return static_cast<int>(i);
    }
  }
  return -1;
}

LRESULT CALLBACK pfDialogWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  auto* st = reinterpret_cast<PortForwardDlgState*>(::GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      st = static_cast<PortForwardDlgState*>(cs->lpCreateParams);
      ::SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(st));
      return ::DefWindowProcW(hwnd, msg, wp, lp);
    }
    case WM_ERASEBKGND:
      return 1;
    case WM_PAINT: {
      PAINTSTRUCT ps{};
      ::BeginPaint(hwnd, &ps);
      renderPortForwardDialog(hwnd, st);
      ::EndPaint(hwnd, &ps);
      return 0;
    }
    case WM_CTLCOLOREDIT: {
      if (st && st->editBgBrush) {
        HDC hdc = reinterpret_cast<HDC>(wp);
        ::SetTextColor(hdc, st->editTextColorRef);
        ::SetBkColor(hdc, st->editBgColorRef);
        return reinterpret_cast<LRESULT>(st->editBgBrush);
      }
      break;
    }
    case WM_MOUSEMOVE: {
      if (!st) break;
      POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
      int idx = hitTestPfDialog(st, pt);
      if (idx != st->hoverHitIdx) {
        st->hoverHitIdx = idx;
        ::InvalidateRect(hwnd, nullptr, FALSE);
      }
      TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
      ::TrackMouseEvent(&tme);
      return 0;
    }
    case WM_MOUSELEAVE:
      if (st && st->hoverHitIdx != -1) {
        st->hoverHitIdx = -1;
        ::InvalidateRect(hwnd, nullptr, FALSE);
      }
      return 0;
    case WM_SETCURSOR:
      if (st && LOWORD(lp) == HTCLIENT && st->hoverHitIdx >= 0 &&
          st->hits[static_cast<size_t>(st->hoverHitIdx)].enabled) {
        ::SetCursor(::LoadCursorW(nullptr, IDC_HAND));
        return TRUE;
      }
      break;
    case WM_LBUTTONDOWN: {
      if (!st) break;
      POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
      int idx = hitTestPfDialog(st, pt);
      if (idx >= 0 && st->hits[static_cast<size_t>(idx)].enabled) {
        st->pressedBtn = true;
        st->pressedHitIdx = idx;
        ::SetCapture(hwnd);
        return 0;
      }
      auto focusIfIn = [&](const RECT& rc, HWND ed) {
        if (ed && ::PtInRect(&rc, pt)) {
          ::SetFocus(ed);
          return true;
        }
        return false;
      };
      if (!focusIfIn(st->rcNameBox, st->edName) &&
          !focusIfIn(st->rcLocalPortBox, st->edLocalPort) &&
          !focusIfIn(st->rcRemotePortBox, st->edRemotePort)) {
        focusIfIn(st->rcHostBox, st->edHost);
      }
      return 0;
    }
    case WM_LBUTTONUP: {
      if (!st || !st->pressedBtn) break;
      int pIdx = st->pressedHitIdx;
      st->pressedBtn = false;
      st->pressedHitIdx = -1;
      ::ReleaseCapture();
      POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
      int uIdx = hitTestPfDialog(st, pt);
      if (pIdx >= 0 && uIdx == pIdx) {
        const auto& hit = st->hits[static_cast<size_t>(uIdx)];
        if (!hit.enabled) return 0;
        switch (hit.action) {
          case PfHitAction::DIR_FORWARD:
            if (st->isReverse) {
              st->isReverse = false;
              st->errorMsg.clear();
              layoutPortForwardDialog(hwnd, st, false, true);
              ::InvalidateRect(hwnd, nullptr, FALSE);
            }
            return 0;
          case PfHitAction::DIR_REVERSE:
            if (!st->isReverse) {
              st->isReverse = true;
              st->errorMsg.clear();
              layoutPortForwardDialog(hwnd, st, false, true);
              ::InvalidateRect(hwnd, nullptr, FALSE);
            }
            return 0;
          case PfHitAction::CANCEL_BTN:
            st->accepted = false;
            st->done = true;
            return 0;
          case PfHitAction::SAVE_BTN:
            submitPortForwardDialog(hwnd, st);
            return 0;
          case PfHitAction::NONE:
            break;
        }
      }
      return 0;
    }
    case WM_COMMAND: {
      int id = LOWORD(wp);
      int code = HIWORD(wp);
      if (id == IDOK && st) {
        submitPortForwardDialog(hwnd, st);
        return 0;
      }
      if (id == IDCANCEL && st) {
        st->accepted = false;
        st->done = true;
        return 0;
      }
      if (st && (id == kIdPfNameEdit || id == kIdPfLocalPortEdit || id == kIdPfRemotePortEdit || id == kIdPfHostEdit)) {
        if (code == EN_SETFOCUS) {
          st->focusedEdit = reinterpret_cast<HWND>(lp);
          ::InvalidateRect(hwnd, nullptr, FALSE);
          if (st->focusedEdit) ::InvalidateRect(st->focusedEdit, nullptr, FALSE);
        } else if (code == EN_KILLFOCUS) {
          if (st->focusedEdit == reinterpret_cast<HWND>(lp)) st->focusedEdit = nullptr;
          ::InvalidateRect(hwnd, nullptr, FALSE);
          HWND ed = reinterpret_cast<HWND>(lp);
          if (ed) ::InvalidateRect(ed, nullptr, FALSE);
        } else if (code == EN_CHANGE) {
          if (!st->errorMsg.empty()) {
            st->errorMsg.clear();
            layoutPortForwardDialog(hwnd, st, false, true);
          }
          ::InvalidateRect(hwnd, nullptr, FALSE);
          HWND ed = reinterpret_cast<HWND>(lp);
          if (ed) ::InvalidateRect(ed, nullptr, FALSE);
        }
      }
      break;
    }
    case WM_CLOSE:
      if (st) {
        st->accepted = false;
        st->done = true;
      }
      return 0;
    default:
      return ::DefWindowProcW(hwnd, msg, wp, lp);
  }
  return ::DefWindowProcW(hwnd, msg, wp, lp);
}

}  // namespace

bool HudOverlay::openPortForwardRuleDialog(const PortForwardRule* existing) {
  if (!hInst_) return false;
  int dpi = currentDpi();
  auto sc = [&](int px) { return scalePx(px, dpi); };

  const wchar_t* kCls = L"LdqPortForwardRuleDialogV2";
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  if (!GetClassInfoExW(hInst_, kCls, &wc)) {
    wc.lpfnWndProc = pfDialogWndProc;
    wc.hInstance = hInst_;
    wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
    wc.hbrBackground = nullptr;
    wc.lpszClassName = kCls;
    RegisterClassExW(&wc);
  }

  const HudThemeColors& th = activeHudTheme(lightTheme_);
  PortForwardDlgState st{};
  st.isEdit = (existing != nullptr);
  st.lightTheme = lightTheme_;
  st.reverseUnsupported = telemetry_.reverseForwardUnsupported;
  st.isReverse = (existing && existing->direction == "reverse");
  if (!st.isEdit && st.reverseUnsupported) {
    st.isReverse = false;
  }
  st.dpi = dpi;
  st.existingRules = cfg_.portForwards;
  if (existing) {
    st.ruleId = existing->id;
    st.ruleEnabled = existing->enabled;
  }
  st.editBgColorRef = toColorRef(th.appBackground);
  st.editTextColorRef = toColorRef(th.textPrimary);
  st.editMutedColorRef = toColorRef(th.textMuted);
  st.editBgBrush = ::CreateSolidBrush(st.editBgColorRef);

  int caretW = (dpi >= 192) ? 2 : 1;
  int caretH = sc(16);
  int caretY = sc(5);
  std::wstring editFontFace = uiFont_.empty() ? L"Segoe UI" : utf8ToWide(uiFont_);
  st.font = CreateFontW(
      -sc(13), 0, 0, 0, FW_NORMAL, FALSE, FALSE, FALSE,
      DEFAULT_CHARSET, OUT_DEFAULT_PRECIS, CLIP_DEFAULT_PRECIS,
      CLEARTYPE_QUALITY, DEFAULT_PITCH | FF_SWISS, editFontFace.c_str());
  if (st.font) {
    HDC tmpDc = ::GetDC(nullptr);
    if (tmpDc) {
      HFONT oldF = static_cast<HFONT>(::SelectObject(tmpDc, st.font));
      TEXTMETRICW tm{};
      if (::GetTextMetricsW(tmpDc, &tm)) {
        st.editTextH = tm.tmHeight;
        int lead = max<int>(0, static_cast<int>(tm.tmInternalLeading));
        int capH = max<int>(sc(12), static_cast<int>(tm.tmAscent) - lead);
        caretH = capH + max<int>(sc(2), static_cast<int>(tm.tmDescent) / 2);
        caretY = max<int>(1, lead);
      }
      ::SelectObject(tmpDc, oldF);
      ::ReleaseDC(nullptr, tmpDc);
    }
  }
  HBITMAP caretBmp = createPaddedCaretBitmap(
      caretW,
      max<int>(sc(14), st.editTextH + sc(2)),
      caretY,
      caretH);

  layoutPortForwardDialog(nullptr, &st, false, false);

  DWORD dwStyle = WS_OVERLAPPED | WS_CAPTION | WS_SYSMENU | WS_CLIPCHILDREN;
  DWORD dwExStyle = WS_EX_DLGMODALFRAME | (topmostApplied_ ? WS_EX_TOPMOST : 0);
  RECT adj{0, 0, st.clientW, st.clientH};
  ::AdjustWindowRectEx(&adj, dwStyle, FALSE, dwExStyle);
  int dlgW = adj.right - adj.left;
  int dlgH = adj.bottom - adj.top;

  RECT parentRc{};
  if (!ownerHwnd_ || !GetWindowRect(ownerHwnd_, &parentRc)) {
    SystemParametersInfoW(SPI_GETWORKAREA, 0, &parentRc, 0);
  }
  int dlgX = parentRc.left + ((parentRc.right - parentRc.left) - dlgW) / 2;
  int dlgY = parentRc.top + ((parentRc.bottom - parentRc.top) - dlgH) / 2;

  modalDialogOpen_ = true;
  if (ownerHwnd_) EnableWindow(ownerHwnd_, FALSE);
  if (panelHwnd_) EnableWindow(panelHwnd_, FALSE);

  HWND dlg = CreateWindowExW(
      dwExStyle,
      kCls,
      existing ? L"编辑 TCP 端口映射规则" : L"新增 TCP 端口映射规则",
      dwStyle | WS_VISIBLE,
      dlgX, dlgY, dlgW, dlgH,
      ownerHwnd_ ? ownerHwnd_ : panelHwnd_,
      nullptr, hInst_, &st);
  if (!dlg) {
    if (caretBmp) DeleteObject(caretBmp);
    if (st.font) DeleteObject(st.font);
    if (st.editBgBrush) DeleteObject(st.editBgBrush);
    if (panelHwnd_) EnableWindow(panelHwnd_, TRUE);
    if (ownerHwnd_) EnableWindow(ownerHwnd_, TRUE);
    modalDialogOpen_ = false;
    return false;
  }
  applyDialogDwmTheme(dlg, lightTheme_);

  auto createInput = [&](int id, const std::wstring& val, DWORD extraStyle, const wchar_t* placeholder) {
    HWND ed = CreateWindowExW(
        0, L"EDIT", val.c_str(),
        WS_CHILD | WS_VISIBLE | WS_TABSTOP | ES_AUTOHSCROLL | extraStyle,
        0, 0, 100, 20, dlg, reinterpret_cast<HMENU>(static_cast<INT_PTR>(id)), hInst_, nullptr);
    if (ed && st.font) {
      SendMessageW(ed, WM_SETFONT, reinterpret_cast<WPARAM>(st.font), TRUE);
    }
    attachPfEditMeta(ed, placeholder, st.editMutedColorRef, st.font, caretBmp, sc(2), sc(4));
    return ed;
  };

  std::wstring nameVal = existing ? utf8ToWide(existing->name) : L"";
  std::wstring lpVal = (existing && existing->localPort > 0) ? std::to_wstring(existing->localPort) : L"";
  std::wstring rpVal = (existing && existing->remotePort > 0) ? std::to_wstring(existing->remotePort) : L"";
  std::wstring defHost = L"127.0.0.1";
  if (existing) {
    const std::string& h = (existing->direction == "reverse") ? existing->localHost : existing->remoteHost;
    if (!h.empty()) defHost = utf8ToWide(h);
  }

  st.edName = createInput(kIdPfNameEdit, nameVal, 0, L"例如 Web / SSH（可选）");
  st.edLocalPort = createInput(kIdPfLocalPortEdit, lpVal, ES_NUMBER, L"如 18080");
  st.edRemotePort = createInput(kIdPfRemotePortEdit, rpVal, ES_NUMBER, L"如 8080");
  st.edHost = createInput(kIdPfHostEdit, defHost, 0, L"127.0.0.1");

  layoutPortForwardDialog(dlg, &st, true, true);
  ::InvalidateRect(dlg, nullptr, FALSE);
  SetFocus(st.edLocalPort);

  MSG msg{};
  while (!st.done) {
    BOOL gm = GetMessageW(&msg, nullptr, 0, 0);
    if (gm <= 0) break;
    if (msg.message == WM_KEYDOWN) {
      if (msg.wParam == VK_ESCAPE) {
        st.accepted = false;
        st.done = true;
        break;
      }
      if (msg.wParam == VK_RETURN) {
        submitPortForwardDialog(dlg, &st);
        continue;
      }
    }
    if (IsDialogMessageW(dlg, &msg)) continue;
    TranslateMessage(&msg);
    DispatchMessageW(&msg);
  }

  st.rt.Reset();
  DestroyWindow(dlg);
  if (caretBmp) {
    DeleteObject(caretBmp);
    caretBmp = nullptr;
  }
  if (st.font) {
    DeleteObject(st.font);
    st.font = nullptr;
  }
  if (st.editBgBrush) {
    DeleteObject(st.editBgBrush);
    st.editBgBrush = nullptr;
  }
  if (panelHwnd_) EnableWindow(panelHwnd_, TRUE);
  if (ownerHwnd_) {
    EnableWindow(ownerHwnd_, TRUE);
    SetForegroundWindow(ownerHwnd_);
  }
  if (panelHwnd_ && panelOpen_) {
    SetForegroundWindow(panelHwnd_);
  }
  modalDialogOpen_ = false;

  if (st.accepted) {
    auto nextRules = cfg_.portForwards;
    bool updated = false;
    if (existing) {
      for (auto& ex : nextRules) {
        if (ex.id == st.result.id) {
          ex = st.result;
          updated = true;
          break;
        }
      }
    }
    if (!updated) {
      nextRules.push_back(st.result);
    }
    cfg_.portForwards = normalizePortForwardRules(std::move(nextRules));
    if (callbacks_.onApplyPortForwards) {
      callbacks_.onApplyPortForwards(cfg_.portForwards);
    }
    rebuildLayouts(currentDpi());
    reposition();
    return true;
  }
  return false;
}

void HudOverlay::syncNetworkDraftFromConfig(bool force) {
  if (!force && networkDraftDirty_) {
    draftHasPassword_ = !cfg_.password.empty() || cfg_.hasPassword || !draftPassword_.empty();
    return;
  }
  draftProtocol_ = cfg_.sessionProtocol.empty() ? "RDP" : cfg_.sessionProtocol;
  draftTransportMode_ = cfg_.transportMode.empty() ? "P2P_FIRST" : cfg_.transportMode;
  draftRelayPoolIds_ = cfg_.relayPoolIds;
  draftHost_ = (cfg_.transportMode == "DIRECT_TCP") ? cfg_.host : "";
  draftPort_ = (cfg_.port > 0) ? cfg_.port : 3389;
  draftUsername_ = cfg_.username;
  draftDomain_ = cfg_.domain;
  if (force) {
    draftPassword_.clear();
  }
  draftHasPassword_ = !cfg_.password.empty() || cfg_.hasPassword || !draftPassword_.empty();
}

bool HudOverlay::hasPendingNetworkChanges() const {
  if (!networkDraftDirty_) return false;
  std::string curProto = cfg_.sessionProtocol.empty() ? "RDP" : cfg_.sessionProtocol;
  std::string curTransport = cfg_.transportMode.empty() ? "P2P_FIRST" : cfg_.transportMode;
  if (draftProtocol_ != curProto || draftTransportMode_ != curTransport) return true;
  if (draftTransportMode_ != "DIRECT_TCP") {
    if (draftRelayPoolIds_ != cfg_.relayPoolIds) return true;
  } else {
    if (draftHost_ != cfg_.host || draftPort_ != (cfg_.port > 0 ? cfg_.port : 3389)) return true;
  }
  if (draftProtocol_ == "RDP") {
    if (draftUsername_ != cfg_.username || draftDomain_ != cfg_.domain || !draftPassword_.empty()) return true;
  }
  return false;
}

std::wstring HudOverlay::currentNetworkBlockerMessage() const {
  bool legacyRelayOk = cfg_.relayPool.empty() && !cfg_.tunnelServer.empty();
  return hud_fmt::validateNetworkChannelBlocker(
      draftProtocol_,
      draftTransportMode_,
      draftHost_,
      draftUsername_,
      draftHasPassword_,
      draftRelayPoolIds_.size(),
      legacyRelayOk,
      cfg_.hasTunnelToken);
}

namespace {

struct NetParamsDlgState {
  int kind = 1;  // 1=creds, 2=direct host+port
  bool lightTheme = false;
  int dpi = 96;
  bool done = false;
  bool accepted = false;
  int hoverHitIdx = -1;
  bool pressedBtn = false;
  int pressedHitIdx = -1;
  int clientW = 390;
  int clientH = 220;
  int editTextH = 16;

  HWND ed1 = nullptr;
  HWND ed2 = nullptr;
  HWND ed3 = nullptr;
  HWND focusedEdit = nullptr;
  HFONT font = nullptr;
  HBRUSH editBgBrush = nullptr;
  COLORREF editBgColorRef = RGB(10, 10, 12);
  COLORREF editTextColorRef = RGB(244, 244, 245);
  COLORREF editMutedColorRef = RGB(113, 113, 122);
  ComPtr<ID2D1HwndRenderTarget> rt;
  std::wstring errorMsg;

  std::string out1;
  std::string out2;
  std::string out3;

  RECT rcHeaderTitle{};
  RECT rcHeaderSub{};
  int dividerY = 0;
  RECT rcCard{};
  RECT rcLbl1{};
  RECT rcBox1{};
  RECT rcLbl2{};
  RECT rcBox2{};
  RECT rcLbl3{};
  RECT rcBox3{};
  RECT rcErrorBox{};
  RECT rcCancelBtn{};
  RECT rcSaveBtn{};
};

void layoutNetParamsDialog(HWND dlg, NetParamsDlgState* st, bool repositionEdits) {
  if (!st) return;
  auto sc = [&](int px) { return hud_fmt::scalePx96(px, st->dpi); };
  const int W = sc(390);
  const int padX = sc(16);
  const int cardPadX = sc(12);
  const int cardPadY = sc(12);
  const int lblH = sc(16);
  const int boxH = sc(34);
  int y = sc(14);

  st->rcHeaderTitle = {padX, y, W - padX, y + sc(22)};
  y += sc(23);
  st->rcHeaderSub = {padX, y, W - padX, y + sc(17)};
  y += sc(22);
  st->dividerY = y;
  y += sc(10);

  int cardTop = y;
  int inX = padX + cardPadX;
  int inW = (W - padX * 2) - cardPadX * 2;
  int inY = cardTop + cardPadY;

  st->rcLbl1 = {inX, inY, inX + inW, inY + lblH};
  inY += lblH + sc(5);
  st->rcBox1 = {inX, inY, inX + inW, inY + boxH};
  inY += boxH;
  inY += sc(10);
  st->rcLbl2 = {inX, inY, inX + inW, inY + lblH};
  inY += lblH + sc(5);
  st->rcBox2 = {inX, inY, inX + inW, inY + boxH};
  inY += boxH;
  st->rcLbl3 = {};
  st->rcBox3 = {};
  if (st->kind == 1) {
    inY += sc(10);
    st->rcLbl3 = {inX, inY, inX + inW, inY + lblH};
    inY += lblH + sc(5);
    st->rcBox3 = {inX, inY, inX + inW, inY + boxH};
    inY += boxH;
  }

  inY += cardPadY;
  st->rcCard = {padX, cardTop, W - padX, inY};
  y = inY;

  if (!st->errorMsg.empty()) {
    y += sc(10);
    st->rcErrorBox = {padX, y, W - padX, y + sc(34)};
    y += sc(34);
  } else {
    st->rcErrorBox = {};
  }

  y += sc(12);
  int btnH = sc(34);
  int saveW = sc(92);
  int cancelW = sc(78);
  int btnGap = sc(8);
  st->rcSaveBtn = {W - padX - saveW, y, W - padX, y + btnH};
  st->rcCancelBtn = {st->rcSaveBtn.left - btnGap - cancelW, y, st->rcSaveBtn.left - btnGap, y + btnH};
  y += btnH + sc(14);
  st->clientW = W;
  st->clientH = y;

  if (dlg && repositionEdits) {
    auto placeEdit = [&](HWND ed, const RECT& rc) {
      if (!ed) return;
      if (rc.right <= rc.left) {
        ::ShowWindow(ed, SW_HIDE);
        return;
      }
      int eh = min(max(sc(16), st->editTextH), max(sc(16), static_cast<int>(rc.bottom - rc.top) - sc(6)));
      int ey = static_cast<int>(rc.top) + (static_cast<int>(rc.bottom - rc.top) - eh) / 2;
      ::MoveWindow(ed, static_cast<int>(rc.left) + sc(10), ey,
                   max(sc(20), static_cast<int>(rc.right - rc.left) - sc(20)), eh, TRUE);
      ::ShowWindow(ed, SW_SHOW);
    };
    placeEdit(st->ed1, st->rcBox1);
    placeEdit(st->ed2, st->rcBox2);
    placeEdit(st->ed3, st->rcBox3);
  }
}

void renderNetParamsDialog(HWND hwnd, NetParamsDlgState* st) {
  if (!st) return;
  D2DContext& d2d = getD2D();
  if (!d2d.init()) return;
  RECT cli{};
  ::GetClientRect(hwnd, &cli);
  int cw = max(1, static_cast<int>(cli.right - cli.left));
  int ch = max(1, static_cast<int>(cli.bottom - cli.top));
  if (!st->rt) {
    D2D1_RENDER_TARGET_PROPERTIES props = D2D1::RenderTargetProperties(
        D2D1_RENDER_TARGET_TYPE_DEFAULT,
        D2D1::PixelFormat(DXGI_FORMAT_B8G8R8A8_UNORM, D2D1_ALPHA_MODE_IGNORE), 96.0f, 96.0f);
    D2D1_HWND_RENDER_TARGET_PROPERTIES hprops = D2D1::HwndRenderTargetProperties(hwnd, D2D1::SizeU(cw, ch));
    if (FAILED(d2d.d2dFactory->CreateHwndRenderTarget(props, hprops, &st->rt)) || !st->rt) return;
    st->rt->SetAntialiasMode(D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
    st->rt->SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_CLEARTYPE);
    if (d2d.clearTypeParams) {
      st->rt->SetTextRenderingParams(d2d.clearTypeParams.Get());
    }
  } else {
    st->rt->Resize(D2D1::SizeU(cw, ch));
  }
  ID2D1RenderTarget* rt = st->rt.Get();
  const HudThemeColors& th = activeHudTheme(st->lightTheme);
  auto scF = [&](int px) { return static_cast<float>(hud_fmt::scalePx96(px, st->dpi)); };
  auto rcF = [](const RECT& r) {
    return D2D1::RectF(static_cast<float>(r.left), static_cast<float>(r.top),
                       static_cast<float>(r.right), static_cast<float>(r.bottom));
  };
  auto fTitle = createTextFormat(scF(15), DWRITE_FONT_WEIGHT_SEMI_BOLD);
  auto fLabel = createTextFormat(scF(12), DWRITE_FONT_WEIGHT_MEDIUM);
  auto fSub = createTextFormat(scF(11), DWRITE_FONT_WEIGHT_NORMAL);
  auto fBtnBold = createTextFormat(scF(12), DWRITE_FONT_WEIGHT_SEMI_BOLD, true, DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  auto fBtnReg = createTextFormat(scF(12), DWRITE_FONT_WEIGHT_MEDIUM, true, DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  const wchar_t* title = (st->kind == 1) ? L"编辑 Windows RDP 凭据" : L"修改 RDP 直连目标";
  const wchar_t* sub = L"修改后将在卡片内点击「应用并重连」时生效";

  rt->BeginDraw();
  D2D1_COLOR_F bgOpaque = th.panelSurface;
  bgOpaque.a = 1.0f;
  rt->Clear(bgOpaque);

  drawTextD2D(rt, title, rcF(st->rcHeaderTitle), fTitle.Get(), th.textPrimary);
  drawTextD2D(rt, sub, rcF(st->rcHeaderSub), fSub.Get(), th.textMuted);
  ComPtr<ID2D1SolidColorBrush> divBr;
  if (SUCCEEDED(rt->CreateSolidColorBrush(th.hairlineBorder, &divBr)) && divBr) {
    float dy = std::floor(static_cast<float>(st->dividerY)) + 0.5f;
    rt->DrawLine({0.0f, dy}, {static_cast<float>(cw), dy}, divBr.Get(), 1.0f);
  }
  fillAndStrokeRoundedRect(rt, rcF(st->rcCard), scF(11), th.surfaceSubtle, th.hairlineBorder, 1.0f);

  auto drawInputBox = [&](const RECT& rc, HWND ed) {
    bool foc = (ed != nullptr && st->focusedEdit == ed);
    fillAndStrokeRoundedRect(rt, rcF(rc), scF(8), th.appBackground,
                             foc ? (st->lightTheme ? rgba(113, 113, 122, 0.95f) : rgba(161, 161, 170, 0.85f)) : th.hairlineBorder,
                             foc ? 1.25f : 1.0f);
  };
  if (st->kind == 1) {
    drawTextD2D(rt, L"Windows 用户名", rcF(st->rcLbl1), fLabel.Get(), th.textSecondary);
    drawInputBox(st->rcBox1, st->ed1);
    drawTextD2D(rt, L"域（可选）", rcF(st->rcLbl2), fLabel.Get(), th.textSecondary);
    drawInputBox(st->rcBox2, st->ed2);
    drawTextD2D(rt, L"Windows RDP 登录密码（留空保持原密码）", rcF(st->rcLbl3), fLabel.Get(), th.textSecondary);
    drawInputBox(st->rcBox3, st->ed3);
  } else {
    drawTextD2D(rt, L"被控设备 IP / 域名", rcF(st->rcLbl1), fLabel.Get(), th.textSecondary);
    drawInputBox(st->rcBox1, st->ed1);
    drawTextD2D(rt, L"RDP 端口", rcF(st->rcLbl2), fLabel.Get(), th.textSecondary);
    drawInputBox(st->rcBox2, st->ed2);
  }

  fillAndStrokeRoundedRect(rt, rcF(st->rcCancelBtn), scF(8),
                           (st->hoverHitIdx == 0) ? th.chipHoverBg : th.surfaceElevated,
                           (st->hoverHitIdx == 0) ? th.textSecondary : th.hairlineBorder, 1.0f);
  drawTextD2D(rt, L"取消", rcF(st->rcCancelBtn), fBtnReg.Get(), th.textPrimary);

  D2D1_COLOR_F saveFill = (st->hoverHitIdx == 1) ? th.accentPrimaryHover : th.accentPrimary;
  fillAndStrokeRoundedRect(rt, rcF(st->rcSaveBtn), scF(8), saveFill, saveFill, 1.0f);
  drawTextD2D(rt, L"确定", rcF(st->rcSaveBtn), fBtnBold.Get(), th.accentOnPrimary);

  if (rt->EndDraw() == D2DERR_RECREATE_TARGET) st->rt.Reset();
}

LRESULT CALLBACK netParamsDlgWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  auto* st = reinterpret_cast<NetParamsDlgState*>(::GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      st = static_cast<NetParamsDlgState*>(cs->lpCreateParams);
      ::SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(st));
      return TRUE;
    }
    case WM_PAINT: {
      PAINTSTRUCT ps{};
      ::BeginPaint(hwnd, &ps);
      renderNetParamsDialog(hwnd, st);
      ::EndPaint(hwnd, &ps);
      return 0;
    }
    case WM_CTLCOLOREDIT:
      if (st && st->editBgBrush) {
        HDC hdc = reinterpret_cast<HDC>(wp);
        ::SetBkColor(hdc, st->editBgColorRef);
        ::SetTextColor(hdc, st->editTextColorRef);
        return reinterpret_cast<LRESULT>(st->editBgBrush);
      }
      break;
    case WM_MOUSEMOVE:
      if (st) {
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        int hit = ::PtInRect(&st->rcCancelBtn, pt) ? 0 : (::PtInRect(&st->rcSaveBtn, pt) ? 1 : -1);
        if (hit != st->hoverHitIdx) {
          st->hoverHitIdx = hit;
          ::InvalidateRect(hwnd, nullptr, FALSE);
        }
      }
      return 0;
    case WM_LBUTTONUP:
      if (st) {
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        if (::PtInRect(&st->rcCancelBtn, pt)) {
          st->accepted = false;
          st->done = true;
        } else if (::PtInRect(&st->rcSaveBtn, pt)) {
          st->out1 = readControlUtf8(st->ed1);
          st->out2 = readControlUtf8(st->ed2);
          st->out3 = readControlUtf8(st->ed3);
          st->accepted = true;
          st->done = true;
        }
      }
      return 0;
    case WM_COMMAND: {
      int id = LOWORD(wp);
      int code = HIWORD(wp);
      if (id == IDOK && st) {
        st->out1 = readControlUtf8(st->ed1);
        st->out2 = readControlUtf8(st->ed2);
        st->out3 = readControlUtf8(st->ed3);
        st->accepted = true;
        st->done = true;
        return 0;
      }
      if (id == IDCANCEL && st) {
        st->accepted = false;
        st->done = true;
        return 0;
      }
      if (st && (code == EN_SETFOCUS || code == EN_KILLFOCUS)) {
        st->focusedEdit = (code == EN_SETFOCUS) ? reinterpret_cast<HWND>(lp) : nullptr;
        ::InvalidateRect(hwnd, nullptr, FALSE);
      }
      break;
    }
    case WM_CLOSE:
      if (st) {
        st->accepted = false;
        st->done = true;
      }
      return 0;
    default:
      return ::DefWindowProcW(hwnd, msg, wp, lp);
  }
  return ::DefWindowProcW(hwnd, msg, wp, lp);
}

}  // namespace

bool HudOverlay::openNetworkParamsEditDialog(int kind) {
  if (!hInst_ || (kind != 1 && kind != 2)) return false;
  int dpi = currentDpi();
  auto sc = [&](int px) { return scalePx(px, dpi); };

  const wchar_t* kCls = L"LdqNetParamsEditDialogV1";
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  if (!GetClassInfoExW(hInst_, kCls, &wc)) {
    wc.lpfnWndProc = netParamsDlgWndProc;
    wc.hInstance = hInst_;
    wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
    wc.lpszClassName = kCls;
    RegisterClassExW(&wc);
  }

  const HudThemeColors& th = activeHudTheme(lightTheme_);
  NetParamsDlgState st{};
  st.kind = kind;
  st.lightTheme = lightTheme_;
  st.dpi = dpi;
  st.editBgColorRef = toColorRef(th.appBackground);
  st.editTextColorRef = toColorRef(th.textPrimary);
  st.editMutedColorRef = toColorRef(th.textMuted);
  st.editBgBrush = ::CreateSolidBrush(st.editBgColorRef);
  std::wstring editFontFace = uiFont_.empty() ? L"Segoe UI" : utf8ToWide(uiFont_);
  st.font = CreateFontW(-sc(13), 0, 0, 0, FW_NORMAL, FALSE, FALSE, FALSE,
                        DEFAULT_CHARSET, OUT_DEFAULT_PRECIS, CLIP_DEFAULT_PRECIS,
                        CLEARTYPE_QUALITY, DEFAULT_PITCH | FF_SWISS, editFontFace.c_str());
  HBITMAP caretBmp = createPaddedCaretBitmap((dpi >= 192) ? 2 : 1, sc(18), sc(1), sc(16));
  layoutNetParamsDialog(nullptr, &st, false);

  DWORD dwStyle = WS_OVERLAPPED | WS_CAPTION | WS_SYSMENU | WS_CLIPCHILDREN;
  DWORD dwExStyle = WS_EX_DLGMODALFRAME | (topmostApplied_ ? WS_EX_TOPMOST : 0);
  RECT adj{0, 0, st.clientW, st.clientH};
  ::AdjustWindowRectEx(&adj, dwStyle, FALSE, dwExStyle);
  RECT parentRc{};
  if (!ownerHwnd_ || !GetWindowRect(ownerHwnd_, &parentRc)) {
    SystemParametersInfoW(SPI_GETWORKAREA, 0, &parentRc, 0);
  }
  int dlgW = adj.right - adj.left;
  int dlgH = adj.bottom - adj.top;
  int dlgX = parentRc.left + ((parentRc.right - parentRc.left) - dlgW) / 2;
  int dlgY = parentRc.top + ((parentRc.bottom - parentRc.top) - dlgH) / 2;

  modalDialogOpen_ = true;
  if (ownerHwnd_) EnableWindow(ownerHwnd_, FALSE);
  if (panelHwnd_) EnableWindow(panelHwnd_, FALSE);

  HWND dlg = CreateWindowExW(
      dwExStyle, kCls,
      kind == 1 ? L"编辑 Windows RDP 凭据" : L"修改 RDP 直连目标",
      dwStyle | WS_VISIBLE, dlgX, dlgY, dlgW, dlgH, ownerHwnd_ ? ownerHwnd_ : panelHwnd_, nullptr, hInst_, &st);
  if (!dlg) {
    if (caretBmp) DeleteObject(caretBmp);
    if (st.font) DeleteObject(st.font);
    if (st.editBgBrush) DeleteObject(st.editBgBrush);
    if (panelHwnd_) EnableWindow(panelHwnd_, TRUE);
    if (ownerHwnd_) EnableWindow(ownerHwnd_, TRUE);
    modalDialogOpen_ = false;
    return false;
  }
  applyDialogDwmTheme(dlg, lightTheme_);

  auto createEd = [&](const std::wstring& val, DWORD extraStyle, const wchar_t* ph) {
    HWND ed = CreateWindowExW(0, L"EDIT", val.c_str(), WS_CHILD | WS_VISIBLE | WS_TABSTOP | ES_AUTOHSCROLL | extraStyle,
                              0, 0, 100, 20, dlg, nullptr, hInst_, nullptr);
    if (ed && st.font) SendMessageW(ed, WM_SETFONT, reinterpret_cast<WPARAM>(st.font), TRUE);
    attachPfEditMeta(ed, ph, st.editMutedColorRef, st.font, caretBmp, sc(2), sc(4));
    return ed;
  };
  if (kind == 1) {
    st.ed1 = createEd(utf8ToWide(draftUsername_), 0, L"Administrator");
    st.ed2 = createEd(utf8ToWide(draftDomain_), 0, L"可选");
    st.ed3 = createEd(utf8ToWide(draftPassword_), ES_PASSWORD, draftHasPassword_ ? L"已配置，留空保持不变" : L"登录密码");
  } else {
    st.ed1 = createEd(utf8ToWide(draftHost_), 0, L"192.168.1.10");
    st.ed2 = createEd(std::to_wstring(draftPort_ > 0 ? draftPort_ : 3389), ES_NUMBER, L"3389");
  }

  layoutNetParamsDialog(dlg, &st, true);
  ::InvalidateRect(dlg, nullptr, FALSE);
  SetFocus(st.ed1);

  MSG msg{};
  while (!st.done) {
    BOOL gm = GetMessageW(&msg, nullptr, 0, 0);
    if (gm <= 0) break;
    if (msg.message == WM_KEYDOWN && msg.wParam == VK_ESCAPE) {
      st.accepted = false;
      st.done = true;
      break;
    }
    if (IsDialogMessageW(dlg, &msg)) continue;
    TranslateMessage(&msg);
    DispatchMessageW(&msg);
  }
  st.rt.Reset();
  DestroyWindow(dlg);
  if (caretBmp) DeleteObject(caretBmp);
  if (st.font) DeleteObject(st.font);
  if (st.editBgBrush) DeleteObject(st.editBgBrush);
  if (panelHwnd_) EnableWindow(panelHwnd_, TRUE);
  if (ownerHwnd_) {
    EnableWindow(ownerHwnd_, TRUE);
    SetForegroundWindow(ownerHwnd_);
  }
  if (panelHwnd_ && panelOpen_) SetForegroundWindow(panelHwnd_);
  modalDialogOpen_ = false;

  if (st.accepted) {
    if (kind == 1) {
      draftUsername_ = st.out1;
      draftDomain_ = st.out2;
      if (!st.out3.empty()) {
        draftPassword_ = st.out3;
        draftHasPassword_ = true;
      }
    } else {
      draftHost_ = st.out1;
      int p = st.out2.empty() ? 3389 : std::atoi(st.out2.c_str());
      if (p >= 1 && p <= 65535) draftPort_ = p;
    }
    networkDraftDirty_ = true;
    rebuildPanelLayout(currentDpi());
    repositionPanel();
    return true;
  }
  return false;
}

void HudOverlay::renderWaitModal(int winX, int winY) {
  if (!waitHwnd_ || waitW_ <= 0 || waitH_ <= 0) return;
  int dpi = currentDpi();
  LayeredRenderSurface surface;
  if (!surface.begin(waitW_, waitH_)) return;
  ID2D1RenderTarget* rt = surface.rt.Get();
  const HudThemeColors& th = activeHudTheme(lightTheme_);

  const float w = static_cast<float>(waitW_);
  const float h = static_cast<float>(waitH_);
  const D2D1_COLOR_F cardBg = lightTheme_ ? rgba(255, 255, 255, 0.96f) : rgba(19, 19, 22, 0.96f);
  fillAndStrokeRoundedRect(
      rt,
      D2D1::RectF(0.0f, 0.0f, w, h),
      static_cast<float>(scalePx(16, dpi)),
      cardBg,
      th.panelBorder,
      1.0f);

  auto fBadge = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true);
  auto fTitle = createTextFormat(static_cast<float>(scalePx(16, dpi)), DWRITE_FONT_WEIGHT_BOLD, true);
  auto fSub   = createTextFormat(static_cast<float>(scalePx(13, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true,
                                 DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_NEAR, false);
  auto fTimer = createTextFormat(static_cast<float>(scalePx(12, dpi)), DWRITE_FONT_WEIGHT_NORMAL, true);
  auto fBtn   = createTextFormat(static_cast<float>(scalePx(13, dpi)), DWRITE_FONT_WEIGHT_MEDIUM, true,
                                 DWRITE_TEXT_ALIGNMENT_CENTER);

  const float pad = static_cast<float>(scalePx(20, dpi));
  const float yBadge = static_cast<float>(scalePx(18, dpi));
  const float badgeH = static_cast<float>(scalePx(24, dpi));
  const bool isConnectingOnly = !isHostUpdating_ && !isReconnecting_ && !isSessionEnded_;
  const D2D1_COLOR_F accentColor = isSessionEnded_ ? th.statusDanger : (isConnectingOnly ? th.accentPrimary : th.statusWarning);
  const D2D1_COLOR_F badgeFill = isSessionEnded_
      ? th.dangerCardBg
      : (isConnectingOnly ? th.waitConnectingBadgeBg : th.warnCardBg);
  const D2D1_COLOR_F badgeStroke = isSessionEnded_
      ? th.dangerCardBorder
      : (isConnectingOnly ? th.waitConnectingBadgeBd : th.warnCardBorder);

  const float dotSz = static_cast<float>(scalePx(7, dpi));

  const wchar_t* badgeText = nullptr;
  std::wstring titleText;
  std::wstring subText;
  if (isSessionEnded_) {
    if (sessionEndedReason_ == "taken_over") {
      badgeText = L"已被接管";
      titleText = L"当前远控已被接管";
      subText = L"已有其他设备接管当前控制权";
    } else if (sessionEndedReason_ == "consent_rejected") {
      badgeText = L"未获授权";
      titleText = L"未开启屏幕共享";
      subText = L"对方拒绝了屏幕共享授权";
    } else if (sessionEndedReason_ == "consent_timeout") {
      badgeText = L"请求超时";
      titleText = L"等待确认超时";
      subText = L"等待对方确认屏幕共享超时";
    } else if (sessionEndedReason_ == "host_locked") {
      badgeText = L"设备锁屏";
      titleText = L"被控端已锁屏";
      subText = L"被控端已锁屏，无法启用屏幕共享";
    } else if (sessionEndedReason_ == "control_denied") {
      badgeText = L"未允许控制";
      titleText = L"对方未允许控制";
      subText = L"对方未允许你控制此设备";
    } else if (sessionEndedReason_ == "peer_unpaired") {
      badgeText = L"配对已解除";
      titleText = L"对方已解除配对";
      subText = L"对方已解除与本机的配对，连接已断开";
    } else {
      badgeText = L"已被断开";
      titleText = L"远控连接已断开";
      subText = L"远程会话已结束";
    }
    if (!statusNotice_.empty()) {
      subText = utf8ToWide(statusNotice_);
    }
  } else if (isHostUpdating_) {
    badgeText = L"更新维护中";
    titleText = L"被控端更新中";
    subText = !statusNotice_.empty() ? utf8ToWide(statusNotice_) : L"更新完成后将自动重连";
  } else if (isReconnecting_) {
    badgeText = L"自动重连中";
    titleText = L"连接中断，正在重连";
    subText = !statusNotice_.empty() ? utf8ToWide(statusNotice_) : L"网络波动，正在尝试恢复";
  } else {
    badgeText = L"连接中";
    titleText = !cfg_.profileName.empty() ? (L"正在连接 " + utf8ToWide(cfg_.profileName)) : L"正在连接主机";
    subText = !statusNotice_.empty() ? utf8ToWide(statusNotice_) : L"正在建立安全连接";
  }

  const int measuredBadgeW = measureTextPxDWrite(badgeText ? badgeText : L"", fBadge.Get());
  const float minBadgeW = static_cast<float>(scalePx(isConnectingOnly ? 78 : (isSessionEnded_ ? 92 : 104), dpi));
  const float badgeW = max(minBadgeW, static_cast<float>(scalePx(34, dpi) + measuredBadgeW));
  D2D1_RECT_F badgeRc{pad, yBadge, pad + badgeW, yBadge + badgeH};
  fillAndStrokeRoundedRect(rt, badgeRc, badgeH * 0.5f, badgeFill, badgeStroke, 1.0f);
  fillCircle(rt, pad + static_cast<float>(scalePx(10, dpi)), yBadge + (badgeH - dotSz) * 0.5f, dotSz, accentColor);

  drawTextD2D(
      rt,
      badgeText,
      D2D1::RectF(pad + static_cast<float>(scalePx(22, dpi)), yBadge, badgeRc.right - scalePx(8, dpi), badgeRc.bottom),
      fBadge.Get(),
      accentColor);

  const float yTitle = yBadge + badgeH + static_cast<float>(scalePx(9, dpi));
  drawTextD2D(
      rt,
      titleText.c_str(),
      D2D1::RectF(pad, yTitle, w - pad, yTitle + static_cast<float>(scalePx(24, dpi))),
      fTitle.Get(),
      th.textPrimary);

  const float ySub = yTitle + static_cast<float>(scalePx(26, dpi));
  drawTextD2D(
      rt,
      subText.c_str(),
      D2D1::RectF(pad, ySub, w - pad, ySub + static_cast<float>(scalePx(32, dpi))),
      fSub.Get(),
      th.textSecondary);

  const float yPill = ySub + static_cast<float>(scalePx(34, dpi));
  const float pillH = static_cast<float>(scalePx(32, dpi));
  D2D1_RECT_F pillRc{pad, yPill, w - pad, yPill + pillH};
  fillAndStrokeRoundedRect(
      rt,
      pillRc,
      static_cast<float>(scalePx(8, dpi)),
      th.surfaceElevated,
      th.hairlineBorder,
      1.0f);
  wchar_t waitBuf[64]{};
  float textStartX = pillRc.left + static_cast<float>(scalePx(24, dpi));
  if (isSessionEnded_) {
    fillCircle(rt, pillRc.left + static_cast<float>(scalePx(10, dpi)), yPill + (pillH - dotSz) * 0.5f, dotSz, accentColor);
    if (sessionEndedReason_ == "control_denied") {
      std::swprintf(waitBuf, 64, L"请在对方设备开启「允许控制本机」后重试");
    } else if (sessionEndedReason_ == "peer_unpaired") {
      std::swprintf(waitBuf, 64, L"如需继续控制请重新添加并配对设备");
    } else {
      std::swprintf(waitBuf, 64, L"自动重连已暂停，可手动重新接管");
    }
  } else {
    // 14dp rotating progress spinner matching Android SessionStatusModalCard.
    const float spinR = static_cast<float>(scalePx(7, dpi));
    const float spinStroke = max(1.8f, static_cast<float>(scalePx(2, dpi)));
    const float spinCx = pillRc.left + static_cast<float>(scalePx(17, dpi));
    const float spinCy = yPill + pillH * 0.5f;
    textStartX = spinCx + spinR + static_cast<float>(scalePx(8, dpi));
    D2D1_COLOR_F trackCol = D2D1::ColorF(accentColor.r, accentColor.g, accentColor.b, 0.22f);
    ComPtr<ID2D1SolidColorBrush> trackBr;
    if (SUCCEEDED(rt->CreateSolidColorBrush(trackCol, &trackBr)) && trackBr) {
      rt->DrawEllipse(D2D1::Ellipse(D2D1::Point2F(spinCx, spinCy), spinR, spinR), trackBr.Get(), spinStroke);
    }
    D2DContext& ctx = getD2D();
    if (!ctx.roundStrokeStyle && ctx.d2dFactory) {
      D2D1_STROKE_STYLE_PROPERTIES props{};
      props.startCap = D2D1_CAP_STYLE_ROUND;
      props.endCap = D2D1_CAP_STYLE_ROUND;
      props.lineJoin = D2D1_LINE_JOIN_ROUND;
      ctx.d2dFactory->CreateStrokeStyle(props, nullptr, 0, &ctx.roundStrokeStyle);
    }
    ComPtr<ID2D1SolidColorBrush> spinBr;
    if (SUCCEEDED(rt->CreateSolidColorBrush(accentColor, &spinBr)) && spinBr && ctx.d2dFactory) {
      constexpr float kArcSweep = 4.36f; // ~250 deg
      const float a0 = waitSpinnerPhase_;
      const float a1 = a0 + kArcSweep;
      ComPtr<ID2D1PathGeometry> arcGeom;
      if (SUCCEEDED(ctx.d2dFactory->CreatePathGeometry(&arcGeom)) && arcGeom) {
        ComPtr<ID2D1GeometrySink> sink;
        if (SUCCEEDED(arcGeom->Open(&sink)) && sink) {
          sink->BeginFigure(D2D1::Point2F(spinCx + spinR * std::cos(a0), spinCy + spinR * std::sin(a0)), D2D1_FIGURE_BEGIN_HOLLOW);
          D2D1_ARC_SEGMENT seg{};
          seg.point = D2D1::Point2F(spinCx + spinR * std::cos(a1), spinCy + spinR * std::sin(a1));
          seg.size = D2D1::SizeF(spinR, spinR);
          seg.rotationAngle = 0.0f;
          seg.sweepDirection = D2D1_SWEEP_DIRECTION_CLOCKWISE;
          seg.arcSize = D2D1_ARC_SIZE_LARGE;
          sink->AddArc(seg);
          sink->EndFigure(D2D1_FIGURE_END_OPEN);
          if (SUCCEEDED(sink->Close())) {
            rt->DrawGeometry(arcGeom.Get(), spinBr.Get(), spinStroke, ctx.roundStrokeStyle.Get());
          }
        }
      }
    }
    int sec = max(0, hostUpdatingWaitSec_);
    std::swprintf(waitBuf, 64, L"已等待 %02d:%02d", sec / 60, sec % 60);
  }
  drawTextD2D(
      rt,
      waitBuf,
      D2D1::RectF(textStartX, pillRc.top,
                  pillRc.right - static_cast<float>(scalePx(10, dpi)), pillRc.bottom),
      fTimer.Get(),
      th.textPrimary);

  // Bottom action buttons aligned with Android SessionStatusModalCard.
  D2D1_RECT_F exitRc{
      static_cast<float>(waitExitRc_.left), static_cast<float>(waitExitRc_.top),
      static_cast<float>(waitExitRc_.right), static_cast<float>(waitExitRc_.bottom)};
  if (isConnectingOnly) {
    fillAndStrokeRoundedRect(
        rt,
        exitRc,
        static_cast<float>(scalePx(9, dpi)),
        (waitHoverBtn_ == 0) ? th.waitCancelHoverBg : th.surfaceElevated,
        th.panelBorder,
        1.0f);
    drawTextD2D(rt, L"取消", exitRc, fBtn.Get(), th.textPrimary);
  } else {
    fillAndStrokeRoundedRect(
        rt,
        exitRc,
        static_cast<float>(scalePx(9, dpi)),
        (waitHoverBtn_ == 0) ? th.dangerBtnHoverBg : th.dangerBtnBg,
        th.dangerCardBorder,
        1.0f);
    drawTextD2D(rt, isSessionEnded_ ? L"退出会话" : L"退出", exitRc, fBtn.Get(), th.statusDanger);
  }

  if (isWaitPrimaryButtonVisible() && waitRetryRc_.right > waitRetryRc_.left) {
    D2D1_RECT_F retryRc{
        static_cast<float>(waitRetryRc_.left), static_cast<float>(waitRetryRc_.top),
        static_cast<float>(waitRetryRc_.right), static_cast<float>(waitRetryRc_.bottom)};
    fillAndStrokeRoundedRect(
        rt,
        retryRc,
        static_cast<float>(scalePx(9, dpi)),
        (waitHoverBtn_ == 1) ? th.accentPrimaryHover : th.accentPrimary,
        th.borderStrong,
        1.0f);
    const wchar_t* retryLabel = isSessionEnded_ ? L"重新接管" : L"立即重试";
    drawTextD2D(rt, retryLabel, retryRc, fBtn.Get(), th.accentOnPrimary);
  }

  surface.commit(waitHwnd_, winX, winY);
}

LRESULT CALLBACK HudOverlay::waitWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  HudOverlay* self = reinterpret_cast<HudOverlay*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<HudOverlay*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      return TRUE;
    }
    case WM_TIMER:
      if (self && wp == kTimerWaitSpinner) {
        self->tickWaitSpinner();
        return 0;
      }
      break;
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    case WM_MOUSEMOVE:
      if (self) {
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        int hit = self->hitTestWaitModal(pt);
        if (hit != self->waitHoverBtn_) {
          self->waitHoverBtn_ = hit;
          self->repositionWaitModal();
        }
        TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
        TrackMouseEvent(&tme);
      }
      return 0;
    case WM_MOUSELEAVE:
      if (self && self->waitHoverBtn_ != -1) {
        self->waitHoverBtn_ = -1;
        self->repositionWaitModal();
      }
      return 0;
    case WM_LBUTTONDOWN:
      if (self) {
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        int hit = self->hitTestWaitModal(pt);
        if (hit == 0 && self->callbacks_.onDisconnect) {
          self->callbacks_.onDisconnect();
        } else if (hit == 1 && self->callbacks_.onRetryReconnect) {
          self->callbacks_.onRetryReconnect();
        }
      }
      return 0;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return DefWindowProcW(hwnd, msg, wp, lp);
}

LRESULT CALLBACK HudOverlay::floatingWndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  HudOverlay* self = reinterpret_cast<HudOverlay*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  switch (msg) {
    case WM_NCCREATE: {
      auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
      self = static_cast<HudOverlay*>(cs->lpCreateParams);
      SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
      return TRUE;
    }
    case WM_MOUSEACTIVATE:
      return MA_NOACTIVATE;
    case WM_SETCURSOR:
      if (self && LOWORD(lp) == HTCLIENT) {
        if (self->floatingDockEdge_ != stream::FloatingDockEdge::NONE) {
          SetCursor(LoadCursorW(nullptr, IDC_HAND));
          return TRUE;
        }
        POINT pt{};
        GetCursorPos(&pt);
        ScreenToClient(hwnd, &pt);
        if (self->hitTestFloatingButton(pt) >= 0) {
          SetCursor(LoadCursorW(nullptr, IDC_HAND));
          return TRUE;
        }
        LRESULT borderHit = self->hitTestFloatingBorder(pt, self->floatingW_, self->floatingH_, self->currentDpi());
        LPCWSTR curId = IDC_ARROW;
        switch (borderHit) {
          case HTTOPLEFT:
          case HTBOTTOMRIGHT: curId = IDC_SIZENWSE; break;
          case HTTOPRIGHT:
          case HTBOTTOMLEFT: curId = IDC_SIZENESW; break;
          case HTLEFT:
          case HTRIGHT: curId = IDC_SIZEWE; break;
          case HTTOP:
          case HTBOTTOM: curId = IDC_SIZENS; break;
          default: break;
        }
        SetCursor(LoadCursorW(nullptr, curId));
        return TRUE;
      }
      break;
    case WM_MOUSEMOVE:
      if (self) {
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        if (self->resizingFloating_ && self->ownerHwnd_) {
          POINT curScreen{};
          GetCursorPos(&curScreen);
          const int dx = curScreen.x - self->floatingDragStartScreen_.x;
          const int dy = curScreen.y - self->floatingDragStartScreen_.y;
          RECT rc = self->floatingResizeStartOwnerRc_;
          const int startW = std::max<int>(1, static_cast<int>(rc.right - rc.left));
          const int startH = std::max<int>(1, static_cast<int>(rc.bottom - rc.top));
          const LRESULT ht = self->floatingResizeHit_;
          if (ht == HTLEFT || ht == HTTOPLEFT || ht == HTBOTTOMLEFT) rc.left += dx;
          if (ht == HTRIGHT || ht == HTTOPRIGHT || ht == HTBOTTOMRIGHT) rc.right += dx;
          if (ht == HTTOP || ht == HTTOPLEFT || ht == HTTOPRIGHT) rc.top += dy;
          if (ht == HTBOTTOM || ht == HTBOTTOMLEFT || ht == HTBOTTOMRIGHT) rc.bottom += dy;

          HMONITOR hm = MonitorFromRect(&self->floatingResizeStartOwnerRc_, MONITOR_DEFAULTTONEAREST);
          MONITORINFO mi{sizeof(mi)};
          int maxWorkW = 0;
          int maxWorkH = 0;
          if (GetMonitorInfoW(hm, &mi)) {
            maxWorkW = mi.rcWork.right - mi.rcWork.left;
            maxWorkH = mi.rcWork.bottom - mi.rcWork.top;
            if (ht == HTRIGHT || ht == HTTOPRIGHT || ht == HTBOTTOMRIGHT) {
              maxWorkW = max(1, static_cast<int>(mi.rcWork.right - self->floatingResizeStartOwnerRc_.left));
            } else if (ht == HTLEFT || ht == HTTOPLEFT || ht == HTBOTTOMLEFT) {
              maxWorkW = max(1, static_cast<int>(self->floatingResizeStartOwnerRc_.right - mi.rcWork.left));
            }
            if (ht == HTBOTTOM || ht == HTBOTTOMLEFT || ht == HTBOTTOMRIGHT) {
              maxWorkH = max(1, static_cast<int>(mi.rcWork.bottom - self->floatingResizeStartOwnerRc_.top));
            } else if (ht == HTTOP || ht == HTTOPLEFT || ht == HTTOPRIGHT) {
              maxWorkH = max(1, static_cast<int>(self->floatingResizeStartOwnerRc_.bottom - mi.rcWork.top));
            }
          }
          const int dpi = self->currentDpi();
          const int aspectW = (self->actualW_ > 0) ? self->actualW_ : ((self->cfg_.width > 0) ? self->cfg_.width : 1920);
          const int aspectH = (self->actualH_ > 0) ? self->actualH_ : ((self->cfg_.height > 0) ? self->cfg_.height : 1080);
          stream::adjustWindowRectForAspectRatio(
              static_cast<int>(ht - 9),
              rc.left, rc.top, rc.right, rc.bottom,
              aspectW, aspectH,
              0, 0,
              startW, startH,
              self->floatingResizeCornerDrives_,
              maxWorkW, maxWorkH,
              self->scalePx(160, dpi),
              self->scalePx(100, dpi));
          SetWindowPos(
              self->ownerHwnd_,
              HWND_TOPMOST,
              rc.left,
              rc.top,
              std::max<int>(1, static_cast<int>(rc.right - rc.left)),
              std::max<int>(1, static_cast<int>(rc.bottom - rc.top)),
              SWP_NOACTIVATE);
          return 0;
        }
        if (self->draggingFloating_ && self->ownerHwnd_) {
          POINT curScreen{};
          GetCursorPos(&curScreen);
          self->pushFloatingVelSample(curScreen.x, GetTickCount64());
          const int dx = curScreen.x - self->floatingDragStartScreen_.x;
          const int dy = curScreen.y - self->floatingDragStartScreen_.y;
          const int dpi = self->currentDpi();
          const int thresh = self->scalePx(4, dpi);
          if (!self->floatingMoved_ && (dx * dx + dy * dy) > (thresh * thresh)) {
            self->floatingMoved_ = true;
            self->stopFloatingDockAnimation();
            self->floatingDockTabHover_ = false;
            if (self->floatingControlsVisible_) {
              self->floatingControlsVisible_ = false;
              self->floatingHoverBtn_ = -1;
            }
            self->repositionFloatingOverlay();
          }
          if (self->floatingMoved_) {
            RECT ownerWr{};
            GetWindowRect(self->ownerHwnd_, &ownerWr);
            const int ow = std::max<int>(1, static_cast<int>(ownerWr.right - ownerWr.left));
            const int oh = std::max<int>(1, static_cast<int>(ownerWr.bottom - ownerWr.top));
            const int rawX = self->floatingDragStartOwnerX_ + dx;
            const int rawY = self->floatingDragStartOwnerY_ + dy;
            POINT probe{rawX + ow / 2, rawY + oh / 2};
            HMONITOR hm = MonitorFromPoint(probe, MONITOR_DEFAULTTONEAREST);
            MONITORINFO mi{sizeof(mi)};
            int clampX = rawX;
            int clampY = rawY;
            bool allowLeftDock = true;
            bool allowRightDock = true;
            if (GetMonitorInfoW(hm, &mi)) {
              queryMonitorDockAllowance(mi, allowLeftDock, allowRightDock);
              const int workX = mi.rcWork.left;
              const int workY = mi.rcWork.top;
              const int workW = std::max<int>(320, static_cast<int>(mi.rcWork.right - mi.rcWork.left));
              const int workH = std::max<int>(240, static_cast<int>(mi.rcWork.bottom - mi.rcWork.top));
              const int peekW = stream::computeFloatingDockPeekWidthPx(dpi);
              const int margin = self->scalePx(12, dpi);
              stream::clampFloatingDragPosition(
                  rawX, rawY, ow, oh,
                  workX, workY, workW, workH,
                  margin, peekW, allowLeftDock, allowRightDock,
                  clampX, clampY);
              self->updateFloatingDragEdgeHint(
                  clampX, ow, workX, workW, mi.rcMonitor,
                  curScreen.x, dx, dpi, allowLeftDock, allowRightDock);
            }
            SetWindowPos(self->ownerHwnd_, HWND_TOPMOST, clampX, clampY, 0, 0, SWP_NOSIZE | SWP_NOACTIVATE);
          }
          return 0;
        }
        if (self->floatingDockEdge_ != stream::FloatingDockEdge::NONE) {
          if (self->floatingControlsVisible_) {
            self->hideFloatingControlsNow();
          }
          if (!self->floatingDockTabHover_) {
            self->floatingDockTabHover_ = true;
            self->repositionFloatingOverlay();
          }
          TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
          TrackMouseEvent(&tme);
          return 0;
        }
        const bool wasVisible = self->floatingControlsVisible_;
        self->floatingControlsVisible_ = true;
        self->scheduleFloatingControlsAutoHide();
        const int hit = self->hitTestFloatingButton(pt);
        if (!wasVisible || hit != self->floatingHoverBtn_) {
          self->floatingHoverBtn_ = hit;
          self->repositionFloatingOverlay();
        }
        TRACKMOUSEEVENT tme{sizeof(TRACKMOUSEEVENT), TME_LEAVE, hwnd, 0};
        TrackMouseEvent(&tme);
      }
      return 0;
    case WM_MOUSELEAVE:
      if (self && !self->draggingFloating_ && !self->resizingFloating_) {
        if (self->floatingDockTabHover_) {
          self->floatingDockTabHover_ = false;
          self->repositionFloatingOverlay();
        }
        self->hideFloatingControlsNow();
      }
      return 0;
    case WM_TIMER:
      if (self && wp == kTimerFloatingAnim) {
        if (!self->floatingDockAnimActive_ || !self->ownerHwnd_) {
          self->stopFloatingDockAnimation();
          return 0;
        }
        const ULONGLONG now = GetTickCount64();
        const double dur = static_cast<double>(max(1, self->floatingAnimDurationMs_));
        const double rawT = static_cast<double>(now - self->floatingAnimStartTick_) / dur;
        const double t = std::clamp(rawT, 0.0, 1.0);
        double easeX = t;
        const double inv = 1.0 - t;
        const double cubicOut = 1.0 - inv * inv * inv;
        if (self->floatingAnimSpringPop_) {
          const double u = t - 1.0;
          constexpr double kTension = 0.60;
          easeX = u * u * ((kTension + 1.0) * u + kTension) + 1.0;
        } else {
          easeX = cubicOut;
        }
        const int curX = self->floatingAnimStartX_ + static_cast<int>(std::lround((self->floatingAnimTargetX_ - self->floatingAnimStartX_) * easeX));
        const int curY = self->floatingAnimStartY_ + static_cast<int>(std::lround((self->floatingAnimTargetY_ - self->floatingAnimStartY_) * cubicOut));
        const int curW = max(1, self->floatingAnimStartW_ + static_cast<int>(std::lround((self->floatingAnimTargetW_ - self->floatingAnimStartW_) * cubicOut)));
        const int curH = max(1, self->floatingAnimStartH_ + static_cast<int>(std::lround((self->floatingAnimTargetH_ - self->floatingAnimStartH_) * cubicOut)));
        SetWindowPos(self->ownerHwnd_, HWND_TOPMOST, curX, curY, curW, curH, SWP_NOACTIVATE);
        if (t >= 1.0) {
          self->stopFloatingDockAnimation();
          self->repositionFloatingOverlay();
        }
        return 0;
      }
      if (self && wp == kTimerFloatingAutoHide && !self->draggingFloating_ && !self->resizingFloating_) {
        self->hideFloatingControlsNow();
        return 0;
      }
      break;
    case WM_LBUTTONDOWN:
      if (self && self->ownerHwnd_) {
        self->stopFloatingDockAnimation();
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        if (self->floatingDockEdge_ == stream::FloatingDockEdge::NONE) {
          const int btn = self->hitTestFloatingButton(pt);
          if (btn == 0) {
            if (self->callbacks_.onDisconnect) self->callbacks_.onDisconnect();
            return 0;
          }
          if (btn == 1) {
            if (self->cfg_.sessionProtocol == "DIRECT_STREAM") {
              self->cfg_.redirectAudio = !self->cfg_.redirectAudio;
              self->applyStreamSettingsRefresh();
              self->scheduleFloatingControlsAutoHide();
              self->repositionFloatingOverlay();
            }
            return 0;
          }
          if (btn == 2) {
            self->hideFloatingControlsNow();
            if (self->callbacks_.onToggleFloating) self->callbacks_.onToggleFloating();
            return 0;
          }
          const LRESULT borderHit = self->hitTestFloatingBorder(pt, self->floatingW_, self->floatingH_, self->currentDpi());
          if (borderHit != HTCLIENT) {
            GetWindowRect(self->ownerHwnd_, &self->floatingResizeStartOwnerRc_);
            GetCursorPos(&self->floatingDragStartScreen_);
            self->resizingFloating_ = true;
            self->floatingResizeHit_ = borderHit;
            self->floatingResizeCornerDrives_ = -1;
            self->hideFloatingControlsNow();
            SetCapture(hwnd);
            return 0;
          }
        }
        RECT wr{};
        GetWindowRect(self->ownerHwnd_, &wr);
        self->floatingDragStartOwnerX_ = wr.left;
        self->floatingDragStartOwnerY_ = wr.top;
        self->draggingFloating_ = true;
        self->floatingMoved_ = false;
        GetCursorPos(&self->floatingDragStartScreen_);
        self->floatingVelCount_ = 0;
        self->pushFloatingVelSample(self->floatingDragStartScreen_.x, GetTickCount64());
        SetCapture(hwnd);
      }
      return 0;
    case WM_LBUTTONUP:
      if (self && self->resizingFloating_) {
        self->resizingFloating_ = false;
        self->floatingResizeHit_ = HTCLIENT;
        self->floatingResizeCornerDrives_ = -1;
        ReleaseCapture();
        return 0;
      }
      if (self && self->draggingFloating_) {
        const bool didDrag = self->floatingMoved_;
        POINT curScreen{};
        GetCursorPos(&curScreen);
        const int totalDx = curScreen.x - self->floatingDragStartScreen_.x;
        const float vx = didDrag ? self->computeFloatingVelocityX(curScreen.x, GetTickCount64()) : 0.0f;
        self->draggingFloating_ = false;
        self->floatingMoved_ = false;
        ReleaseCapture();
        if (didDrag) {
          self->settleFloatingAfterDrag(vx, curScreen, totalDx);
        } else if (self->floatingDockEdge_ != stream::FloatingDockEdge::NONE) {
          self->popOutFloatingFromDock();
        } else {
          self->floatingControlsVisible_ = !self->floatingControlsVisible_;
          if (self->floatingControlsVisible_) {
            self->scheduleFloatingControlsAutoHide();
          } else {
            KillTimer(hwnd, kTimerFloatingAutoHide);
          }
          self->repositionFloatingOverlay();
        }
      }
      return 0;
    case WM_LBUTTONDBLCLK:
      if (self) {
        if (self->floatingDockEdge_ != stream::FloatingDockEdge::NONE) {
          self->popOutFloatingFromDock();
          return 0;
        }
        POINT pt{static_cast<short>(LOWORD(lp)), static_cast<short>(HIWORD(lp))};
        if (self->hitTestFloatingButton(pt) < 0 &&
            self->hitTestFloatingBorder(pt, self->floatingW_, self->floatingH_, self->currentDpi()) == HTCLIENT &&
            self->callbacks_.onToggleFloatingSize) {
          self->resetFloatingDockState();
          self->hideFloatingControlsNow();
          self->callbacks_.onToggleFloatingSize();
        }
      }
      return 0;
    case WM_CAPTURECHANGED:
      if (self) {
        self->draggingFloating_ = false;
        self->resizingFloating_ = false;
        self->floatingResizeHit_ = HTCLIENT;
        self->floatingResizeCornerDrives_ = -1;
        self->floatingMoved_ = false;
      }
      return 0;
    default:
      return DefWindowProcW(hwnd, msg, wp, lp);
  }
  return DefWindowProcW(hwnd, msg, wp, lp);
}

void drawSideChevron(ID2D1RenderTarget* rt, float cx, float cy, float size, bool pointingRight, D2D1_COLOR_F color) {
  if (!rt) return;
  ComPtr<ID2D1SolidColorBrush> br;
  if (FAILED(rt->CreateSolidColorBrush(color, &br)) || !br) return;
  ComPtr<ID2D1StrokeStyle> roundStyle;
  if (getD2D().d2dFactory) {
    D2D1_STROKE_STYLE_PROPERTIES props{};
    props.startCap = D2D1_CAP_STYLE_ROUND;
    props.endCap = D2D1_CAP_STYLE_ROUND;
    props.lineJoin = D2D1_LINE_JOIN_ROUND;
    getD2D().d2dFactory->CreateStrokeStyle(props, nullptr, 0, &roundStyle);
  }
  const float stroke = max(1.5f, size * 0.16f);
  const float dx = size * 0.26f;
  const float dy = size * 0.44f;
  const float dir = pointingRight ? 1.0f : -1.0f;
  rt->DrawLine({cx - dir * dx, cy - dy}, {cx + dir * dx, cy}, br.Get(), stroke, roundStyle.Get());
  rt->DrawLine({cx + dir * dx, cy}, {cx - dir * dx, cy + dy}, br.Get(), stroke, roundStyle.Get());
}

void queryMonitorDockAllowance(const MONITORINFO& mi, bool& allowLeft, bool& allowRight) {
  struct Probe {
    RECT cur{};
    bool hasLeft = false;
    bool hasRight = false;
  } probe{mi.rcMonitor};
  EnumDisplayMonitors(
      nullptr, nullptr,
      [](HMONITOR, HDC, LPRECT lprc, LPARAM dwData) -> BOOL {
        auto* p = reinterpret_cast<Probe*>(dwData);
        if (!lprc) return TRUE;
        if (EqualRect(lprc, &p->cur)) return TRUE;
        const LONG overlapY = min(p->cur.bottom, lprc->bottom) - max(p->cur.top, lprc->top);
        if (overlapY <= 8) return TRUE;
        if (std::abs(lprc->right - p->cur.left) <= 8) p->hasLeft = true;
        if (std::abs(lprc->left - p->cur.right) <= 8) p->hasRight = true;
        return TRUE;
      },
      reinterpret_cast<LPARAM>(&probe));
  allowLeft = !probe.hasLeft;
  allowRight = !probe.hasRight;
}

}  // namespace ldq_viewer
