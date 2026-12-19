#include "stream_renderer.hpp"
#include "viewer_log.hpp"

#include <dxgi1_5.h>

#include <algorithm>
#include <cstring>

using Microsoft::WRL::ComPtr;

namespace ldq_viewer::stream {

namespace {

using D3DCompileFn = HRESULT(WINAPI*)(
    LPCVOID pSrcData,
    SIZE_T SrcDataSize,
    LPCSTR pSourceName,
    const void* pDefines,
    void* pInclude,
    LPCSTR pEntrypoint,
    LPCSTR pTarget,
    UINT Flags1,
    UINT Flags2,
    ID3DBlob** ppCode,
    ID3DBlob** ppErrorMsgs);

struct QuadConstants {
  float posRect[4];  // ndcLeft, ndcTop, ndcRight, ndcBottom
  float uvRect[4];   // u0, v0, u1, v1
};

const char* kQuadVS = R"(
cbuffer QuadCB : register(b0) {
  float4 posRect;
  float4 uvRect;
};
struct VSOut {
  float4 pos : SV_POSITION;
  float2 uv  : TEXCOORD0;
};
VSOut main(uint vid : SV_VertexID) {
  float2 corner = float2((vid == 1 || vid == 3) ? 1.0 : 0.0, (vid == 2 || vid == 3) ? 1.0 : 0.0);
  VSOut o;
  o.pos = float4(lerp(posRect.x, posRect.z, corner.x), lerp(posRect.y, posRect.w, corner.y), 0.0, 1.0);
  o.uv  = float2(lerp(uvRect.x, uvRect.z, corner.x), lerp(uvRect.y, uvRect.w, corner.y));
  return o;
}
)";

// ITU-R BT.709 Studio (Y 16..235, UV 16..240) -> Full-Range RGB
const char* kNv12PS = R"(
Texture2D<float> texY   : register(t0);
Texture2D<float2> texUV : register(t1);
SamplerState samLinear  : register(s0);
float4 main(float4 pos : SV_POSITION, float2 uv : TEXCOORD0) : SV_TARGET {
  float y = (texY.Sample(samLinear, uv) - (16.0 / 255.0)) * (255.0 / 219.0);
  float2 c = (texUV.Sample(samLinear, uv) - (128.0 / 255.0)) * (255.0 / 224.0);
  float r = y + 1.5748 * c.y;
  float g = y - 0.187324 * c.x - 0.468124 * c.y;
  float b = y + 1.8556 * c.x;
  return float4(saturate(float3(r, g, b)), 1.0);
}
)";

const char* kRgbaPS = R"(
Texture2D<float4> texRgba : register(t0);
SamplerState samLinear    : register(s0);
float4 main(float4 pos : SV_POSITION, float2 uv : TEXCOORD0) : SV_TARGET {
  return texRgba.Sample(samLinear, uv);
}
)";

constexpr uint32_t kClearPixelBgra = 0xFF08080Au;

std::string wideDescToUtf8(const WCHAR* ws) {
  if (!ws || !ws[0]) return {};
  int n = ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, nullptr, 0, nullptr, nullptr);
  if (n <= 1) return {};
  std::string out(static_cast<size_t>(n - 1), '\0');
  ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, out.data(), n, nullptr, nullptr);
  return out;
}

void fillBgraRect(uint8_t* base, UINT rowPitch, int x, int y, int w, int h, uint32_t bgraPixel) {
  if (!base || w <= 0 || h <= 0) return;
  for (int row = 0; row < h; ++row) {
    uint32_t* dst = reinterpret_cast<uint32_t*>(base + static_cast<size_t>(y + row) * rowPitch) + x;
    std::fill_n(dst, static_cast<size_t>(w), bgraPixel);
  }
}

void clearLetterboxMarginsLocked(
    uint8_t* base,
    UINT rowPitch,
    uint32_t bufW,
    uint32_t bufH,
    const AspectFitRect& fit) {
  const int bw = static_cast<int>(bufW);
  const int bh = static_cast<int>(bufH);
  if (fit.y > 0) {
    fillBgraRect(base, rowPitch, 0, 0, bw, fit.y, kClearPixelBgra);
  }
  if (fit.y + fit.h < bh) {
    fillBgraRect(base, rowPitch, 0, fit.y + fit.h, bw, bh - (fit.y + fit.h), kClearPixelBgra);
  }
  if (fit.x > 0) {
    fillBgraRect(base, rowPitch, 0, fit.y, fit.x, fit.h, kClearPixelBgra);
  }
  if (fit.x + fit.w < bw) {
    fillBgraRect(base, rowPitch, fit.x + fit.w, fit.y, bw - (fit.x + fit.w), fit.h, kClearPixelBgra);
  }
}

struct CpuNv12View {
  const uint8_t* yPlane = nullptr;
  uint32_t yStride = 0;
  const uint8_t* uvPlane = nullptr;
  uint32_t uvStride = 0;

  ComPtr<IMF2DBuffer> locked2d;
  ComPtr<IMFMediaBuffer> locked1d;

  ~CpuNv12View() {
    if (locked2d) {
      locked2d->Unlock2D();
    } else if (locked1d) {
      locked1d->Unlock();
    }
  }
};

bool lockCpuNv12Frame(
    const DecodedVideoFrame& frame,
    std::vector<uint8_t>& padScratch,
    CpuNv12View& view) {
  const uint32_t codedW = std::max<uint32_t>(2, frame.codedWidth & ~1U);
  const uint32_t codedH = std::max<uint32_t>(2, frame.codedHeight & ~1U);
  const size_t minRowStride = codedW;
  const size_t totalRows = static_cast<size_t>(codedH) + codedH / 2;

  if (!frame.cpuNv12.empty()) {
    const uint32_t stride = std::max<uint32_t>(codedW, frame.cpuStride);
    const size_t needBytes = static_cast<size_t>(stride) * totalRows;
    if (frame.cpuNv12.size() < needBytes) {
      return false;
    }
    view.yPlane = frame.cpuNv12.data();
    view.yStride = stride;
    view.uvPlane = frame.cpuNv12.data() + static_cast<size_t>(stride) * codedH;
    view.uvStride = stride;
    return true;
  }

  if (!frame.cpuBuf) {
    return false;
  }

  ComPtr<IMF2DBuffer> buf2d;
  if (SUCCEEDED(frame.cpuBuf.As(&buf2d)) && buf2d) {
    BYTE* scan0 = nullptr;
    LONG pitch = 0;
    if (SUCCEEDED(buf2d->Lock2D(&scan0, &pitch)) && scan0 && pitch > 0 &&
        static_cast<size_t>(pitch) >= minRowStride) {
      view.locked2d = std::move(buf2d);
      view.yPlane = scan0;
      view.yStride = static_cast<uint32_t>(pitch);
      view.uvPlane = scan0 + static_cast<size_t>(view.yStride) * codedH;
      view.uvStride = view.yStride;
      return true;
    }
    if (scan0) {
      buf2d->Unlock2D();
    }
  }

  BYTE* raw = nullptr;
  DWORD curLen = 0;
  if (FAILED(frame.cpuBuf->Lock(&raw, nullptr, &curLen)) || !raw || curLen == 0) {
    return false;
  }
  const uint32_t stride = std::max<uint32_t>(
      codedW,
      static_cast<uint32_t>(std::max<int32_t>(1, frame.cpuDefaultStride)));
  const size_t needBytes = static_cast<size_t>(stride) * totalRows;
  if (curLen >= needBytes) {
    view.locked1d = frame.cpuBuf;
    view.yPlane = raw;
    view.yStride = stride;
    view.uvPlane = raw + static_cast<size_t>(stride) * codedH;
    view.uvStride = stride;
    return true;
  }

  padScratch.assign(raw, raw + curLen);
  frame.cpuBuf->Unlock();
  padScratch.resize(needBytes, 0);
  view.yPlane = padScratch.data();
  view.yStride = stride;
  view.uvPlane = padScratch.data() + static_cast<size_t>(stride) * codedH;
  view.uvStride = stride;
  return true;
}

}  // namespace

StreamRenderer::~StreamRenderer() {
  shutdown();
}

bool StreamRenderer::initialize(HWND hwnd, uint32_t clientW, uint32_t clientH, bool forceSoftwareAdapter) {
  shutdown();
  std::lock_guard<std::mutex> lk(mu_);
  hwnd_ = hwnd;
  clientW_ = std::max<uint32_t>(1, clientW);
  clientH_ = std::max<uint32_t>(1, clientH);
  backBufW_ = clientW_;
  backBufH_ = clientH_;
  if (!createDeviceAndSwapChain(hwnd_, clientW_, clientH_, forceSoftwareAdapter)) {
    return false;
  }
  if (isSoftwareAdapter_) {
    if (!resizeSoftwareBackBufferLocked(clientW_, clientH_)) {
      return false;
    }
    return presentSwFrameLocked();
  }
  if (!compileShaders()) {
    return false;
  }
  if (!createRenderTarget()) {
    return false;
  }
  drawSceneLocked();
  return true;
}

void StreamRenderer::shutdown() {
  std::lock_guard<std::mutex> lk(mu_);
  hasFrame_ = false;
  hasCursorShape_ = false;
  hasLastSwFit_ = false;
  hasSwCursorPatch_ = false;
  isSoftwareAdapter_ = false;
  adapterName_.clear();
  cursorRgba_.clear();
  swCursorBackup_.clear();
  nv12PadScratch_.clear();
  swScaleScratch_ = {};
  swFrameBgra_.clear();
  swFrameStride_ = 0;
  hasBottomNav_ = false;
  bottomNavW_ = 0;
  bottomNavH_ = 0;
  bottomNavBgra_.clear();
  bottomNavSrv_.Reset();
  bottomNavTex_.Reset();
  cursorSrv_.Reset();
  cursorTex_.Reset();
  srvY_.Reset();
  srvUV_.Reset();
  nv12SrvTex_.Reset();
  nv12CpuStaging_.Reset();
  alphaBlend_.Reset();
  samplerLinear_.Reset();
  quadCB_.Reset();
  rgbaPS_.Reset();
  nv12PS_.Reset();
  quadVS_.Reset();
  rtv_.Reset();
  swapChain_.Reset();
  dxgiMgr_.Reset();
  ctx_.Reset();
  device_.Reset();
  if (d3dCompilerDll_) {
    ::FreeLibrary(d3dCompilerDll_);
    d3dCompilerDll_ = nullptr;
  }
}

bool StreamRenderer::createDeviceAndSwapChain(HWND hwnd, uint32_t w, uint32_t h, bool forceSoftwareAdapter) {
  const UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT;
  const D3D_FEATURE_LEVEL levels[] = {
      D3D_FEATURE_LEVEL_11_1,
      D3D_FEATURE_LEVEL_11_0,
      D3D_FEATURE_LEVEL_10_1,
      D3D_FEATURE_LEVEL_10_0,
  };
  D3D_FEATURE_LEVEL actualLevel = D3D_FEATURE_LEVEL_11_0;
  HRESULT hr = E_FAIL;
  bool usedWarpDriver = false;
  if (!forceSoftwareAdapter) {
    hr = ::D3D11CreateDevice(
        nullptr,
        D3D_DRIVER_TYPE_HARDWARE,
        nullptr,
        flags,
        levels,
        sizeof(levels) / sizeof(levels[0]),
        D3D11_SDK_VERSION,
        &device_,
        &actualLevel,
        &ctx_);
    if (FAILED(hr) || !device_) {
      hr = ::D3D11CreateDevice(
          nullptr,
          D3D_DRIVER_TYPE_HARDWARE,
          nullptr,
          D3D11_CREATE_DEVICE_BGRA_SUPPORT,
          levels,
          sizeof(levels) / sizeof(levels[0]),
          D3D11_SDK_VERSION,
          &device_,
          &actualLevel,
          &ctx_);
    }
  }
  if (forceSoftwareAdapter || FAILED(hr) || !device_) {
    usedWarpDriver = true;
    hr = ::D3D11CreateDevice(
        nullptr,
        D3D_DRIVER_TYPE_WARP,
        nullptr,
        D3D11_CREATE_DEVICE_BGRA_SUPPORT,
        levels,
        sizeof(levels) / sizeof(levels[0]),
        D3D11_SDK_VERSION,
        &device_,
        &actualLevel,
        &ctx_);
  }
  if (FAILED(hr) || !device_ || !ctx_) {
    logViewer("StreamRenderer: D3D11CreateDevice failed: 0x%08lX", static_cast<unsigned long>(hr));
    return false;
  }

  ComPtr<IDXGIDevice> dxgiDev;
  ComPtr<IDXGIAdapter> adapter;
  ComPtr<IDXGIFactory2> factory2;
  if (FAILED(device_.As(&dxgiDev)) ||
      FAILED(dxgiDev->GetAdapter(&adapter)) ||
      FAILED(adapter->GetParent(IID_PPV_ARGS(&factory2))) || !factory2) {
    logViewer("StreamRenderer: failed to obtain IDXGIFactory2");
    return false;
  }

  ComPtr<IDXGIAdapter1> adapter1;
  DXGI_ADAPTER_DESC1 adesc{};
  if (SUCCEEDED(adapter.As(&adapter1)) && adapter1 && SUCCEEDED(adapter1->GetDesc1(&adesc))) {
    adapterName_ = wideDescToUtf8(adesc.Description);
    const bool flagSoftware = (adesc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0;
    const bool msBasicRender = (adesc.VendorId == 0x1414 && adesc.DeviceId == 0x008C);
    isSoftwareAdapter_ = forceSoftwareAdapter || usedWarpDriver || flagSoftware || msBasicRender;
    logViewer("StreamRenderer: adapter=\"%s\" vendor=0x%04X device=0x%04X software=%d",
              adapterName_.c_str(), adesc.VendorId, adesc.DeviceId, isSoftwareAdapter_ ? 1 : 0);
  } else {
    adapterName_ = usedWarpDriver ? "Microsoft Basic Render Driver" : "Unknown";
    isSoftwareAdapter_ = forceSoftwareAdapter || usedWarpDriver;
    logViewer("StreamRenderer: adapter=\"%s\" software=%d", adapterName_.c_str(), isSoftwareAdapter_ ? 1 : 0);
  }

  if (!isSoftwareAdapter_) {
    ComPtr<ID3D10Multithread> mt;
    if (SUCCEEDED(device_.As(&mt)) && mt) {
      mt->SetMultithreadProtected(TRUE);
    }

    if (SUCCEEDED(::MFCreateDXGIDeviceManager(&resetToken_, &dxgiMgr_)) && dxgiMgr_) {
      dxgiMgr_->ResetDevice(device_.Get(), resetToken_);
    }
  }

  // Keep windowed flip-model swapchain synchronized with DWM composition to avoid resize tearing/flash.
  allowTearing_ = false;

  DXGI_SWAP_CHAIN_DESC1 scd{};
  scd.Width = w;
  scd.Height = h;
  scd.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
  scd.SampleDesc.Count = 1;
  scd.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
  scd.BufferCount = 2;
  scd.SwapEffect = DXGI_SWAP_EFFECT_FLIP_DISCARD;
  // Avoid DWM stretching stale frames vertically when the window height changes for the bottom nav bar.
  scd.Scaling = DXGI_SCALING_NONE;
  scd.AlphaMode = DXGI_ALPHA_MODE_IGNORE;
  scd.Flags = allowTearing_ ? DXGI_SWAP_CHAIN_FLAG_ALLOW_TEARING : 0;

  hr = factory2->CreateSwapChainForHwnd(device_.Get(), hwnd, &scd, nullptr, nullptr, &swapChain_);
  if (FAILED(hr) || !swapChain_) {
    scd.Scaling = DXGI_SCALING_STRETCH;
    hr = factory2->CreateSwapChainForHwnd(device_.Get(), hwnd, &scd, nullptr, nullptr, &swapChain_);
  }
  if (FAILED(hr) || !swapChain_) {
    scd.Flags = 0;
    allowTearing_ = false;
    hr = factory2->CreateSwapChainForHwnd(device_.Get(), hwnd, &scd, nullptr, nullptr, &swapChain_);
  }
  if (FAILED(hr) || !swapChain_) {
    logViewer("StreamRenderer: CreateSwapChainForHwnd failed: 0x%08lX", static_cast<unsigned long>(hr));
    return false;
  }

  factory2->MakeWindowAssociation(hwnd, DXGI_MWA_NO_ALT_ENTER);
  return true;
}

bool StreamRenderer::compileShaders() {
  d3dCompilerDll_ = ::LoadLibraryW(L"d3dcompiler_47.dll");
  if (!d3dCompilerDll_) {
    logViewer("StreamRenderer: LoadLibraryW(d3dcompiler_47.dll) failed");
    return false;
  }
  auto pCompile = reinterpret_cast<D3DCompileFn>(::GetProcAddress(d3dCompilerDll_, "D3DCompile"));
  if (!pCompile) {
    logViewer("StreamRenderer: D3DCompile not found");
    return false;
  }

  auto compile = [&](const char* src, const char* target, ComPtr<ID3DBlob>& blob) -> bool {
    ComPtr<ID3DBlob> err;
    HRESULT hr = pCompile(src, std::strlen(src), nullptr, nullptr, nullptr, "main", target, 0, 0, &blob, &err);
    if (FAILED(hr) || !blob) {
      if (err) {
        logViewer("Shader compile error: %.*s", static_cast<int>(err->GetBufferSize()), static_cast<const char*>(err->GetBufferPointer()));
      }
      return false;
    }
    return true;
  };

  ComPtr<ID3DBlob> vsBlob, nv12Blob, rgbaBlob;
  if (!compile(kQuadVS, "vs_4_0", vsBlob) ||
      !compile(kNv12PS, "ps_4_0", nv12Blob) ||
      !compile(kRgbaPS, "ps_4_0", rgbaBlob)) {
    return false;
  }

  if (FAILED(device_->CreateVertexShader(vsBlob->GetBufferPointer(), vsBlob->GetBufferSize(), nullptr, &quadVS_)) ||
      FAILED(device_->CreatePixelShader(nv12Blob->GetBufferPointer(), nv12Blob->GetBufferSize(), nullptr, &nv12PS_)) ||
      FAILED(device_->CreatePixelShader(rgbaBlob->GetBufferPointer(), rgbaBlob->GetBufferSize(), nullptr, &rgbaPS_))) {
    return false;
  }

  D3D11_BUFFER_DESC cbd{};
  cbd.ByteWidth = sizeof(QuadConstants);
  cbd.Usage = D3D11_USAGE_DEFAULT;
  cbd.BindFlags = D3D11_BIND_CONSTANT_BUFFER;
  if (FAILED(device_->CreateBuffer(&cbd, nullptr, &quadCB_))) return false;

  D3D11_SAMPLER_DESC sd{};
  sd.Filter = D3D11_FILTER_MIN_MAG_MIP_LINEAR;
  sd.AddressU = D3D11_TEXTURE_ADDRESS_CLAMP;
  sd.AddressV = D3D11_TEXTURE_ADDRESS_CLAMP;
  sd.AddressW = D3D11_TEXTURE_ADDRESS_CLAMP;
  sd.MaxLOD = D3D11_FLOAT32_MAX;
  if (FAILED(device_->CreateSamplerState(&sd, &samplerLinear_))) return false;

  D3D11_BLEND_DESC bd{};
  bd.RenderTarget[0].BlendEnable = TRUE;
  bd.RenderTarget[0].SrcBlend = D3D11_BLEND_SRC_ALPHA;
  bd.RenderTarget[0].DestBlend = D3D11_BLEND_INV_SRC_ALPHA;
  bd.RenderTarget[0].BlendOp = D3D11_BLEND_OP_ADD;
  bd.RenderTarget[0].SrcBlendAlpha = D3D11_BLEND_ONE;
  bd.RenderTarget[0].DestBlendAlpha = D3D11_BLEND_INV_SRC_ALPHA;
  bd.RenderTarget[0].BlendOpAlpha = D3D11_BLEND_OP_ADD;
  bd.RenderTarget[0].RenderTargetWriteMask = D3D11_COLOR_WRITE_ENABLE_ALL;
  if (FAILED(device_->CreateBlendState(&bd, &alphaBlend_))) return false;

  return true;
}

bool StreamRenderer::createRenderTarget() {
  if (!swapChain_ || !device_) return false;
  rtv_.Reset();
  ComPtr<ID3D11Texture2D> back;
  if (FAILED(swapChain_->GetBuffer(0, IID_PPV_ARGS(&back))) || !back) return false;
  return SUCCEEDED(device_->CreateRenderTargetView(back.Get(), nullptr, &rtv_));
}

bool StreamRenderer::resizeSoftwareBackBufferLocked(uint32_t targetW, uint32_t targetH) {
  if (!device_ || !ctx_ || !swapChain_) return false;
  const uint32_t tw = std::max<uint32_t>(1, targetW);
  const uint32_t th = std::max<uint32_t>(1, targetH);
  if (!swFrameBgra_.empty() && backBufW_ == tw && backBufH_ == th) {
    return true;
  }

  hasSwCursorPatch_ = false;
  hasLastSwFit_ = false;

  if (backBufW_ != tw || backBufH_ != th) {
    rtv_.Reset();
    HRESULT rhr = swapChain_->ResizeBuffers(0, tw, th, DXGI_FORMAT_UNKNOWN, 0);
    if (FAILED(rhr)) {
      logViewer("StreamRenderer: software ResizeBuffers(%ux%u) failed: 0x%08lX",
                tw, th, static_cast<unsigned long>(rhr));
      return false;
    }
    backBufW_ = tw;
    backBufH_ = th;
  }

  swFrameStride_ = tw * 4U;
  swFrameBgra_.resize(static_cast<size_t>(swFrameStride_) * th);
  fillBgraRect(swFrameBgra_.data(), swFrameStride_, 0, 0,
               static_cast<int>(tw), static_cast<int>(th), kClearPixelBgra);
  return true;
}

void StreamRenderer::restoreSwCursorPatchLocked(uint8_t* base, UINT rowPitch) {
  if (!hasSwCursorPatch_ || !base || swPatchW_ <= 0 || swPatchH_ <= 0) {
    hasSwCursorPatch_ = false;
    return;
  }
  if (swPatchX_ >= 0 && swPatchY_ >= 0 &&
      swPatchX_ + swPatchW_ <= static_cast<int>(backBufW_) &&
      swPatchY_ + swPatchH_ <= static_cast<int>(backBufH_)) {
    const size_t rowBytes = static_cast<size_t>(swPatchW_) * 4;
    for (int r = 0; r < swPatchH_; ++r) {
      std::memcpy(
          base + static_cast<size_t>(swPatchY_ + r) * rowPitch + static_cast<size_t>(swPatchX_) * 4,
          swCursorBackup_.data() + static_cast<size_t>(r) * rowBytes,
          rowBytes);
    }
  }
  hasSwCursorPatch_ = false;
}

void StreamRenderer::applySwCursorPatchLocked(uint8_t* base, UINT rowPitch) {
  hasSwCursorPatch_ = false;
  if (!base || !cursorVisible_ || !hasCursorShape_ || cursorRgba_.empty() ||
      cursorW_ == 0 || cursorH_ == 0 || backBufW_ == 0 || backBufH_ == 0) {
    return;
  }

  const uint32_t swAvailH = (backBufH_ > 1U && clientH_ > 0U && bottomReservePx_ > 0U)
      ? std::max<uint32_t>(
            1U,
            backBufH_ - std::min<uint32_t>(
                backBufH_ - 1U,
                static_cast<uint32_t>(std::lround(
                    static_cast<double>(bottomReservePx_) * static_cast<double>(backBufH_) /
                    static_cast<double>(clientH_)))))
      : backBufH_;
  const AspectFitRect fit = computeAspectFitRect(
      static_cast<int>(backBufW_), static_cast<int>(swAvailH),
      static_cast<int>(streamW_), static_cast<int>(streamH_));
  const float sx = static_cast<float>(fit.w) / static_cast<float>(std::max<uint32_t>(1, streamW_));
  const float sy = static_cast<float>(fit.h) / static_cast<float>(std::max<uint32_t>(1, streamH_));
  const float bmpScaleX = static_cast<float>(fit.w) / static_cast<float>(std::max<uint32_t>(1, captureW_));
  const float bmpScaleY = static_cast<float>(fit.h) / static_cast<float>(std::max<uint32_t>(1, captureH_));

  const float drawX = static_cast<float>(fit.x) + static_cast<float>(cursorX_) * sx;
  const float drawY = static_cast<float>(fit.y) + static_cast<float>(cursorY_) * sy;
  const int left = static_cast<int>(std::lround(drawX - static_cast<float>(cursorHotX_) * bmpScaleX));
  const int top = static_cast<int>(std::lround(drawY - static_cast<float>(cursorHotY_) * bmpScaleY));
  const int drawW = std::max<int>(1, static_cast<int>(std::lround(static_cast<float>(cursorW_) * bmpScaleX)));
  const int drawH = std::max<int>(1, static_cast<int>(std::lround(static_cast<float>(cursorH_) * bmpScaleY)));

  const int x0 = std::max<int>(0, left);
  const int y0 = std::max<int>(0, top);
  const int x1 = std::min<int>(static_cast<int>(backBufW_), left + drawW);
  const int y1 = std::min<int>(static_cast<int>(backBufH_), top + drawH);
  if (x0 >= x1 || y0 >= y1) return;

  swPatchX_ = x0;
  swPatchY_ = y0;
  swPatchW_ = x1 - x0;
  swPatchH_ = y1 - y0;
  const size_t rowBytes = static_cast<size_t>(swPatchW_) * 4;
  swCursorBackup_.resize(static_cast<size_t>(swPatchH_) * rowBytes);

  for (int y = y0; y < y1; ++y) {
    uint8_t* dstRow = base + static_cast<size_t>(y) * rowPitch + static_cast<size_t>(x0) * 4;
    std::memcpy(swCursorBackup_.data() + static_cast<size_t>(y - y0) * rowBytes, dstRow, rowBytes);

    int cy = static_cast<int>((static_cast<int64_t>(y - top) * cursorH_) / drawH);
    cy = std::clamp(cy, 0, static_cast<int>(cursorH_) - 1);
    for (int x = x0; x < x1; ++x) {
      int cx = static_cast<int>((static_cast<int64_t>(x - left) * cursorW_) / drawW);
      cx = std::clamp(cx, 0, static_cast<int>(cursorW_) - 1);
      const size_t srcIdx = (static_cast<size_t>(cy) * cursorW_ + static_cast<size_t>(cx)) * 4;
      const uint32_t r = cursorRgba_[srcIdx + 0];
      const uint32_t g = cursorRgba_[srcIdx + 1];
      const uint32_t b = cursorRgba_[srcIdx + 2];
      const uint32_t a = cursorRgba_[srcIdx + 3];
      if (a == 0) continue;
      uint8_t* p = dstRow + static_cast<size_t>(x - x0) * 4;
      if (a == 255) {
        p[0] = static_cast<uint8_t>(b);
        p[1] = static_cast<uint8_t>(g);
        p[2] = static_cast<uint8_t>(r);
        p[3] = 255;
      } else {
        const uint32_t invA = 255U - a;
        p[0] = static_cast<uint8_t>((b * a + static_cast<uint32_t>(p[0]) * invA + 127U) / 255U);
        p[1] = static_cast<uint8_t>((g * a + static_cast<uint32_t>(p[1]) * invA + 127U) / 255U);
        p[2] = static_cast<uint8_t>((r * a + static_cast<uint32_t>(p[2]) * invA + 127U) / 255U);
        p[3] = 255;
      }
    }
  }
  hasSwCursorPatch_ = true;
}

bool StreamRenderer::presentSwFrameLocked() {
  if (!swapChain_ || !ctx_ || swFrameBgra_.empty() || swFrameStride_ == 0) return false;
  ComPtr<ID3D11Texture2D> backBuf;
  if (FAILED(swapChain_->GetBuffer(0, IID_PPV_ARGS(&backBuf))) || !backBuf) {
    return false;
  }
  ctx_->UpdateSubresource(backBuf.Get(), 0, nullptr, swFrameBgra_.data(), swFrameStride_, 0);
  HRESULT hr = swapChain_->Present(0, 0);
  return SUCCEEDED(hr);
}

void StreamRenderer::resizeSwapChain(uint32_t clientW, uint32_t clientH) {
  std::lock_guard<std::mutex> lk(mu_);
  clientW_ = std::max<uint32_t>(1, clientW);
  clientH_ = std::max<uint32_t>(1, clientH);
  if (!swapChain_) return;
  if (isSoftwareAdapter_) {
    uint32_t targetW = clientW_;
    uint32_t targetH = clientH_;
    if (hasFrame_) {
      computeSoftwareBackBufferSize(clientW_, clientH_, visibleW_, visibleH_, streamW_, streamH_, targetW, targetH, bottomReservePx_);
    }
    if (resizeSoftwareBackBufferLocked(targetW, targetH)) {
      presentSwFrameLocked();
    }
    return;
  }
  if (ctx_) {
    ctx_->OMSetRenderTargets(0, nullptr, nullptr);
  }
  rtv_.Reset();
  UINT flags = allowTearing_ ? DXGI_SWAP_CHAIN_FLAG_ALLOW_TEARING : 0;
  HRESULT hr = swapChain_->ResizeBuffers(0, clientW_, clientH_, DXGI_FORMAT_UNKNOWN, flags);
  if (FAILED(hr)) {
    swapChain_->ResizeBuffers(0, clientW_, clientH_, DXGI_FORMAT_UNKNOWN, 0);
  }
  backBufW_ = clientW_;
  backBufH_ = clientH_;
  createRenderTarget();
  drawSceneLocked();
}

bool StreamRenderer::ensureNv12Textures(uint32_t codedW, uint32_t codedH, bool needCpuStaging) {
  if (codedW == 0 || codedH == 0 || !device_) return false;
  if (!nv12SrvTex_ || nv12CodedW_ != codedW || nv12CodedH_ != codedH) {
    srvY_.Reset();
    srvUV_.Reset();
    nv12SrvTex_.Reset();
    nv12CpuStaging_.Reset();

    D3D11_TEXTURE2D_DESC td{};
    td.Width = codedW;
    td.Height = codedH;
    td.MipLevels = 1;
    td.ArraySize = 1;
    td.Format = DXGI_FORMAT_NV12;
    td.SampleDesc.Count = 1;
    td.Usage = D3D11_USAGE_DEFAULT;
    td.BindFlags = D3D11_BIND_SHADER_RESOURCE;
    if (FAILED(device_->CreateTexture2D(&td, nullptr, &nv12SrvTex_)) || !nv12SrvTex_) {
      return false;
    }

    D3D11_SHADER_RESOURCE_VIEW_DESC yDesc{};
    yDesc.Format = DXGI_FORMAT_R8_UNORM;
    yDesc.ViewDimension = D3D11_SRV_DIMENSION_TEXTURE2D;
    yDesc.Texture2D.MipLevels = 1;
    if (FAILED(device_->CreateShaderResourceView(nv12SrvTex_.Get(), &yDesc, &srvY_))) {
      return false;
    }

    D3D11_SHADER_RESOURCE_VIEW_DESC uvDesc{};
    uvDesc.Format = DXGI_FORMAT_R8G8_UNORM;
    uvDesc.ViewDimension = D3D11_SRV_DIMENSION_TEXTURE2D;
    uvDesc.Texture2D.MipLevels = 1;
    if (FAILED(device_->CreateShaderResourceView(nv12SrvTex_.Get(), &uvDesc, &srvUV_))) {
      return false;
    }

    nv12CodedW_ = codedW;
    nv12CodedH_ = codedH;
  }

  if (needCpuStaging && !nv12CpuStaging_) {
    D3D11_TEXTURE2D_DESC sd{};
    sd.Width = codedW;
    sd.Height = codedH;
    sd.MipLevels = 1;
    sd.ArraySize = 1;
    sd.Format = DXGI_FORMAT_NV12;
    sd.SampleDesc.Count = 1;
    sd.Usage = D3D11_USAGE_STAGING;
    sd.CPUAccessFlags = D3D11_CPU_ACCESS_WRITE;
    if (FAILED(device_->CreateTexture2D(&sd, nullptr, &nv12CpuStaging_)) || !nv12CpuStaging_) {
      return false;
    }
  }
  return true;
}

bool StreamRenderer::uploadFrameToNv12(const DecodedVideoFrame& frame) {
  if (frame.gpuTex) {
    D3D11_TEXTURE2D_DESC sd{};
    frame.gpuTex->GetDesc(&sd);
    if (!ensureNv12Textures(sd.Width, sd.Height, false)) return false;
    ctx_->CopySubresourceRegion(
        nv12SrvTex_.Get(), 0, 0, 0, 0,
        frame.gpuTex.Get(), frame.subresourceIndex, nullptr);
    cropX_ = frame.cropX;
    cropY_ = frame.cropY;
    visibleW_ = std::max<uint32_t>(1, frame.visibleWidth);
    visibleH_ = std::max<uint32_t>(1, frame.visibleHeight);
    return true;
  }

  CpuNv12View nv12;
  if (lockCpuNv12Frame(frame, nv12PadScratch_, nv12)) {
    uint32_t cw = std::max<uint32_t>(2, frame.codedWidth & ~1U);
    uint32_t ch = std::max<uint32_t>(2, frame.codedHeight & ~1U);
    if (!ensureNv12Textures(cw, ch, true)) return false;

    D3D11_MAPPED_SUBRESOURCE mapped{};
    if (FAILED(ctx_->Map(nv12CpuStaging_.Get(), 0, D3D11_MAP_WRITE, 0, &mapped))) {
      return false;
    }
    const size_t uvRows = ch / 2;
    const size_t copyYBytes = std::min<size_t>(cw, nv12.yStride);
    const size_t copyUvBytes = std::min<size_t>(cw, nv12.uvStride);
    uint8_t* dstBase = static_cast<uint8_t*>(mapped.pData);
    for (size_t r = 0; r < ch; ++r) {
      std::memcpy(dstBase + r * mapped.RowPitch, nv12.yPlane + r * nv12.yStride, copyYBytes);
    }
    for (size_t r = 0; r < uvRows; ++r) {
      std::memcpy(dstBase + (static_cast<size_t>(ch) + r) * mapped.RowPitch,
                  nv12.uvPlane + r * nv12.uvStride, copyUvBytes);
    }
    ctx_->Unmap(nv12CpuStaging_.Get(), 0);
    ctx_->CopyResource(nv12SrvTex_.Get(), nv12CpuStaging_.Get());
    cropX_ = frame.cropX;
    cropY_ = frame.cropY;
    visibleW_ = std::max<uint32_t>(1, frame.visibleWidth);
    visibleH_ = std::max<uint32_t>(1, frame.visibleHeight);
    return true;
  }
  return false;
}

void StreamRenderer::updateCursorShape(const uint8_t* rgba, uint32_t w, uint32_t h) {
  std::lock_guard<std::mutex> lk(mu_);
  if (!device_ || !rgba || w == 0 || h == 0) {
    hasCursorShape_ = false;
    cursorRgba_.clear();
    cursorSrv_.Reset();
    cursorTex_.Reset();
    cursorW_ = 0;
    cursorH_ = 0;
    return;
  }
  if (isSoftwareAdapter_) {
    cursorW_ = w;
    cursorH_ = h;
    cursorRgba_.assign(rgba, rgba + static_cast<size_t>(w) * h * 4);
    hasCursorShape_ = true;
    return;
  }
  if (!cursorTex_ || cursorW_ != w || cursorH_ != h) {
    cursorSrv_.Reset();
    cursorTex_.Reset();
    D3D11_TEXTURE2D_DESC td{};
    td.Width = w;
    td.Height = h;
    td.MipLevels = 1;
    td.ArraySize = 1;
    td.Format = DXGI_FORMAT_R8G8B8A8_UNORM;
    td.SampleDesc.Count = 1;
    td.Usage = D3D11_USAGE_DEFAULT;
    td.BindFlags = D3D11_BIND_SHADER_RESOURCE;
    if (FAILED(device_->CreateTexture2D(&td, nullptr, &cursorTex_)) || !cursorTex_) return;
    if (FAILED(device_->CreateShaderResourceView(cursorTex_.Get(), nullptr, &cursorSrv_)) || !cursorSrv_) return;
    cursorW_ = w;
    cursorH_ = h;
  }
  ctx_->UpdateSubresource(cursorTex_.Get(), 0, nullptr, rgba, w * 4U, 0);
  hasCursorShape_ = true;
}

void StreamRenderer::setBottomNavBgra(const uint8_t* bgra, uint32_t w, uint32_t h, bool repaint) {
  bool shouldRepaint = false;
  {
    std::lock_guard<std::mutex> lk(mu_);
    if (!device_ || !bgra || w == 0 || h == 0) {
      shouldRepaint = repaint && hasBottomNav_ && device_ && ctx_ && swapChain_;
      hasBottomNav_ = false;
      bottomNavW_ = 0;
      bottomNavH_ = 0;
      bottomNavBgra_.clear();
      bottomNavSrv_.Reset();
      bottomNavTex_.Reset();
    } else if (isSoftwareAdapter_) {
      bottomNavW_ = w;
      bottomNavH_ = h;
      bottomNavBgra_.assign(bgra, bgra + static_cast<size_t>(w) * h * 4);
      hasBottomNav_ = true;
      shouldRepaint = repaint && ctx_ && swapChain_;
    } else {
      if (!bottomNavTex_ || bottomNavW_ != w || bottomNavH_ != h) {
        bottomNavSrv_.Reset();
        bottomNavTex_.Reset();
        D3D11_TEXTURE2D_DESC td{};
        td.Width = w;
        td.Height = h;
        td.MipLevels = 1;
        td.ArraySize = 1;
        td.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        td.SampleDesc.Count = 1;
        td.Usage = D3D11_USAGE_DEFAULT;
        td.BindFlags = D3D11_BIND_SHADER_RESOURCE;
        if (FAILED(device_->CreateTexture2D(&td, nullptr, &bottomNavTex_)) || !bottomNavTex_) return;
        if (FAILED(device_->CreateShaderResourceView(bottomNavTex_.Get(), nullptr, &bottomNavSrv_)) || !bottomNavSrv_) return;
        bottomNavW_ = w;
        bottomNavH_ = h;
      }
      ctx_->UpdateSubresource(bottomNavTex_.Get(), 0, nullptr, bgra, w * 4U, 0);
      hasBottomNav_ = true;
      shouldRepaint = repaint && ctx_ && swapChain_;
    }
  }
  if (shouldRepaint) {
    presentCursorOrRepaint();
  }
}

void StreamRenderer::applySwBottomNavLocked(
    uint8_t* base,
    UINT rowPitch,
    const AspectFitRect& fit,
    uint32_t swReserve) {
  if (!base || !hasBottomNav_ || bottomNavBgra_.empty() ||
      bottomNavW_ == 0 || bottomNavH_ == 0 || swReserve == 0 ||
      fit.w <= 0 || backBufW_ == 0 || backBufH_ == 0) {
    return;
  }
  const int dstX0 = std::clamp(fit.x, 0, static_cast<int>(backBufW_) - 1);
  const int dstY0 = std::clamp(fit.y + fit.h, 0, static_cast<int>(backBufH_));
  const int dstW = std::clamp(fit.w, 0, static_cast<int>(backBufW_) - dstX0);
  const int rawEnd = dstY0 + static_cast<int>(swReserve);
  const int dstY1 = (rawEnd >= static_cast<int>(backBufH_) - 2)
      ? static_cast<int>(backBufH_)
      : std::min<int>(static_cast<int>(backBufH_), rawEnd);
  const int dstH = dstY1 - dstY0;
  if (dstW <= 0 || dstH <= 0) return;

  if (static_cast<uint32_t>(dstW) == bottomNavW_ && static_cast<uint32_t>(dstH) == bottomNavH_) {
    const size_t rowBytes = static_cast<size_t>(dstW) * 4;
    for (int y = 0; y < dstH; ++y) {
      std::memcpy(
          base + static_cast<size_t>(dstY0 + y) * rowPitch + static_cast<size_t>(dstX0) * 4,
          bottomNavBgra_.data() + static_cast<size_t>(y) * rowBytes,
          rowBytes);
    }
    return;
  }

  for (int y = 0; y < dstH; ++y) {
    const uint32_t sy = std::min<uint32_t>(
        bottomNavH_ - 1,
        static_cast<uint32_t>((static_cast<uint64_t>(y) * bottomNavH_) / static_cast<uint32_t>(dstH)));
    const uint32_t* srcRow = reinterpret_cast<const uint32_t*>(bottomNavBgra_.data()) +
                             static_cast<size_t>(sy) * bottomNavW_;
    uint32_t* dstRow = reinterpret_cast<uint32_t*>(base + static_cast<size_t>(dstY0 + y) * rowPitch) + dstX0;
    for (int x = 0; x < dstW; ++x) {
      const uint32_t sx = std::min<uint32_t>(
          bottomNavW_ - 1,
          static_cast<uint32_t>((static_cast<uint64_t>(x) * bottomNavW_) / static_cast<uint32_t>(dstW)));
      dstRow[x] = srcRow[sx];
    }
  }
}

void StreamRenderer::setCursorState(
    int x,
    int y,
    int hotX,
    int hotY,
    bool visible,
    uint32_t streamW,
    uint32_t streamH,
    uint32_t captureW,
    uint32_t captureH) {
  std::lock_guard<std::mutex> lk(mu_);
  cursorX_ = x;
  cursorY_ = y;
  cursorHotX_ = hotX;
  cursorHotY_ = hotY;
  cursorVisible_ = visible;
  if (streamW > 0 && streamH > 0) {
    streamW_ = streamW;
    streamH_ = streamH;
  }
  if (captureW > 0 && captureH > 0) {
    captureW_ = captureW;
    captureH_ = captureH;
  }
}

void StreamRenderer::setBottomReservePx(uint32_t px, bool repaint) {
  bool shouldRepaint = false;
  {
    std::lock_guard<std::mutex> lk(mu_);
    if (bottomReservePx_ == px) return;
    bottomReservePx_ = px;
    hasLastSwFit_ = false;
    hasSwCursorPatch_ = false;
    shouldRepaint = repaint && (device_ && ctx_ && swapChain_ && hasFrame_);
  }
  if (shouldRepaint) {
    presentCursorOrRepaint();
  }
}

uint32_t StreamRenderer::bottomReservePx() const {
  std::lock_guard<std::mutex> lk(mu_);
  return bottomReservePx_;
}

AspectFitRect StreamRenderer::currentFitRect() const {
  std::lock_guard<std::mutex> lk(mu_);
  const uint32_t reserve = (clientH_ > bottomReservePx_ + 1U) ? bottomReservePx_ : 0U;
  const uint32_t availH = std::max<uint32_t>(1U, clientH_ - reserve);
  return computeAspectFitRect(static_cast<int>(clientW_), static_cast<int>(availH),
                              static_cast<int>(streamW_), static_cast<int>(streamH_));
}

bool StreamRenderer::presentFrame(
    const DecodedVideoFrame& frame,
    uint32_t streamW,
    uint32_t streamH,
    uint32_t captureW,
    uint32_t captureH) {
  std::lock_guard<std::mutex> lk(mu_);
  if (!device_ || !ctx_ || !swapChain_) return false;
  if (streamW > 0 && streamH > 0) {
    streamW_ = streamW;
    streamH_ = streamH;
  }
  if (captureW > 0 && captureH > 0) {
    captureW_ = captureW;
    captureH_ = captureH;
  }

  if (isSoftwareAdapter_) {
    cropX_ = frame.cropX;
    cropY_ = frame.cropY;
    visibleW_ = std::max<uint32_t>(1, frame.visibleWidth > 0 ? frame.visibleWidth : frame.codedWidth);
    visibleH_ = std::max<uint32_t>(1, frame.visibleHeight > 0 ? frame.visibleHeight : frame.codedHeight);

    uint32_t targetW = clientW_;
    uint32_t targetH = clientH_;
    computeSoftwareBackBufferSize(clientW_, clientH_, visibleW_, visibleH_, streamW_, streamH_, targetW, targetH, bottomReservePx_);
    if (swFrameBgra_.empty() || backBufW_ != targetW || backBufH_ != targetH) {
      if (!resizeSoftwareBackBufferLocked(targetW, targetH)) return false;
    }

    CpuNv12View nv12;
    if (!lockCpuNv12Frame(frame, nv12PadScratch_, nv12)) {
      return false;
    }

    uint8_t* dstBase = swFrameBgra_.data();
    restoreSwCursorPatchLocked(dstBase, swFrameStride_);

    const uint32_t swReserve = (backBufH_ > 1U && clientH_ > 0U && bottomReservePx_ > 0U)
        ? std::min<uint32_t>(
              backBufH_ - 1U,
              static_cast<uint32_t>(std::lround(
                  static_cast<double>(bottomReservePx_) * static_cast<double>(backBufH_) /
                  static_cast<double>(clientH_))))
        : 0U;
    const uint32_t swAvailH = std::max<uint32_t>(1U, backBufH_ - swReserve);
    AspectFitRect fit = computeAspectFitRect(
        static_cast<int>(backBufW_), static_cast<int>(swAvailH),
        static_cast<int>(streamW_), static_cast<int>(streamH_));
    fit.x = std::clamp(fit.x, 0, static_cast<int>(backBufW_) - 1);
    fit.y = std::clamp(fit.y, 0, static_cast<int>(backBufH_) - 1);
    fit.w = std::clamp(fit.w, 1, static_cast<int>(backBufW_) - fit.x);
    fit.h = std::clamp(fit.h, 1, static_cast<int>(backBufH_) - fit.y);

    if (!hasLastSwFit_ || lastSwFit_.x != fit.x || lastSwFit_.y != fit.y ||
        lastSwFit_.w != fit.w || lastSwFit_.h != fit.h) {
      clearLetterboxMarginsLocked(dstBase, swFrameStride_, backBufW_, backBufH_, fit);
      lastSwFit_ = fit;
      hasLastSwFit_ = true;
    }

    uint8_t* videoDst = dstBase + static_cast<size_t>(fit.y) * swFrameStride_ + static_cast<size_t>(fit.x) * 4;
    convertNv12ToBgra(
        nv12.yPlane,
        nv12.yStride,
        nv12.uvPlane,
        nv12.uvStride,
        cropX_,
        cropY_,
        visibleW_,
        visibleH_,
        videoDst,
        swFrameStride_,
        static_cast<uint32_t>(fit.w),
        static_cast<uint32_t>(fit.h),
        &swScaleScratch_);

    applySwBottomNavLocked(dstBase, swFrameStride_, fit, swReserve);
    applySwCursorPatchLocked(dstBase, swFrameStride_);
    hasFrame_ = true;
    return presentSwFrameLocked();
  }

  if (!rtv_) return false;
  if (!uploadFrameToNv12(frame)) return false;
  hasFrame_ = true;
  return drawSceneLocked();
}

bool StreamRenderer::presentCursorOrRepaint() {
  std::lock_guard<std::mutex> lk(mu_);
  if (!device_ || !ctx_ || !swapChain_) return false;
  if (isSoftwareAdapter_) {
    if (swFrameBgra_.empty() && !resizeSoftwareBackBufferLocked(backBufW_, backBufH_)) {
      return false;
    }
    uint8_t* dstBase = swFrameBgra_.data();
    restoreSwCursorPatchLocked(dstBase, swFrameStride_);
    const uint32_t swReserve = (backBufH_ > 1U && clientH_ > 0U && bottomReservePx_ > 0U)
        ? std::min<uint32_t>(
              backBufH_ - 1U,
              static_cast<uint32_t>(std::lround(
                  static_cast<double>(bottomReservePx_) * static_cast<double>(backBufH_) /
                  static_cast<double>(clientH_))))
        : 0U;
    const uint32_t swAvailH = std::max<uint32_t>(1U, backBufH_ - swReserve);
    AspectFitRect fit = computeAspectFitRect(
        static_cast<int>(backBufW_), static_cast<int>(swAvailH),
        static_cast<int>(streamW_), static_cast<int>(streamH_));
    applySwBottomNavLocked(dstBase, swFrameStride_, fit, swReserve);
    applySwCursorPatchLocked(dstBase, swFrameStride_);
    return presentSwFrameLocked();
  }
  if (!rtv_) return false;
  return drawSceneLocked();
}

bool StreamRenderer::drawSceneLocked() {
  if (!rtv_ || !swapChain_ || !ctx_) return false;

  const float clearColor[4] = {0.03f, 0.03f, 0.04f, 1.0f};
  ctx_->ClearRenderTargetView(rtv_.Get(), clearColor);

  D3D11_VIEWPORT vp{};
  vp.Width = static_cast<float>(clientW_);
  vp.Height = static_cast<float>(clientH_);
  vp.MaxDepth = 1.0f;
  ctx_->RSSetViewports(1, &vp);

  ID3D11RenderTargetView* rtvs[1] = {rtv_.Get()};
  ctx_->OMSetRenderTargets(1, rtvs, nullptr);
  ctx_->IASetInputLayout(nullptr);
  ctx_->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLESTRIP);
  ctx_->VSSetShader(quadVS_.Get(), nullptr, 0);
  ID3D11Buffer* cbs[1] = {quadCB_.Get()};
  ctx_->VSSetConstantBuffers(0, 1, cbs);
  ID3D11SamplerState* sams[1] = {samplerLinear_.Get()};
  ctx_->PSSetSamplers(0, 1, sams);

  auto toNdcX = [&](float px) -> float { return (px / static_cast<float>(clientW_)) * 2.0f - 1.0f; };
  auto toNdcY = [&](float py) -> float { return 1.0f - (py / static_cast<float>(clientH_)) * 2.0f; };

  const uint32_t reserve = (clientH_ > bottomReservePx_ + 1U) ? bottomReservePx_ : 0U;
  const uint32_t availH = std::max<uint32_t>(1U, clientH_ - reserve);
  AspectFitRect fit = computeAspectFitRect(static_cast<int>(clientW_), static_cast<int>(availH),
                                           static_cast<int>(streamW_), static_cast<int>(streamH_));

  if (hasFrame_ && srvY_ && srvUV_ && nv12CodedW_ > 0 && nv12CodedH_ > 0) {
    QuadConstants qc{};
    qc.posRect[0] = toNdcX(static_cast<float>(fit.x));
    qc.posRect[1] = toNdcY(static_cast<float>(fit.y));
    qc.posRect[2] = toNdcX(static_cast<float>(fit.x + fit.w));
    qc.posRect[3] = toNdcY(static_cast<float>(fit.y + fit.h));
    qc.uvRect[0] = static_cast<float>(cropX_) / static_cast<float>(nv12CodedW_);
    qc.uvRect[1] = static_cast<float>(cropY_) / static_cast<float>(nv12CodedH_);
    qc.uvRect[2] = static_cast<float>(cropX_ + visibleW_) / static_cast<float>(nv12CodedW_);
    qc.uvRect[3] = static_cast<float>(cropY_ + visibleH_) / static_cast<float>(nv12CodedH_);

    ctx_->UpdateSubresource(quadCB_.Get(), 0, nullptr, &qc, 0, 0);
    ctx_->OMSetBlendState(nullptr, nullptr, 0xFFFFFFFF);
    ctx_->PSSetShader(nv12PS_.Get(), nullptr, 0);
    ID3D11ShaderResourceView* srvs[2] = {srvY_.Get(), srvUV_.Get()};
    ctx_->PSSetShaderResources(0, 2, srvs);
    ctx_->Draw(4, 0);
  }

  if (hasBottomNav_ && bottomNavSrv_ && bottomNavW_ > 0 && bottomNavH_ > 0 && reserve > 0U && fit.w > 0) {
    const float navLeft = static_cast<float>(fit.x);
    const float navRight = static_cast<float>(fit.x + fit.w);
    const float navTop = static_cast<float>(fit.y + fit.h);
    const float navBottom = (fit.y + fit.h + static_cast<int>(reserve) >= static_cast<int>(clientH_) - 2)
        ? static_cast<float>(clientH_)
        : (navTop + static_cast<float>(reserve));
    QuadConstants nc{};
    nc.posRect[0] = toNdcX(navLeft);
    nc.posRect[1] = toNdcY(navTop);
    nc.posRect[2] = toNdcX(navRight);
    nc.posRect[3] = toNdcY(navBottom);
    nc.uvRect[0] = 0.0f;
    nc.uvRect[1] = 0.0f;
    nc.uvRect[2] = 1.0f;
    nc.uvRect[3] = 1.0f;

    ctx_->UpdateSubresource(quadCB_.Get(), 0, nullptr, &nc, 0, 0);
    ctx_->OMSetBlendState(nullptr, nullptr, 0xFFFFFFFF);
    ctx_->PSSetShader(rgbaPS_.Get(), nullptr, 0);
    ID3D11ShaderResourceView* srvs[2] = {bottomNavSrv_.Get(), nullptr};
    ctx_->PSSetShaderResources(0, 2, srvs);
    ctx_->Draw(4, 0);
  }

  if (cursorVisible_ && hasCursorShape_ && cursorSrv_ && cursorW_ > 0 && cursorH_ > 0) {
    const float sx = static_cast<float>(fit.w) / static_cast<float>(std::max<uint32_t>(1, streamW_));
    const float sy = static_cast<float>(fit.h) / static_cast<float>(std::max<uint32_t>(1, streamH_));
    const float bmpScaleX = static_cast<float>(fit.w) / static_cast<float>(std::max<uint32_t>(1, captureW_));
    const float bmpScaleY = static_cast<float>(fit.h) / static_cast<float>(std::max<uint32_t>(1, captureH_));

    const float drawX = static_cast<float>(fit.x) + static_cast<float>(cursorX_) * sx;
    const float drawY = static_cast<float>(fit.y) + static_cast<float>(cursorY_) * sy;
    const float left = drawX - static_cast<float>(cursorHotX_) * bmpScaleX;
    const float top = drawY - static_cast<float>(cursorHotY_) * bmpScaleY;
    const float right = left + static_cast<float>(cursorW_) * bmpScaleX;
    const float bottom = top + static_cast<float>(cursorH_) * bmpScaleY;

    QuadConstants cc{};
    cc.posRect[0] = toNdcX(left);
    cc.posRect[1] = toNdcY(top);
    cc.posRect[2] = toNdcX(right);
    cc.posRect[3] = toNdcY(bottom);
    cc.uvRect[0] = 0.0f;
    cc.uvRect[1] = 0.0f;
    cc.uvRect[2] = 1.0f;
    cc.uvRect[3] = 1.0f;

    ctx_->UpdateSubresource(quadCB_.Get(), 0, nullptr, &cc, 0, 0);
    ctx_->OMSetBlendState(alphaBlend_.Get(), nullptr, 0xFFFFFFFF);
    ctx_->PSSetShader(rgbaPS_.Get(), nullptr, 0);
    ID3D11ShaderResourceView* srvs[2] = {cursorSrv_.Get(), nullptr};
    ctx_->PSSetShaderResources(0, 2, srvs);
    ctx_->Draw(4, 0);
  }

  ID3D11ShaderResourceView* nullSrvs[2] = {nullptr, nullptr};
  ctx_->PSSetShaderResources(0, 2, nullSrvs);

  UINT presentFlags = allowTearing_ ? DXGI_PRESENT_ALLOW_TEARING : 0;
  HRESULT hr = swapChain_->Present(0, presentFlags);
  if (FAILED(hr) && presentFlags != 0) {
    hr = swapChain_->Present(0, 0);
  }
  return SUCCEEDED(hr);
}

}  // namespace ldq_viewer::stream
