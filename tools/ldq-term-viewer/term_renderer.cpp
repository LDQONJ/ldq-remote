#include "term_renderer.hpp"
#include "../ldq-remote-viewer/svg_icons_data.hpp"

#include <dwrite_1.h>
#include <dwrite_2.h>

#include <algorithm>
#include <array>
#include <atomic>
#include <cctype>
#include <cmath>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <unordered_map>
#include <vector>

namespace ldq::termui {

namespace {

enum TermSvgIcon {
  kSvgControlPanel = 0,
  kSvgPower = 1,
  kSvgRefresh = 2,
  kSvgNavDisplay = 3,
  kSvgNavSecurity = 4,
};

std::wstring trimLowerWide(const std::wstring& src) {
  size_t a = 0;
  size_t b = src.size();
  while (a < b && (src[a] == L' ' || src[a] == L'\t' || src[a] == L'\r' || src[a] == L'\n')) ++a;
  while (b > a && (src[b - 1] == L' ' || src[b - 1] == L'\t' || src[b - 1] == L'\r' || src[b - 1] == L'\n')) --b;
  std::wstring out = src.substr(a, b - a);
  if (!out.empty()) CharLowerBuffW(out.data(), static_cast<DWORD>(out.size()));
  return out;
}

bool parseSvgNumber(const char*& p, float& out) {
  while (*p && (std::isspace(static_cast<unsigned char>(*p)) || *p == ',')) ++p;
  if (!*p) return false;
  char* endPtr = nullptr;
  float v = std::strtof(p, &endPtr);
  if (endPtr == p) return false;
  p = endPtr;
  out = v;
  return true;
}

bool parseSvgArcFlag(const char*& p, bool& out) {
  while (*p && (std::isspace(static_cast<unsigned char>(*p)) || *p == ',')) ++p;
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
  float cx = 0.0f, cy = 0.0f, sx = 0.0f, sy = 0.0f;
  float prevCp2x = 0.0f, prevCp2y = 0.0f;
  bool figureOpen = false;
  auto closeOpen = [&](D2D1_FIGURE_END endType) {
    if (figureOpen) {
      sink->EndFigure(endType);
      figureOpen = false;
    }
  };
  while (*p) {
    while (*p && (std::isspace(static_cast<unsigned char>(*p)) || *p == ',')) ++p;
    if (!*p) break;
    if (std::isalpha(static_cast<unsigned char>(*p))) {
      cmd = *p++;
    } else {
      if (cmd == 'M') cmd = 'L';
      else if (cmd == 'm') cmd = 'l';
    }
    if (cmd == 'Z' || cmd == 'z') {
      closeOpen(D2D1_FIGURE_END_CLOSED);
      cx = sx; cy = sy; prevCp2x = cx; prevCp2y = cy; prevCmd = cmd;
      continue;
    }
    switch (cmd) {
      case 'M': case 'm': {
        float x = 0, y = 0;
        if (!parseSvgNumber(p, x) || !parseSvgNumber(p, y)) return false;
        closeOpen(D2D1_FIGURE_END_OPEN);
        if (cmd == 'm') { x += cx; y += cy; }
        cx = sx = x; cy = sy = y;
        sink->BeginFigure(D2D1::Point2F(cx, cy), D2D1_FIGURE_BEGIN_FILLED);
        figureOpen = true;
        break;
      }
      case 'L': case 'l': {
        float x = 0, y = 0;
        if (!parseSvgNumber(p, x) || !parseSvgNumber(p, y) || !figureOpen) return false;
        if (cmd == 'l') { x += cx; y += cy; }
        cx = x; cy = y;
        sink->AddLine(D2D1::Point2F(cx, cy));
        break;
      }
      case 'H': case 'h': {
        float x = 0;
        if (!parseSvgNumber(p, x) || !figureOpen) return false;
        cx = (cmd == 'h') ? (cx + x) : x;
        sink->AddLine(D2D1::Point2F(cx, cy));
        break;
      }
      case 'V': case 'v': {
        float y = 0;
        if (!parseSvgNumber(p, y) || !figureOpen) return false;
        cy = (cmd == 'v') ? (cy + y) : y;
        sink->AddLine(D2D1::Point2F(cx, cy));
        break;
      }
      case 'C': case 'c': {
        float x1 = 0, y1 = 0, x2 = 0, y2 = 0, x = 0, y = 0;
        if (!parseSvgNumber(p, x1) || !parseSvgNumber(p, y1) ||
            !parseSvgNumber(p, x2) || !parseSvgNumber(p, y2) ||
            !parseSvgNumber(p, x) || !parseSvgNumber(p, y) || !figureOpen) return false;
        if (cmd == 'c') { x1 += cx; y1 += cy; x2 += cx; y2 += cy; x += cx; y += cy; }
        sink->AddBezier(D2D1::BezierSegment(D2D1::Point2F(x1, y1), D2D1::Point2F(x2, y2), D2D1::Point2F(x, y)));
        prevCp2x = x2; prevCp2y = y2; cx = x; cy = y;
        break;
      }
      case 'S': case 's': {
        float x2 = 0, y2 = 0, x = 0, y = 0;
        if (!parseSvgNumber(p, x2) || !parseSvgNumber(p, y2) ||
            !parseSvgNumber(p, x) || !parseSvgNumber(p, y) || !figureOpen) return false;
        float x1 = cx, y1 = cy;
        if (prevCmd == 'C' || prevCmd == 'c' || prevCmd == 'S' || prevCmd == 's') {
          x1 = 2.0f * cx - prevCp2x;
          y1 = 2.0f * cy - prevCp2y;
        }
        if (cmd == 's') { x2 += cx; y2 += cy; x += cx; y += cy; }
        sink->AddBezier(D2D1::BezierSegment(D2D1::Point2F(x1, y1), D2D1::Point2F(x2, y2), D2D1::Point2F(x, y)));
        prevCp2x = x2; prevCp2y = y2; cx = x; cy = y;
        break;
      }
      case 'A': case 'a': {
        float rx = 0, ry = 0, rot = 0, x = 0, y = 0;
        bool largeArc = false, sweep = false;
        if (!parseSvgNumber(p, rx) || !parseSvgNumber(p, ry) ||
            !parseSvgNumber(p, rot) || !parseSvgArcFlag(p, largeArc) ||
            !parseSvgArcFlag(p, sweep) || !parseSvgNumber(p, x) ||
            !parseSvgNumber(p, y) || !figureOpen) return false;
        if (cmd == 'a') { x += cx; y += cy; }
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
        cx = x; cy = y;
        break;
      }
      default:
        return false;
    }
    prevCmd = cmd;
  }
  closeOpen(D2D1_FIGURE_END_OPEN);
  return true;
}

ComRef<ID2D1PathGeometry> buildSvgGeom(ID2D1Factory* factory, const char* const* paths, size_t count) {
  ComRef<ID2D1PathGeometry> geom;
  if (!factory || !paths || count == 0 || FAILED(factory->CreatePathGeometry(geom.put()))) return geom;
  ComRef<ID2D1GeometrySink> sink;
  if (FAILED(geom->Open(sink.put()))) {
    geom.reset();
    return geom;
  }
  sink->SetFillMode(D2D1_FILL_MODE_WINDING);
  for (size_t i = 0; i < count; ++i) {
    if (!appendSvgPathToSink(paths[i], sink.get())) {
      sink->Close();
      geom.reset();
      return geom;
    }
  }
  if (FAILED(sink->Close())) geom.reset();
  return geom;
}

// Exact palette tokens aligned with tools/ldq-remote-viewer/hud_overlay.cpp
struct ViewerHudPalette {
  uint32_t appBg;
  uint32_t surfaceElevated;
  uint32_t surfaceSubtle;
  uint32_t hairlineBorder;
  uint32_t borderStrong;
  uint32_t textPrimary;
  uint32_t textSecondary;
  uint32_t textMuted;
  uint32_t accentPrimary;
  uint32_t accentPrimaryHover;
  uint32_t accentOnPrimary;
  uint32_t statusSuccess;
  uint32_t statusWarning;
  uint32_t statusDanger;
  uint32_t panelSurface;
  float panelSurfaceAlpha;
  uint32_t panelBorder;
  float panelBorderAlpha;
  uint32_t rowHoverBg;
  float rowHoverAlpha;
  uint32_t segHoverBg;
  float segHoverAlpha;
  uint32_t chipHoverBg;
  uint32_t dangerBtnBg;
  float dangerBtnAlpha;
  float dangerBtnHoverAlpha;
  float dangerBorderAlpha;
};

const ViewerHudPalette& viewerHudPalette(bool light) {
  static const ViewerHudPalette kDark{
      0x0A0A0Cu, 0x1B1B20u, 0x17171Bu, 0x27272Eu, 0x3A3A44u,
      0xF4F4F5u, 0xA1A1AAu, 0x71717Au,
      0xFAFAFAu, 0xFFFFFFu, 0x09090Bu,
      0x34C759u, 0xF59E0Bu, 0xEF4444u,
      0x111116u, 0.96f, 0x3A3A44u, 0.72f,
      0x27272Eu, 0.35f, 0x27272Eu, 0.50f, 0x26262Eu,
      0xEF4444u, 0.10f, 0.22f, 0.55f,
  };
  static const ViewerHudPalette kLight{
      0xF4F5F7u, 0xF1F3F6u, 0xF8F9FBu, 0xE2E5EBu, 0xCBD0D8u,
      0x111827u, 0x4B5563u, 0x6B7280u,
      0x18181Bu, 0x27272Au, 0xFFFFFFu,
      0x16A34Au, 0xD97706u, 0xDC2626u,
      0xFFFFFFu, 0.97f, 0xCBD0D8u, 0.92f,
      0x0F172Au, 0.05f, 0x0F172Au, 0.07f, 0xE5E7EBu,
      0xDC2626u, 0.08f, 0.16f, 0.42f,
  };
  return light ? kLight : kDark;
}

} // namespace

static std::wstring utf8ToWide(const std::string& s) {
  if (s.empty()) return {};
  int need = MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), nullptr, 0);
  if (need <= 0) return {};
  std::wstring out(static_cast<size_t>(need), L'\0');
  MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), out.data(), need);
  return out;
}

static bool isCjkOrWideCodepoint(uint32_t cp) {
  return (cp >= 0x2E80u && cp <= 0x9FFFu) ||
         (cp >= 0x3000u && cp <= 0x303Fu) ||
         (cp >= 0x3040u && cp <= 0x30FFu) ||
         (cp >= 0x3400u && cp <= 0x4DBFu) ||
         (cp >= 0xAC00u && cp <= 0xD7AFu) ||
         (cp >= 0xF900u && cp <= 0xFAFFu) ||
         (cp >= 0xFE10u && cp <= 0xFE6Fu) ||
         (cp >= 0xFF00u && cp <= 0xFFEFu) ||
         (cp >= 0x20000u && cp <= 0x2FFFFu) ||
         cp == 0x2014u || cp == 0x2018u || cp == 0x2019u ||
         cp == 0x201Cu || cp == 0x201Du || cp == 0x2026u;
}

static std::string wideToUtf8Local(const std::wstring& w) {
  if (w.empty()) return {};
  int need = WideCharToMultiByte(CP_UTF8, 0, w.data(), static_cast<int>(w.size()), nullptr, 0, nullptr, nullptr);
  if (need <= 0) return {};
  std::string out(static_cast<size_t>(need), '\0');
  WideCharToMultiByte(CP_UTF8, 0, w.data(), static_cast<int>(w.size()), out.data(), need, nullptr, nullptr);
  return out;
}

static void codepointToUtf16(uint32_t cp, std::wstring& out) {
  if (cp <= 0xFFFFu) {
    out.push_back(static_cast<wchar_t>(cp));
  } else if (cp <= 0x10FFFFu) {
    uint32_t u = cp - 0x10000u;
    out.push_back(static_cast<wchar_t>(0xD800u | (u >> 10)));
    out.push_back(static_cast<wchar_t>(0xDC00u | (u & 0x3FFu)));
  }
}

constexpr UINT kBundledFontResIds[4] = {101, 102, 103, 104};

struct EmbeddedFontBlob {
  const uint8_t* data = nullptr;
  UINT64 size = 0;
};

class EmbeddedFontFileStream final : public IDWriteFontFileStream {
 public:
  EmbeddedFontFileStream(const uint8_t* data, UINT64 size) : data_(data), size_(size) {}

  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
    if (!ppv) return E_POINTER;
    if (riid == __uuidof(IUnknown) || riid == __uuidof(IDWriteFontFileStream)) {
      *ppv = static_cast<IDWriteFontFileStream*>(this);
      AddRef();
      return S_OK;
    }
    *ppv = nullptr;
    return E_NOINTERFACE;
  }

  ULONG STDMETHODCALLTYPE AddRef() override { return ref_.fetch_add(1, std::memory_order_relaxed) + 1; }
  ULONG STDMETHODCALLTYPE Release() override {
    ULONG r = ref_.fetch_sub(1, std::memory_order_acq_rel) - 1;
    if (r == 0) delete this;
    return r;
  }

  HRESULT STDMETHODCALLTYPE ReadFileFragment(void const** fragmentStart, UINT64 fileOffset,
                                             UINT64 fragmentSize, void** fragmentContext) override {
    if (!fragmentStart || !fragmentContext) return E_POINTER;
    if (!data_ || fileOffset > size_ || fragmentSize > size_ - fileOffset) {
      *fragmentStart = nullptr;
      *fragmentContext = nullptr;
      return E_FAIL;
    }
    *fragmentStart = data_ + fileOffset;
    *fragmentContext = nullptr;
    return S_OK;
  }

  void STDMETHODCALLTYPE ReleaseFileFragment(void*) override {}

  HRESULT STDMETHODCALLTYPE GetFileSize(UINT64* fileSize) override {
    if (!fileSize) return E_POINTER;
    *fileSize = size_;
    return S_OK;
  }

  HRESULT STDMETHODCALLTYPE GetLastWriteTime(UINT64* lastWriteTime) override {
    if (!lastWriteTime) return E_POINTER;
    *lastWriteTime = 0;
    return S_OK;
  }

 private:
  const uint8_t* data_;
  UINT64 size_;
  std::atomic<ULONG> ref_{1};
};

class EmbeddedFontCollectionLoader;

class EmbeddedFontFileEnumerator final : public IDWriteFontFileEnumerator {
 public:
  EmbeddedFontFileEnumerator(IDWriteFactory* factory, IDWriteFontFileLoader* loader, UINT32 count)
      : factory_(factory), loader_(loader), count_(count) {
    if (factory_) factory_->AddRef();
    if (loader_) loader_->AddRef();
  }

  ~EmbeddedFontFileEnumerator() {
    if (current_) current_->Release();
    if (loader_) loader_->Release();
    if (factory_) factory_->Release();
  }

  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
    if (!ppv) return E_POINTER;
    if (riid == __uuidof(IUnknown) || riid == __uuidof(IDWriteFontFileEnumerator)) {
      *ppv = static_cast<IDWriteFontFileEnumerator*>(this);
      AddRef();
      return S_OK;
    }
    *ppv = nullptr;
    return E_NOINTERFACE;
  }

  ULONG STDMETHODCALLTYPE AddRef() override { return ref_.fetch_add(1, std::memory_order_relaxed) + 1; }
  ULONG STDMETHODCALLTYPE Release() override {
    ULONG r = ref_.fetch_sub(1, std::memory_order_acq_rel) - 1;
    if (r == 0) delete this;
    return r;
  }

  HRESULT STDMETHODCALLTYPE MoveNext(BOOL* hasCurrentFile) override {
    if (!hasCurrentFile) return E_POINTER;
    if (current_) {
      current_->Release();
      current_ = nullptr;
    }
    if (nextIndex_ >= count_) {
      *hasCurrentFile = FALSE;
      return S_OK;
    }
    UINT32 key = nextIndex_++;
    HRESULT hr = factory_->CreateCustomFontFileReference(&key, sizeof(key), loader_, &current_);
    if (FAILED(hr)) {
      *hasCurrentFile = FALSE;
      return hr;
    }
    *hasCurrentFile = TRUE;
    return S_OK;
  }

  HRESULT STDMETHODCALLTYPE GetCurrentFontFile(IDWriteFontFile** fontFile) override {
    if (!fontFile) return E_POINTER;
    if (!current_) {
      *fontFile = nullptr;
      return E_FAIL;
    }
    current_->AddRef();
    *fontFile = current_;
    return S_OK;
  }

 private:
  IDWriteFactory* factory_;
  IDWriteFontFileLoader* loader_;
  IDWriteFontFile* current_ = nullptr;
  UINT32 count_;
  UINT32 nextIndex_ = 0;
  std::atomic<ULONG> ref_{1};
};

class EmbeddedFontCollectionLoader final : public IDWriteFontCollectionLoader,
                                           public IDWriteFontFileLoader {
 public:
  explicit EmbeddedFontCollectionLoader(std::vector<EmbeddedFontBlob> blobs) : blobs_(std::move(blobs)) {}

  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
    if (!ppv) return E_POINTER;
    if (riid == __uuidof(IUnknown) || riid == __uuidof(IDWriteFontCollectionLoader)) {
      *ppv = static_cast<IDWriteFontCollectionLoader*>(this);
      AddRef();
      return S_OK;
    }
    if (riid == __uuidof(IDWriteFontFileLoader)) {
      *ppv = static_cast<IDWriteFontFileLoader*>(this);
      AddRef();
      return S_OK;
    }
    *ppv = nullptr;
    return E_NOINTERFACE;
  }

  ULONG STDMETHODCALLTYPE AddRef() override { return ref_.fetch_add(1, std::memory_order_relaxed) + 1; }
  ULONG STDMETHODCALLTYPE Release() override {
    ULONG r = ref_.fetch_sub(1, std::memory_order_acq_rel) - 1;
    if (r == 0) delete this;
    return r;
  }

  HRESULT STDMETHODCALLTYPE CreateEnumeratorFromKey(
      IDWriteFactory* factory, void const*, UINT32,
      IDWriteFontFileEnumerator** fontFileEnumerator) override {
    if (!fontFileEnumerator) return E_POINTER;
    *fontFileEnumerator = new (std::nothrow) EmbeddedFontFileEnumerator(
        factory, static_cast<IDWriteFontFileLoader*>(this), static_cast<UINT32>(blobs_.size()));
    return *fontFileEnumerator ? S_OK : E_OUTOFMEMORY;
  }

  HRESULT STDMETHODCALLTYPE CreateStreamFromKey(
      void const* fontFileReferenceKey, UINT32 fontFileReferenceKeySize,
      IDWriteFontFileStream** fontFileStream) override {
    if (!fontFileStream) return E_POINTER;
    *fontFileStream = nullptr;
    if (!fontFileReferenceKey || fontFileReferenceKeySize != sizeof(UINT32)) return E_INVALIDARG;
    UINT32 idx = 0;
    std::memcpy(&idx, fontFileReferenceKey, sizeof(idx));
    if (idx >= blobs_.size()) return E_INVALIDARG;
    *fontFileStream = new (std::nothrow) EmbeddedFontFileStream(blobs_[idx].data, blobs_[idx].size);
    return *fontFileStream ? S_OK : E_OUTOFMEMORY;
  }

 private:
  std::vector<EmbeddedFontBlob> blobs_;
  std::atomic<ULONG> ref_{1};
};

std::vector<EmbeddedFontBlob> loadBundledFontResources() {
  std::vector<EmbeddedFontBlob> blobs;
  HMODULE hMod = GetModuleHandleW(nullptr);
  for (UINT id : kBundledFontResIds) {
    HRSRC hrsrc = FindResourceW(hMod, MAKEINTRESOURCEW(id), RT_RCDATA);
    if (!hrsrc) continue;
    DWORD sz = SizeofResource(hMod, hrsrc);
    HGLOBAL hg = LoadResource(hMod, hrsrc);
    if (!hg || sz < 16) continue;
    const void* ptr = LockResource(hg);
    if (!ptr) continue;
    blobs.push_back({static_cast<const uint8_t*>(ptr), static_cast<UINT64>(sz)});
  }
  return blobs;
}

struct TermRenderer::GlyphCache {
  static constexpr size_t kMaxEntries = 4096;

  struct Key {
    uint32_t chars[VTERM_MAX_CHARS_PER_CELL]{};
    uint8_t charCount = 0;
    uint8_t width = 1;
    uint8_t flags = 0; // bit0=bold, bit1=italic, bit2=useCjkFmt

    bool operator==(const Key& o) const {
      if (charCount != o.charCount || width != o.width || flags != o.flags) return false;
      for (uint8_t i = 0; i < charCount; ++i) {
        if (chars[i] != o.chars[i]) return false;
      }
      return true;
    }
  };

  struct KeyHash {
    size_t operator()(const Key& k) const noexcept {
      size_t h = static_cast<size_t>(k.charCount) * 1315423911u;
      h ^= static_cast<size_t>(k.width) * 2654435761u + (h << 6) + (h >> 2);
      h ^= static_cast<size_t>(k.flags) * 2246822519u + (h << 6) + (h >> 2);
      for (uint8_t i = 0; i < k.charCount; ++i) {
        h ^= static_cast<size_t>(k.chars[i]) * 0x9e3779b9u + (h << 6) + (h >> 2);
      }
      return h;
    }
  };

  struct Entry {
    ComRef<IDWriteTextLayout> layout;
    ComRef<IDWriteFontFace> fontFace;
    float fontEmSize = 0.0f;
    float originX = 0.0f;
    float baselineY = 0.0f;
    float advanceOffset = 0.0f;
    float ascenderOffset = 0.0f;
    uint16_t glyphIndex = 0;
    uint8_t bidiLevel = 0;
    BOOL isSideways = FALSE;
    bool canBatch = false;
  };

  class RunExtractor final : public IDWriteTextRenderer {
  public:
    RunExtractor(IDWriteFactory2* f2, float pixelsPerDip, Entry& entry)
        : f2_(f2), pixelsPerDip_(pixelsPerDip), entry_(entry) {}

    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
      if (!ppv) return E_POINTER;
      if (riid == __uuidof(IUnknown) || riid == __uuidof(IDWritePixelSnapping) ||
          riid == __uuidof(IDWriteTextRenderer)) {
        *ppv = static_cast<IDWriteTextRenderer*>(this);
        AddRef();
        return S_OK;
      }
      *ppv = nullptr;
      return E_NOINTERFACE;
    }
    ULONG STDMETHODCALLTYPE AddRef() override { return ++ref_; }
    ULONG STDMETHODCALLTYPE Release() override { return --ref_; }

    HRESULT STDMETHODCALLTYPE IsPixelSnappingDisabled(void*, BOOL* isDisabled) override {
      if (isDisabled) *isDisabled = FALSE;
      return S_OK;
    }
    HRESULT STDMETHODCALLTYPE GetCurrentTransform(void*, DWRITE_MATRIX* transform) override {
      if (transform) *transform = {1.0f, 0.0f, 0.0f, 1.0f, 0.0f, 0.0f};
      return S_OK;
    }
    HRESULT STDMETHODCALLTYPE GetPixelsPerDip(void*, FLOAT* pixelsPerDip) override {
      if (pixelsPerDip) *pixelsPerDip = pixelsPerDip_;
      return S_OK;
    }
    HRESULT STDMETHODCALLTYPE DrawGlyphRun(void*, FLOAT bx, FLOAT by,
                                           DWRITE_MEASURING_MODE measuringMode,
                                           DWRITE_GLYPH_RUN const* run,
                                           DWRITE_GLYPH_RUN_DESCRIPTION const* desc,
                                           IUnknown*) override {
      calls_++;
      if (calls_ != 1 || !run || run->glyphCount != 1 || !run->fontFace) {
        entry_.canBatch = false;
        entry_.fontFace.reset();
        return S_OK;
      }
      if (f2_) {
        IDWriteColorGlyphRunEnumerator* colorEnum = nullptr;
        HRESULT chr = f2_->TranslateColorGlyphRun(bx, by, run, desc, measuringMode, nullptr, 0, &colorEnum);
        if (colorEnum) colorEnum->Release();
        if (chr != DWRITE_E_NOCOLOR) {
          entry_.canBatch = false;
          entry_.fontFace.reset();
          return S_OK;
        }
      }
      run->fontFace->AddRef();
      *entry_.fontFace.put() = run->fontFace;
      entry_.fontEmSize = run->fontEmSize;
      entry_.originX = bx;
      entry_.baselineY = by;
      entry_.glyphIndex = run->glyphIndices[0];
      entry_.advanceOffset = run->glyphOffsets ? run->glyphOffsets[0].advanceOffset : 0.0f;
      entry_.ascenderOffset = run->glyphOffsets ? run->glyphOffsets[0].ascenderOffset : 0.0f;
      entry_.bidiLevel = static_cast<uint8_t>(run->bidiLevel);
      entry_.isSideways = run->isSideways;
      entry_.canBatch = true;
      return S_OK;
    }
    HRESULT STDMETHODCALLTYPE DrawUnderline(void*, FLOAT, FLOAT, DWRITE_UNDERLINE const*, IUnknown*) override {
      return S_OK;
    }
    HRESULT STDMETHODCALLTYPE DrawStrikethrough(void*, FLOAT, FLOAT, DWRITE_STRIKETHROUGH const*, IUnknown*) override {
      return S_OK;
    }
    HRESULT STDMETHODCALLTYPE DrawInlineObject(void*, FLOAT, FLOAT, IDWriteInlineObject*, BOOL, BOOL, IUnknown*) override {
      calls_ += 2;
      entry_.canBatch = false;
      entry_.fontFace.reset();
      return S_OK;
    }

  private:
    ULONG ref_ = 1;
    IDWriteFactory2* f2_ = nullptr;
    float pixelsPerDip_ = 1.0f;
    Entry& entry_;
    int calls_ = 0;
  };

  ComRef<IDWriteFactory2> dwFactory2;
  std::unordered_map<Key, std::unique_ptr<Entry>, KeyHash> entries;

  void clear() { entries.clear(); }
};

TermRenderer::TermRenderer() = default;

TermRenderer::~TermRenderer() {
  clearGlyphCache();
  glyphCache_.reset();
  termFmt_.reset();
  termBoldFmt_.reset();
  termCjkFmt_.reset();
  termCjkBoldFmt_.reset();
  uiMonoFmt_.reset();
  bundledFontCollection_.reset();
  if (bundledLoadersRegistered_ && dwFactory_ && bundledLoaderToken_) {
    auto* loader = static_cast<EmbeddedFontCollectionLoader*>(bundledLoaderToken_);
    dwFactory_->UnregisterFontCollectionLoader(loader);
    dwFactory_->UnregisterFontFileLoader(loader);
    loader->Release();
    bundledLoaderToken_ = nullptr;
    bundledLoadersRegistered_ = false;
  }
  discardTarget();
}

bool TermRenderer::init(HWND hwnd) {
  hwnd_ = hwnd;
  if (FAILED(D2D1CreateFactory(D2D1_FACTORY_TYPE_SINGLE_THREADED, d2dFactory_.put()))) {
    return false;
  }
  if (FAILED(DWriteCreateFactory(DWRITE_FACTORY_TYPE_SHARED, __uuidof(IDWriteFactory),
                                 reinterpret_cast<IUnknown**>(dwFactory_.put())))) {
    return false;
  }
  glyphCache_ = std::make_unique<GlyphCache>();
  dwFactory_->QueryInterface(__uuidof(IDWriteFactory2),
                             reinterpret_cast<void**>(glyphCache_->dwFactory2.put()));
  if (SUCCEEDED(dwFactory_->CreateTypography(monoTypography_.put())) && monoTypography_) {
    // Match Windows Terminal default: disable contextual alternates and ligatures in monospace grid.
    monoTypography_->AddFontFeature({DWRITE_FONT_FEATURE_TAG_CONTEXTUAL_ALTERNATES, 0});
    monoTypography_->AddFontFeature({DWRITE_FONT_FEATURE_TAG_STANDARD_LIGATURES, 0});
  }
  float dashes[] = {2.0f, 2.0f};
  D2D1_STROKE_STYLE_PROPERTIES ssp = D2D1::StrokeStyleProperties(
      D2D1_CAP_STYLE_FLAT, D2D1_CAP_STYLE_FLAT, D2D1_CAP_STYLE_FLAT,
      D2D1_LINE_JOIN_MITER, 10.0f, D2D1_DASH_STYLE_CUSTOM, 0.0f);
  d2dFactory_->CreateStrokeStyle(&ssp, dashes, 2, dashedStyle_.put());
  D2D1_STROKE_STYLE_PROPERTIES rsp = D2D1::StrokeStyleProperties(
      D2D1_CAP_STYLE_ROUND, D2D1_CAP_STYLE_ROUND, D2D1_CAP_STYLE_ROUND,
      D2D1_LINE_JOIN_ROUND);
  d2dFactory_->CreateStrokeStyle(&rsp, nullptr, 0, roundStyle_.put());
  if (auto blobs = loadBundledFontResources(); blobs.size() == 4) {
    auto* loader = new (std::nothrow) EmbeddedFontCollectionLoader(std::move(blobs));
    if (loader) {
      HRESULT hr1 = dwFactory_->RegisterFontFileLoader(loader);
      HRESULT hr2 = dwFactory_->RegisterFontCollectionLoader(loader);
      if (SUCCEEDED(hr1) && SUCCEEDED(hr2)) {
        UINT32 key = 1;
        if (SUCCEEDED(dwFactory_->CreateCustomFontCollection(loader, &key, sizeof(key),
                                                             bundledFontCollection_.put())) &&
            bundledFontCollection_) {
          bundledLoaderToken_ = loader;
          bundledLoadersRegistered_ = true;
        } else {
          dwFactory_->UnregisterFontCollectionLoader(loader);
          dwFactory_->UnregisterFontFileLoader(loader);
          loader->Release();
        }
      } else {
        if (SUCCEEDED(hr1)) dwFactory_->UnregisterFontFileLoader(loader);
        if (SUCCEEDED(hr2)) dwFactory_->UnregisterFontCollectionLoader(loader);
        loader->Release();
      }
    }
  }
  rebuildTextFormats();
  return ensureTarget();
}

void TermRenderer::clearGlyphCache() {
  if (glyphCache_) glyphCache_->clear();
}

void TermRenderer::updateDpi(UINT dpi) {
  dpi_ = std::max<UINT>(96, dpi);
  if (rt_) {
    rt_->SetDpi(static_cast<float>(dpi_), static_cast<float>(dpi_));
  }
  viewW_ = static_cast<float>(pixelW_) * 96.0f / static_cast<float>(dpi_);
  viewH_ = static_cast<float>(pixelH_) * 96.0f / static_cast<float>(dpi_);
  clearGlyphCache();
  measureCellMetrics();
}

void TermRenderer::resize(UINT pixelW, UINT pixelH) {
  UINT nw = std::max<UINT>(1, pixelW);
  UINT nh = std::max<UINT>(1, pixelH);
  if (nw == pixelW_ && nh == pixelH_ && rt_) return;
  pixelW_ = nw;
  pixelH_ = nh;
  viewW_ = static_cast<float>(pixelW_) * 96.0f / static_cast<float>(dpi_);
  viewH_ = static_cast<float>(pixelH_) * 96.0f / static_cast<float>(dpi_);
  if (rt_) {
    HRESULT hr = rt_->Resize(D2D1::SizeU(pixelW_, pixelH_));
    if (hr == D2DERR_RECREATE_TARGET) {
      discardTarget();
    }
  }
}

void TermRenderer::updateFontSize(float fontSizePt) {
  updateFonts(fontSizePt, latinFamilyPref_, cjkFamilyPref_, lineHeight_, cellWidthFactor_);
}

void TermRenderer::updateLineHeight(float lineHeight) {
  float snapped = clampSnapLineHeight(lineHeight);
  if (std::fabs(snapped - lineHeight_) < 0.001f) return;
  lineHeight_ = snapped;
  measureCellMetrics();
}

void TermRenderer::updateCellWidth(float cellWidth) {
  float snapped = clampSnapCellWidth(cellWidth);
  if (std::fabs(snapped - cellWidthFactor_) < 0.001f) return;
  cellWidthFactor_ = snapped;
  measureCellMetrics();
}

void TermRenderer::updateFonts(float fontSizePt, const std::string& latinFamily, const std::string& cjkFamily,
                               float lineHeight, float cellWidth) {
  float next = clampSnapFontSizePt(fontSizePt);
  float nextLh = lineHeight >= 0.0f ? clampSnapLineHeight(lineHeight) : lineHeight_;
  float nextCw = cellWidth >= 0.0f ? clampSnapCellWidth(cellWidth) : cellWidthFactor_;
  bool fontChanged = (std::fabs(next - fontSizePt_) >= 0.001f || latinFamily != latinFamilyPref_ || cjkFamily != cjkFamilyPref_ || !termFmt_);
  bool metricsChanged = (std::fabs(nextLh - lineHeight_) >= 0.001f || std::fabs(nextCw - cellWidthFactor_) >= 0.001f);
  if (!fontChanged && !metricsChanged) return;
  fontSizePt_ = next;
  lineHeight_ = nextLh;
  cellWidthFactor_ = nextCw;
  latinFamilyPref_ = latinFamily;
  cjkFamilyPref_ = cjkFamily;
  if (fontChanged) {
    rebuildTextFormats();
  } else {
    measureCellMetrics();
  }
}

bool TermRenderer::ensureTarget() {
  if (rt_) return true;
  if (!hwnd_ || !d2dFactory_) return false;
  D2D1_RENDER_TARGET_PROPERTIES props = D2D1::RenderTargetProperties(
      D2D1_RENDER_TARGET_TYPE_DEFAULT,
      D2D1::PixelFormat(DXGI_FORMAT_B8G8R8A8_UNORM, D2D1_ALPHA_MODE_IGNORE),
      static_cast<float>(dpi_), static_cast<float>(dpi_));
  D2D1_HWND_RENDER_TARGET_PROPERTIES hprops = D2D1::HwndRenderTargetProperties(
      hwnd_, D2D1::SizeU(pixelW_, pixelH_), D2D1_PRESENT_OPTIONS_NONE);
  if (FAILED(d2dFactory_->CreateHwndRenderTarget(props, hprops, rt_.put()))) {
    return false;
  }
  rt_->SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_CLEARTYPE);
  rt_->CreateSolidColorBrush(D2D1::ColorF(1, 1, 1, 1), brush_.put());
  return true;
}

void TermRenderer::discardTarget() {
  brush_.reset();
  rt_.reset();
}

void TermRenderer::rebuildTextFormats() {
  if (!dwFactory_) return;
  // Convert typographic points (pt) to DIPs (96/72 = 4/3), matching Windows Terminal.
  const float fs = fontSizePt_ * (96.0f / 72.0f);
  auto makeFmt = [&](ComRef<IDWriteTextFormat>& out, const wchar_t* family, float size,
                     DWRITE_FONT_WEIGHT weight, IDWriteFontCollection* coll = nullptr) {
    out.reset();
    dwFactory_->CreateTextFormat(family, coll, weight, DWRITE_FONT_STYLE_NORMAL,
                                 DWRITE_FONT_STRETCH_NORMAL, size, L"zh-CN", out.put());
  };

  // Resolve Latin font (user preference -> bundled JetBrains Mono -> Cascadia Mono -> Consolas)
  ComRef<IDWriteFontCollection> sysFonts;
  dwFactory_->GetSystemFontCollection(sysFonts.put());
  auto fontExistsIn = [](IDWriteFontCollection* coll, const std::wstring& name) -> bool {
    if (!coll || name.empty()) return false;
    UINT32 idx = 0;
    BOOL exists = FALSE;
    return SUCCEEDED(coll->FindFamilyName(name.c_str(), &idx, &exists)) && exists;
  };
  auto fontExists = [&](const std::wstring& name) -> bool {
    return fontExistsIn(sysFonts.get(), name);
  };

  IDWriteFontCollection* latinColl = nullptr;
  std::wstring latinName = utf8ToWide(latinFamilyPref_);
  if (latinName.empty() || !fontExists(latinName)) {
    if (fontExistsIn(bundledFontCollection_.get(), L"JetBrains Mono")) {
      latinName = L"JetBrains Mono";
      latinColl = bundledFontCollection_.get();
    } else if (fontExists(L"Cascadia Mono")) {
      latinName = L"Cascadia Mono";
    } else {
      latinName = L"Consolas";
    }
  }
  resolvedLatinFamily_ = latinName;

  std::wstring cjkName = utf8ToWide(cjkFamilyPref_);
  if (!cjkName.empty() && !fontExists(cjkName)) {
    cjkName.clear();
  }
  resolvedCjkFamily_ = cjkName;

  makeFmt(termFmt_, resolvedLatinFamily_.c_str(), fs, DWRITE_FONT_WEIGHT_NORMAL, latinColl);
  makeFmt(termBoldFmt_, resolvedLatinFamily_.c_str(), fs, DWRITE_FONT_WEIGHT_BOLD, latinColl);
  if (termFmt_) termFmt_->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
  if (termBoldFmt_) termBoldFmt_->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);

  // Query primary Latin font vertical metrics so Latin and CJK glyphs share one unified baseline.
  latinAscentDip_ = fs * 1.02f;
  latinDescentDip_ = fs * 0.30f;
  latinLineGapDip_ = 0.0f;
  IDWriteFontCollection* metricsColl = latinColl ? latinColl : sysFonts.get();
  if (metricsColl) {
    UINT32 famIdx = 0;
    BOOL famExists = FALSE;
    if (SUCCEEDED(metricsColl->FindFamilyName(resolvedLatinFamily_.c_str(), &famIdx, &famExists)) && famExists) {
      ComRef<IDWriteFontFamily> fam;
      if (SUCCEEDED(metricsColl->GetFontFamily(famIdx, fam.put())) && fam) {
        ComRef<IDWriteFont> font;
        if (SUCCEEDED(fam->GetFirstMatchingFont(DWRITE_FONT_WEIGHT_NORMAL, DWRITE_FONT_STRETCH_NORMAL,
                                                DWRITE_FONT_STYLE_NORMAL, font.put())) && font) {
          DWRITE_FONT_METRICS fm{};
          font->GetMetrics(&fm);
          if (fm.designUnitsPerEm > 0) {
            float em = fs / static_cast<float>(fm.designUnitsPerEm);
            latinAscentDip_ = static_cast<float>(fm.ascent) * em;
            latinDescentDip_ = static_cast<float>(fm.descent) * em;
            latinLineGapDip_ = std::max(0.0f, static_cast<float>(fm.lineGap) * em);
          }
        }
      }
    }
  }

  if (!resolvedCjkFamily_.empty()) {
    makeFmt(termCjkFmt_, resolvedCjkFamily_.c_str(), fs, DWRITE_FONT_WEIGHT_NORMAL);
    makeFmt(termCjkBoldFmt_, resolvedCjkFamily_.c_str(), fs, DWRITE_FONT_WEIGHT_BOLD);
    if (termCjkFmt_) termCjkFmt_->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
    if (termCjkBoldFmt_) termCjkBoldFmt_->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
  } else {
    termCjkFmt_.reset();
    termCjkBoldFmt_.reset();
  }

  const wchar_t* uiFamily = L"Segoe UI Variable Text";
  if (!fontExists(uiFamily)) {
    uiFamily = L"Microsoft YaHei UI";
  }
  makeFmt(uiFmt_, uiFamily, 12.5f, DWRITE_FONT_WEIGHT_NORMAL);
  makeFmt(uiTabFmt_, uiFamily, 12.0f, DWRITE_FONT_WEIGHT_NORMAL);
  makeFmt(uiTabSemiFmt_, uiFamily, 12.0f, DWRITE_FONT_WEIGHT_SEMI_BOLD);
  makeFmt(uiSmallFmt_, uiFamily, 11.5f, DWRITE_FONT_WEIGHT_NORMAL);
  makeFmt(uiTinyFmt_, uiFamily, 10.5f, DWRITE_FONT_WEIGHT_MEDIUM);
  makeFmt(uiSemiFmt_, uiFamily, 12.5f, DWRITE_FONT_WEIGHT_SEMI_BOLD);
  makeFmt(uiTitleFmt_, uiFamily, 13.5f, DWRITE_FONT_WEIGHT_SEMI_BOLD);
  makeFmt(uiMonoFmt_, resolvedLatinFamily_.c_str(), 12.0f, DWRITE_FONT_WEIGHT_MEDIUM, latinColl);
  if (fontExists(L"Segoe Fluent Icons")) {
    makeFmt(uiCaptionIconFmt_, L"Segoe Fluent Icons", 10.0f, DWRITE_FONT_WEIGHT_NORMAL);
  } else if (fontExists(L"Segoe MDL2 Assets")) {
    makeFmt(uiCaptionIconFmt_, L"Segoe MDL2 Assets", 10.0f, DWRITE_FONT_WEIGHT_NORMAL);
  } else {
    uiCaptionIconFmt_.reset();
  }
  clearGlyphCache();
  measureCellMetrics();
}

void TermRenderer::ensureFontLists() {
  if (fontListsLoaded_ || !dwFactory_) return;
  fontListsLoaded_ = true;
  latinFonts_.clear();
  cjkFonts_.clear();
  latinFonts_.push_back({"", L"自动（默认）", true, true});
  cjkFonts_.push_back({"", L"自动（默认）", false, true});

  ComRef<IDWriteFontCollection> sysFonts;
  if (FAILED(dwFactory_->GetSystemFontCollection(sysFonts.put())) || !sysFonts) return;
  auto readLocName = [](IDWriteLocalizedStrings* names, const wchar_t* locale, std::wstring& out) -> bool {
    if (!names) return false;
    UINT32 idx = 0;
    BOOL exists = FALSE;
    if (locale && FAILED(names->FindLocaleName(locale, &idx, &exists))) return false;
    if (locale && !exists) return false;
    if (!locale && names->GetCount() == 0) return false;
    UINT32 len = 0;
    if (FAILED(names->GetStringLength(idx, &len)) || len == 0) return false;
    out.resize(len);
    return SUCCEEDED(names->GetString(idx, out.data(), len + 1));
  };

  UINT32 count = sysFonts->GetFontFamilyCount();
  for (UINT32 i = 0; i < count; ++i) {
    ComRef<IDWriteFontFamily> fam;
    if (FAILED(sysFonts->GetFontFamily(i, fam.put())) || !fam) continue;
    ComRef<IDWriteLocalizedStrings> names;
    if (FAILED(fam->GetFamilyNames(names.put())) || !names) continue;
    std::wstring canon, disp;
    if (!readLocName(names.get(), L"en-US", canon) && !readLocName(names.get(), nullptr, canon)) continue;
    if (!readLocName(names.get(), L"zh-CN", disp)) disp = canon;
    if (canon.empty() || canon[0] == L'@') continue;

    bool isMono = false;
    bool hasCjk = false;
    ComRef<IDWriteFont> font;
    if (SUCCEEDED(fam->GetFirstMatchingFont(DWRITE_FONT_WEIGHT_NORMAL, DWRITE_FONT_STRETCH_NORMAL,
                                            DWRITE_FONT_STYLE_NORMAL, font.put())) && font) {
      BOOL exists = FALSE;
      if (SUCCEEDED(font->HasCharacter(0x4E2Du, &exists)) && exists) {
        hasCjk = true;
      }
      IDWriteFont1* f1 = nullptr;
      if (SUCCEEDED(font->QueryInterface(__uuidof(IDWriteFont1), reinterpret_cast<void**>(&f1))) && f1) {
        isMono = f1->IsMonospacedFont() != FALSE;
        f1->Release();
      }
    }
    SystemFontItem item{wideToUtf8Local(canon), disp, isMono, hasCjk};
    latinFonts_.push_back(item);
    if (hasCjk) {
      cjkFonts_.push_back(item);
    }
  }

  auto ciLess = [](const std::wstring& a, const std::wstring& b) {
    return _wcsicmp(a.c_str(), b.c_str()) < 0;
  };
  if (latinFonts_.size() > 1) {
    std::sort(latinFonts_.begin() + 1, latinFonts_.end(), [&](const SystemFontItem& a, const SystemFontItem& b) {
      if (a.isMono != b.isMono) return a.isMono;
      return ciLess(a.displayName, b.displayName);
    });
  }
  if (cjkFonts_.size() > 1) {
    std::sort(cjkFonts_.begin() + 1, cjkFonts_.end(), [&](const SystemFontItem& a, const SystemFontItem& b) {
      return ciLess(a.displayName, b.displayName);
    });
  }
}

void TermRenderer::measureCellMetrics() {
  if (!dwFactory_ || !termFmt_) return;
  const float scale = dpiScale();
  auto snapDip = [scale](float dip) -> float {
    return std::round(dip * scale) / scale;
  };
  const float fs = fontSizePt_ * (96.0f / 72.0f);

  gridOriginX_ = snapDip(kPadLeftDip);
  gridOriginY_ = snapDip(kTitlebarDip + kPadTopDip);

  float naturalCw = fs * 0.60f;
  ComRef<IDWriteTextLayout> layout;
  if (SUCCEEDED(dwFactory_->CreateTextLayout(L"MMMMMMMMMM", 10, termFmt_.get(), 2000.0f, 200.0f,
                                             layout.put()))) {
    DWRITE_TEXT_METRICS tm{};
    if (SUCCEEDED(layout->GetMetrics(&tm))) {
      float cw = tm.widthIncludingTrailingWhitespace / 10.0f;
      if (cw > 2.0f) naturalCw = cw;
    }
  }
  if (fs > 1.0f) {
    naturalCellWidthFactor_ = std::clamp(naturalCw / fs, 0.46f, 0.90f);
  }
  float rawCw = (cellWidthFactor_ > 0.0f) ? (fs * cellWidthFactor_) : naturalCw;
  cellW_ = std::max(2.0f, snapDip(rawCw));
  // Match Windows Terminal (AtlasEngine): unset (0) uses font advanceHeight (ascent+descent+lineGap);
  // explicit multiplier multiplies fontSizeInPx (pt -> DIP), then rounds to physical pixels.
  float naturalH = latinAscentDip_ + latinDescentDip_ + latinLineGapDip_;
  if (fs > 1.0f) {
    naturalLineHeightFactor_ = std::clamp(naturalH / fs, 0.90f, 2.20f);
  }
  float rawCh = (lineHeight_ > 0.0f) ? (fs * lineHeight_) : naturalH;
  float ch = snapDip(rawCh);
  if (ch > 6.0f) cellH_ = ch;

  // Match Windows Terminal baseline: ascent + (lineGap + adjustedHeight - advanceHeight) / 2.
  baselineDip_ = snapDip(latinAscentDip_ + (latinLineGapDip_ + cellH_ - naturalH) * 0.5f);
  if (termFmt_) termFmt_->SetLineSpacing(DWRITE_LINE_SPACING_METHOD_UNIFORM, cellH_, baselineDip_);
  if (termBoldFmt_) termBoldFmt_->SetLineSpacing(DWRITE_LINE_SPACING_METHOD_UNIFORM, cellH_, baselineDip_);
  if (termCjkFmt_) termCjkFmt_->SetLineSpacing(DWRITE_LINE_SPACING_METHOD_UNIFORM, cellH_, baselineDip_);
  if (termCjkBoldFmt_) termCjkBoldFmt_->SetLineSpacing(DWRITE_LINE_SPACING_METHOD_UNIFORM, cellH_, baselineDip_);
  clearGlyphCache();
}

void TermRenderer::calcGridSize(int& outCols, int& outRows) const {
  float availW = std::max(40.0f, viewW_ - gridOriginX_ - kPadRightDip);
  float availH = std::max(24.0f, viewH_ - gridOriginY_ - kPadBottomDip);
  outCols = std::clamp(static_cast<int>(std::floor(availW / cellW_)), 20, 500);
  outRows = std::clamp(static_cast<int>(std::floor(availH / cellH_)), 5, 200);
}

bool TermRenderer::pointToCell(float dipX, float dipY, int& outRow, int& outCol) const {
  if (dipY < kTitlebarDip) return false;
  int cols = 80, rows = 24;
  calcGridSize(cols, rows);
  outCol = std::clamp(static_cast<int>(std::floor((dipX - gridOriginX_) / cellW_)), 0, cols - 1);
  outRow = std::clamp(static_cast<int>(std::floor((dipY - gridOriginY_) / cellH_)), 0, rows - 1);
  return true;
}

bool TermRenderer::pointToFracCell(float dipX, float dipY, int& outRow, float& outFracCol, bool clampY) const {
  if (!clampY && dipY < kTitlebarDip) return false;
  int cols = 80, rows = 24;
  calcGridSize(cols, rows);
  outFracCol = std::clamp((dipX - gridOriginX_) / cellW_, 0.0f, static_cast<float>(cols));
  outRow = std::clamp(static_cast<int>(std::floor((dipY - gridOriginY_) / cellH_)), 0, rows - 1);
  return true;
}

D2D1_POINT_2F TermRenderer::cellToDip(int row, int col) const {
  return D2D1::Point2F(gridOriginX_ + static_cast<float>(col) * cellW_,
                       gridOriginY_ + static_cast<float>(row) * cellH_);
}

D2D1_RECT_F TermRenderer::tabTitleRect(uint32_t localId) const {
  for (const auto& kv : tabTitleRects_) {
    if (kv.first == localId) return kv.second;
  }
  return D2D1::RectF(0, 0, 0, 0);
}

D2D1_RECT_F TermRenderer::floatOrbRect(const TermPrefs& prefs, float overrideX, float overrideY) const {
  float minY = kTitlebarDip + kFloatMarginDip;
  float maxY = std::max(minY, viewH_ - kFloatOrbSizeDip - kFloatMarginDip);
  float x = (overrideX >= 0.0f)
                ? overrideX
                : (prefs.floatOnLeft ? kFloatMarginDip : std::max(kFloatMarginDip, viewW_ - kFloatOrbSizeDip - kFloatMarginDip));
  float y = (overrideY >= 0.0f)
                ? overrideY
                : (minY + (maxY - minY) * std::clamp(prefs.floatYFraction, 0.0f, 1.0f));
  return D2D1::RectF(x, y, x + kFloatOrbSizeDip, y + kFloatOrbSizeDip);
}

D2D1_COLOR_F TermRenderer::rgb(uint32_t c, float alpha) const {
  return D2D1::ColorF(static_cast<float>((c >> 16) & 0xFFu) / 255.0f,
                      static_cast<float>((c >> 8) & 0xFFu) / 255.0f,
                      static_cast<float>(c & 0xFFu) / 255.0f, alpha);
}

void TermRenderer::fillRect(const D2D1_RECT_F& r, uint32_t c, float alpha) {
  brush_->SetColor(rgb(c, alpha));
  rt_->FillRectangle(r, brush_.get());
}

void TermRenderer::drawRect(const D2D1_RECT_F& r, uint32_t c, float stroke, float alpha) {
  brush_->SetColor(rgb(c, alpha));
  rt_->DrawRectangle(r, brush_.get(), stroke);
}

void TermRenderer::fillRoundRect(const D2D1_RECT_F& r, float rad, uint32_t c, float alpha) {
  brush_->SetColor(rgb(c, alpha));
  rt_->FillRoundedRectangle(D2D1::RoundedRect(r, rad, rad), brush_.get());
}

void TermRenderer::drawRoundRect(const D2D1_RECT_F& r, float rad, uint32_t c, float stroke, float alpha) {
  float inset = stroke * 0.5f;
  D2D1_RECT_F br = D2D1::RectF(r.left + inset, r.top + inset, r.right - inset, r.bottom - inset);
  float brr = std::max(0.0f, rad - inset);
  brush_->SetColor(rgb(c, alpha));
  rt_->DrawRoundedRectangle(D2D1::RoundedRect(br, brr, brr), brush_.get(), stroke);
}

void TermRenderer::drawText(const std::wstring& txt, const D2D1_RECT_F& r, IDWriteTextFormat* fmt,
                            uint32_t c, float alpha, DWRITE_TEXT_ALIGNMENT align,
                            DWRITE_PARAGRAPH_ALIGNMENT valign, bool ellipsis) {
  if (!fmt || txt.empty() || !dwFactory_) return;
  float rw = std::max(1.0f, r.right - r.left);
  float rh = std::max(1.0f, r.bottom - r.top);
  ComRef<IDWriteTextLayout> layout;
  if (FAILED(dwFactory_->CreateTextLayout(txt.c_str(), static_cast<UINT32>(txt.size()), fmt, rw, rh, layout.put()))) {
    return;
  }
  layout->SetTextAlignment(align);
  layout->SetParagraphAlignment(valign);
  layout->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
  if (ellipsis) {
    DWRITE_TRIMMING tr{DWRITE_TRIMMING_GRANULARITY_CHARACTER, 0, 0};
    ComRef<IDWriteInlineObject> sign;
    dwFactory_->CreateEllipsisTrimmingSign(fmt, sign.put());
    layout->SetTrimming(&tr, sign.get());
  }
  brush_->SetColor(rgb(c, alpha));
  rt_->DrawTextLayout(D2D1::Point2F(r.left, r.top), layout.get(), brush_.get(),
                      D2D1_DRAW_TEXT_OPTIONS_CLIP | D2D1_DRAW_TEXT_OPTIONS_ENABLE_COLOR_FONT);
}

bool TermRenderer::drawBoxOrBlockGlyph(uint32_t cp, float x, float y, float w, float h, uint32_t fg) {
  if (cp < 0x2500u || cp > 0x259Fu) return false;
  brush_->SetColor(rgb(fg, 1.0f));
  float cx = x + w * 0.5f;
  float cy = y + h * 0.5f;
  float stroke = std::max(1.0f, std::round(cellW_ * 0.13f));
  float heavy = std::max(2.0f, stroke * 1.9f);
  auto line = [&](float x1, float y1, float x2, float y2, float t) {
    rt_->DrawLine(D2D1::Point2F(x1, y1), D2D1::Point2F(x2, y2), brush_.get(), t);
  };

  // Block elements U+2580..U+259F
  if (cp >= 0x2580u && cp <= 0x259Fu) {
    switch (cp) {
      case 0x2580: fillRect(D2D1::RectF(x, y, x + w, cy), fg); return true;
      case 0x2581: case 0x2582: case 0x2583: case 0x2584:
      case 0x2585: case 0x2586: case 0x2587: case 0x2588: {
        float frac = static_cast<float>(cp - 0x2580u) / 8.0f;
        fillRect(D2D1::RectF(x, y + h * (1.0f - frac), x + w, y + h), fg);
        return true;
      }
      case 0x2589: case 0x258A: case 0x258B: case 0x258C:
      case 0x258D: case 0x258E: case 0x258F: {
        float frac = static_cast<float>(0x2590u - cp) / 8.0f;
        fillRect(D2D1::RectF(x, y, x + w * frac, y + h), fg);
        return true;
      }
      case 0x2590: fillRect(D2D1::RectF(cx, y, x + w, y + h), fg); return true;
      case 0x2591: fillRect(D2D1::RectF(x, y, x + w, y + h), fg, 0.25f); return true;
      case 0x2592: fillRect(D2D1::RectF(x, y, x + w, y + h), fg, 0.50f); return true;
      case 0x2593: fillRect(D2D1::RectF(x, y, x + w, y + h), fg, 0.75f); return true;
      case 0x2594: fillRect(D2D1::RectF(x, y, x + w, y + h / 8.0f), fg); return true;
      case 0x2595: fillRect(D2D1::RectF(x + w * 7.0f / 8.0f, y, x + w, y + h), fg); return true;
      default: return false;
    }
  }

  // Common box-drawing arms (light/heavy/double)
  float l = 0, r = 0, u = 0, d = 0; // 0=none, 1=light, 2=heavy, 3=double
  switch (cp) {
    case 0x2500: l = r = 1; break;
    case 0x2501: l = r = 2; break;
    case 0x2502: u = d = 1; break;
    case 0x2503: u = d = 2; break;
    case 0x250C: case 0x256D: r = d = 1; break;
    case 0x250F: r = d = 2; break;
    case 0x2510: case 0x256E: l = d = 1; break;
    case 0x2513: l = d = 2; break;
    case 0x2514: case 0x2570: r = u = 1; break;
    case 0x2517: r = u = 2; break;
    case 0x2518: case 0x256F: l = u = 1; break;
    case 0x251B: l = u = 2; break;
    case 0x251C: u = d = r = 1; break;
    case 0x2523: u = d = r = 2; break;
    case 0x2524: u = d = l = 1; break;
    case 0x252B: u = d = l = 2; break;
    case 0x252C: l = r = d = 1; break;
    case 0x2533: l = r = d = 2; break;
    case 0x2534: l = r = u = 1; break;
    case 0x253B: l = r = u = 2; break;
    case 0x253C: l = r = u = d = 1; break;
    case 0x254B: l = r = u = d = 2; break;
    case 0x2550: l = r = 3; break;
    case 0x2551: u = d = 3; break;
    case 0x2554: r = d = 3; break;
    case 0x2557: l = d = 3; break;
    case 0x255A: r = u = 3; break;
    case 0x255D: l = u = 3; break;
    case 0x2560: u = d = r = 3; break;
    case 0x2563: u = d = l = 3; break;
    case 0x2566: l = r = d = 3; break;
    case 0x2569: l = r = u = 3; break;
    case 0x256C: l = r = u = d = 3; break;
    case 0x2574: l = 1; break;
    case 0x2575: u = 1; break;
    case 0x2576: r = 1; break;
    case 0x2577: d = 1; break;
    case 0x2578: l = 2; break;
    case 0x2579: u = 2; break;
    case 0x257A: r = 2; break;
    case 0x257B: d = 2; break;
    default: return false;
  }
  float gap = std::max(1.5f, stroke * 1.4f);
  if (l == 1) line(x, cy, cx, cy, stroke);
  else if (l == 2) line(x, cy, cx, cy, heavy);
  else if (l == 3) { line(x, cy - gap, cx, cy - gap, stroke); line(x, cy + gap, cx, cy + gap, stroke); }
  if (r == 1) line(cx, cy, x + w, cy, stroke);
  else if (r == 2) line(cx, cy, x + w, cy, heavy);
  else if (r == 3) { line(cx, cy - gap, x + w, cy - gap, stroke); line(cx, cy + gap, x + w, cy + gap, stroke); }
  if (u == 1) line(cx, y, cx, cy, stroke);
  else if (u == 2) line(cx, y, cx, cy, heavy);
  else if (u == 3) { line(cx - gap, y, cx - gap, cy, stroke); line(cx + gap, y, cx + gap, cy, stroke); }
  if (d == 1) line(cx, cy, cx, y + h, stroke);
  else if (d == 2) line(cx, cy, cx, y + h, heavy);
  else if (d == 3) { line(cx - gap, cy, cx - gap, y + h, stroke); line(cx + gap, cy, cx + gap, y + h, stroke); }
  return true;
}

void TermRenderer::render(const RenderFrameState& st) {
  if (!ensureTarget()) return;
  hits_.clear();
  tabTitleRects_.clear();
  scrollbarRect_ = D2D1::RectF(0, 0, 0, 0);
  fontSliderRect_ = D2D1::RectF(0, 0, 0, 0);
  fontSearchRect_ = D2D1::RectF(0, 0, 0, 0);
  panelScrollTrackRect_ = D2D1::RectF(0, 0, 0, 0);
  panelScrollThumbRect_ = D2D1::RectF(0, 0, 0, 0);
  panelMaxScrollY_ = 0.0f;

  rt_->BeginDraw();
  rt_->Clear(rgb(st.scheme.bg));

  drawTerminalGrid(st);
  drawScrollbar(st);
  if (st.showEmptyCard) drawEmptyCard(st);
  if (st.showReconnectBanner) drawReconnectBanner(st);
  drawTitlebar(st);

  D2D1_RECT_F orbRect = floatOrbRect(st.prefs, st.floatDragX, st.floatDragY);
  if (st.panelOpen) {
    hits_.push_back({D2D1::RectF(0, kTitlebarDip, viewW_, viewH_), HitKind::PanelBackdrop, 0, {}});
    drawControlPanel(st, orbRect);
  }
  drawFloatOrb(st);
  if (!st.toastText.empty()) drawToast(st);

  HRESULT hr = rt_->EndDraw();
  if (hr == D2DERR_RECREATE_TARGET) {
    discardTarget();
  }
}

void TermRenderer::drawTitlebar(const RenderFrameState& st) {
  const auto& sc = st.scheme;
  uint32_t sepCol = sc.isLight ? 0x000000u : 0xFFFFFFu;
  fillRect(D2D1::RectF(0, 0, viewW_, kTitlebarDip), sc.stripBg);

  // Caption buttons on right (3 × 46px, matching Windows 10/11 native metrics)
  float capW = 46.0f;
  float closeX = viewW_ - capW;
  float maxX = closeX - capW;
  float minX = maxX - capW;

  D2D1_RECT_F rMin = D2D1::RectF(minX, 0, maxX, kTitlebarDip);
  D2D1_RECT_F rMax = D2D1::RectF(maxX, 0, closeX, kTitlebarDip);
  D2D1_RECT_F rClose = D2D1::RectF(closeX, 0, viewW_, kTitlebarDip);
  if (st.hoveredKind == HitKind::CaptionMin) fillRect(rMin, sc.tabHoverBg);
  if (st.hoveredKind == HitKind::CaptionMax) fillRect(rMax, sc.tabHoverBg);
  if (st.hoveredKind == HitKind::CaptionClose) fillRect(rClose, 0xC42B1Cu);

  uint32_t capFg = sc.textMuted;
  uint32_t minFg = (st.hoveredKind == HitKind::CaptionMin) ? sc.textPrimary : capFg;
  uint32_t maxFg = (st.hoveredKind == HitKind::CaptionMax) ? sc.textPrimary : capFg;
  uint32_t closeFg = (st.hoveredKind == HitKind::CaptionClose) ? 0xFFFFFFu : capFg;
  if (uiCaptionIconFmt_) {
    // Use grayscale AA so thin 1px caption icon strokes stay crisp without ClearType color fringing.
    auto prevAA = rt_->GetTextAntialiasMode();
    rt_->SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_GRAYSCALE);
    drawText(L"\uE921", rMin, uiCaptionIconFmt_.get(), minFg, 1.0f,
             DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false);
    drawText(st.windowMaximized ? L"\uE923" : L"\uE922", rMax, uiCaptionIconFmt_.get(), maxFg, 1.0f,
             DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false);
    drawText(L"\uE8BB", rClose, uiCaptionIconFmt_.get(), closeFg, 1.0f,
             DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false);
    rt_->SetTextAntialiasMode(prevAA);
  } else {
    float cy = kTitlebarDip * 0.5f;
    float minCx = minX + capW * 0.5f;
    float maxCx = maxX + capW * 0.5f;
    float closeCx = closeX + capW * 0.5f;
    brush_->SetColor(rgb(minFg));
    rt_->DrawLine(D2D1::Point2F(minCx - 5.0f, cy), D2D1::Point2F(minCx + 5.0f, cy), brush_.get(), 1.0f);
    brush_->SetColor(rgb(maxFg));
    if (st.windowMaximized) {
      D2D1_RECT_F front = D2D1::RectF(maxCx - 5.0f, cy - 3.0f, maxCx + 3.0f, cy + 5.0f);
      rt_->DrawLine(D2D1::Point2F(maxCx - 3.0f, cy - 5.0f), D2D1::Point2F(maxCx + 5.0f, cy - 5.0f), brush_.get(), 1.0f);
      rt_->DrawLine(D2D1::Point2F(maxCx + 5.0f, cy - 5.0f), D2D1::Point2F(maxCx + 5.0f, cy + 3.0f), brush_.get(), 1.0f);
      rt_->DrawLine(D2D1::Point2F(maxCx - 3.0f, cy - 5.0f), D2D1::Point2F(maxCx - 3.0f, cy - 3.0f), brush_.get(), 1.0f);
      rt_->DrawLine(D2D1::Point2F(maxCx + 3.0f, cy + 3.0f), D2D1::Point2F(maxCx + 5.0f, cy + 3.0f), brush_.get(), 1.0f);
      rt_->DrawRectangle(front, brush_.get(), 1.0f);
    } else {
      rt_->DrawRectangle(D2D1::RectF(maxCx - 5.0f, cy - 5.0f, maxCx + 5.0f, cy + 5.0f), brush_.get(), 1.0f);
    }
    brush_->SetColor(rgb(closeFg));
    rt_->DrawLine(D2D1::Point2F(closeCx - 5.0f, cy - 5.0f), D2D1::Point2F(closeCx + 5.0f, cy + 5.0f), brush_.get(), 1.0f);
    rt_->DrawLine(D2D1::Point2F(closeCx + 5.0f, cy - 5.0f), D2D1::Point2F(closeCx - 5.0f, cy + 5.0f), brush_.get(), 1.0f);
  }

  // Base drag region pushed first (lowest hitTest priority) so tabs and buttons override it.
  hits_.push_back({D2D1::RectF(0, 0, minX, kTitlebarDip), HitKind::DragTitlebar, 0, {}});

  hits_.push_back({rMin, HitKind::CaptionMin, 0, {}});
  hits_.push_back({rMax, HitKind::CaptionMax, 0, {}});
  hits_.push_back({rClose, HitKind::CaptionClose, 0, {}});

  // Route status pill left of caption buttons (exact DWrite measurement so short windows don't prematurely clip)
  std::wstring pillText = st.deviceName.empty() ? L"远程设备" : st.deviceName;
  if (!st.routeBadge.empty() && st.routeBadge != st.deviceName) {
    pillText += L"  " + st.routeBadge;
  } else if (!st.tunnelConnected) {
    pillText += L"  已断开";
  }
  float measuredPillTextW = static_cast<float>(pillText.size()) * 6.8f;
  if (dwFactory_ && uiSmallFmt_ && !pillText.empty()) {
    ComRef<IDWriteTextLayout> pLayout;
    if (SUCCEEDED(dwFactory_->CreateTextLayout(pillText.c_str(), static_cast<UINT32>(pillText.size()),
                                               uiSmallFmt_.get(), 400.0f, 24.0f, pLayout.put()))) {
      pLayout->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
      DWRITE_TEXT_METRICS tm{};
      if (SUCCEEDED(pLayout->GetMetrics(&tm))) {
        measuredPillTextW = tm.widthIncludingTrailingWhitespace;
      }
    }
  }
  float pillW = std::min(260.0f, std::max(48.0f, std::ceil(measuredPillTextW) + 31.0f));
  float pillRight = minX - 8.0f;
  float minPillLeft = std::max(180.0f, pillRight - std::min(pillW, std::max(48.0f, pillRight - 180.0f)));
  float pillLeft = std::max(minPillLeft, pillRight - pillW);
  if (pillRight > pillLeft + 48.0f) {
    D2D1_RECT_F rPill = D2D1::RectF(pillLeft, 4.0f, pillRight, 28.0f);
    fillRoundRect(rPill, 12.0f, sc.isLight ? 0x000000u : 0xFFFFFFu, 0.08f);
    uint32_t dotCol = st.tunnelConnected ? 0x22C55Eu : 0xF59E0Bu;
    brush_->SetColor(rgb(dotCol));
    rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(pillLeft + 12.0f, 16.0f), 3.5f, 3.5f), brush_.get());
    drawText(pillText, D2D1::RectF(pillLeft + 21.0f, 4.0f, pillRight - 8.0f, 28.0f), uiSmallFmt_.get(), sc.textMuted);
  }

  // Tabs + optional Windows-Terminal-style overflow arrows (< / >) + NewTab (+ / v)
  constexpr float kMinTabW = 112.0f;
  constexpr float kMaxTabW = 198.0f;
  constexpr float kArrowW = 24.0f;
  float stripStart = 8.0f;
  float stripEnd = std::max(stripStart + 120.0f, pillLeft - 68.0f);
  float availW = stripEnd - stripStart;
  size_t n = st.tabs.size();
  bool overflow = (n > 0 && static_cast<float>(n) * kMinTabW > availW + 0.5f);
  float viewLeft = stripStart;
  float viewRight = stripEnd;
  float tabW = 0.0f;
  float scrollX = 0.0f;
  if (overflow) {
    viewLeft = stripStart + kArrowW + 2.0f;
    viewRight = stripEnd - kArrowW - 2.0f;
    if (viewRight < viewLeft + 40.0f) viewRight = viewLeft + 40.0f;
    tabW = kMinTabW;
    float contentW = static_cast<float>(n) * tabW;
    float viewW = viewRight - viewLeft;
    tabMaxScrollX_ = std::max(0.0f, contentW - viewW);
    scrollX = std::clamp(st.tabScrollX, 0.0f, tabMaxScrollX_);
  } else {
    tabW = n > 0 ? std::clamp(availW / static_cast<float>(n), kMinTabW, kMaxTabW) : 0.0f;
    tabMaxScrollX_ = 0.0f;
    scrollX = 0.0f;
  }
  tabViewLeft_ = viewLeft;
  tabViewRight_ = viewRight;
  tabWidthDip_ = tabW;

  auto drawTriangleArrow = [&](float cx, float cy, bool leftDir, float alpha) {
    ComRef<ID2D1PathGeometry> tri;
    if (SUCCEEDED(d2dFactory_->CreatePathGeometry(tri.put()))) {
      ComRef<ID2D1GeometrySink> sink;
      if (SUCCEEDED(tri->Open(sink.put()))) {
        if (leftDir) {
          sink->BeginFigure(D2D1::Point2F(cx + 3.0f, cy - 4.5f), D2D1_FIGURE_BEGIN_FILLED);
          sink->AddLine(D2D1::Point2F(cx - 3.0f, cy));
          sink->AddLine(D2D1::Point2F(cx + 3.0f, cy + 4.5f));
        } else {
          sink->BeginFigure(D2D1::Point2F(cx - 3.0f, cy - 4.5f), D2D1_FIGURE_BEGIN_FILLED);
          sink->AddLine(D2D1::Point2F(cx + 3.0f, cy));
          sink->AddLine(D2D1::Point2F(cx - 3.0f, cy + 4.5f));
        }
        sink->EndFigure(D2D1_FIGURE_END_CLOSED);
        sink->Close();
        brush_->SetColor(rgb(sc.textPrimary, alpha));
        rt_->FillGeometry(tri.get(), brush_.get());
      }
    }
  };

  auto drawOneTab = [&](size_t i, float baseLeft, float drawOffsetX, bool isDragged) {
    const auto& tab = st.tabs[i];
    float tx = baseLeft + drawOffsetX;
    D2D1_RECT_F rTab = D2D1::RectF(tx, 4.0f, tx + tabW, kTitlebarDip);
    bool hovered = (static_cast<int>(i) == st.hoveredTabIdx) || isDragged;
    if (isDragged) {
      fillRoundRect(D2D1::RectF(rTab.left, rTab.top, rTab.right, rTab.bottom + 8.0f), 7.0f, tab.active ? sc.bg : sc.tabHoverBg);
      drawRoundRect(D2D1::RectF(rTab.left, rTab.top, rTab.right, rTab.bottom + 4.0f), 7.0f, sc.textMuted, 1.0f, 0.45f);
    } else if (tab.active) {
      // Rounded top corners seamlessly connected to terminal viewport
      fillRoundRect(D2D1::RectF(rTab.left, rTab.top, rTab.right, rTab.bottom + 8.0f), 7.0f, sc.bg);
    } else if (hovered) {
      fillRoundRect(D2D1::RectF(rTab.left, rTab.top, rTab.right, rTab.bottom + 8.0f), 7.0f, sc.tabHoverBg);
    } else if (i > 0 && !st.tabs[i - 1].active && static_cast<int>(i - 1) != st.hoveredTabIdx && st.tabs[i - 1].localId != st.dragTabId) {
      fillRect(D2D1::RectF(tx, 10.0f, tx + 1.0f, 26.0f), sepCol, 0.12f);
    }

    // Small terminal glyph icon
    uint32_t fg = tab.active ? sc.textPrimary : sc.textMuted;
    D2D1_RECT_F rIcon = D2D1::RectF(tx + 10.0f, 12.0f, tx + 24.0f, 24.0f);
    drawRoundRect(rIcon, 2.5f, fg, 1.2f, 0.85f);
    brush_->SetColor(rgb(fg, 0.85f));
    rt_->DrawLine(D2D1::Point2F(rIcon.left + 3.5f, rIcon.top + 3.5f), D2D1::Point2F(rIcon.left + 6.5f, rIcon.top + 6.0f), brush_.get(), 1.2f);
    rt_->DrawLine(D2D1::Point2F(rIcon.left + 6.5f, rIcon.top + 6.0f), D2D1::Point2F(rIcon.left + 3.5f, rIcon.top + 8.5f), brush_.get(), 1.2f);

    float closeBtnLeft = rTab.right - 26.0f;
    float rightTextEdge = closeBtnLeft - 4.0f;
    if (tab.status == TabStatus::Reconnecting || tab.status == TabStatus::Detached || tab.status == TabStatus::Exited) {
      uint32_t dCol = tab.status == TabStatus::Reconnecting ? 0xF59E0Bu
                    : tab.status == TabStatus::Detached ? 0x22C55Eu : 0x71717Au;
      brush_->SetColor(rgb(dCol, tab.status == TabStatus::Detached ? 0.82f : 1.0f));
      rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(closeBtnLeft - 7.0f, 18.0f), 3.0f, 3.0f), brush_.get());
      rightTextEdge -= 14.0f;
    }

    D2D1_RECT_F rTitle = D2D1::RectF(tx + 30.0f, 6.0f, rightTextEdge, 30.0f);
    D2D1_RECT_F rEdit = D2D1::RectF(rTitle.left, 7.0f, std::max(rTitle.left + 40.0f, rTitle.right), 29.0f);
    tabTitleRects_.push_back({tab.localId, rEdit});
    if (tab.editing) {
      fillRoundRect(rEdit, 5.0f, sc.stripBg);
      drawRoundRect(rEdit, 5.0f, sc.textMuted, 1.0f, 0.75f);
    } else {
      drawText(tab.title, rTitle, tab.active ? uiTabSemiFmt_.get() : uiTabFmt_.get(), fg);
    }

    D2D1_RECT_F rTabClose = D2D1::RectF(closeBtnLeft, 8.0f, closeBtnLeft + 20.0f, 28.0f);
    if (!isDragged && hovered && st.hoveredTabClose) {
      fillRoundRect(rTabClose, 4.0f, sepCol, 0.16f);
    }
    brush_->SetColor(rgb(fg, !isDragged && hovered && st.hoveredTabClose ? 1.0f : 0.72f));
    rt_->DrawLine(D2D1::Point2F(rTabClose.left + 6, rTabClose.top + 6), D2D1::Point2F(rTabClose.right - 6, rTabClose.bottom - 6), brush_.get(), 1.2f);
    rt_->DrawLine(D2D1::Point2F(rTabClose.right - 6, rTabClose.top + 6), D2D1::Point2F(rTabClose.left + 6, rTabClose.bottom - 6), brush_.get(), 1.2f);

    if (!isDragged) {
      float clLeft = std::max(baseLeft, viewLeft);
      float clRight = std::min(baseLeft + tabW, viewRight);
      if (clRight > clLeft) {
        // Push TabItem before TabClose so reverse hitTest checks the close button first.
        hits_.push_back({D2D1::RectF(clLeft, 4.0f, clRight, kTitlebarDip), HitKind::TabItem, tab.localId, {}});
        float cLeft = std::max(baseLeft + tabW - 26.0f, viewLeft);
        float cRight = std::min(baseLeft + tabW - 6.0f, viewRight);
        if (cRight > cLeft + 2.0f) {
          hits_.push_back({D2D1::RectF(cLeft, 8.0f, cRight, 28.0f), HitKind::TabClose, tab.localId, {}});
        }
      }
    }
  };

  rt_->PushAxisAlignedClip(D2D1::RectF(viewLeft, 0.0f, viewRight, kTitlebarDip + 1.0f), D2D1_ANTIALIAS_MODE_ALIASED);
  int draggedIdx = -1;
  float draggedBaseLeft = 0.0f;
  for (size_t i = 0; i < n; ++i) {
    float baseLeft = viewLeft + static_cast<float>(i) * tabW - scrollX;
    if (st.dragTabId != 0 && st.tabs[i].localId == st.dragTabId) {
      draggedIdx = static_cast<int>(i);
      draggedBaseLeft = baseLeft;
      continue;
    }
    if (baseLeft + tabW < viewLeft - 2.0f || baseLeft > viewRight + 2.0f) continue;
    drawOneTab(i, baseLeft, 0.0f, false);
  }
  if (draggedIdx >= 0) {
    drawOneTab(static_cast<size_t>(draggedIdx), draggedBaseLeft, st.dragOffsetX, true);
  }
  rt_->PopAxisAlignedClip();

  if (overflow) {
    bool canL = scrollX > 0.5f;
    bool canR = scrollX < tabMaxScrollX_ - 0.5f;
    D2D1_RECT_F rArrowL = D2D1::RectF(stripStart, 6.0f, stripStart + kArrowW, 30.0f);
    D2D1_RECT_F rArrowR = D2D1::RectF(stripEnd - kArrowW, 6.0f, stripEnd, 30.0f);
    if (canL && st.hoveredKind == HitKind::TabScrollLeft) fillRoundRect(rArrowL, 6.0f, sc.tabHoverBg);
    if (canR && st.hoveredKind == HitKind::TabScrollRight) fillRoundRect(rArrowR, 6.0f, sc.tabHoverBg);
    drawTriangleArrow((rArrowL.left + rArrowL.right) * 0.5f, 18.0f, true, canL ? 0.86f : 0.28f);
    drawTriangleArrow((rArrowR.left + rArrowR.right) * 0.5f, 18.0f, false, canR ? 0.86f : 0.28f);
    hits_.push_back({rArrowL, HitKind::TabScrollLeft, 0, {}});
    hits_.push_back({rArrowR, HitKind::TabScrollRight, 0, {}});
  }

  // + / v group (fixed right of ▶ arrow when overflowing)
  float groupX = overflow ? (stripEnd + 6.0f) : (viewLeft + static_cast<float>(n) * tabW + 6.0f);
  D2D1_RECT_F rPlus = D2D1::RectF(groupX, 6.0f, groupX + 28.0f, 30.0f);
  D2D1_RECT_F rDrop = D2D1::RectF(groupX + 29.0f, 6.0f, groupX + 53.0f, 30.0f);
  if (st.hoveredKind == HitKind::NewTabBtn) fillRoundRect(rPlus, 6.0f, sc.tabHoverBg);
  if (st.hoveredKind == HitKind::MenuDropBtn) fillRoundRect(rDrop, 6.0f, sc.tabHoverBg);
  brush_->SetColor(rgb(st.hoveredKind == HitKind::NewTabBtn ? sc.textPrimary : sc.textMuted));
  rt_->DrawLine(D2D1::Point2F(rPlus.left + 9, 18), D2D1::Point2F(rPlus.right - 9, 18), brush_.get(), 1.4f);
  rt_->DrawLine(D2D1::Point2F(rPlus.left + 14, 13), D2D1::Point2F(rPlus.left + 14, 23), brush_.get(), 1.4f);
  fillRect(D2D1::RectF(groupX + 28.0f, 12.0f, groupX + 29.0f, 24.0f), sepCol, 0.14f);
  brush_->SetColor(rgb(st.hoveredKind == HitKind::MenuDropBtn ? sc.textPrimary : sc.textMuted));
  rt_->DrawLine(D2D1::Point2F(rDrop.left + 8, 16), D2D1::Point2F(rDrop.left + 12, 20), brush_.get(), 1.4f);
  rt_->DrawLine(D2D1::Point2F(rDrop.left + 12, 20), D2D1::Point2F(rDrop.left + 16, 16), brush_.get(), 1.4f);
  hits_.push_back({rPlus, HitKind::NewTabBtn, 0, {}});
  hits_.push_back({rDrop, HitKind::MenuDropBtn, 0, {}});
}

void TermRenderer::drawTerminalGrid(const RenderFrameState& st) {
  auto* buf = st.activeBuffer;
  if (!buf || !termFmt_) return;

  rt_->PushAxisAlignedClip(D2D1::RectF(0.0f, kTitlebarDip, viewW_, viewH_), D2D1_ANTIALIAS_MODE_ALIASED);
  const int rows = buf->rows();
  const int cols = buf->cols();
  std::vector<RenderCell> rowCells(static_cast<size_t>(cols));
  std::vector<UINT16> gIdx;
  std::vector<FLOAT> gAdv;
  std::vector<DWRITE_GLYPH_OFFSET> gOff;
  gIdx.reserve(static_cast<size_t>(cols));
  gAdv.reserve(static_cast<size_t>(cols));
  gOff.reserve(static_cast<size_t>(cols));
  struct RowDeco { float x, y, w, h; uint32_t fg; };
  std::vector<RowDeco> rowDecos;
  const float scale = dpiScale();

  auto getOrCreateGlyph = [&](const RenderCell& cell, bool useCjkFmt, float w) -> GlyphCache::Entry* {
    if (!glyphCache_) return nullptr;
    GlyphCache::Key key{};
    key.charCount = cell.charCount;
    key.width = std::max<uint8_t>(1, cell.width);
    key.flags = (cell.bold ? 1u : 0u) | (cell.italic ? 2u : 0u) | (useCjkFmt ? 4u : 0u);
    for (uint8_t i = 0; i < cell.charCount; ++i) key.chars[i] = cell.chars[i];

    auto it = glyphCache_->entries.find(key);
    if (it != glyphCache_->entries.end()) return it->second.get();

    if (glyphCache_->entries.size() >= GlyphCache::kMaxEntries) {
      glyphCache_->clear();
    }
    std::wstring g;
    for (uint8_t i = 0; i < cell.charCount; ++i) codepointToUtf16(cell.chars[i], g);
    IDWriteTextFormat* fmt = useCjkFmt
                                 ? ((cell.bold && termCjkBoldFmt_) ? termCjkBoldFmt_.get() : termCjkFmt_.get())
                                 : ((cell.bold && termBoldFmt_) ? termBoldFmt_.get() : termFmt_.get());
    float layoutW = cell.width == 2 ? w : (w + 1.0f);
    auto entry = std::make_unique<GlyphCache::Entry>();
    if (FAILED(dwFactory_->CreateTextLayout(g.c_str(), static_cast<UINT32>(g.size()), fmt,
                                            layoutW, cellH_, entry->layout.put())) ||
        !entry->layout) {
      return nullptr;
    }
    // Use NEAR with the format's unified UNIFORM line spacing/baseline so Latin and CJK align on one line.
    entry->layout->SetParagraphAlignment(DWRITE_PARAGRAPH_ALIGNMENT_NEAR);
    entry->layout->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
    if (monoTypography_) {
      entry->layout->SetTypography(monoTypography_.get(), {0, static_cast<UINT32>(g.size())});
    }
    if (cell.width == 2) {
      entry->layout->SetTextAlignment(DWRITE_TEXT_ALIGNMENT_CENTER);
    }
    if (cell.italic) {
      entry->layout->SetFontStyle(DWRITE_FONT_STYLE_ITALIC, {0, static_cast<UINT32>(g.size())});
    }
    // Extract single monochrome glyph run once so repeated frames can batch via DrawGlyphRun.
    // Multi-run/color-emoji glyphs stay on the cached IDWriteTextLayout fallback path.
    GlyphCache::RunExtractor extractor(glyphCache_->dwFactory2.get(), scale, *entry);
    entry->layout->Draw(nullptr, &extractor, 0.0f, 0.0f);
    if (entry->canBatch) {
      entry->layout.reset();
    }
    auto* raw = entry.get();
    glyphCache_->entries.emplace(key, std::move(entry));
    return raw;
  };

  for (int r = 0; r < rows; ++r) {
    float y = gridOriginY_ + static_cast<float>(r) * cellH_;
    for (int c = 0; c < cols; ++c) {
      buf->getViewportCell(r, c, rowCells[static_cast<size_t>(c)]);
    }

    // 1. Batched background runs (grid origin and cell dimensions are pixel-snapped).
    int c = 0;
    while (c < cols) {
      uint32_t bg = rowCells[static_cast<size_t>(c)].bg;
      if (bg == st.scheme.bg && !rowCells[static_cast<size_t>(c)].selected) {
        c++;
        continue;
      }
      int start = c++;
      while (c < cols && rowCells[static_cast<size_t>(c)].bg == bg) c++;
      float x0 = gridOriginX_ + static_cast<float>(start) * cellW_;
      float x1 = gridOriginX_ + static_cast<float>(c) * cellW_;
      fillRect(D2D1::RectF(x0, y, x1, y + cellH_), bg);
    }

    // 2. Cached & row-batched glyphs (fallback to cached IDWriteTextLayout for multi-run/color emoji)
    rowDecos.clear();
    IDWriteFontFace* curFace = nullptr;
    float curEmSize = 0.0f;
    float curBaselineY = 0.0f;
    float batchOriginX = 0.0f;
    float prevGlyphOriginX = 0.0f;
    uint32_t curFg = 0;
    uint8_t curBidi = 0;
    BOOL curSideways = FALSE;

    auto flushGlyphRun = [&]() {
      if (!curFace || gIdx.empty()) return;
      DWRITE_GLYPH_RUN run{};
      run.fontFace = curFace;
      run.fontEmSize = curEmSize;
      run.glyphCount = static_cast<UINT32>(gIdx.size());
      run.glyphIndices = gIdx.data();
      run.glyphAdvances = gAdv.data();
      run.glyphOffsets = gOff.data();
      run.isSideways = curSideways;
      run.bidiLevel = curBidi;
      brush_->SetColor(rgb(curFg));
      rt_->DrawGlyphRun(D2D1::Point2F(batchOriginX, y + curBaselineY), &run, brush_.get(),
                        DWRITE_MEASURING_MODE_NATURAL);
      gIdx.clear();
      gAdv.clear();
      gOff.clear();
      curFace = nullptr;
    };

    for (c = 0; c < cols; ++c) {
      const auto& cell = rowCells[static_cast<size_t>(c)];
      if (cell.width == 0 || cell.conceal || cell.charCount == 0 || cell.chars[0] == 0 || cell.chars[0] == ' ' ||
          cell.chars[0] == TerminalBuffer::kWideTailSentinel) {
        continue;
      }
      float x = gridOriginX_ + static_cast<float>(c) * cellW_;
      float w = cellW_ * static_cast<float>(std::max<uint8_t>(1, cell.width));

      if (cell.charCount == 1 && cell.chars[0] >= 0x2500u && cell.chars[0] <= 0x259Fu) {
        flushGlyphRun();
        if (drawBoxOrBlockGlyph(cell.chars[0], x, y, w, cellH_, cell.fg)) {
          continue;
        }
      }

      bool useCjkFmt = !resolvedCjkFamily_.empty() && termCjkFmt_ &&
                       (cell.width == 2 || isCjkOrWideCodepoint(cell.chars[0]));
      GlyphCache::Entry* entry = getOrCreateGlyph(cell, useCjkFmt, w);
      if (entry) {
        if (entry->canBatch) {
          if (curFace && (curFace != entry->fontFace.get() || curFg != cell.fg ||
                          curEmSize != entry->fontEmSize || curBaselineY != entry->baselineY ||
                          curBidi != entry->bidiLevel || curSideways != entry->isSideways)) {
            flushGlyphRun();
          }
          float glyphOriginX = x + entry->originX;
          if (!curFace) {
            curFace = entry->fontFace.get();
            curFg = cell.fg;
            curEmSize = entry->fontEmSize;
            curBaselineY = entry->baselineY;
            curBidi = entry->bidiLevel;
            curSideways = entry->isSideways;
            batchOriginX = glyphOriginX;
          } else {
            gAdv.back() = glyphOriginX - prevGlyphOriginX;
          }
          prevGlyphOriginX = glyphOriginX;
          gIdx.push_back(entry->glyphIndex);
          gAdv.push_back(w);
          gOff.push_back({entry->advanceOffset, entry->ascenderOffset});
        } else {
          flushGlyphRun();
          // Do not hard-clip individual glyphs to [x, x+w] x [y, y+cellH_]: italic slant and tall
          // ascenders naturally overhang a single cell.
          brush_->SetColor(rgb(cell.fg));
          rt_->DrawTextLayout(D2D1::Point2F(x, y), entry->layout.get(), brush_.get(),
                              D2D1_DRAW_TEXT_OPTIONS_ENABLE_COLOR_FONT);
        }
      }
      if (cell.underline) {
        rowDecos.push_back({x, y + cellH_ - 2.0f, w, 1.0f, cell.fg});
      }
      if (cell.strike) {
        rowDecos.push_back({x, y + cellH_ * 0.5f, w, 1.0f, cell.fg});
      }
    }
    flushGlyphRun();
    for (const auto& d : rowDecos) {
      fillRect(D2D1::RectF(d.x, d.y, d.x + d.w, d.y + d.h), d.fg);
    }
  }

  // 3. Cursor (pinned to user preference; live preview even while panel is open!)
  if (buf->scrollOffset() == 0 && buf->cursorVisible()) {
    VTermPos cp = buf->cursorPos();
    if (cp.row >= 0 && cp.row < rows && cp.col >= 0 && cp.col < cols) {
      bool drawSolid = st.windowFocused ? st.cursorBlinkOn : true;
      if (drawSolid || !st.imeCompStr.empty()) {
        RenderCell under{};
        buf->getViewportCell(cp.row, cp.col, under);
        float x = gridOriginX_ + static_cast<float>(cp.col) * cellW_;
        float y = gridOriginY_ + static_cast<float>(cp.row) * cellH_;
        float w = cellW_ * static_cast<float>(std::max<uint8_t>(1, under.width));
        const std::string& cs = st.prefs.cursorStyle;
        if (cs == "block") {
          if (st.windowFocused || st.panelOpen) {
            fillRect(D2D1::RectF(x, y, x + w, y + cellH_), st.scheme.cursor);
            if (under.charCount > 0 && under.chars[0] != 0 && under.chars[0] != ' ' &&
                under.chars[0] != TerminalBuffer::kWideTailSentinel) {
              std::wstring g;
              for (uint8_t i = 0; i < under.charCount; ++i) codepointToUtf16(under.chars[i], g);
              rt_->PushAxisAlignedClip(D2D1::RectF(x, y, x + w, y + cellH_), D2D1_ANTIALIAS_MODE_ALIASED);
              bool useCjkCur = !resolvedCjkFamily_.empty() && termCjkFmt_ &&
                               (under.width == 2 || isCjkOrWideCodepoint(under.chars[0]));
              drawText(g, D2D1::RectF(x, y, x + (under.width == 2 ? w : w + 1.0f), y + cellH_),
                       useCjkCur ? termCjkFmt_.get() : termFmt_.get(),
                       st.scheme.cursorAccent, 1.0f,
                       under.width == 2 ? DWRITE_TEXT_ALIGNMENT_CENTER : DWRITE_TEXT_ALIGNMENT_LEADING,
                       DWRITE_PARAGRAPH_ALIGNMENT_NEAR, false);
              rt_->PopAxisAlignedClip();
            }
          } else {
            drawRect(D2D1::RectF(x + 0.5f, y + 0.5f, x + w - 0.5f, y + cellH_ - 0.5f), st.scheme.cursor, 1.0f);
          }
        } else if (cs == "underline") {
          fillRect(D2D1::RectF(x, y + cellH_ - 2.5f, x + w, y + cellH_), st.scheme.cursor);
        } else {
          fillRect(D2D1::RectF(x, y, x + 2.0f, y + cellH_), st.scheme.cursor);
        }
      }
    }
  }

  // 4. Inline IMM32 IME composition preview (dashed underline right at cursor cell)
  if (!st.imeCompStr.empty()) {
    VTermPos cp = buf->cursorPos();
    float cx = gridOriginX_ + static_cast<float>(std::clamp(cp.col, 0, cols - 1)) * cellW_;
    float cy = gridOriginY_ + static_cast<float>(std::clamp(cp.row, 0, rows - 1)) * cellH_;
    ComRef<IDWriteTextLayout> layout;
    if (SUCCEEDED(dwFactory_->CreateTextLayout(st.imeCompStr.c_str(), static_cast<UINT32>(st.imeCompStr.size()),
                                               termFmt_.get(), std::max(80.0f, viewW_ - cx - 8.0f), cellH_,
                                               layout.put()))) {
      layout->SetParagraphAlignment(DWRITE_PARAGRAPH_ALIGNMENT_NEAR);
      if (!resolvedCjkFamily_.empty()) {
        size_t i = 0;
        while (i < st.imeCompStr.size()) {
          uint32_t cp = st.imeCompStr[i];
          UINT32 len = 1;
          if (cp >= 0xD800u && cp <= 0xDBFFu && i + 1 < st.imeCompStr.size()) {
            uint32_t lo = st.imeCompStr[i + 1];
            if (lo >= 0xDC00u && lo <= 0xDFFFu) {
              cp = 0x10000u + (((cp - 0xD800u) << 10) | (lo - 0xDC00u));
              len = 2;
            }
          }
          if (isCjkOrWideCodepoint(cp)) {
            layout->SetFontFamilyName(resolvedCjkFamily_.c_str(), {static_cast<UINT32>(i), len});
          }
          i += len;
        }
      }
      DWRITE_TEXT_METRICS tm{};
      layout->GetMetrics(&tm);
      float cw = std::max(cellW_, tm.widthIncludingTrailingWhitespace + 2.0f);
      fillRect(D2D1::RectF(cx, cy, cx + cw, cy + cellH_), st.scheme.bg, 0.96f);
      brush_->SetColor(rgb(st.scheme.fg));
      rt_->DrawTextLayout(D2D1::Point2F(cx, cy), layout.get(), brush_.get());
      brush_->SetColor(rgb(st.scheme.ansi[4]));
      rt_->DrawLine(D2D1::Point2F(cx, cy + cellH_ - 1.5f), D2D1::Point2F(cx + cw, cy + cellH_ - 1.5f),
                    brush_.get(), 1.2f, dashedStyle_.get());
    }
  }
  rt_->PopAxisAlignedClip();
}

void TermRenderer::drawScrollbar(const RenderFrameState& st) {
  auto* buf = st.activeBuffer;
  if (!buf || buf->altScreen() || buf->scrollbackSize() <= 0 || st.scrollbarAlpha <= 0.01f) return;
  float top = kTitlebarDip + 4.0f;
  float bot = viewH_ - 4.0f;
  float trackH = std::max(24.0f, bot - top);
  float total = static_cast<float>(buf->totalLines());
  float vis = static_cast<float>(buf->rows());
  float thumbH = std::max(26.0f, trackH * (vis / total));
  float frac = 1.0f - static_cast<float>(buf->scrollOffset()) / static_cast<float>(buf->scrollbackSize());
  float thumbY = top + (trackH - thumbH) * std::clamp(frac, 0.0f, 1.0f);
  scrollbarRect_ = D2D1::RectF(viewW_ - 10.0f, top, viewW_ - 1.0f, bot);
  D2D1_RECT_F thumb = D2D1::RectF(viewW_ - 6.0f, thumbY, viewW_ - 2.0f, thumbY + thumbH);
  fillRoundRect(thumb, 2.0f, st.scheme.isLight ? 0x000000u : 0xFFFFFFu, 0.34f * st.scrollbarAlpha);
  hits_.push_back({scrollbarRect_, HitKind::ScrollbarTrack, 0, {}});
}

void TermRenderer::drawSvgIcon(int iconIdx, float cx, float cy, float size, uint32_t color, float alpha) {
  if (!d2dFactory_ || !rt_ || !brush_ || iconIdx < 0 || iconIdx >= 5 || size <= 1.0f) return;
  auto& cachedStroke = svgStrokeIcons_[iconIdx];
  auto& cachedFill = svgFillIcons_[iconIdx];
  if (!cachedStroke) {
    const ldq_viewer::SvgStrokeIconSpec* spec = nullptr;
    switch (iconIdx) {
      case kSvgControlPanel: spec = &ldq_viewer::kSvgIconControlPanel; break;
      case kSvgPower: spec = &ldq_viewer::kSvgIconPower; break;
      case kSvgRefresh: spec = &ldq_viewer::kSvgIconRefresh; break;
      case kSvgNavDisplay: spec = &ldq_viewer::kSvgIconNavDisplay; break;
      case kSvgNavSecurity: spec = &ldq_viewer::kSvgIconNavSecurity; break;
      default: return;
    }
    cachedStroke = buildSvgGeom(d2dFactory_.get(), spec->strokePaths, spec->strokeCount);
    cachedFill = buildSvgGeom(d2dFactory_.get(), spec->fillPaths, spec->fillCount);
    svgStrokeWidths_[iconIdx] = spec->strokeWidth;
  }
  if (!cachedStroke) return;
  float s = size / 1024.0f;
  float minGridStroke = (1.18f / size) * 1024.0f;
  float drawStrokeW = std::max(svgStrokeWidths_[iconIdx], minGridStroke);
  D2D1::Matrix3x2F oldXf{};
  rt_->GetTransform(&oldXf);
  rt_->SetTransform(
      D2D1::Matrix3x2F::Translation(-512.0f, -512.0f) *
      D2D1::Matrix3x2F::Scale(s, s) *
      D2D1::Matrix3x2F::Translation(cx, cy) *
      oldXf);
  brush_->SetColor(rgb(color, alpha));
  rt_->DrawGeometry(cachedStroke.get(), brush_.get(), drawStrokeW, roundStyle_.get());
  if (cachedFill) {
    rt_->FillGeometry(cachedFill.get(), brush_.get());
  }
  rt_->SetTransform(oldXf);
}

void TermRenderer::drawChevron(float cx, float cy, float size, bool down, uint32_t color, float alpha) {
  if (!rt_ || !brush_) return;
  brush_->SetColor(rgb(color, alpha));
  float stroke = std::max(1.3f, size * 0.14f);
  float half = size * 0.36f;
  if (down) {
    rt_->DrawLine(D2D1::Point2F(cx - half * 1.15f, cy - half * 0.45f), D2D1::Point2F(cx, cy + half * 0.55f), brush_.get(), stroke, roundStyle_.get());
    rt_->DrawLine(D2D1::Point2F(cx, cy + half * 0.55f), D2D1::Point2F(cx + half * 1.15f, cy - half * 0.45f), brush_.get(), stroke, roundStyle_.get());
  } else {
    rt_->DrawLine(D2D1::Point2F(cx - half * 0.45f, cy - half * 1.15f), D2D1::Point2F(cx + half * 0.55f, cy), brush_.get(), stroke, roundStyle_.get());
    rt_->DrawLine(D2D1::Point2F(cx + half * 0.55f, cy), D2D1::Point2F(cx - half * 0.45f, cy + half * 1.15f), brush_.get(), stroke, roundStyle_.get());
  }
}

void TermRenderer::drawReconnectBanner(const RenderFrameState& st) {
  const auto& th = viewerHudPalette(st.scheme.isLight);
  std::wstring txt = st.reconnectText.empty() ? L"连接中断，后台任务仍在运行，正在重连..." : st.reconnectText;
  float rightPad = st.reconnectShowRetry ? 56.0f : 16.0f;
  float w = std::min(viewW_ - 32.0f, std::max(260.0f, static_cast<float>(txt.size()) * 12.0f + 42.0f + rightPad));
  float x0 = (viewW_ - w) * 0.5f;
  D2D1_RECT_F r = D2D1::RectF(x0, kTitlebarDip + 10.0f, x0 + w, kTitlebarDip + 42.0f);
  fillRoundRect(r, 16.0f, th.panelSurface, th.panelSurfaceAlpha);
  drawRoundRect(r, 16.0f, th.panelBorder, 1.0f, th.panelBorderAlpha);

  // Spinning arc while actively reconnecting; static dot when host IPC pipe itself closed.
  float scx = x0 + 20.0f;
  float scy = r.top + 16.0f;
  brush_->SetColor(rgb(th.statusWarning));
  if (st.reconnectShowRetry) {
    float a0 = st.spinnerAngle;
    for (int i = 0; i < 6; ++i) {
      float a1 = a0 + static_cast<float>(i) * 0.45f;
      float a2 = a1 + 0.42f;
      rt_->DrawLine(D2D1::Point2F(scx + std::cos(a1) * 5.5f, scy + std::sin(a1) * 5.5f),
                    D2D1::Point2F(scx + std::cos(a2) * 5.5f, scy + std::sin(a2) * 5.5f),
                    brush_.get(), 1.8f);
    }
    D2D1_RECT_F rRetry = D2D1::RectF(r.right - 52.0f, r.top + 4.0f, r.right - 8.0f, r.bottom - 4.0f);
    if (st.hoveredKind == HitKind::RetryBtn) {
      fillRoundRect(rRetry, 12.0f, th.surfaceElevated);
    }
    drawText(txt, D2D1::RectF(x0 + 34.0f, r.top, rRetry.left - 4.0f, r.bottom), uiSmallFmt_.get(), th.textPrimary);
    drawText(L"重试", rRetry, uiSemiFmt_.get(), th.textPrimary, 1.0f,
             DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false);
    hits_.push_back({rRetry, HitKind::RetryBtn, 0, {}});
  } else {
    rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(scx, scy), 4.0f, 4.0f), brush_.get());
    drawText(txt, D2D1::RectF(x0 + 34.0f, r.top, r.right - 14.0f, r.bottom), uiSmallFmt_.get(), th.textPrimary);
  }
}

void TermRenderer::drawEmptyCard(const RenderFrameState& st) {
  const auto& th = viewerHudPalette(st.scheme.isLight);
  float cw = std::min(400.0f, viewW_ - 40.0f);
  float ch = st.emptyShowRetry ? 152.0f : 112.0f;
  D2D1_RECT_F r = D2D1::RectF((viewW_ - cw) * 0.5f, (viewH_ + kTitlebarDip - ch) * 0.5f,
                              (viewW_ + cw) * 0.5f, (viewH_ + kTitlebarDip + ch) * 0.5f);
  fillRoundRect(r, 18.0f, th.panelSurface, th.panelSurfaceAlpha);
  drawRoundRect(r, 18.0f, th.panelBorder, 1.0f, th.panelBorderAlpha);
  drawText(st.emptyTitle, D2D1::RectF(r.left + 20, r.top + 22, r.right - 20, r.top + 48),
           uiTitleFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
  drawText(st.emptyDesc, D2D1::RectF(r.left + 20, r.top + 52, r.right - 20, r.top + 92),
           uiSmallFmt_.get(), th.textMuted, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
  if (st.emptyShowRetry) {
    D2D1_RECT_F rBtn = D2D1::RectF((r.left + r.right) * 0.5f - 54.0f, r.bottom - 48.0f,
                                   (r.left + r.right) * 0.5f + 54.0f, r.bottom - 16.0f);
    fillRoundRect(rBtn, 10.0f, st.hoveredKind == HitKind::RetryBtn ? th.accentPrimaryHover : th.accentPrimary);
    drawText(L"重新连接", rBtn, uiSemiFmt_.get(), th.accentOnPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    hits_.push_back({rBtn, HitKind::RetryBtn, 0, {}});
  }
}

void TermRenderer::drawFloatOrb(const RenderFrameState& st) {
  // Exact match to ldq-remote-viewer renderRightOrbButton (40px, rgba(58,58,66,0.62) / hover rgba(76,76,86,0.86))
  D2D1_RECT_F r = floatOrbRect(st.prefs, st.floatDragX, st.floatDragY);
  float cx = (r.left + r.right) * 0.5f;
  float cy = (r.top + r.bottom) * 0.5f;
  float rad = kFloatOrbSizeDip * 0.5f;
  bool hovered = (st.hoveredKind == HitKind::FloatOrb) || st.panelOpen;

  uint32_t bg = hovered ? 0x4C4C56u : 0x3A3A42u;
  float bgAlpha = hovered ? 0.86f : 0.62f;
  brush_->SetColor(rgb(bg, bgAlpha));
  rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rad, rad), brush_.get());

  uint32_t bd = !st.tunnelConnected ? 0xF59E0Bu : 0xFFFFFFu;
  float bdAlpha = !st.tunnelConnected ? 0.72f : (hovered ? 0.45f : 0.28f);
  brush_->SetColor(rgb(bd, bdAlpha));
  rt_->DrawEllipse(D2D1::Ellipse(D2D1::Point2F(cx, cy), rad - 0.5f, rad - 0.5f), brush_.get(), 1.0f);

  drawSvgIcon(kSvgControlPanel, cx, cy, 20.0f, st.tunnelConnected ? 0xF4F4F5u : 0xF59E0Bu, 1.0f);
  hits_.push_back({r, HitKind::FloatOrb, 0, {}});
}

void TermRenderer::getPanelSearchColors(bool isLight, uint32_t& outBg, uint32_t& outFg, uint32_t& outMuted) {
  const auto& th = viewerHudPalette(isLight);
  outBg = th.appBg;
  outFg = th.textPrimary;
  outMuted = th.textMuted;
}

D2D1_RECT_F TermRenderer::calcFontSearchRect(const TermPrefs& prefs, float overrideOrbX, float overrideOrbY) const {
  const float pad = 12.0f;
  float panelW = std::min(352.0f, std::max(276.0f, viewW_ - 68.0f));
  float maxH = std::max(200.0f, viewH_ - kTitlebarDip - 20.0f);
  float panelH = std::min(440.0f, maxH);
  D2D1_RECT_F orbRect = floatOrbRect(prefs, overrideOrbX, overrideOrbY);
  float px = prefs.floatOnLeft ? (orbRect.right + 10.0f) : (orbRect.left - panelW - 10.0f);
  px = std::clamp(px, 10.0f, std::max(10.0f, viewW_ - panelW - 10.0f));
  float py = std::clamp(orbRect.top - 24.0f, kTitlebarDip + 10.0f,
                        std::max(kTitlebarDip + 10.0f, viewH_ - panelH - 10.0f));
  float divY = py + 56.0f;
  return D2D1::RectF(px + pad, divY + 10.0f, px + panelW - pad, divY + 42.0f);
}

void TermRenderer::drawControlPanel(const RenderFrameState& st, const D2D1_RECT_F& orbRect) {
  const auto& th = viewerHudPalette(st.scheme.isLight);
  const float pad = 12.0f;
  panelMaxScrollY_ = 0.0f;

  float panelW = std::min(352.0f, std::max(276.0f, viewW_ - 68.0f));
  // Exact 12px uniform padding on left/right/top-below-divider/bottom:
  // Home: 56 + 12 + 60 + 12 + 50 + 12 + 92 + 12 = 306
  // Display: 56 + 1 (divider) + 12 + 277 + 12 + 244 + 12 + 1 (bottom border) = 615 (zero spurious scrollbar)
  // Session: 56 + 12 + 102 + 12 + 96 + 12 = 290
  float wantH = st.panelPage == PanelPage::Home ? 306.0f
              : st.panelPage == PanelPage::Display ? 615.0f
              : st.panelPage == PanelPage::Session ? 290.0f : 440.0f;
  float maxH = std::max(200.0f, viewH_ - kTitlebarDip - 20.0f);
  float panelH = std::min(wantH, maxH);

  float px = st.prefs.floatOnLeft ? (orbRect.right + 10.0f) : (orbRect.left - panelW - 10.0f);
  px = std::clamp(px, 10.0f, std::max(10.0f, viewW_ - panelW - 10.0f));
  float py = std::clamp(orbRect.top - 24.0f, kTitlebarDip + 10.0f,
                        std::max(kTitlebarDip + 10.0f, viewH_ - panelH - 10.0f));
  D2D1_RECT_F rPanel = D2D1::RectF(px, py, px + panelW, py + panelH);

  // Crisp viewer panel surface & 1px inset border (radius 18px; no hard offset shadow crescent)
  fillRoundRect(rPanel, 18.0f, th.panelSurface, th.panelSurfaceAlpha);
  drawRoundRect(rPanel, 18.0f, th.panelBorder, 1.0f, th.panelBorderAlpha);
  // Absorb clicks on any empty area inside the panel so they never dismiss it via PanelBackdrop.
  hits_.push_back({rPanel, HitKind::PanelSurface, 0, {}});

  // Fixed Compact Header (56px, exact match to ldq-remote-viewer)
  float hy = py + 12.0f;
  D2D1_RECT_F rCollapse = D2D1::RectF(px + panelW - pad - 48.0f, hy + 2.0f, px + panelW - pad, hy + 30.0f);
  if (st.hoveredKind == HitKind::PanelCollapse) {
    fillRoundRect(rCollapse, 8.0f, th.surfaceElevated);
    drawRoundRect(rCollapse, 8.0f, th.hairlineBorder, 1.0f);
  }
  drawText(L"收起", rCollapse, uiFmt_.get(), st.hoveredKind == HitKind::PanelCollapse ? th.textPrimary : th.textSecondary,
           1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
  hits_.push_back({rCollapse, HitKind::PanelCollapse, 0, {}});

  if (st.panelPage == PanelPage::Home) {
    float dotSz = 8.0f;
    brush_->SetColor(rgb(st.tunnelConnected ? th.statusSuccess : th.statusWarning));
    rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(px + pad + dotSz * 0.5f, py + 11.0f + 10.0f), dotSz * 0.5f, dotSz * 0.5f), brush_.get());

    std::wstring host = st.deviceName.empty() ? L"远程终端" : st.deviceName;
    std::wstring badgeTxt = st.routeBadge.empty() ? (st.tunnelConnected ? L"TERM" : L"断开") : st.routeBadge;
    float badgeTextW = static_cast<float>(badgeTxt.size()) * 6.2f;
    if (dwFactory_ && uiTinyFmt_) {
      ComRef<IDWriteTextLayout> bl;
      if (SUCCEEDED(dwFactory_->CreateTextLayout(badgeTxt.c_str(), static_cast<UINT32>(badgeTxt.size()),
                                                 uiTinyFmt_.get(), 180.0f, 18.0f, bl.put()))) {
        bl->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
        DWRITE_TEXT_METRICS tm{};
        if (SUCCEEDED(bl->GetMetrics(&tm))) badgeTextW = tm.widthIncludingTrailingWhitespace;
      }
    }
    float badgeW = std::min(130.0f, std::max(40.0f, std::ceil(badgeTextW) + 14.0f));
    float tx = px + pad + dotSz + 8.0f;
    float maxTitleRight = rCollapse.left - 8.0f - badgeW - 6.0f;
    float titleMeasW = 80.0f;
    if (dwFactory_ && uiTitleFmt_) {
      ComRef<IDWriteTextLayout> tl;
      if (SUCCEEDED(dwFactory_->CreateTextLayout(host.c_str(), static_cast<UINT32>(host.size()),
                                                 uiTitleFmt_.get(), 240.0f, 20.0f, tl.put()))) {
        tl->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
        DWRITE_TEXT_METRICS tm{};
        if (SUCCEEDED(tl->GetMetrics(&tm))) titleMeasW = tm.widthIncludingTrailingWhitespace;
      }
    }
    float titleRight = std::min(maxTitleRight, tx + std::ceil(titleMeasW) + 4.0f);
    drawText(host, D2D1::RectF(tx, py + 10.0f, std::max(tx + 24.0f, titleRight), py + 31.0f), uiTitleFmt_.get(), th.textPrimary);

    float bx = std::max(tx + 24.0f, titleRight) + 6.0f;
    D2D1_RECT_F rBadge = D2D1::RectF(bx, py + 12.0f, bx + badgeW, py + 30.0f);
    fillRoundRect(rBadge, 5.0f, th.surfaceElevated);
    drawRoundRect(rBadge, 5.0f, th.hairlineBorder, 1.0f);
    drawText(badgeTxt, rBadge, uiTinyFmt_.get(), th.textSecondary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);

    int cols = st.activeBuffer ? st.activeBuffer->cols() : 80;
    int rows = st.activeBuffer ? st.activeBuffer->rows() : 24;
    std::wstring sub = std::to_wstring(st.tabs.size()) + L" 个标签 · " +
                       std::to_wstring(cols) + L"×" + std::to_wstring(rows);
    drawText(sub, D2D1::RectF(tx, py + 32.0f, rCollapse.left - 4.0f, py + 49.0f), uiTinyFmt_.get(), th.textSecondary);
  } else {
    D2D1_RECT_F rBack = D2D1::RectF(px + pad - 4.0f, hy + 2.0f, px + pad + 64.0f, hy + 30.0f);
    bool bHov = (st.hoveredKind == HitKind::PanelBack);
    if (bHov) {
      fillRoundRect(rBack, 8.0f, th.surfaceElevated);
      drawRoundRect(rBack, 8.0f, th.hairlineBorder, 1.0f);
    }
    uint32_t bFg = bHov ? th.textPrimary : th.textSecondary;
    float cxB = rBack.left + 12.0f, cyB = (rBack.top + rBack.bottom) * 0.5f;
    brush_->SetColor(rgb(bFg));
    rt_->DrawLine(D2D1::Point2F(cxB + 2.0f, cyB - 4.0f), D2D1::Point2F(cxB - 2.0f, cyB), brush_.get(), 1.5f);
    rt_->DrawLine(D2D1::Point2F(cxB - 2.0f, cyB), D2D1::Point2F(cxB + 2.0f, cyB + 4.0f), brush_.get(), 1.5f);
    drawText(L"返回", D2D1::RectF(rBack.left + 20.0f, rBack.top, rBack.right, rBack.bottom), uiFmt_.get(), bFg);
    hits_.push_back({rBack, HitKind::PanelBack, 0, {}});

    const wchar_t* title = st.panelPage == PanelPage::Display ? L"显示与外观"
                         : st.panelPage == PanelPage::Session ? L"账户与会话"
                         : st.panelPage == PanelPage::FontLatin ? L"选择英文字体"
                         : L"选择中文字体";
    drawText(title, D2D1::RectF(rBack.right + 4.0f, hy + 2.0f, rCollapse.left - 4.0f, hy + 30.0f),
             uiSemiFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
  }

  // Full-width hairline divider at y = 56px
  float divY = py + 56.0f;
  fillRect(D2D1::RectF(px + 1.0f, divY, px + panelW - 1.0f, divY + 1.0f), th.hairlineBorder);

  bool isFontPage = (st.panelPage == PanelPage::FontLatin || st.panelPage == PanelPage::FontCjk);
  float ix0 = px + pad, ix1 = px + panelW - pad, iw = ix1 - ix0;
  float bodyTop = divY + 1.0f;
  float bodyBottom = py + panelH - (isFontPage ? 10.0f : 1.0f);

  std::vector<const SystemFontItem*> filteredFonts;
  if (isFontPage) {
    D2D1_RECT_F rSearch = D2D1::RectF(ix0, divY + 10.0f, ix1, divY + 42.0f);
    fontSearchRect_ = rSearch;
    fillRoundRect(rSearch, 8.0f, th.appBg);
    drawRoundRect(rSearch, 8.0f, st.fontSearchFocused ? th.accentPrimary : th.hairlineBorder,
                  st.fontSearchFocused ? 1.5f : 1.0f);
    float scx = rSearch.left + 14.5f;
    float scy = (rSearch.top + rSearch.bottom) * 0.5f - 0.5f;
    brush_->SetColor(rgb(st.fontSearchFocused ? th.accentPrimary : th.textMuted));
    rt_->DrawEllipse(D2D1::Ellipse(D2D1::Point2F(scx, scy), 4.2f, 4.2f), brush_.get(), 1.3f);
    rt_->DrawLine(D2D1::Point2F(scx + 3.0f, scy + 3.0f), D2D1::Point2F(scx + 6.0f, scy + 6.0f),
                  brush_.get(), 1.3f);
    hits_.push_back({rSearch, HitKind::FontSearchBox, 0, {}});

    if (!st.fontSearchQuery.empty()) {
      D2D1_RECT_F rClear = D2D1::RectF(rSearch.right - 26.0f, rSearch.top + 4.0f,
                                        rSearch.right - 4.0f, rSearch.bottom - 4.0f);
      bool cHov = (st.hoveredKind == HitKind::FontSearchClear);
      if (cHov) fillRoundRect(rClear, 6.0f, th.surfaceElevated);
      float ccx = (rClear.left + rClear.right) * 0.5f;
      float ccy = (rClear.top + rClear.bottom) * 0.5f;
      brush_->SetColor(rgb(cHov ? th.textPrimary : th.textMuted));
      rt_->DrawLine(D2D1::Point2F(ccx - 3.6f, ccy - 3.6f), D2D1::Point2F(ccx + 3.6f, ccy + 3.6f), brush_.get(), 1.3f);
      rt_->DrawLine(D2D1::Point2F(ccx + 3.6f, ccy - 3.6f), D2D1::Point2F(ccx - 3.6f, ccy + 3.6f), brush_.get(), 1.3f);
      hits_.push_back({rClear, HitKind::FontSearchClear, 0, {}});
    }

    bodyTop = rSearch.bottom + 8.0f;

    ensureFontLists();
    bool isLatin = (st.panelPage == PanelPage::FontLatin);
    const auto& flist = isLatin ? latinFonts_ : cjkFonts_;
    std::wstring needle = trimLowerWide(st.fontSearchQuery);
    filteredFonts.reserve(flist.size());
    for (const auto& fi : flist) {
      if (needle.empty()) {
        filteredFonts.push_back(&fi);
      } else {
        std::wstring dLow = trimLowerWide(fi.displayName);
        std::wstring fLow = trimLowerWide(utf8ToWide(fi.family));
        bool matchMonoTag = (isLatin && fi.isMono && !fi.family.empty() && needle == L"等宽");
        if (dLow.find(needle) != std::wstring::npos || fLow.find(needle) != std::wstring::npos || matchMonoTag) {
          filteredFonts.push_back(&fi);
        }
      }
    }
  }

  float bodyH = std::max(1.0f, bodyBottom - bodyTop);

  auto pushClippedHit = [&](const D2D1_RECT_F& r, HitKind kind, const std::string& data = {}) {
    D2D1_RECT_F clipped = D2D1::RectF(r.left, std::max(r.top, bodyTop), r.right, std::min(r.bottom, bodyBottom));
    if (clipped.bottom > clipped.top + 1.0f && clipped.right > clipped.left + 1.0f) {
      hits_.push_back({clipped, kind, 0, data});
    }
  };

  rt_->PushAxisAlignedClip(D2D1::RectF(px + 1.0f, bodyTop, px + panelW - 1.0f, bodyBottom),
                           D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);

  float scrollY = 0.0f;
  if (st.panelPage == PanelPage::Display || isFontPage) {
    float contentH = 0.0f;
    if (st.panelPage == PanelPage::Display) {
      contentH = 678.0f; // 12 + 312 + 12 + 330 + 12
    } else if (filteredFonts.empty()) {
      contentH = 68.0f;
    } else {
      contentH = static_cast<float>(filteredFonts.size()) * 36.0f + 12.0f;
    }
    panelMaxScrollY_ = std::max(0.0f, contentH - bodyH);
    scrollY = std::clamp(st.panelScrollY, 0.0f, panelMaxScrollY_);
  }

  float cy = (isFontPage ? bodyTop : (divY + 12.0f)) - scrollY;

  if (st.panelPage == PanelPage::Home) {
    float gap = 8.0f;
    const auto order = mergeTermTileOrder(st.termTileOrder);
    float tw = (iw - gap * static_cast<float>(std::max<size_t>(1, order.size()) - 1)) /
               static_cast<float>(std::max<size_t>(1, order.size()));
    auto drawTile = [&](int idx, const std::string& key, const wchar_t* label, HitKind hk, bool danger, bool isDragging) {
      float tx = ix0 + static_cast<float>(idx) * (tw + gap) + (isDragging ? st.dragTermTileOffsetX : 0.0f);
      D2D1_RECT_F rt = D2D1::RectF(tx, cy, tx + tw, cy + 60.0f);
      bool hover = (!isDragging && st.hoveredKind == hk);
      if (isDragging) {
        fillRoundRect(D2D1::RectF(rt.left, rt.top + 2.5f, rt.right, rt.bottom + 2.5f), 11.0f, 0x000000,
                      st.scheme.isLight ? 0.16f : 0.36f);
      }
      if (danger) {
        fillRoundRect(rt, 11.0f, th.dangerBtnBg, hover ? th.dangerBtnHoverAlpha : th.dangerBtnAlpha);
        drawRoundRect(rt, 11.0f, isDragging ? 0x3B82F6 : th.statusDanger, isDragging ? 1.8f : 1.0f,
                      isDragging ? 1.0f : th.dangerBorderAlpha);
      } else {
        fillRoundRect(rt, 11.0f, (hover || isDragging) ? th.surfaceElevated : th.surfaceSubtle);
        drawRoundRect(rt, 11.0f, isDragging ? 0x3B82F6 : (hover ? th.borderStrong : th.hairlineBorder),
                      isDragging ? 1.8f : 1.0f);
      }
      uint32_t fg = danger ? th.statusDanger : ((hover || isDragging) ? th.textPrimary : th.textSecondary);
      float icx = (rt.left + rt.right) * 0.5f;
      float icy = rt.top + 22.0f;
      if (key == "exit") {
        drawSvgIcon(kSvgPower, icx, icy, 20.0f, fg);
      } else if (key == "new_tab") {
        brush_->SetColor(rgb(fg));
        rt_->DrawLine(D2D1::Point2F(icx - 7.5f, icy), D2D1::Point2F(icx + 7.5f, icy), brush_.get(), 1.9f);
        rt_->DrawLine(D2D1::Point2F(icx, icy - 7.5f), D2D1::Point2F(icx, icy + 7.5f), brush_.get(), 1.9f);
      } else {
        drawSvgIcon(kSvgRefresh, icx, icy, 20.0f, fg);
      }
      drawText(label, D2D1::RectF(rt.left + 4.0f, rt.top + 36.0f, rt.right - 4.0f, rt.bottom - 6.0f),
               uiTinyFmt_.get(), fg, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
      if (!isDragging) {
        pushClippedHit(rt, hk);
      }
    };
    auto drawByKey = [&](int idx, const std::string& key, bool isDragging) {
      if (key == "exit") drawTile(idx, key, L"后台退出", HitKind::TileExit, true, isDragging);
      else if (key == "new_tab") drawTile(idx, key, L"新建标签", HitKind::TileNewTab, false, isDragging);
      else if (key == "sync") drawTile(idx, key, L"同步会话", HitKind::TileSync, false, isDragging);
    };
    int draggingIdx = -1;
    for (int i = 0; i < static_cast<int>(order.size()); ++i) {
      if (!st.dragTermTileKey.empty() && order[static_cast<size_t>(i)] == st.dragTermTileKey) {
        draggingIdx = i;
        continue;
      }
      drawByKey(i, order[static_cast<size_t>(i)], false);
    }
    if (draggingIdx >= 0) {
      drawByKey(draggingIdx, order[static_cast<size_t>(draggingIdx)], true);
    }
    cy += 72.0f;

    D2D1_RECT_F rChipCard = D2D1::RectF(ix0, cy, ix1, cy + 50.0f);
    fillRoundRect(rChipCard, 12.0f, th.surfaceSubtle);
    drawRoundRect(rChipCard, 12.0f, th.hairlineBorder, 1.0f);
    const wchar_t* chipLabels[4] = {L"Ctrl+C", L"复制", L"粘贴", L"全选"};
    HitKind chipKinds[4] = {HitKind::ChipCtrlC, HitKind::ChipCopy, HitKind::ChipPaste, HitKind::ChipSelectAll};
    float cw = (iw - 20.0f - 18.0f) / 4.0f;
    for (int i = 0; i < 4; ++i) {
      float cx0 = ix0 + 10.0f + static_cast<float>(i) * (cw + 6.0f);
      D2D1_RECT_F rc = D2D1::RectF(cx0, cy + 10.0f, cx0 + cw, cy + 40.0f);
      bool hover = (st.hoveredKind == chipKinds[i]);
      fillRoundRect(rc, 8.0f, hover ? th.chipHoverBg : th.surfaceElevated);
      drawRoundRect(rc, 8.0f, hover ? th.textSecondary : th.hairlineBorder, 1.0f);
      drawText(chipLabels[i], rc, uiTinyFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
      pushClippedHit(rc, chipKinds[i]);
    }
    cy += 62.0f;

    D2D1_RECT_F rNav = D2D1::RectF(ix0, cy, ix1, cy + 92.0f);
    fillRoundRect(rNav, 12.0f, th.surfaceSubtle);
    drawRoundRect(rNav, 12.0f, th.hairlineBorder, 1.0f);
    auto drawNavRow = [&](float ry, float rh, int svgIcon, const wchar_t* label, const std::wstring& val, HitKind hk) {
      D2D1_RECT_F rRow = D2D1::RectF(ix0 + 4.0f, ry, ix1 - 4.0f, ry + rh);
      bool hover = (st.hoveredKind == hk);
      if (hover) fillRoundRect(rRow, 8.0f, th.rowHoverBg, th.rowHoverAlpha);
      drawSvgIcon(svgIcon, ix0 + 21.0f, ry + rh * 0.5f, 15.0f, hover ? th.textPrimary : th.textSecondary);
      drawText(label, D2D1::RectF(ix0 + 36.0f, ry, ix0 + 165.0f, ry + rh), uiFmt_.get(), th.textPrimary);
      drawChevron(ix1 - 16.0f, ry + rh * 0.5f, 10.0f, false, th.textMuted);
      if (!val.empty()) {
        drawText(val, D2D1::RectF(ix0 + 150.0f, ry, ix1 - 28.0f, ry + rh), uiSmallFmt_.get(),
                 hover ? th.textPrimary : th.textSecondary, 1.0f, DWRITE_TEXT_ALIGNMENT_TRAILING);
      }
      pushClippedHit(rRow, hk);
    };
    std::wstring dispVal = formatFontSizePtWide(st.prefs.fontSizePt) + L" · " + utf8ToWide(st.scheme.name);
    drawNavRow(cy + 2.0f, 44.0f, kSvgNavDisplay, L"显示与外观", dispVal, HitKind::NavDisplay);
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 46.0f, ix1 - 12.0f, cy + 47.0f), th.hairlineBorder);
    drawNavRow(cy + 47.0f, 43.0f, kSvgNavSecurity, L"账户与会话", st.credLabel, HitKind::NavSession);
  } else if (st.panelPage == PanelPage::Display) {
    // Card 1: Font size, Line height, Cell width, Latin/CJK font pickers, Cursor & Auto-copy (height = 312px)
    D2D1_RECT_F rC1 = D2D1::RectF(ix0, cy, ix1, cy + 312.0f);
    fillRoundRect(rC1, 12.0f, th.surfaceSubtle);
    drawRoundRect(rC1, 12.0f, th.hairlineBorder, 1.0f);
    drawText(L"字体与光标", D2D1::RectF(ix0 + 12, cy + 8, ix1 - 12, cy + 26), uiSmallFmt_.get(), th.textSecondary);

    drawText(L"终端字号", D2D1::RectF(ix0 + 12, cy + 28, ix0 + 96, cy + 54), uiFmt_.get(), th.textPrimary);
    D2D1_RECT_F rDec = D2D1::RectF(ix1 - 124, cy + 29, ix1 - 94, cy + 53);
    D2D1_RECT_F rVal = D2D1::RectF(ix1 - 92, cy + 29, ix1 - 44, cy + 53);
    D2D1_RECT_F rInc = D2D1::RectF(ix1 - 42, cy + 29, ix1 - 12, cy + 53);
    bool decHov = (st.hoveredKind == HitKind::FontDec);
    bool incHov = (st.hoveredKind == HitKind::FontInc);
    fillRoundRect(rDec, 8.0f, decHov ? th.chipHoverBg : th.surfaceElevated);
    drawRoundRect(rDec, 8.0f, decHov ? th.textSecondary : th.hairlineBorder, 1.0f);
    fillRoundRect(rInc, 8.0f, incHov ? th.chipHoverBg : th.surfaceElevated);
    drawRoundRect(rInc, 8.0f, incHov ? th.textSecondary : th.hairlineBorder, 1.0f);
    drawText(L"A-", rDec, uiTinyFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    drawText(formatFontSizePtWide(st.prefs.fontSizePt), rVal, uiMonoFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    drawText(L"A+", rInc, uiTinyFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    pushClippedHit(rDec, HitKind::FontDec);
    pushClippedHit(rInc, HitKind::FontInc);

    fontSliderRect_ = D2D1::RectF(ix0 + 12, cy + 56, ix1 - 12, cy + 74);
    float thumbR = 7.0f;
    float trackL = fontSliderRect_.left + thumbR;
    float trackR = fontSliderRect_.right - thumbR;
    float sFrac = std::clamp((st.prefs.fontSizePt - 5.0f) / 19.0f, 0.0f, 1.0f);
    float trackY = cy + 65.0f;
    float thumbX = trackL + (trackR - trackL) * sFrac;
    fillRoundRect(D2D1::RectF(trackL, trackY - 2.0f, trackR, trackY + 2.0f), 2.0f, th.appBg);
    drawRoundRect(D2D1::RectF(trackL, trackY - 2.0f, trackR, trackY + 2.0f), 2.0f, th.hairlineBorder, 1.0f);
    if (thumbX > trackL + 1.0f) {
      fillRoundRect(D2D1::RectF(trackL, trackY - 2.0f, thumbX, trackY + 2.0f), 2.0f, th.accentPrimary);
    }
    brush_->SetColor(rgb(st.hoveredKind == HitKind::FontSlider ? th.accentPrimaryHover : th.accentPrimary));
    rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(thumbX, trackY), thumbR, thumbR), brush_.get());
    pushClippedHit(fontSliderRect_, HitKind::FontSlider);

    // Line height stepper row (0 = auto, step 0.05, click center value to reset to auto)
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 77.0f, ix1 - 12.0f, cy + 78.0f), th.hairlineBorder);
    drawText(L"行高", D2D1::RectF(ix0 + 12.0f, cy + 79.0f, ix0 + 96.0f, cy + 113.0f), uiFmt_.get(), th.textPrimary);
    D2D1_RECT_F rLhDec = D2D1::RectF(ix1 - 124, cy + 84, ix1 - 94, cy + 108);
    D2D1_RECT_F rLhVal = D2D1::RectF(ix1 - 92, cy + 84, ix1 - 44, cy + 108);
    D2D1_RECT_F rLhInc = D2D1::RectF(ix1 - 42, cy + 84, ix1 - 12, cy + 108);
    bool lhDecHov = (st.hoveredKind == HitKind::LineHeightDec);
    bool lhValHov = (st.hoveredKind == HitKind::LineHeightReset);
    bool lhIncHov = (st.hoveredKind == HitKind::LineHeightInc);
    fillRoundRect(rLhDec, 8.0f, lhDecHov ? th.chipHoverBg : th.surfaceElevated);
    drawRoundRect(rLhDec, 8.0f, lhDecHov ? th.textSecondary : th.hairlineBorder, 1.0f);
    if (lhValHov && st.prefs.lineHeight > 0.0f) {
      fillRoundRect(rLhVal, 6.0f, th.rowHoverBg, th.rowHoverAlpha);
    }
    fillRoundRect(rLhInc, 8.0f, lhIncHov ? th.chipHoverBg : th.surfaceElevated);
    drawRoundRect(rLhInc, 8.0f, lhIncHov ? th.textSecondary : th.hairlineBorder, 1.0f);
    drawText(L"−", rLhDec, uiFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    drawText(formatLineHeightWide(st.prefs.lineHeight), rLhVal,
             st.prefs.lineHeight > 0.0f ? uiMonoFmt_.get() : uiSmallFmt_.get(),
             lhValHov && st.prefs.lineHeight > 0.0f ? th.accentPrimary : th.textPrimary,
             1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    drawText(L"+", rLhInc, uiFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    pushClippedHit(rLhDec, HitKind::LineHeightDec);
    pushClippedHit(rLhVal, HitKind::LineHeightReset);
    pushClippedHit(rLhInc, HitKind::LineHeightInc);

    // Cell width stepper row (0 = auto, step 0.02, click center value to reset to auto)
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 112.0f, ix1 - 12.0f, cy + 113.0f), th.hairlineBorder);
    drawText(L"单元格宽度", D2D1::RectF(ix0 + 12.0f, cy + 114.0f, ix0 + 112.0f, cy + 148.0f), uiFmt_.get(), th.textPrimary);
    D2D1_RECT_F rCwDec = D2D1::RectF(ix1 - 124, cy + 119, ix1 - 94, cy + 143);
    D2D1_RECT_F rCwVal = D2D1::RectF(ix1 - 92, cy + 119, ix1 - 44, cy + 143);
    D2D1_RECT_F rCwInc = D2D1::RectF(ix1 - 42, cy + 119, ix1 - 12, cy + 143);
    bool cwDecHov = (st.hoveredKind == HitKind::CellWidthDec);
    bool cwValHov = (st.hoveredKind == HitKind::CellWidthReset);
    bool cwIncHov = (st.hoveredKind == HitKind::CellWidthInc);
    fillRoundRect(rCwDec, 8.0f, cwDecHov ? th.chipHoverBg : th.surfaceElevated);
    drawRoundRect(rCwDec, 8.0f, cwDecHov ? th.textSecondary : th.hairlineBorder, 1.0f);
    if (cwValHov && st.prefs.cellWidth > 0.0f) {
      fillRoundRect(rCwVal, 6.0f, th.rowHoverBg, th.rowHoverAlpha);
    }
    fillRoundRect(rCwInc, 8.0f, cwIncHov ? th.chipHoverBg : th.surfaceElevated);
    drawRoundRect(rCwInc, 8.0f, cwIncHov ? th.textSecondary : th.hairlineBorder, 1.0f);
    drawText(L"−", rCwDec, uiFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    drawText(formatCellWidthWide(st.prefs.cellWidth), rCwVal,
             st.prefs.cellWidth > 0.0f ? uiMonoFmt_.get() : uiSmallFmt_.get(),
             cwValHov && st.prefs.cellWidth > 0.0f ? th.accentPrimary : th.textPrimary,
             1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    drawText(L"+", rCwInc, uiFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    pushClippedHit(rCwDec, HitKind::CellWidthDec);
    pushClippedHit(rCwVal, HitKind::CellWidthReset);
    pushClippedHit(rCwInc, HitKind::CellWidthInc);

    // Latin & CJK font picker nav rows
    auto drawFontRow = [&](float ry, const wchar_t* label, const std::wstring& val, HitKind hk) {
      D2D1_RECT_F rRow = D2D1::RectF(ix0 + 4.0f, ry, ix1 - 4.0f, ry + 34.0f);
      bool hover = (st.hoveredKind == hk);
      if (hover) fillRoundRect(rRow, 8.0f, th.rowHoverBg, th.rowHoverAlpha);
      drawText(label, D2D1::RectF(ix0 + 12.0f, ry, ix0 + 96.0f, ry + 34.0f), uiFmt_.get(), th.textPrimary);
      drawChevron(ix1 - 16.0f, ry + 17.0f, 10.0f, false, th.textMuted);
      drawText(val, D2D1::RectF(ix0 + 92.0f, ry, ix1 - 28.0f, ry + 34.0f), uiSmallFmt_.get(),
               hover ? th.textPrimary : th.textSecondary, 1.0f, DWRITE_TEXT_ALIGNMENT_TRAILING);
      pushClippedHit(rRow, hk);
    };
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 147.0f, ix1 - 12.0f, cy + 148.0f), th.hairlineBorder);
    std::wstring latinLbl = st.prefs.termFontLatin.empty()
                                ? (L"自动 (" + resolvedLatinFamily_ + L")")
                                : utf8ToWide(st.prefs.termFontLatin);
    drawFontRow(cy + 149.0f, L"英文字体", latinLbl, HitKind::NavFontLatin);
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 183.0f, ix1 - 12.0f, cy + 184.0f), th.hairlineBorder);
    std::wstring cjkLbl = st.prefs.termFontCjk.empty() ? L"自动（默认）" : utf8ToWide(st.prefs.termFontCjk);
    drawFontRow(cy + 184.0f, L"中文字体", cjkLbl, HitKind::NavFontCjk);
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 218.0f, ix1 - 12.0f, cy + 219.0f), th.hairlineBorder);

    drawText(L"光标样式", D2D1::RectF(ix0 + 12, cy + 223, ix1 - 12, cy + 241), uiSmallFmt_.get(), th.textSecondary);
    D2D1_RECT_F rCS = D2D1::RectF(ix0 + 12, cy + 243, ix1 - 12, cy + 273);
    fillRoundRect(rCS, 9.0f, th.appBg);
    drawRoundRect(rCS, 9.0f, th.hairlineBorder, 1.0f);
    const char* csIds[3] = {"bar", "block", "underline"};
    const wchar_t* csLab[3] = {L"竖线", L"方块", L"下划线"};
    HitKind csHits[3] = {HitKind::CursorBar, HitKind::CursorBlock, HitKind::CursorUnderline};
    float sw = (rCS.right - rCS.left - 8.0f) / 3.0f;
    for (int i = 0; i < 3; ++i) {
      bool act = (st.prefs.cursorStyle == csIds[i]);
      bool hov = (st.hoveredKind == csHits[i]);
      D2D1_RECT_F rb = D2D1::RectF(rCS.left + 2 + i * (sw + 2), rCS.top + 2, rCS.left + 2 + i * (sw + 2) + sw, rCS.bottom - 2);
      if (act) fillRoundRect(rb, 7.0f, th.accentPrimary);
      else if (hov) fillRoundRect(rb, 7.0f, th.segHoverBg, th.segHoverAlpha);
      drawText(csLab[i], rb, act ? uiSemiFmt_.get() : uiSmallFmt_.get(),
               act ? th.accentOnPrimary : (hov ? th.textPrimary : th.textSecondary), 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
      pushClippedHit(rb, csHits[i]);
    }

    D2D1_RECT_F rAuto = D2D1::RectF(ix0 + 4.0f, cy + 278.0f, ix1 - 4.0f, cy + 308.0f);
    if (st.hoveredKind == HitKind::AutoCopySwitch) fillRoundRect(rAuto, 8.0f, th.rowHoverBg, th.rowHoverAlpha);
    drawText(L"选中文本时复制", D2D1::RectF(ix0 + 12.0f, rAuto.top, ix1 - 60.0f, rAuto.bottom), uiFmt_.get(), th.textPrimary);
    float swW = 40.0f, swH = 22.0f;
    D2D1_RECT_F rSw = D2D1::RectF(ix1 - 12.0f - swW, (rAuto.top + rAuto.bottom - swH) * 0.5f,
                                  ix1 - 12.0f, (rAuto.top + rAuto.bottom + swH) * 0.5f);
    fillRoundRect(rSw, swH * 0.5f, st.prefs.autoCopySelection ? th.accentPrimary : th.appBg);
    drawRoundRect(rSw, swH * 0.5f, st.prefs.autoCopySelection ? th.accentPrimary : th.borderStrong, 1.0f);
    float swX = st.prefs.autoCopySelection ? (rSw.right - 11.0f) : (rSw.left + 11.0f);
    brush_->SetColor(rgb(st.prefs.autoCopySelection ? th.accentOnPrimary : th.textSecondary));
    rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(swX, rSw.top + swH * 0.5f), 7.0f, 7.0f), brush_.get());
    pushClippedHit(rAuto, HitKind::AutoCopySwitch);
    cy += 324.0f;

    // Card 2: Theme override, 12 presets & contrast boost (height = 330px)
    D2D1_RECT_F rC2 = D2D1::RectF(ix0, cy, ix1, cy + 330.0f);
    fillRoundRect(rC2, 12.0f, th.surfaceSubtle);
    drawRoundRect(rC2, 12.0f, th.hairlineBorder, 1.0f);
    drawText(L"终端外观与配色", D2D1::RectF(ix0 + 12, cy + 8, ix1 - 12, cy + 26), uiSmallFmt_.get(), th.textSecondary);

    D2D1_RECT_F rTO = D2D1::RectF(ix0 + 12, cy + 30, ix1 - 12, cy + 60);
    fillRoundRect(rTO, 9.0f, th.appBg);
    drawRoundRect(rTO, 9.0f, th.hairlineBorder, 1.0f);
    const char* toIds[3] = {"follow", "dark", "light"};
    const wchar_t* toLab[3] = {L"跟随应用", L"深色", L"浅色"};
    HitKind toHits[3] = {HitKind::ThemeFollow, HitKind::ThemeDark, HitKind::ThemeLight};
    for (int i = 0; i < 3; ++i) {
      bool act = (st.prefs.themeOverride == toIds[i]);
      bool hov = (st.hoveredKind == toHits[i]);
      D2D1_RECT_F rb = D2D1::RectF(rTO.left + 2 + i * (sw + 2), rTO.top + 2, rTO.left + 2 + i * (sw + 2) + sw, rTO.bottom - 2);
      if (act) fillRoundRect(rb, 7.0f, th.accentPrimary);
      else if (hov) fillRoundRect(rb, 7.0f, th.segHoverBg, th.segHoverAlpha);
      drawText(toLab[i], rb, act ? uiSemiFmt_.get() : uiSmallFmt_.get(),
               act ? th.accentOnPrimary : (hov ? th.textPrimary : th.textSecondary), 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
      pushClippedHit(rb, toHits[i]);
    }

    float gy = cy + 68.0f;
    float chipW = (iw - 24.0f - 6.0f) * 0.5f;
    const auto& all = allColorSchemes();
    for (size_t i = 0; i < all.size(); ++i) {
      int col = static_cast<int>(i % 2);
      int row = static_cast<int>(i / 2);
      float sx = ix0 + 12.0f + static_cast<float>(col) * (chipW + 6.0f);
      float sy = gy + static_cast<float>(row) * 28.0f;
      const auto& sc = all[i];
      bool sel = (st.scheme.id == sc.id);
      D2D1_RECT_F rc = D2D1::RectF(sx, sy, sx + chipW, sy + 24.0f);
      fillRoundRect(rc, 8.0f, sel ? th.accentPrimary : th.appBg);
      drawRoundRect(rc, 8.0f, sel ? th.accentPrimary : th.hairlineBorder, 1.0f);
      D2D1_RECT_F rSwMini = D2D1::RectF(sx + 6, sy + 6, sx + 28, sy + 18);
      fillRoundRect(rSwMini, 4.0f, sc.bg);
      drawRoundRect(rSwMini, 4.0f, sel ? th.accentOnPrimary : 0x808080u, 0.8f, sel ? 0.35f : 0.45f);
      uint32_t dots[3] = {sc.fg, sc.ansi[4], sc.ansi[2]};
      for (int d = 0; d < 3; ++d) {
        brush_->SetColor(rgb(dots[d]));
        rt_->FillEllipse(D2D1::Ellipse(D2D1::Point2F(rSwMini.left + 5.0f + d * 6.0f, sy + 12.0f), 2.1f, 2.1f), brush_.get());
      }
      drawText(utf8ToWide(sc.name), D2D1::RectF(sx + 33, sy, sx + chipW - 5, sy + 24),
               uiTinyFmt_.get(), sel ? th.accentOnPrimary : th.textSecondary);
      pushClippedHit(rc, HitKind::SchemeChip, sc.id);
    }

    float cby = cy + 240.0f;
    fillRect(D2D1::RectF(ix0 + 12.0f, cby, ix1 - 12.0f, cby + 1.0f), th.hairlineBorder);
    drawText(L"对比度增强", D2D1::RectF(ix0 + 12.0f, cby + 8.0f, ix1 - 12.0f, cby + 26.0f), uiSmallFmt_.get(), th.textSecondary);
    D2D1_RECT_F rCB = D2D1::RectF(ix0 + 12.0f, cby + 30.0f, ix1 - 12.0f, cby + 60.0f);
    fillRoundRect(rCB, 9.0f, th.appBg);
    drawRoundRect(rCB, 9.0f, th.hairlineBorder, 1.0f);
    const char* cbIds[3] = {"off", "balanced", "high"};
    const wchar_t* cbLab[3] = {L"关闭", L"适中", L"强"};
    HitKind cbHits[3] = {HitKind::ContrastOff, HitKind::ContrastBalanced, HitKind::ContrastHigh};
    for (int i = 0; i < 3; ++i) {
      bool act = (st.prefs.contrastBoost == cbIds[i]);
      bool hov = (st.hoveredKind == cbHits[i]);
      D2D1_RECT_F rb = D2D1::RectF(rCB.left + 2 + i * (sw + 2), rCB.top + 2, rCB.left + 2 + i * (sw + 2) + sw, rCB.bottom - 2);
      if (act) fillRoundRect(rb, 7.0f, th.accentPrimary);
      else if (hov) fillRoundRect(rb, 7.0f, th.segHoverBg, th.segHoverAlpha);
      drawText(cbLab[i], rb, act ? uiSemiFmt_.get() : uiSmallFmt_.get(),
               act ? th.accentOnPrimary : (hov ? th.textPrimary : th.textSecondary), 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
      pushClippedHit(rb, cbHits[i]);
    }
    drawText(L"适中 3.0:1，强 4.5:1",
             D2D1::RectF(ix0 + 12.0f, cby + 65.0f, ix1 - 12.0f, cby + 84.0f), uiTinyFmt_.get(), th.textMuted);
  } else if (st.panelPage == PanelPage::Session) {
    D2D1_RECT_F rS1 = D2D1::RectF(ix0, cy, ix1, cy + 102.0f);
    fillRoundRect(rS1, 12.0f, th.surfaceSubtle);
    drawRoundRect(rS1, 12.0f, th.hairlineBorder, 1.0f);
    const wchar_t* hostOsLabel = st.isDarwinHost ? L"macOS" : (st.isLinuxHost ? L"Linux" : L"Windows");
    std::wstring credTitle = std::wstring(hostOsLabel) + L" 登录凭证与账号";
    std::wstring forceLogonTitle = std::wstring(L"使用指定 ") + hostOsLabel + L" 账号新建";
    drawText(credTitle,
             D2D1::RectF(ix0 + 12, cy + 8, ix1 - 12, cy + 26), uiSmallFmt_.get(), th.textSecondary);
    auto drawSessRow = [&](float ry, float rh, const wchar_t* label, const std::wstring& val, HitKind hk) {
      D2D1_RECT_F rRow = D2D1::RectF(ix0 + 4.0f, ry, ix1 - 4.0f, ry + rh);
      bool hover = (st.hoveredKind == hk);
      if (hover) fillRoundRect(rRow, 8.0f, th.rowHoverBg, th.rowHoverAlpha);
      drawText(label, D2D1::RectF(ix0 + 12.0f, ry, ix1 - 92.0f, ry + rh), uiFmt_.get(), th.textPrimary);
      drawChevron(ix1 - 16.0f, ry + rh * 0.5f, 10.0f, false, th.textMuted);
      drawText(val, D2D1::RectF(ix0 + 140.0f, ry, ix1 - 28.0f, ry + rh), uiSmallFmt_.get(),
               hover ? th.textPrimary : th.textSecondary, 1.0f, DWRITE_TEXT_ALIGNMENT_TRAILING);
      pushClippedHit(rRow, hk);
    };
    drawSessRow(cy + 28.0f, 34.0f, L"管理加密登录凭证", st.credLabel.empty() ? L"未配置" : st.credLabel, HitKind::CredManage);
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 63.0f, ix1 - 12.0f, cy + 64.0f), th.hairlineBorder);
    drawSessRow(cy + 65.0f, 34.0f, forceLogonTitle.c_str(), L"新建标签", HitKind::ForceLogon);
    cy += 114.0f;

    D2D1_RECT_F rS2 = D2D1::RectF(ix0, cy, ix1, cy + 96.0f);
    fillRoundRect(rS2, 12.0f, th.surfaceSubtle);
    drawRoundRect(rS2, 12.0f, th.hairlineBorder, 1.0f);
    drawText(L"终端会话管理", D2D1::RectF(ix0 + 12, cy + 8, ix1 - 12, cy + 26), uiSmallFmt_.get(), th.textSecondary);
    drawSessRow(cy + 28.0f, 32.0f, L"同步并恢复后台终端会话", L"立即检查", HitKind::SessionSync);
    fillRect(D2D1::RectF(ix0 + 12.0f, cy + 61.0f, ix1 - 12.0f, cy + 62.0f), th.hairlineBorder);
    drawText(L"关闭窗口时后台进程继续运行；点击标签 × 才会结束。",
             D2D1::RectF(ix0 + 12, cy + 65, ix1 - 12, cy + 92), uiTinyFmt_.get(), th.textMuted);
  } else {
    // Scrollable installed system font picker (FontLatin / FontCjk)
    bool isLatin = (st.panelPage == PanelPage::FontLatin);
    const std::string& selected = isLatin ? st.prefs.termFontLatin : st.prefs.termFontCjk;
    HitKind itemHit = isLatin ? HitKind::FontItemLatin : HitKind::FontItemCjk;

    float listTop = cy;
    float rowH = 36.0f;
    if (filteredFonts.empty()) {
      D2D1_RECT_F rEmpty = D2D1::RectF(ix0, listTop, ix1, listTop + 68.0f);
      fillRoundRect(rEmpty, 12.0f, th.surfaceSubtle);
      drawRoundRect(rEmpty, 12.0f, th.hairlineBorder, 1.0f);
      drawText(L"未找到匹配的字体", rEmpty, uiSmallFmt_.get(), th.textMuted, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
    } else {
      float listH = std::max(rowH, static_cast<float>(filteredFonts.size()) * rowH + 8.0f);
      D2D1_RECT_F rListCard = D2D1::RectF(ix0, listTop, ix1, listTop + listH);
      fillRoundRect(rListCard, 12.0f, th.surfaceSubtle);
      drawRoundRect(rListCard, 12.0f, th.hairlineBorder, 1.0f);

      float ry = listTop + 4.0f;
      for (size_t i = 0; i < filteredFonts.size(); ++i) {
        const auto& fi = *filteredFonts[i];
        if (ry + rowH >= bodyTop - 4.0f && ry <= bodyBottom + 4.0f) {
          bool sel = (fi.family == selected);
          D2D1_RECT_F rRow = D2D1::RectF(ix0 + 4.0f, ry + 2.0f, ix1 - 4.0f, ry + rowH - 2.0f);
          if (sel) {
            fillRoundRect(rRow, 8.0f, th.accentPrimary);
          }
          uint32_t fg = sel ? th.accentOnPrimary : th.textPrimary;
          float textR = ix1 - (sel ? 34.0f : (isLatin && fi.isMono && !fi.family.empty() ? 48.0f : 14.0f));
          // Preview font name using its own font family
          ComRef<IDWriteTextLayout> layout;
          if (dwFactory_ && uiFmt_ &&
              SUCCEEDED(dwFactory_->CreateTextLayout(fi.displayName.c_str(), static_cast<UINT32>(fi.displayName.size()),
                                                     uiFmt_.get(), std::max(40.0f, textR - (ix0 + 14.0f)), rowH - 4.0f,
                                                     layout.put()))) {
            layout->SetParagraphAlignment(DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
            layout->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
            if (!fi.family.empty()) {
              std::wstring famW = utf8ToWide(fi.family);
              layout->SetFontFamilyName(famW.c_str(), {0, static_cast<UINT32>(fi.displayName.size())});
            }
            DWRITE_TRIMMING tr{DWRITE_TRIMMING_GRANULARITY_CHARACTER, 0, 0};
            ComRef<IDWriteInlineObject> sign;
            dwFactory_->CreateEllipsisTrimmingSign(uiFmt_.get(), sign.put());
            layout->SetTrimming(&tr, sign.get());
            brush_->SetColor(rgb(fg));
            rt_->DrawTextLayout(D2D1::Point2F(ix0 + 14.0f, ry + 2.0f), layout.get(), brush_.get(),
                                D2D1_DRAW_TEXT_OPTIONS_CLIP);
          }
          if (sel) {
            drawText(L"✓", D2D1::RectF(ix1 - 30.0f, ry, ix1 - 12.0f, ry + rowH), uiSemiFmt_.get(),
                     th.accentOnPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
          } else if (isLatin && fi.isMono && !fi.family.empty()) {
            drawText(L"等宽", D2D1::RectF(ix1 - 46.0f, ry, ix1 - 12.0f, ry + rowH), uiTinyFmt_.get(),
                     th.textMuted, 1.0f, DWRITE_TEXT_ALIGNMENT_TRAILING);
          }
          if (i + 1 < filteredFonts.size() && !sel && filteredFonts[i + 1]->family != selected) {
            fillRect(D2D1::RectF(ix0 + 12.0f, ry + rowH, ix1 - 12.0f, ry + rowH + 1.0f), th.hairlineBorder, 0.7f);
          }
          pushClippedHit(rRow, itemHit, fi.family);
        }
        ry += rowH;
      }
    }
  }

  rt_->PopAxisAlignedClip();

  // Interactive draggable scrollbar in the right 12px panel gutter when content exceeds viewport
  if (panelMaxScrollY_ > 0.5f) {
    panelScrollTrackRect_ = D2D1::RectF(px + panelW - 12.0f, bodyTop + 2.0f, px + panelW - 1.0f, bodyBottom - 2.0f);
    float trackH = std::max(1.0f, panelScrollTrackRect_.bottom - panelScrollTrackRect_.top);
    float totalH = bodyH + panelMaxScrollY_;
    float thumbH = std::min(trackH, std::max(28.0f, trackH * (bodyH / totalH)));
    float maxTravel = std::max(1.0f, trackH - thumbH);
    float thumbY = panelScrollTrackRect_.top + maxTravel * (scrollY / panelMaxScrollY_);
    panelScrollThumbRect_ = D2D1::RectF(panelScrollTrackRect_.left, thumbY, panelScrollTrackRect_.right, thumbY + thumbH);

    bool sbActive = st.panelScrollDragging || (st.hoveredKind == HitKind::PanelScrollbar);
    if (sbActive) {
      D2D1_RECT_F rTrackVis = D2D1::RectF(px + panelW - 7.5f, panelScrollTrackRect_.top,
                                            px + panelW - 2.5f, panelScrollTrackRect_.bottom);
      fillRoundRect(rTrackVis, 2.5f, th.hairlineBorder, 0.35f);
    }
    float thumbW = sbActive ? 5.0f : 3.0f;
    float thumbR = px + panelW - (sbActive ? 2.5f : 3.5f);
    uint32_t thumbCol = st.panelScrollDragging ? th.accentPrimary
                      : (sbActive ? th.textSecondary : th.borderStrong);
    fillRoundRect(D2D1::RectF(thumbR - thumbW, thumbY, thumbR, thumbY + thumbH),
                  thumbW * 0.5f, thumbCol, sbActive ? 1.0f : 0.85f);
    hits_.push_back({panelScrollTrackRect_, HitKind::PanelScrollbar, 0, {}});
  }
}

void TermRenderer::drawToast(const RenderFrameState& st) {
  const auto& th = viewerHudPalette(st.scheme.isLight);
  float w = std::min(viewW_ - 40.0f, std::max(140.0f, static_cast<float>(st.toastText.size()) * 12.5f + 32.0f));
  D2D1_RECT_F r = D2D1::RectF((viewW_ - w) * 0.5f, viewH_ - 48.0f, (viewW_ + w) * 0.5f, viewH_ - 16.0f);
  fillRoundRect(r, 10.0f, th.panelSurface, th.panelSurfaceAlpha);
  drawRoundRect(r, 10.0f, th.panelBorder, 1.0f, th.panelBorderAlpha);
  drawText(st.toastText, r, uiSmallFmt_.get(), th.textPrimary, 1.0f, DWRITE_TEXT_ALIGNMENT_CENTER);
}

HitRegion TermRenderer::hitTest(float dipX, float dipY) const {
  for (auto it = hits_.rbegin(); it != hits_.rend(); ++it) {
    const auto& r = it->rect;
    if (dipX >= r.left && dipX <= r.right && dipY >= r.top && dipY <= r.bottom) {
      return *it;
    }
  }
  return {};
}

} // namespace ldq::termui
