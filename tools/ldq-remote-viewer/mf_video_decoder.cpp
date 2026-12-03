#include "mf_video_decoder.hpp"
#include "viewer_log.hpp"

#include <icodecapi.h>
#include <codecapi.h>
#include <mferror.h>

#include <algorithm>
#include <chrono>
#include <cstring>
#include <thread>

using Microsoft::WRL::ComPtr;

namespace ldq_viewer::stream {

namespace {

// Standard CLSID_CMSH264DecoderMft present on Windows 8/10/11 desktop & WoA.
const CLSID kClsidMsH264DecoderMft = {
    0x62ce7e72, 0x4c71, 0x4d20, {0xb1, 0x5d, 0x45, 0x28, 0x31, 0xa8, 0x7d, 0x9d}};

// {9C27891A-ED7A-40e1-88E8-B22727A024EE} - MF_LOW_LATENCY / CODECAPI_AVLowLatencyMode.
// Defined explicitly because MF_LOW_LATENCY is a DEFINE_GUID symbol (not a macro, so
// #ifdef MF_LOW_LATENCY silently compiles out on both MSVC and Zig/MinGW).
const GUID kMfLowLatencyGuid = {
    0x9c27891a, 0xed7a, 0x40e1, {0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}};

std::string activateFriendlyName(IMFActivate* act) {
  if (!act) return "DecoderMFT";
  wchar_t* wname = nullptr;
  UINT32 len = 0;
  if (SUCCEEDED(act->GetAllocatedString(MFT_FRIENDLY_NAME_Attribute, &wname, &len)) && wname) {
    int n = ::WideCharToMultiByte(CP_UTF8, 0, wname, -1, nullptr, 0, nullptr, nullptr);
    std::string out = (n > 1) ? std::string(static_cast<size_t>(n - 1), '\0') : std::string("DecoderMFT");
    if (n > 1) {
      ::WideCharToMultiByte(CP_UTF8, 0, wname, -1, out.data(), n, nullptr, nullptr);
    }
    ::CoTaskMemFree(wname);
    return out;
  }
  return "DecoderMFT";
}

HRESULT setCodecApiLowLatency(IMFTransform* xf) {
  if (!xf) return E_POINTER;
  ComPtr<ICodecAPI> api;
  HRESULT hrQi = xf->QueryInterface(IID_PPV_ARGS(&api));
  if (FAILED(hrQi) || !api) return FAILED(hrQi) ? hrQi : E_NOINTERFACE;
  VARIANT v{};
  ::VariantInit(&v);
  v.vt = VT_UI4;
  v.ulVal = 1;
  HRESULT hr = api->SetValue(&kMfLowLatencyGuid, &v);
  ::VariantClear(&v);
  if (FAILED(hr)) {
    ::VariantInit(&v);
    v.vt = VT_BOOL;
    v.boolVal = VARIANT_TRUE;
    hr = api->SetValue(&kMfLowLatencyGuid, &v);
    ::VariantClear(&v);
  }
  return hr;
}

void setCodecApiUi4(IMFTransform* xf, const GUID& key, ULONG val) {
  if (!xf) return;
  ComPtr<ICodecAPI> api;
  if (FAILED(xf->QueryInterface(IID_PPV_ARGS(&api))) || !api) return;
  VARIANT v{};
  ::VariantInit(&v);
  v.vt = VT_UI4;
  v.ulVal = val;
  api->SetValue(&key, &v);
  ::VariantClear(&v);
}

}  // namespace

MfVideoDecoder::~MfVideoDecoder() {
  shutdown();
}

bool MfVideoDecoder::isHevcSupported() {
  HRESULT hrInit = ::MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET);
  MFT_REGISTER_TYPE_INFO inInfo{MFMediaType_Video, MFVideoFormat_HEVC};
  MFT_REGISTER_TYPE_INFO outInfo{MFMediaType_Video, MFVideoFormat_NV12};
  IMFActivate** acts = nullptr;
  UINT32 count = 0;
  HRESULT hr = ::MFTEnumEx(
      MFT_CATEGORY_VIDEO_DECODER,
      MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER,
      &inInfo,
      &outInfo,
      &acts,
      &count);
  bool found = false;
  if (SUCCEEDED(hr) && acts) {
    for (UINT32 i = 0; i < count; ++i) {
      if (!found) {
        ComPtr<IMFTransform> testXf;
        if (SUCCEEDED(acts[i]->ActivateObject(IID_PPV_ARGS(&testXf))) && testXf) {
          found = true;
          testXf.Reset();
          acts[i]->ShutdownObject();
        }
      }
      acts[i]->Release();
    }
    ::CoTaskMemFree(acts);
  }
  if (SUCCEEDED(hrInit)) {
    ::MFShutdown();
  }
  return found;
}

bool MfVideoDecoder::isHevcHardwareSupported(
    ID3D11Device* d3dDevice,
    IMFDXGIDeviceManager* dxgiManager,
    bool isSoftwareAdapter) {
  if (isSoftwareAdapter || !d3dDevice || !dxgiManager) {
    return false;
  }
  HRESULT hrInit = ::MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET);
  MFT_REGISTER_TYPE_INFO inInfo{MFMediaType_Video, MFVideoFormat_HEVC};
  MFT_REGISTER_TYPE_INFO outInfo{MFMediaType_Video, MFVideoFormat_NV12};
  IMFActivate** acts = nullptr;
  UINT32 count = 0;
  HRESULT hr = ::MFTEnumEx(
      MFT_CATEGORY_VIDEO_DECODER,
      MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER,
      &inInfo,
      &outInfo,
      &acts,
      &count);
  bool found = false;
  if (SUCCEEDED(hr) && acts) {
    for (UINT32 i = 0; i < count; ++i) {
      if (!found) {
        ComPtr<IMFTransform> testXf;
        if (SUCCEEDED(acts[i]->ActivateObject(IID_PPV_ARGS(&testXf))) && testXf) {
          ComPtr<IMFAttributes> attrs;
          testXf->GetAttributes(&attrs);
          UINT32 asyncVal = 0;
          bool asyncOk = true;
          if (attrs && SUCCEEDED(attrs->GetUINT32(MF_TRANSFORM_ASYNC, &asyncVal)) && asyncVal != 0) {
            asyncOk = SUCCEEDED(attrs->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, TRUE));
          }
          UINT32 d3dAware = 0;
          if (attrs) {
            attrs->GetUINT32(MF_SA_D3D11_AWARE, &d3dAware);
          }
          if (asyncOk && d3dAware != 0) {
            if (SUCCEEDED(testXf->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER,
                                                 reinterpret_cast<ULONG_PTR>(dxgiManager)))) {
              found = true;
            }
          }
          testXf.Reset();
          acts[i]->ShutdownObject();
        }
      }
      acts[i]->Release();
    }
    ::CoTaskMemFree(acts);
  }
  if (SUCCEEDED(hrInit)) {
    ::MFShutdown();
  }
  return found;
}

void MfVideoDecoder::shutdown() {
  std::lock_guard<std::mutex> lk(mu_);
  if (transform_) {
    transform_->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
    transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
  }
  for (size_t s = 0; s < kReusableOutSlots; ++s) {
    reusableOutBufs_[s].Reset();
    reusableOutSamples_[s].Reset();
    reusableOutBufCap_[s] = 0;
  }
  eventGen_.Reset();
  transform_.Reset();
  initialized_ = false;
  isAsync_ = false;
  usesD3D11_ = false;
  needInputCredits_ = 0;
  lowLatencyAttrHr_ = E_NOTIMPL;
  lowLatencyApiHr_ = E_NOTIMPL;
  if (mfStarted_) {
    ::MFShutdown();
    mfStarted_ = false;
  }
}

bool MfVideoDecoder::init(
    ID3D11Device* d3dDevice,
    IMFDXGIDeviceManager* dxgiManager,
    uint32_t width,
    uint32_t height,
    bool isHevc) {
  shutdown();
  std::lock_guard<std::mutex> lk(mu_);

  HRESULT hr = ::MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET);
  if (FAILED(hr)) {
    logViewer("MFStartup failed: 0x%08lX", static_cast<unsigned long>(hr));
    return false;
  }
  mfStarted_ = true;

  width_ = std::max<uint32_t>(16, width);
  height_ = std::max<uint32_t>(16, height);
  codedWidth_ = width_;
  codedHeight_ = height_;
  cropX_ = 0;
  cropY_ = 0;
  visibleWidth_ = width_;
  visibleHeight_ = height_;
  cpuDefaultStride_ = static_cast<int32_t>(width_);
  isHevc_ = isHevc;

  const GUID subType = isHevc ? MFVideoFormat_HEVC : MFVideoFormat_H264;
  MFT_REGISTER_TYPE_INFO inInfo{MFMediaType_Video, subType};
  MFT_REGISTER_TYPE_INFO outInfo{MFMediaType_Video, MFVideoFormat_NV12};

  struct Pass {
    DWORD flags;
    bool tryHw;
    bool tryD3D;
  };
  std::vector<Pass> passes;
  if (dxgiManager && d3dDevice) {
    passes.push_back({MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER, true, true});
    passes.push_back({MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER, false, true});
  }
  passes.push_back({MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER, false, false});

  bool ok = false;
  for (const auto& pass : passes) {
    if (ok) break;
    IMFActivate** acts = nullptr;
    UINT32 count = 0;
    HRESULT ehr = ::MFTEnumEx(MFT_CATEGORY_VIDEO_DECODER, pass.flags, &inInfo, &outInfo, &acts, &count);
    if (FAILED(ehr) || !acts || count == 0) {
      if (acts) ::CoTaskMemFree(acts);
      continue;
    }
    for (UINT32 i = 0; i < count; ++i) {
      if (!ok) {
        ok = tryActivateCandidate(acts[i], dxgiManager, pass.tryHw, pass.tryD3D);
        if (!ok) {
          acts[i]->ShutdownObject();
        }
      }
      acts[i]->Release();
    }
    ::CoTaskMemFree(acts);
  }

  // Fallback directly to inbox CMSH264DecoderMft if enumeration yielded nothing usable.
  if (!ok && !isHevc) {
    ComPtr<IMFTransform> inbox;
    if (SUCCEEDED(::CoCreateInstance(kClsidMsH264DecoderMft, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&inbox))) && inbox) {
      if (dxgiManager) {
        ok = activateTransform(inbox, "CMSH264DecoderMft", dxgiManager, true, true);
        if (!ok) {
          inbox.Reset();
          if (SUCCEEDED(::CoCreateInstance(kClsidMsH264DecoderMft, nullptr, CLSCTX_INPROC_SERVER, IID_PPV_ARGS(&inbox))) && inbox) {
            ok = activateTransform(inbox, "CMSH264DecoderMft", nullptr, false, false);
          }
        }
      } else {
        ok = activateTransform(inbox, "CMSH264DecoderMft", nullptr, false, false);
      }
    }
  }

  if (!ok) {
    logViewer("MfVideoDecoder: failed to init decoder codec=%s %ux%u", isHevc ? "HEVC" : "H264", width_, height_);
    return false;
  }

  initialized_ = true;
  logViewer("MfVideoDecoder ready: %s d3d11=%d async=%d %ux%u llAttr=0x%lX llApi=0x%lX",
            codecName_.c_str(), usesD3D11_ ? 1 : 0, isAsync_ ? 1 : 0, width_, height_,
            static_cast<unsigned long>(lowLatencyAttrHr_),
            static_cast<unsigned long>(lowLatencyApiHr_));
  return true;
}

bool MfVideoDecoder::tryActivateCandidate(
    IMFActivate* activate,
    IMFDXGIDeviceManager* dxgiManager,
    bool tryHardware,
    bool tryD3D11) {
  std::string name = activateFriendlyName(activate);
  ComPtr<IMFTransform> xf;
  if (FAILED(activate->ActivateObject(IID_PPV_ARGS(&xf))) || !xf) {
    return false;
  }
  return activateTransform(std::move(xf), name, dxgiManager, tryHardware, tryD3D11);
}

bool MfVideoDecoder::activateTransform(
    ComPtr<IMFTransform> xf,
    const std::string& friendlyName,
    IMFDXGIDeviceManager* dxgiManager,
    bool tryHardware,
    bool tryD3D11) {
  lowLatencyAttrHr_ = E_NOTIMPL;
  lowLatencyApiHr_ = E_NOTIMPL;

  ComPtr<IMFAttributes> attrs;
  xf->GetAttributes(&attrs);

  bool isAsync = false;
  UINT32 asyncVal = 0;
  if (attrs && SUCCEEDED(attrs->GetUINT32(MF_TRANSFORM_ASYNC, &asyncVal)) && asyncVal != 0) {
    isAsync = true;
    if (FAILED(attrs->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, TRUE))) {
      return false;
    }
  }

  lowLatencyAttrHr_ = E_POINTER;
  if (attrs) {
    lowLatencyAttrHr_ = attrs->SetUINT32(kMfLowLatencyGuid, TRUE);
  }

  UINT32 d3dAware = 0;
  if (attrs) {
    attrs->GetUINT32(MF_SA_D3D11_AWARE, &d3dAware);
  }
  if (tryD3D11 && (d3dAware == 0 || !dxgiManager)) {
    return false;
  }

  transform_ = xf;
  isAsync_ = isAsync;
  usesD3D11_ = false;
  needInputCredits_ = 0;

  if (tryD3D11) {
    HRESULT d3dHr = transform_->ProcessMessage(
        MFT_MESSAGE_SET_D3D_MANAGER,
        reinterpret_cast<ULONG_PTR>(dxgiManager));
    if (FAILED(d3dHr)) {
      transform_.Reset();
      return false;
    }
    usesD3D11_ = true;
  }

  if (isAsync_) {
    if (FAILED(transform_.As(&eventGen_)) || !eventGen_) {
      transform_.Reset();
      return false;
    }
  }

  lowLatencyApiHr_ = setCodecApiLowLatency(transform_.Get());
  if (!isHevc_) {
    setCodecApiUi4(transform_.Get(), CODECAPI_AVDecVideoAcceleration_H264, tryHardware ? 1 : 0);
  }

  if (!configureMediaTypes()) {
    eventGen_.Reset();
    transform_.Reset();
    return false;
  }

  lowLatencyApiHr_ = setCodecApiLowLatency(transform_.Get());

  MFT_OUTPUT_STREAM_INFO osi{};
  if (SUCCEEDED(transform_->GetOutputStreamInfo(0, &osi))) {
    outStreamFlags_ = osi.dwFlags;
    outMinSize_ = std::max<DWORD>(osi.cbSize, width_ * height_ * 3 / 2);
  } else {
    outStreamFlags_ = 0;
    outMinSize_ = width_ * height_ * 3 / 2;
  }

  if (FAILED(transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0)) ||
      FAILED(transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0))) {
    eventGen_.Reset();
    transform_.Reset();
    return false;
  }

  codecName_ = friendlyName + (isHevc_ ? (usesD3D11_ ? " [HEVC-DXVA]" : " [HEVC-CPU]")
                                       : (usesD3D11_ ? " [H264-DXVA]" : " [H264-CPU]"));
  return true;
}

bool MfVideoDecoder::configureMediaTypes() {
  ComPtr<IMFMediaType> inType;
  if (FAILED(::MFCreateMediaType(&inType)) || !inType) return false;
  inType->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
  inType->SetGUID(MF_MT_SUBTYPE, isHevc_ ? MFVideoFormat_HEVC : MFVideoFormat_H264);
  ::MFSetAttributeSize(inType.Get(), MF_MT_FRAME_SIZE, width_, height_);
  ::MFSetAttributeRatio(inType.Get(), MF_MT_FRAME_RATE, 60, 1);
  ::MFSetAttributeRatio(inType.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
  inType->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
  inType->SetUINT32(kMfLowLatencyGuid, TRUE);

  if (FAILED(transform_->SetInputType(0, inType.Get(), 0))) {
    return false;
  }
  return selectNv12OutputType();
}

bool MfVideoDecoder::selectNv12OutputType() {
  for (DWORD idx = 0;; ++idx) {
    ComPtr<IMFMediaType> avail;
    HRESULT hr = transform_->GetOutputAvailableType(0, idx, &avail);
    if (hr == MF_E_NO_MORE_TYPES || FAILED(hr)) break;
    GUID sub{};
    if (SUCCEEDED(avail->GetGUID(MF_MT_SUBTYPE, &sub)) && sub == MFVideoFormat_NV12) {
      if (SUCCEEDED(transform_->SetOutputType(0, avail.Get(), 0))) {
        refreshOutputGeometry();
        return true;
      }
    }
  }
  return false;
}

void MfVideoDecoder::refreshOutputGeometry() {
  codedWidth_ = width_;
  codedHeight_ = height_;
  cropX_ = 0;
  cropY_ = 0;
  visibleWidth_ = width_;
  visibleHeight_ = height_;
  cpuDefaultStride_ = static_cast<int32_t>(width_);

  ComPtr<IMFMediaType> curOut;
  if (FAILED(transform_->GetOutputCurrentType(0, &curOut)) || !curOut) return;

  UINT32 fw = 0, fh = 0;
  if (SUCCEEDED(::MFGetAttributeSize(curOut.Get(), MF_MT_FRAME_SIZE, &fw, &fh)) && fw > 0 && fh > 0) {
    codedWidth_ = fw;
    codedHeight_ = fh;
    visibleWidth_ = fw;
    visibleHeight_ = fh;
    cpuDefaultStride_ = static_cast<int32_t>(fw);
  }

  UINT32 strideU = 0;
  if (SUCCEEDED(curOut->GetUINT32(MF_MT_DEFAULT_STRIDE, &strideU)) && strideU > 0) {
    cpuDefaultStride_ = static_cast<int32_t>(strideU);
  }

  MFVideoArea area{};
  UINT32 cbArea = 0;
  if (SUCCEEDED(curOut->GetBlob(MF_MT_MINIMUM_DISPLAY_APERTURE, reinterpret_cast<UINT8*>(&area), sizeof(area), &cbArea)) &&
      cbArea >= sizeof(MFVideoArea) && area.Area.cx > 0 && area.Area.cy > 0) {
    cropX_ = static_cast<uint32_t>(std::max<LONG>(0, area.OffsetX.value));
    cropY_ = static_cast<uint32_t>(std::max<LONG>(0, area.OffsetY.value));
    visibleWidth_ = static_cast<uint32_t>(area.Area.cx);
    visibleHeight_ = static_cast<uint32_t>(area.Area.cy);
  } else {
    visibleWidth_ = std::min(codedWidth_, width_);
    visibleHeight_ = std::min(codedHeight_, height_);
  }

  MFT_OUTPUT_STREAM_INFO osi{};
  if (SUCCEEDED(transform_->GetOutputStreamInfo(0, &osi))) {
    outStreamFlags_ = osi.dwFlags;
    outMinSize_ = std::max<DWORD>(osi.cbSize, codedWidth_ * codedHeight_ * 3 / 2);
  }
}

bool MfVideoDecoder::extractSampleToFrame(IMFSample* sample, DecodedVideoFrame& out) {
  if (!sample) return false;

  LONGLONG st = 0;
  if (SUCCEEDED(sample->GetSampleTime(&st)) && st >= 0) {
    out.ptsUs = static_cast<uint64_t>(st / 10);
  }

  DWORD bufCount = 0;
  ComPtr<IMFMediaBuffer> buf;
  if (SUCCEEDED(sample->GetBufferCount(&bufCount)) && bufCount > 1) {
    if (FAILED(sample->ConvertToContiguousBuffer(&buf)) || !buf) {
      return false;
    }
  } else {
    if (FAILED(sample->GetBufferByIndex(0, &buf)) || !buf) {
      return false;
    }
  }

  out.cropX = cropX_;
  out.cropY = cropY_;
  out.visibleWidth = visibleWidth_;
  out.visibleHeight = visibleHeight_;
  out.codedWidth = codedWidth_;
  out.codedHeight = codedHeight_;

  ComPtr<IMFDXGIBuffer> dxgiBuf;
  if (SUCCEEDED(buf.As(&dxgiBuf)) && dxgiBuf) {
    ComPtr<ID3D11Texture2D> tex;
    UINT subIdx = 0;
    if (SUCCEEDED(dxgiBuf->GetResource(IID_PPV_ARGS(&tex))) && tex &&
        SUCCEEDED(dxgiBuf->GetSubresourceIndex(&subIdx))) {
      D3D11_TEXTURE2D_DESC td{};
      tex->GetDesc(&td);
      out.gpuTex = std::move(tex);
      out.subresourceIndex = subIdx;
      out.codedWidth = td.Width;
      out.codedHeight = td.Height;
      if (out.visibleWidth == 0 || out.visibleWidth > td.Width) out.visibleWidth = td.Width;
      if (out.visibleHeight == 0 || out.visibleHeight > td.Height) out.visibleHeight = td.Height;
      return true;
    }
  }

  out.cpuSample = sample;
  out.cpuBuf = std::move(buf);
  out.cpuDefaultStride = cpuDefaultStride_;
  return true;
}

bool MfVideoDecoder::drainOneOutput(std::vector<DecodedVideoFrame>& outFrames, size_t* outDecodedCount) {
  for (;;) {
    MFT_OUTPUT_DATA_BUFFER odb{};
    ComPtr<IMFSample> allocSample;
    const bool providerAllocates =
        (outStreamFlags_ & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) != 0;
    if (!providerAllocates) {
      const DWORD needCap = std::max<DWORD>(outMinSize_, 4096);
      int chosenSlot = -1;
      for (size_t s = 0; s < kReusableOutSlots; ++s) {
        bool inUse = false;
        for (const auto& f : outFrames) {
          if (f.cpuSample.Get() == reusableOutSamples_[s].Get() && reusableOutSamples_[s] != nullptr) {
            inUse = true;
            break;
          }
        }
        if (!inUse) {
          chosenSlot = static_cast<int>(s);
          break;
        }
      }
      if (chosenSlot >= 0) {
        if (!reusableOutSamples_[chosenSlot] || !reusableOutBufs_[chosenSlot] ||
            reusableOutBufCap_[chosenSlot] < needCap) {
          reusableOutSamples_[chosenSlot].Reset();
          reusableOutBufs_[chosenSlot].Reset();
          reusableOutBufCap_[chosenSlot] = 0;
          if (FAILED(::MFCreateSample(&reusableOutSamples_[chosenSlot])) || !reusableOutSamples_[chosenSlot]) {
            return false;
          }
          if (FAILED(::MFCreateMemoryBuffer(needCap, &reusableOutBufs_[chosenSlot])) ||
              !reusableOutBufs_[chosenSlot]) {
            reusableOutSamples_[chosenSlot].Reset();
            return false;
          }
          reusableOutSamples_[chosenSlot]->AddBuffer(reusableOutBufs_[chosenSlot].Get());
          reusableOutBufCap_[chosenSlot] = needCap;
        } else {
          reusableOutBufs_[chosenSlot]->SetCurrentLength(0);
        }
        allocSample = reusableOutSamples_[chosenSlot];
        odb.pSample = allocSample.Get();
      } else {
        if (FAILED(::MFCreateSample(&allocSample)) || !allocSample) return false;
        ComPtr<IMFMediaBuffer> outBuf;
        if (FAILED(::MFCreateMemoryBuffer(needCap, &outBuf)) || !outBuf) return false;
        allocSample->AddBuffer(outBuf.Get());
        odb.pSample = allocSample.Get();
      }
    }

    DWORD status = 0;
    HRESULT hr = transform_->ProcessOutput(0, 1, &odb, &status);
    if (odb.pEvents) odb.pEvents->Release();

    if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) {
      return false;
    }
    if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
      if (odb.pSample && odb.pSample != allocSample.Get()) {
        odb.pSample->Release();
      }
      selectNv12OutputType();
      continue;
    }
    if (FAILED(hr) || !odb.pSample) {
      if (odb.pSample && odb.pSample != allocSample.Get()) {
        odb.pSample->Release();
      }
      return false;
    }

    ComPtr<IMFSample> sampleGuard;
    if (odb.pSample == allocSample.Get()) {
      sampleGuard = allocSample;
    } else {
      sampleGuard.Attach(odb.pSample);
    }

    DecodedVideoFrame frame;
    if (extractSampleToFrame(sampleGuard.Get(), frame)) {
      outFrames.push_back(std::move(frame));
      if (outDecodedCount) {
        ++(*outDecodedCount);
      }
      return true;
    }
    return false;
  }
}

bool MfVideoDecoder::pumpAsyncEvents(
    std::vector<DecodedVideoFrame>& outFrames,
    size_t* outDecodedCount,
    bool waitForNeedInput,
    int waitOutputMs) {
  if (!eventGen_) return false;
  auto pumpNonBlocking = [&]() {
    bool gotOut = false;
    for (;;) {
      ComPtr<IMFMediaEvent> ev;
      HRESULT hr = eventGen_->GetEvent(MF_EVENT_FLAG_NO_WAIT, &ev);
      if (FAILED(hr) || !ev) break;
      MediaEventType met = MEUnknown;
      ev->GetType(&met);
      if (met == METransformNeedInput) {
        ++needInputCredits_;
      } else if (met == METransformHaveOutput) {
        if (drainOneOutput(outFrames, outDecodedCount)) gotOut = true;
      }
    }
    return gotOut;
  };

  pumpNonBlocking();
  if (waitForNeedInput) {
    auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(50);
    while (needInputCredits_ <= 0 && std::chrono::steady_clock::now() < deadline) {
      ComPtr<IMFMediaEvent> ev;
      HRESULT hr = eventGen_->GetEvent(MF_EVENT_FLAG_NO_WAIT, &ev);
      if (hr == MF_E_NO_EVENTS_AVAILABLE) {
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
        continue;
      }
      if (FAILED(hr) || !ev) break;
      MediaEventType met = MEUnknown;
      ev->GetType(&met);
      if (met == METransformNeedInput) {
        ++needInputCredits_;
      } else if (met == METransformHaveOutput) {
        drainOneOutput(outFrames, outDecodedCount);
      }
    }
    return needInputCredits_ > 0;
  }

  if (waitOutputMs > 0) {
    auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(waitOutputMs);
    while (outFrames.empty() && std::chrono::steady_clock::now() < deadline) {
      if (pumpNonBlocking()) break;
      std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
  }
  return true;
}

bool MfVideoDecoder::decodeFrame(
    const uint8_t* bitstream,
    size_t len,
    uint64_t ptsUs,
    bool isIdr,
    std::vector<DecodedVideoFrame>& outFrames,
    size_t* outDecodedCount) {
  outFrames.clear();
  if (outDecodedCount) {
    *outDecodedCount = 0;
  }
  std::lock_guard<std::mutex> lk(mu_);
  if (!initialized_ || !transform_ || !bitstream || len == 0) {
    return false;
  }

  ComPtr<IMFSample> inSample;
  if (FAILED(::MFCreateSample(&inSample)) || !inSample) return false;
  ComPtr<IMFMediaBuffer> inBuf;
  if (FAILED(::MFCreateMemoryBuffer(static_cast<DWORD>(len), &inBuf)) || !inBuf) return false;
  BYTE* dst = nullptr;
  if (FAILED(inBuf->Lock(&dst, nullptr, nullptr)) || !dst) return false;
  std::memcpy(dst, bitstream, len);
  inBuf->Unlock();
  inBuf->SetCurrentLength(static_cast<DWORD>(len));
  inSample->AddBuffer(inBuf.Get());
  inSample->SetSampleTime(static_cast<LONGLONG>(ptsUs) * 10LL);
  inSample->SetSampleDuration(166667LL);
  if (isIdr) {
    inSample->SetUINT32(MFSampleExtension_CleanPoint, 1);
  }

  if (isAsync_) {
    if (!pumpAsyncEvents(outFrames, outDecodedCount, true, 0)) {
      return false;
    }
    --needInputCredits_;
    HRESULT hr = transform_->ProcessInput(0, inSample.Get(), 0);
    if (FAILED(hr)) {
      logViewer("MfVideoDecoder async ProcessInput failed: 0x%08lX", static_cast<unsigned long>(hr));
      return false;
    }
    pumpAsyncEvents(outFrames, outDecodedCount, false, 6);
    return true;
  }

  HRESULT hr = transform_->ProcessInput(0, inSample.Get(), 0);
  if (hr == MF_E_NOTACCEPTING) {
    while (drainOneOutput(outFrames, outDecodedCount)) {}
    hr = transform_->ProcessInput(0, inSample.Get(), 0);
  }
  if (FAILED(hr)) {
    logViewer("MfVideoDecoder sync ProcessInput failed: 0x%08lX", static_cast<unsigned long>(hr));
    return false;
  }
  while (drainOneOutput(outFrames, outDecodedCount)) {}
  return true;
}

}  // namespace ldq_viewer::stream
