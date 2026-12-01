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

}  // namespace

StreamRenderer::~StreamRenderer() {
  shutdown();
}

bool StreamRenderer::initialize(HWND hwnd, uint32_t clientW, uint32_t clientH) {
  shutdown();
  std::lock_guard<std::mutex> lk(mu_);
  hwnd_ = hwnd;
  clientW_ = std::max<uint32_t>(1, clientW);
  clientH_ = std::max<uint32_t>(1, clientH);
  if (!createDeviceAndSwapChain(hwnd_, clientW_, clientH_)) {
    return false;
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

bool StreamRenderer::createDeviceAndSwapChain(HWND hwnd, uint32_t w, uint32_t h) {
  const UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT;
  const D3D_FEATURE_LEVEL levels[] = {
      D3D_FEATURE_LEVEL_11_1,
      D3D_FEATURE_LEVEL_11_0,
      D3D_FEATURE_LEVEL_10_1,
      D3D_FEATURE_LEVEL_10_0,
  };
  D3D_FEATURE_LEVEL actualLevel = D3D_FEATURE_LEVEL_11_0;
  HRESULT hr = ::D3D11CreateDevice(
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
  if (FAILED(hr) || !device_) {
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

  ComPtr<ID3D10Multithread> mt;
  if (SUCCEEDED(device_.As(&mt)) && mt) {
    mt->SetMultithreadProtected(TRUE);
  }

  if (SUCCEEDED(::MFCreateDXGIDeviceManager(&resetToken_, &dxgiMgr_)) && dxgiMgr_) {
    dxgiMgr_->ResetDevice(device_.Get(), resetToken_);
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
  scd.Scaling = DXGI_SCALING_STRETCH;
  scd.AlphaMode = DXGI_ALPHA_MODE_IGNORE;
  scd.Flags = allowTearing_ ? DXGI_SWAP_CHAIN_FLAG_ALLOW_TEARING : 0;

  hr = factory2->CreateSwapChainForHwnd(device_.Get(), hwnd, &scd, nullptr, nullptr, &swapChain_);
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

void StreamRenderer::resizeSwapChain(uint32_t clientW, uint32_t clientH) {
  std::lock_guard<std::mutex> lk(mu_);
  clientW_ = std::max<uint32_t>(1, clientW);
  clientH_ = std::max<uint32_t>(1, clientH);
  if (!swapChain_) return;
  if (ctx_) {
    ctx_->OMSetRenderTargets(0, nullptr, nullptr);
  }
  rtv_.Reset();
  UINT flags = allowTearing_ ? DXGI_SWAP_CHAIN_FLAG_ALLOW_TEARING : 0;
  HRESULT hr = swapChain_->ResizeBuffers(0, clientW_, clientH_, DXGI_FORMAT_UNKNOWN, flags);
  if (FAILED(hr)) {
    swapChain_->ResizeBuffers(0, clientW_, clientH_, DXGI_FORMAT_UNKNOWN, 0);
  }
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

  if (!frame.cpuNv12.empty()) {
    uint32_t cw = std::max<uint32_t>(2, frame.codedWidth & ~1U);
    uint32_t ch = std::max<uint32_t>(2, frame.codedHeight & ~1U);
    if (!ensureNv12Textures(cw, ch, true)) return false;

    D3D11_MAPPED_SUBRESOURCE mapped{};
    if (FAILED(ctx_->Map(nv12CpuStaging_.Get(), 0, D3D11_MAP_WRITE, 0, &mapped))) {
      return false;
    }
    const size_t uvRows = ch / 2;
    const size_t srcRows = ch + uvRows;
    const size_t copyBytes = std::min<size_t>(cw, frame.cpuStride);
    uint8_t* dstBase = static_cast<uint8_t*>(mapped.pData);
    for (size_t r = 0; r < srcRows; ++r) {
      size_t srcOff = r * frame.cpuStride;
      if (srcOff + copyBytes > frame.cpuNv12.size()) break;
      std::memcpy(dstBase + r * mapped.RowPitch, frame.cpuNv12.data() + srcOff, copyBytes);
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
    cursorSrv_.Reset();
    cursorTex_.Reset();
    cursorW_ = 0;
    cursorH_ = 0;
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

AspectFitRect StreamRenderer::currentFitRect() const {
  std::lock_guard<std::mutex> lk(mu_);
  return computeAspectFitRect(static_cast<int>(clientW_), static_cast<int>(clientH_),
                              static_cast<int>(streamW_), static_cast<int>(streamH_));
}

bool StreamRenderer::presentFrame(
    const DecodedVideoFrame& frame,
    uint32_t streamW,
    uint32_t streamH,
    uint32_t captureW,
    uint32_t captureH) {
  std::lock_guard<std::mutex> lk(mu_);
  if (!device_ || !ctx_ || !swapChain_ || !rtv_) return false;
  if (streamW > 0 && streamH > 0) {
    streamW_ = streamW;
    streamH_ = streamH;
  }
  if (captureW > 0 && captureH > 0) {
    captureW_ = captureW;
    captureH_ = captureH;
  }
  if (!uploadFrameToNv12(frame)) return false;
  hasFrame_ = true;
  return drawSceneLocked();
}

bool StreamRenderer::presentCursorOrRepaint() {
  std::lock_guard<std::mutex> lk(mu_);
  if (!device_ || !ctx_ || !swapChain_ || !rtv_) return false;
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

  AspectFitRect fit = computeAspectFitRect(static_cast<int>(clientW_), static_cast<int>(clientH_),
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
