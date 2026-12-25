#include "mf_encoder.hpp"
#include "dxgi_capture.hpp"

#include <comdef.h>
#include <dxgi1_2.h>
#include <mferror.h>
#include <propvarutil.h>

#include <algorithm>
#include <cctype>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <thread>

#pragma comment(lib, "mfplat.lib")
#pragma comment(lib, "mfuuid.lib")
#pragma comment(lib, "mf.lib")
#pragma comment(lib, "ole32.lib")

using Microsoft::WRL::ComPtr;

namespace ldq {

namespace {

// {9C27891A-ED7A-40e1-88E8-B22727A024EE} - MF_LOW_LATENCY / CODECAPI_AVLowLatencyMode.
// Defined explicitly because MF_LOW_LATENCY is a DEFINE_GUID symbol (not a macro, so
// #ifdef MF_LOW_LATENCY silently compiles out on both MSVC and Zig/MinGW).
const GUID kMfLowLatencyGuid = {
    0x9c27891a, 0xed7a, 0x40e1, {0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}};

// MFT_ENUM_HARDWARE_VENDOR_ID_Attribute from Windows SDK mftransform.h
const GUID kMftHardwareVendorIdAttr = {
    0x3aecb0cc, 0x035b, 0x4bcc, {0x81, 0x85, 0x2b, 0x8d, 0x55, 0x1e, 0xf3, 0xaf}};

std::string to_lower_ascii(std::string s) {
  for (char& ch : s) {
    if (ch >= 'A' && ch <= 'Z') {
      ch = static_cast<char>(ch - 'A' + 'a');
    }
  }
  return s;
}

std::string trim_ascii(std::string s) {
  size_t b = 0;
  while (b < s.size() && std::isspace(static_cast<unsigned char>(s[b]))) ++b;
  size_t e = s.size();
  while (e > b && std::isspace(static_cast<unsigned char>(s[e - 1]))) --e;
  return s.substr(b, e - b);
}

bool contains_any(const std::string& haystack, const char* const* needles, size_t count) {
  for (size_t i = 0; i < count; ++i) {
    if (haystack.find(needles[i]) != std::string::npos) {
      return true;
    }
  }
  return false;
}

std::string wide_to_utf8(const wchar_t* ws) {
  if (!ws || !ws[0]) return {};
  int n = ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, nullptr, 0, nullptr, nullptr);
  if (n <= 1) return {};
  std::string s(static_cast<size_t>(n - 1), '\0');
  ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, s.data(), n, nullptr, nullptr);
  return s;
}

std::string escape_json_string(const std::string& s) {
  std::string out;
  out.reserve(s.size() + 8);
  for (unsigned char c : s) {
    switch (c) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\b': out += "\\b"; break;
      case '\f': out += "\\f"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default:
        if (c < 0x20) {
          char buf[8]{};
          std::snprintf(buf, sizeof(buf), "\\u%04x", static_cast<unsigned>(c));
          out += buf;
        } else {
          out.push_back(static_cast<char>(c));
        }
        break;
    }
  }
  return out;
}

std::string get_activate_vendor_id(IMFActivate* act) {
  if (!act) return {};
  wchar_t* vendor = nullptr;
  UINT32 len = 0;
  if (SUCCEEDED(act->GetAllocatedString(kMftHardwareVendorIdAttr, &vendor, &len)) && vendor) {
    std::string out = wide_to_utf8(vendor);
    ::CoTaskMemFree(vendor);
    return out;
  }
  return {};
}

struct DxgiHwAdapterEntry {
  std::string vendor;
  std::string name;
};

std::vector<DxgiHwAdapterEntry> enum_dxgi_hardware_adapters() {
  std::vector<DxgiHwAdapterEntry> out;
  ComPtr<IDXGIFactory1> factory;
  if (FAILED(::CreateDXGIFactory1(IID_PPV_ARGS(&factory))) || !factory) {
    return out;
  }
  for (UINT i = 0;; ++i) {
    ComPtr<IDXGIAdapter1> adapter;
    if (FAILED(factory->EnumAdapters1(i, &adapter)) || !adapter) {
      break;
    }
    DXGI_ADAPTER_DESC1 desc{};
    if (FAILED(adapter->GetDesc1(&desc))) {
      continue;
    }
    if ((desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0) {
      continue;
    }
    std::string name = trim_ascii(wide_to_utf8(desc.Description));
    if (name.empty()) {
      name = "GPU Adapter";
    }
    std::string vendor = classify_dxgi_adapter_vendor(desc.VendorId, name);
    bool dup = false;
    for (const auto& existing : out) {
      if (existing.vendor == vendor) {
        dup = true;
        break;
      }
    }
    if (!dup) {
      out.push_back({vendor, name});
    }
  }
  return out;
}

std::string query_d3d11_device_vendor(ID3D11Device* dev) {
  if (!dev) return {};
  ComPtr<IDXGIDevice> dxgi_dev;
  if (FAILED(dev->QueryInterface(IID_PPV_ARGS(&dxgi_dev))) || !dxgi_dev) {
    return {};
  }
  ComPtr<IDXGIAdapter> adapter;
  if (FAILED(dxgi_dev->GetAdapter(&adapter)) || !adapter) {
    return {};
  }
  DXGI_ADAPTER_DESC desc{};
  if (FAILED(adapter->GetDesc(&desc))) {
    return {};
  }
  return classify_dxgi_adapter_vendor(desc.VendorId, wide_to_utf8(desc.Description));
}

bool create_dedicated_d3d11_device_for_vendor(
    const std::string& target_vendor,
    ComPtr<ID3D11Device>& out_dev,
    ComPtr<ID3D11DeviceContext>& out_ctx,
    ComPtr<IMFDXGIDeviceManager>& out_mgr,
    UINT& out_reset_token) {
  out_dev.Reset();
  out_ctx.Reset();
  out_mgr.Reset();
  out_reset_token = 0;
  if (target_vendor.empty()) return false;

  ComPtr<IDXGIFactory1> factory;
  if (FAILED(::CreateDXGIFactory1(IID_PPV_ARGS(&factory))) || !factory) {
    return false;
  }
  for (UINT i = 0;; ++i) {
    ComPtr<IDXGIAdapter1> adapter;
    if (FAILED(factory->EnumAdapters1(i, &adapter)) || !adapter) {
      break;
    }
    DXGI_ADAPTER_DESC1 desc{};
    if (FAILED(adapter->GetDesc1(&desc))) {
      continue;
    }
    if ((desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0) {
      continue;
    }
    const std::string vendor = classify_dxgi_adapter_vendor(desc.VendorId, wide_to_utf8(desc.Description));
    if (vendor != target_vendor) {
      continue;
    }

    D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
    D3D_FEATURE_LEVEL chosen{};
    ComPtr<ID3D11Device> dev;
    ComPtr<ID3D11DeviceContext> ctx;
    UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT;
    HRESULT hr = ::D3D11CreateDevice(
        adapter.Get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr, flags,
        levels, static_cast<UINT>(sizeof(levels) / sizeof(levels[0])),
        D3D11_SDK_VERSION, &dev, &chosen, &ctx);
    if (FAILED(hr)) {
      flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT;
      hr = ::D3D11CreateDevice(
          adapter.Get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr, flags,
          levels, static_cast<UINT>(sizeof(levels) / sizeof(levels[0])),
          D3D11_SDK_VERSION, &dev, &chosen, &ctx);
    }
    if (FAILED(hr) || !dev || !ctx) {
      continue;
    }
    ComPtr<ID3D10Multithread> mt;
    if (SUCCEEDED(dev.As(&mt)) && mt) {
      mt->SetMultithreadProtected(TRUE);
    }
    ComPtr<IMFDXGIDeviceManager> mgr;
    UINT token = 0;
    hr = ::MFCreateDXGIDeviceManager(&token, &mgr);
    if (FAILED(hr) || !mgr) {
      continue;
    }
    hr = mgr->ResetDevice(dev.Get(), token);
    if (FAILED(hr)) {
      continue;
    }
    out_dev = dev;
    out_ctx = ctx;
    out_mgr = mgr;
    out_reset_token = token;
    return true;
  }
  return false;
}

HRESULT set_variant_bool(ICodecAPI* api, const GUID& key, bool v) {
  if (!api) return E_POINTER;
  VARIANT var;
  ::VariantInit(&var);
  var.vt = VT_BOOL;
  var.boolVal = v ? VARIANT_TRUE : VARIANT_FALSE;
  HRESULT hr = api->SetValue(&key, &var);
  ::VariantClear(&var);
  return hr;
}

HRESULT set_variant_ui4(ICodecAPI* api, const GUID& key, ULONG v) {
  if (!api) return E_POINTER;
  VARIANT var;
  ::VariantInit(&var);
  var.vt = VT_UI4;
  var.ulVal = v;
  HRESULT hr = api->SetValue(&key, &var);
  ::VariantClear(&var);
  return hr;
}

std::string get_activate_name(IMFActivate* act) {
  wchar_t* name = nullptr;
  UINT32 len = 0;
  if (SUCCEEDED(act->GetAllocatedString(MFT_FRIENDLY_NAME_Attribute, &name, &len)) && name) {
    std::string out = wide_to_utf8(name);
    ::CoTaskMemFree(name);
    return out;
  }
  return "Unknown MFT";
}

}  // namespace

MfEncoder::~MfEncoder() {
  shutdown();
  if (mf_started_) {
    ::MFShutdown();
    mf_started_ = false;
  }
}

void MfEncoder::shutdown() {
  if (transform_) {
    transform_->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
    transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
  }
  gpu_upload_staging_.Reset();
  gpu_ring_.clear();
  gpu_ring_idx_ = 0;
  codec_api_.Reset();
  event_gen_.Reset();
  transform_.Reset();
  dxgi_mgr_.Reset();
  d3d11_ctx_.Reset();
  d3d11_dev_.Reset();
  initialized_ = false;
  uses_d3d11_ = false;
  d3d11_input_mode_ = D3D11InputMode::kNone;
  is_async_ = false;
  logged_mismatch_ = false;
    need_input_credits_ = 0;
  in_flight_outputs_ = 0;
  consecutive_needin_timeouts_ = 0;
  configured_peak_bitrate_bps_ = 0;
  configured_min_qp_ = 0;
  ready_packets_.clear();
}

bool MfEncoder::init(ID3D11Device* d3d11_device,
                     uint32_t width,
                     uint32_t height,
                     uint32_t fps,
                     uint32_t bitrate_bps,
                     bool prefer_hevc,
                     const std::string& encoder_pref) {
  shutdown();

  if (!mf_started_) {
    HRESULT hr = ::MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET);
    if (FAILED(hr)) {
      std::fprintf(stderr, "[mf] MFStartup failed: 0x%08lX\n", static_cast<unsigned long>(hr));
      return false;
    }
    mf_started_ = true;
  }

  width_ = std::max<uint32_t>(320, width & ~1U);
  height_ = std::max<uint32_t>(240, height & ~1U);
  fps_ = std::clamp<uint32_t>(fps, 15, 120);
  bitrate_bps_ = std::clamp<uint32_t>(bitrate_bps, 500000, 200000000);
  encoder_pref_ = normalize_encoder_preference(encoder_pref);
  pending_idr_ = true;

  auto bind_capture_device = [&](ID3D11Device* dev) {
    if (!dev) return;
    d3d11_dev_ = dev;
    dev->GetImmediateContext(&d3d11_ctx_);
    HRESULT hr = ::MFCreateDXGIDeviceManager(&dxgi_reset_token_, &dxgi_mgr_);
    if (FAILED(hr) || !dxgi_mgr_) {
      dxgi_mgr_.Reset();
      return;
    }
    hr = dxgi_mgr_->ResetDevice(dev, dxgi_reset_token_);
    if (FAILED(hr)) {
      std::fprintf(stderr, "[mf] DXGIDeviceManager::ResetDevice failed: 0x%08lX\n",
                   static_cast<unsigned long>(hr));
      dxgi_mgr_.Reset();
    }
  };

  struct Attempt {
    bool hevc;
    bool hw;
    D3D11InputMode d3d11_mode;
    std::string filter_vendor;
    bool strict_vendor;
  };
  std::vector<Attempt> plan;

  if (encoder_pref_ == "cpu") {
    plan.push_back({false, false, D3D11InputMode::kNone, "", false});
  } else if (encoder_pref_.rfind("gpu:", 0) == 0) {
    const std::string target_vendor = encoder_pref_.substr(4);
    const std::string capture_vendor = query_d3d11_device_vendor(d3d11_device);
    D3D11InputMode preferred_d3d_mode = D3D11InputMode::kNone;
    if (d3d11_device && !capture_vendor.empty() && capture_vendor == target_vendor) {
      bind_capture_device(d3d11_device);
      if (dxgi_mgr_) {
        preferred_d3d_mode = D3D11InputMode::kZeroCopy;
      }
    } else if (create_dedicated_d3d11_device_for_vendor(
                   target_vendor, d3d11_dev_, d3d11_ctx_, dxgi_mgr_, dxgi_reset_token_)) {
      preferred_d3d_mode = D3D11InputMode::kUpload;
    }
    if (prefer_hevc) {
      if (preferred_d3d_mode != D3D11InputMode::kNone) {
        plan.push_back({true, true, preferred_d3d_mode, target_vendor, true});
      }
      plan.push_back({true, true, D3D11InputMode::kNone, target_vendor, true});
    }
    if (preferred_d3d_mode != D3D11InputMode::kNone) {
      plan.push_back({false, true, preferred_d3d_mode, target_vendor, true});
    }
    plan.push_back({false, true, D3D11InputMode::kNone, target_vendor, true});
    plan.push_back({false, false, D3D11InputMode::kNone, "", false});
  } else {
    const std::string capture_vendor = query_d3d11_device_vendor(d3d11_device);
    if (d3d11_device) {
      bind_capture_device(d3d11_device);
    }
    // Prefer D3D11 zero-copy hardware MFTs first, then CPU-input hardware MFTs, then SW H.264.
    if (prefer_hevc) {
      if (dxgi_mgr_) plan.push_back({true, true, D3D11InputMode::kZeroCopy, capture_vendor, false});
      plan.push_back({true, true, D3D11InputMode::kNone, "", false});
    }
    if (dxgi_mgr_) plan.push_back({false, true, D3D11InputMode::kZeroCopy, capture_vendor, false});
    plan.push_back({false, true, D3D11InputMode::kNone, "", false});
    plan.push_back({false, false, D3D11InputMode::kNone, "", false});
  }

  for (const auto& step : plan) {
    ID3D11Device* step_dev = (step.d3d11_mode != D3D11InputMode::kNone) ? d3d11_dev_.Get() : nullptr;
    IMFDXGIDeviceManager* step_mgr = (step.d3d11_mode != D3D11InputMode::kNone) ? dxgi_mgr_.Get() : nullptr;
    if (try_open_encoder(step_dev, step_mgr, step.hevc, step.hw, step.d3d11_mode, step.filter_vendor, step.strict_vendor)) {
      initialized_ = true;
      if (encoder_pref_.rfind("gpu:", 0) == 0 && !is_hardware_) {
        std::fprintf(stderr, "[mf] preferred encoder %s unavailable, falling back to %s\n",
                     encoder_pref_.c_str(), codec_name_.c_str());
      }
      const char* mode_tag = (d3d11_input_mode_ == D3D11InputMode::kZeroCopy)
                                 ? "D3D11-ZeroCopy"
                                 : (d3d11_input_mode_ == D3D11InputMode::kUpload ? "D3D11-CrossGPU" : "CPU-NV12");
      std::printf("[mf] selected %s (%s, %s, %ux%u@%ufps, %u kbps)\n",
                  friendly_name_.c_str(),
                  codec_name_.c_str(),
                  mode_tag,
                  width_, height_, fps_, bitrate_bps_ / 1000);
      return true;
    }
  }

  std::fprintf(stderr, "[mf] failed to initialize any H.264/HEVC MFT encoder\n");
  return false;
}

bool MfEncoder::reconfigure(ID3D11Device* d3d11_device,
                            uint32_t width,
                            uint32_t height,
                            uint32_t fps,
                            uint32_t bitrate_bps,
                            bool prefer_hevc,
                            const std::string& encoder_pref) {
  return init(d3d11_device, width, height, fps, bitrate_bps, prefer_hevc, encoder_pref);
}

bool MfEncoder::try_open_encoder(ID3D11Device* enc_d3d11_device,
                                 IMFDXGIDeviceManager* enc_dxgi_mgr,
                                 bool try_hevc,
                                 bool try_hardware,
                                 D3D11InputMode d3d11_mode,
                                 const std::string& filter_vendor,
                                 bool strict_vendor_match) {
  MFT_REGISTER_TYPE_INFO in_info{};
  in_info.guidMajorType = MFMediaType_Video;
  in_info.guidSubtype = MFVideoFormat_NV12;

  MFT_REGISTER_TYPE_INFO out_info{};
  out_info.guidMajorType = MFMediaType_Video;
  out_info.guidSubtype = try_hevc ? MFVideoFormat_HEVC : MFVideoFormat_H264;

  UINT32 flags = MFT_ENUM_FLAG_SORTANDFILTER;
  if (try_hardware) {
    flags |= MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_SYNCMFT;
  } else {
    flags |= MFT_ENUM_FLAG_SYNCMFT;
  }

  IMFActivate** activates = nullptr;
  UINT32 count = 0;
  HRESULT hr = ::MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER, flags, &in_info, &out_info, &activates, &count);
  if (FAILED(hr) || count == 0 || !activates) {
    return false;
  }

  bool ok = false;
  for (UINT32 i = 0; i < count; ++i) {
    if (!activates[i]) continue;
    bool picked = false;
    if (!ok && activate_and_configure(
                   activates[i], enc_d3d11_device, enc_dxgi_mgr, try_hevc, try_hardware, d3d11_mode, filter_vendor, strict_vendor_match)) {
      ok = true;
      picked = true;
    }
    if (!picked) {
      activates[i]->ShutdownObject();
    }
    activates[i]->Release();
  }
  ::CoTaskMemFree(activates);
  return ok;
}

bool MfEncoder::activate_and_configure(IMFActivate* activate,
                                       ID3D11Device* enc_d3d11_device,
                                       IMFDXGIDeviceManager* enc_dxgi_mgr,
                                       bool try_hevc,
                                       bool try_hardware,
                                       D3D11InputMode d3d11_mode,
                                       const std::string& filter_vendor,
                                       bool strict_vendor_match) {
  friendly_name_ = get_activate_name(activate);
  const std::string hw_vendor_attr = get_activate_vendor_id(activate);
  const bool want_d3d11 = (d3d11_mode != D3D11InputMode::kNone);

  if (try_hardware && !filter_vendor.empty()) {
    const std::string mft_vendor = classify_encoder_vendor(friendly_name_, hw_vendor_attr);
    if (strict_vendor_match) {
      if (mft_vendor != filter_vendor) {
        return false;
      }
    } else if (!mft_vendor.empty() && mft_vendor != filter_vendor) {
      // In auto ZeroCopy mode, skip MFTs that clearly belong to another GPU so we don't misbind capture dxgi_mgr_.
      return false;
    }
  }

  ComPtr<IMFTransform> xf;
  HRESULT hr = activate->ActivateObject(IID_PPV_ARGS(&xf));
  if (FAILED(hr) || !xf) {
    return false;
  }

  ComPtr<IMFAttributes> attrs;
  xf->GetAttributes(&attrs);

  if (attrs) {
    attrs->SetUINT32(kMfLowLatencyGuid, TRUE);
  }

  UINT32 async_val = 0;
  bool is_async = false;
  if (attrs && SUCCEEDED(attrs->GetUINT32(MF_TRANSFORM_ASYNC, &async_val)) && async_val != 0) {
    is_async = true;
    if (FAILED(attrs->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, TRUE))) {
      xf.Reset();
      return false;
    }
  }

  UINT32 d3d11_aware = 0;
  if (attrs) {
    attrs->GetUINT32(MF_SA_D3D11_AWARE, &d3d11_aware);
  }
  // Distinguish genuine hardware MFTs from Microsoft inbox software MFTs and Store
  // CPU extensions when scanning the hardware pass.
  if (try_hardware &&
      should_skip_hardware_pass_mft(friendly_name_,
                                    d3d11_aware != 0,
                                    enc_d3d11_device != nullptr)) {
    return false;
  }
  if (want_d3d11 && (d3d11_aware == 0 || !enc_dxgi_mgr || !enc_d3d11_device)) {
    return false;
  }

  auto reset_partial_state = [&]() {
    gpu_upload_staging_.Reset();
    gpu_ring_.clear();
    gpu_ring_idx_ = 0;
    codec_api_.Reset();
    event_gen_.Reset();
    transform_.Reset();
    uses_d3d11_ = false;
    d3d11_input_mode_ = D3D11InputMode::kNone;
    is_async_ = false;
  };

  reset_partial_state();
  transform_ = xf;
  is_async_ = is_async;
  is_hevc_ = try_hevc;
  is_hardware_ = try_hardware;
  active_vendor_ = try_hardware ? classify_encoder_vendor(friendly_name_, hw_vendor_attr) : std::string();
  need_input_credits_ = 0;
  in_flight_outputs_ = 0;
  consecutive_needin_timeouts_ = 0;
  configured_peak_bitrate_bps_ = 0;
  configured_min_qp_ = 0;
  ready_packets_.clear();

  if (want_d3d11) {
    hr = transform_->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER,
                                    reinterpret_cast<ULONG_PTR>(enc_dxgi_mgr));
    if (FAILED(hr)) {
      std::fprintf(stderr, "[mf] %s rejected D3D_MANAGER (0x%08lX)\n",
                   friendly_name_.c_str(), static_cast<unsigned long>(hr));
      reset_partial_state();
      return false;
    }
    uses_d3d11_ = true;
    d3d11_input_mode_ = d3d11_mode;
  }

  if (is_async_) {
    if (FAILED(transform_.As(&event_gen_))) {
      reset_partial_state();
      return false;
    }
  }

#ifdef __IMFRealTimeClientEx_INTERFACE_DEFINED__
  {
    ComPtr<IMFRealTimeClientEx> rt_client;
    if (SUCCEEDED(transform_.As(&rt_client)) && rt_client) {
      (void)rt_client->SetWorkQueueEx(MFASYNC_CALLBACK_QUEUE_MULTITHREADED, 2);
    }
  }
#endif

  transform_.As(&codec_api_);
  configure_codec_api();

  if (!configure_media_types(try_hevc)) {
    reset_partial_state();
    return false;
  }

  // Re-apply ICodecAPI settings after media types in case driver resets defaults on SetOutputType.
  configure_codec_api();

  if (uses_d3d11_ && !allocate_gpu_ring(enc_d3d11_device, d3d11_input_mode_ == D3D11InputMode::kUpload)) {
    reset_partial_state();
    return false;
  }

  MFT_OUTPUT_STREAM_INFO osi{};
  if (SUCCEEDED(transform_->GetOutputStreamInfo(0, &osi))) {
    out_stream_flags_ = osi.dwFlags;
    out_min_size_ = std::max<DWORD>(osi.cbSize, 1024 * 1024);
  }

  hr = transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
  if (FAILED(hr)) {
    std::fprintf(stderr, "[mf] %s BEGIN_STREAMING failed (0x%08lX)\n",
                 friendly_name_.c_str(), static_cast<unsigned long>(hr));
    reset_partial_state();
    return false;
  }
  hr = transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
  if (FAILED(hr)) {
    std::fprintf(stderr, "[mf] %s START_OF_STREAM failed (0x%08lX)\n",
                 friendly_name_.c_str(), static_cast<unsigned long>(hr));
    reset_partial_state();
    return false;
  }

  if (is_hevc_) {
    codec_name_ = try_hardware ? "HEVC-HW" : "HEVC-SW";
  } else {
    codec_name_ = try_hardware ? "H264-HW" : "H264-SW";
  }
  std::fprintf(stderr, "[mf] init ok: %s async=%d d3d11=%d outFlags=0x%X outMin=%lu\n",
               friendly_name_.c_str(), is_async_ ? 1 : 0, uses_d3d11_ ? 1 : 0,
               out_stream_flags_, static_cast<unsigned long>(out_min_size_));
  return true;
}

std::string normalize_encoder_preference(const std::string& raw) {
  std::string s = to_lower_ascii(trim_ascii(raw));
  if (s.empty() || s == "auto" || s == "hw" || s == "hardware" || s == "gpu") {
    return {};
  }
  if (s == "cpu" || s == "sw" || s == "software") {
    return "cpu";
  }
  if (s == "nvidia" || s == "nvenc" || s == "gpu:nvidia") {
    return "gpu:nvidia";
  }
  if (s == "intel" || s == "qsv" || s == "quicksync" || s == "gpu:intel") {
    return "gpu:intel";
  }
  if (s == "amd" || s == "amf" || s == "radeon" || s == "gpu:amd") {
    return "gpu:amd";
  }
  if (s == "qualcomm" || s == "adreno" || s == "qcom" || s == "gpu:qualcomm") {
    return "gpu:qualcomm";
  }
  if (s.rfind("gpu:", 0) == 0) {
    std::string suffix = s.substr(4);
    if (!suffix.empty() && suffix.size() <= 32) {
      bool valid = true;
      for (char ch : suffix) {
        if (!((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-')) {
          valid = false;
          break;
        }
      }
      if (valid) {
        return "gpu:" + suffix;
      }
    }
  }
  return {};
}

std::string classify_dxgi_adapter_vendor(uint32_t vendor_id, const std::string& desc_utf8) {
  const std::string lower = to_lower_ascii(desc_utf8);
  if (vendor_id == 0x10DE || lower.find("nvidia") != std::string::npos) {
    return "nvidia";
  }
  if (vendor_id == 0x8086 || lower.find("intel") != std::string::npos) {
    return "intel";
  }
  if (vendor_id == 0x1002 || vendor_id == 0x1022 ||
      lower.find("amd") != std::string::npos ||
      lower.find("radeon") != std::string::npos) {
    return "amd";
  }
  if (vendor_id == 0x5143 || vendor_id == 0x4D4F ||
      lower.find("qualcomm") != std::string::npos ||
      lower.find("adreno") != std::string::npos) {
    return "qualcomm";
  }
  if (vendor_id != 0) {
    char buf[16]{};
    std::snprintf(buf, sizeof(buf), "ven_%04x", static_cast<unsigned>(vendor_id & 0xFFFFU));
    return std::string(buf);
  }
  return "other";
}

std::string classify_encoder_vendor(const std::string& friendly_name,
                                    const std::string& hw_vendor_attr) {
  const std::string lower_attr = to_lower_ascii(hw_vendor_attr);
  if (!lower_attr.empty()) {
    if (lower_attr.find("10de") != std::string::npos || lower_attr.find("nvidia") != std::string::npos) {
      return "nvidia";
    }
    if (lower_attr.find("8086") != std::string::npos || lower_attr.find("intel") != std::string::npos) {
      return "intel";
    }
    if (lower_attr.find("1002") != std::string::npos || lower_attr.find("1022") != std::string::npos ||
        lower_attr.find("amd") != std::string::npos) {
      return "amd";
    }
    if (lower_attr.find("5143") != std::string::npos || lower_attr.find("4d4f") != std::string::npos ||
        lower_attr.find("qcom") != std::string::npos || lower_attr.find("qualcomm") != std::string::npos) {
      return "qualcomm";
    }
  }

  const std::string lower = to_lower_ascii(friendly_name);
  if (lower.find("nvidia") != std::string::npos || lower.find("nvenc") != std::string::npos) {
    return "nvidia";
  }
  if (lower.find("intel") != std::string::npos || lower.find("quick sync") != std::string::npos ||
      lower.find("qsv") != std::string::npos) {
    return "intel";
  }
  if (lower.find("amd") != std::string::npos || lower.find("amf") != std::string::npos ||
      lower.find("radeon") != std::string::npos) {
    return "amd";
  }
  if (lower.find("qualcomm") != std::string::npos || lower.find("adreno") != std::string::npos) {
    return "qualcomm";
  }

  const size_t ven_pos = lower_attr.find("ven_");
  if (ven_pos != std::string::npos && ven_pos + 8 <= lower_attr.size()) {
    bool hex_ok = true;
    for (size_t i = 0; i < 4; ++i) {
      if (!std::isxdigit(static_cast<unsigned char>(lower_attr[ven_pos + 4 + i]))) {
        hex_ok = false;
        break;
      }
    }
    if (hex_ok) {
      return lower_attr.substr(ven_pos, 8);
    }
  }
  return {};
}

bool mft_matches_encoder_preference(const std::string& preference,
                                    const std::string& friendly_name,
                                    const std::string& hw_vendor_attr) {
  const std::string norm = normalize_encoder_preference(preference);
  if (norm.empty() || norm.rfind("gpu:", 0) != 0) {
    return true;
  }
  const std::string target_vendor = norm.substr(4);
  return classify_encoder_vendor(friendly_name, hw_vendor_attr) == target_vendor;
}

EncoderInventory enumerate_available_encoders() {
  EncoderInventory inv;
  struct ScopedMf {
    bool started = false;
    ScopedMf() { started = SUCCEEDED(::MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET)); }
    ~ScopedMf() {
      if (started) ::MFShutdown();
    }
  } mf_guard;
  if (!mf_guard.started) {
    return inv;
  }

  const auto dxgi_adapters = enum_dxgi_hardware_adapters();
  if (!dxgi_adapters.empty()) {
    std::vector<HardwareEncoderInfo> candidates(dxgi_adapters.size());
    for (size_t i = 0; i < dxgi_adapters.size(); ++i) {
      candidates[i].id = "gpu:" + dxgi_adapters[i].vendor;
      candidates[i].vendor = dxgi_adapters[i].vendor;
      candidates[i].adapter_name = dxgi_adapters[i].name;
    }

    auto scan_hw_codec = [&](bool hevc) {
      MFT_REGISTER_TYPE_INFO in_info{MFMediaType_Video, MFVideoFormat_NV12};
      MFT_REGISTER_TYPE_INFO out_info{MFMediaType_Video, hevc ? MFVideoFormat_HEVC : MFVideoFormat_H264};
      const UINT32 flags = MFT_ENUM_FLAG_SORTANDFILTER |
                           MFT_ENUM_FLAG_HARDWARE |
                           MFT_ENUM_FLAG_ASYNCMFT |
                           MFT_ENUM_FLAG_SYNCMFT;
      IMFActivate** activates = nullptr;
      UINT32 count = 0;
      if (FAILED(::MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER, flags, &in_info, &out_info, &activates, &count)) ||
          !activates) {
        return;
      }
      for (UINT32 i = 0; i < count; ++i) {
        if (!activates[i]) continue;
        const std::string name = get_activate_name(activates[i]);
        const std::string vattr = get_activate_vendor_id(activates[i]);
        activates[i]->Release();
        if (should_skip_hardware_pass_mft(name, /*d3d11_aware=*/true, /*has_d3d11_device=*/true)) {
          continue;
        }
        const std::string vendor = classify_encoder_vendor(name, vattr);
        if (vendor.empty()) {
          continue;
        }
        for (auto& c : candidates) {
          if (c.vendor == vendor) {
            if (hevc) {
              c.supports_hevc = true;
            } else {
              c.supports_h264 = true;
            }
            if (c.encoder_name.empty()) {
              c.encoder_name = name;
            }
            break;
          }
        }
      }
      ::CoTaskMemFree(activates);
    };

    scan_hw_codec(true);
    scan_hw_codec(false);

    for (auto& c : candidates) {
      if (c.supports_hevc || c.supports_h264) {
        inv.hardware_encoders.push_back(std::move(c));
      }
    }
  }

  {
    MFT_REGISTER_TYPE_INFO in_info{MFMediaType_Video, MFVideoFormat_NV12};
    MFT_REGISTER_TYPE_INFO out_info{MFMediaType_Video, MFVideoFormat_H264};
    IMFActivate** activates = nullptr;
    UINT32 count = 0;
    if (SUCCEEDED(::MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER,
                              MFT_ENUM_FLAG_SORTANDFILTER | MFT_ENUM_FLAG_SYNCMFT,
                              &in_info, &out_info, &activates, &count))) {
      inv.cpu_available = (count > 0);
      if (activates) {
        for (UINT32 i = 0; i < count; ++i) {
          if (activates[i]) activates[i]->Release();
        }
        ::CoTaskMemFree(activates);
      }
    }
  }
  return inv;
}

std::string format_encoder_inventory_json(const EncoderInventory& inv) {
  std::string out = "{\"cpuAvailable\":";
  out += inv.cpu_available ? "true" : "false";
  out += ",\"hardwareEncoders\":[";
  for (size_t i = 0; i < inv.hardware_encoders.size(); ++i) {
    if (i > 0) out.push_back(',');
    const auto& hw = inv.hardware_encoders[i];
    out += "{\"id\":\"";
    out += escape_json_string(hw.id);
    out += "\",\"vendor\":\"";
    out += escape_json_string(hw.vendor);
    out += "\",\"adapterName\":\"";
    out += escape_json_string(hw.adapter_name);
    out += "\",\"encoderName\":\"";
    out += escape_json_string(hw.encoder_name);
    out += "\",\"supportsHevc\":";
    out += hw.supports_hevc ? "true" : "false";
    out += ",\"supportsH264\":";
    out += hw.supports_h264 ? "true" : "false";
    out += "}";
  }
  out += "]}";
  return out;
}

bool should_skip_hardware_pass_mft(const std::string& friendly_name,
                                   bool d3d11_aware,
                                   bool has_d3d11_device) {
  const std::string lower = trim_ascii(to_lower_ascii(friendly_name));
  if (lower == "h264 encoder mft" || lower == "h.264 encoder mft") {
    return true;
  }
  static const char* kSoftwareMftNeedles[] = {
      "microsoft h264",
      "microsoft h.264",
      "hevcvideoextension",
      "hevc video extension",
      "microsoft hevc",
      "microsoft h265",
      "microsoft h.265",
  };
  if (contains_any(lower, kSoftwareMftNeedles,
                   sizeof(kSoftwareMftNeedles) / sizeof(kSoftwareMftNeedles[0]))) {
    return true;
  }
  // On GPU-less / software-adapter hosts (no hardware D3D11 device), reject
  // unaccelerated MFTs that don't identify as known GPU hardware vendors.
  if (!has_d3d11_device && !d3d11_aware) {
    static const char* kHardwareVendorNeedles[] = {
        "nvidia",
        "nvenc",
        "intel",
        "quick sync",
        "amd",
        "amf",
        "radeon",
        "qualcomm",
        "adreno",
    };
    if (!contains_any(lower, kHardwareVendorNeedles,
                      sizeof(kHardwareVendorNeedles) / sizeof(kHardwareVendorNeedles[0]))) {
      return true;
    }
  }
  return false;
}

namespace {

uint32_t compute_intel_pvbr_mean_bps(uint32_t target_bps) {
  const uint32_t clamped = std::clamp<uint32_t>(target_bps, 500000U, 200000000U);
  // Intel QSV PeakConstrainedVBR undershoots steeply at <=2.5 Mbps (needs ~1.35x) while
  // tapering down toward 1.10x above 5 Mbps avoids bursting past wire congestion caps on LAN/Wi-Fi.
  double mult = 1.35;
  if (clamped >= 6000000U) {
    mult = 1.10;
  } else if (clamped > 2500000U) {
    const double t = static_cast<double>(clamped - 2500000U) / 3500000.0;
    mult = 1.35 - t * 0.25;
  }
  return std::clamp<uint32_t>(
      static_cast<uint32_t>(static_cast<double>(clamped) * mult),
      500000U,
      200000000U);
}

}  // namespace

uint32_t compute_hw_cbr_min_qp(uint32_t target_bps) {
  const uint32_t clamped = std::clamp<uint32_t>(target_bps, 500000U, 200000000U);
  // NVIDIA/AMD hardware CBR MFTs drain VBV on static desktops and otherwise drive QP down to 0-4,
  // spending 5-15 KB per identical static P-frame indefinitely (~1-2.5 Mbps idle). A modest MinQP
  // floor keeps desktop text sharp while cutting static P-frames 15-30x (~150-550 B/frame).
  if (clamped <= 2500000U) return 24U;
  if (clamped <= 8000000U) return 23U;
  if (clamped <= 20000000U) return 20U;
  return 18U;
}

void MfEncoder::apply_rate_control_limits(uint32_t target_bps) {
  if (!codec_api_) return;
  const ULONG clamped = std::clamp<uint32_t>(target_bps, 500000U, 200000000U);
  const bool use_intel_pvbr = (is_hardware_ && active_vendor_ == "intel");
  const ULONG mean_bps = use_intel_pvbr ? compute_intel_pvbr_mean_bps(clamped) : clamped;
  set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncCommonMeanBitRate, mean_bps);

  double pixel_scale = (static_cast<double>(width_) * static_cast<double>(height_)) / (1920.0 * 1080.0);
  double scale_root = std::sqrt(std::max(pixel_scale, 0.25));
  ULONG max_vbv = std::clamp<ULONG>(static_cast<ULONG>(520000.0 * scale_root), 280000U, 2000000U);

  if (use_intel_pvbr) {
    // Updating MaxBitRate or BufferSize on Intel QSV after START_OF_STREAM forces an immediate spontaneous IDR
    // frame and floods congestion control; keep MaxBitRate/BufferSize fixed during runtime cap fluctuations.
    if (!initialized_ || configured_peak_bitrate_bps_ == 0 || mean_bps > configured_peak_bitrate_bps_) {
      ULONG peak_bps = std::clamp<ULONG>(
          std::max<ULONG>((mean_bps * 3U) / 2U, 20000000U),
          mean_bps,
          200000000U);
      set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncCommonMaxBitRate, peak_bps);
      configured_peak_bitrate_bps_ = peak_bps;
    }
    if (!initialized_) {
      ULONG vbv_bytes = std::clamp<ULONG>(
          clamped / 8U,
          std::min<ULONG>(220000U, max_vbv),
          std::min<ULONG>(320000U, max_vbv));
      set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncCommonBufferSize, vbv_bytes);
    }
    return;
  }

  set_variant_ui4(codec_api_.Get(),
                  CODECAPI_AVEncCommonMaxBitRate,
                  !is_hardware_ ? std::clamp<ULONG>((clamped * 3U) / 2U, clamped, 200000000U) : clamped);
  // Software H264 MFT starves/freezes blurry macroblocks if given tiny CBR VBV buffers; give it 125ms-scale floor.
  ULONG vbv_bytes = !is_hardware_
                        ? std::clamp<ULONG>(clamped / 8U, std::min<ULONG>(250000U, max_vbv), max_vbv)
                        : std::clamp<ULONG>(clamped / 36U, 32000U, max_vbv);
  set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncCommonBufferSize, vbv_bytes);
  if (is_hardware_) {
    const ULONG min_qp = compute_hw_cbr_min_qp(clamped);
    if (!initialized_ || min_qp != configured_min_qp_) {
      set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncVideoMinQP, min_qp);
      configured_min_qp_ = min_qp;
    }
  }
}

bool MfEncoder::configure_codec_api() {
  if (!codec_api_) return false;
  if (FAILED(set_variant_bool(codec_api_.Get(), CODECAPI_AVLowLatencyMode, true))) {
    set_variant_ui4(codec_api_.Get(), CODECAPI_AVLowLatencyMode, 1);
  }
  // Both Intel QSV and Microsoft inbox CPU H264 MFTs perform poorly under strict CBR:
  // - Intel QSV rejects mid-stream CBR changes and works best with PeakConstrainedVBR.
  // - Inbox CPU H264 MFT also mis-quantizes / blows VBV under PeakConstrainedVBR at high FPS (e.g. 120fps@2Mbps);
  //   UnconstrainedVBR avoids VBV collapse while keeping crisp motion & static refinement.
  // Non-Intel hardware encoders (e.g. NVENC) keep strict CBR.
  const bool use_intel_pvbr = (is_hardware_ && active_vendor_ == "intel");
  const ULONG preferred_rc =
      !is_hardware_
          ? static_cast<ULONG>(eAVEncCommonRateControlMode_UnconstrainedVBR)
          : (use_intel_pvbr ? static_cast<ULONG>(eAVEncCommonRateControlMode_PeakConstrainedVBR)
                            : static_cast<ULONG>(eAVEncCommonRateControlMode_CBR));
  if (FAILED(set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncCommonRateControlMode, preferred_rc))) {
    set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncCommonRateControlMode, eAVEncCommonRateControlMode_CBR);
  }
  apply_rate_control_limits(bitrate_bps_);
  set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncMPVGOPSize, std::max<ULONG>(fps_ * 600, 18000));
  set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncMPVDefaultBPictureCount, 0);
  // QualityVsSpeed=0 causes severe chroma blocks on older Intel QSV / inbox CPU H264 MFTs, while QVS>=33
  // drops Intel Kaby Lake+ HEVC QSV from TU7 (~95fps at 2800x1752) down to TU4 (~37fps, ~32fps end-to-end).
  // QVS=25 selects the fast hardware tier on Intel QSV without chroma artifacts.
  ULONG qvs = 0U;
  if (use_intel_pvbr) {
    qvs = 25U;
  } else if (!is_hardware_) {
    qvs = 35U;
  }
  set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncCommonQualityVsSpeed, qvs);
  if (!is_hardware_) {
    ULONG workers = std::clamp<ULONG>(std::thread::hardware_concurrency(), 4U, 16U);
    set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncNumWorkerThreads, workers);
  }
  return true;
}

bool MfEncoder::configure_media_types(bool is_hevc) {
  auto apply_bt709_tags = [](IMFMediaType* mt, bool include_primaries) {
    if (!mt) return;
    mt->SetUINT32(MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709);
    mt->SetUINT32(MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235);
    if (include_primaries) {
      mt->SetUINT32(MF_MT_VIDEO_PRIMARIES, MFVideoPrimaries_BT709);
      mt->SetUINT32(MF_MT_TRANSFER_FUNCTION, MFVideoTransFunc_709);
    }
  };
  auto build_base_out_type = [&](bool with_color, ComPtr<IMFMediaType>& mt_out) -> bool {
    mt_out.Reset();
    if (FAILED(::MFCreateMediaType(&mt_out)) || !mt_out) return false;
    mt_out->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
    mt_out->SetGUID(MF_MT_SUBTYPE, is_hevc ? MFVideoFormat_HEVC : MFVideoFormat_H264);
    const ULONG avg_bps = (is_hardware_ && active_vendor_ == "intel")
                              ? compute_intel_pvbr_mean_bps(bitrate_bps_)
                              : bitrate_bps_;
    mt_out->SetUINT32(MF_MT_AVG_BITRATE, avg_bps);
    ::MFSetAttributeSize(mt_out.Get(), MF_MT_FRAME_SIZE, width_, height_);
    ::MFSetAttributeRatio(mt_out.Get(), MF_MT_FRAME_RATE, fps_, 1);
    ::MFSetAttributeRatio(mt_out.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
    mt_out->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
    if (!is_hevc) {
      mt_out->SetUINT32(MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_Main);
    }
    if (with_color) {
      apply_bt709_tags(mt_out.Get(), true);
    }
    return true;
  };

  ComPtr<IMFMediaType> out_type;
  HRESULT hr = E_FAIL;
  if (build_base_out_type(true, out_type)) {
    hr = transform_->SetOutputType(0, out_type.Get(), 0);
  }
  if (FAILED(hr) && build_base_out_type(false, out_type)) {
    hr = transform_->SetOutputType(0, out_type.Get(), 0);
  }
  if (FAILED(hr)) {
    std::fprintf(stderr, "[mf] %s SetOutputType failed (0x%08lX)\n",
                 friendly_name_.c_str(), static_cast<unsigned long>(hr));
    return false;
  }

  // Try matching the MFT's preferred NV12 input type first, or construct one cleanly.
  bool input_set = false;
  for (int pass = 0; pass < 2 && !input_set; ++pass) {
    const bool with_color = (pass == 0);
    for (DWORD idx = 0;; ++idx) {
      ComPtr<IMFMediaType> avail;
      HRESULT ehr = transform_->GetInputAvailableType(0, idx, &avail);
      if (ehr == MF_E_NO_MORE_TYPES || FAILED(ehr)) break;
      GUID sub{};
      if (SUCCEEDED(avail->GetGUID(MF_MT_SUBTYPE, &sub)) && sub == MFVideoFormat_NV12) {
        ::MFSetAttributeSize(avail.Get(), MF_MT_FRAME_SIZE, width_, height_);
        ::MFSetAttributeRatio(avail.Get(), MF_MT_FRAME_RATE, fps_, 1);
        ::MFSetAttributeRatio(avail.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
        avail->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
        if (with_color) {
          apply_bt709_tags(avail.Get(), false);
        }
        if (!uses_d3d11_) {
          avail->SetUINT32(MF_MT_DEFAULT_STRIDE, width_);
        }
        if (SUCCEEDED(transform_->SetInputType(0, avail.Get(), 0))) {
          input_set = true;
          break;
        }
      }
    }
  }

  for (int pass = 0; pass < 2 && !input_set; ++pass) {
    ComPtr<IMFMediaType> in_type;
    if (FAILED(::MFCreateMediaType(&in_type))) return false;
    in_type->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
    in_type->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12);
    ::MFSetAttributeSize(in_type.Get(), MF_MT_FRAME_SIZE, width_, height_);
    ::MFSetAttributeRatio(in_type.Get(), MF_MT_FRAME_RATE, fps_, 1);
    ::MFSetAttributeRatio(in_type.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
    in_type->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
    if (pass == 0) {
      apply_bt709_tags(in_type.Get(), false);
    }
    if (!uses_d3d11_) {
      in_type->SetUINT32(MF_MT_DEFAULT_STRIDE, width_);
    }
    hr = transform_->SetInputType(0, in_type.Get(), 0);
    if (SUCCEEDED(hr)) {
      input_set = true;
    } else if (pass == 1) {
      std::fprintf(stderr, "[mf] %s SetInputType failed (0x%08lX)\n",
                   friendly_name_.c_str(), static_cast<unsigned long>(hr));
      return false;
    }
  }

  return input_set;
}

bool MfEncoder::allocate_gpu_ring(ID3D11Device* d3d11_device, bool need_upload_staging) {
  gpu_ring_.clear();
  gpu_upload_staging_.Reset();
  if (!d3d11_device) return false;

  static constexpr UINT kBindCandidates[] = {
      D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE,
      D3D11_BIND_SHADER_RESOURCE,
      0,
  };
  bool created = false;
  for (UINT bind_flags : kBindCandidates) {
    D3D11_TEXTURE2D_DESC td{};
    td.Width = width_;
    td.Height = height_;
    td.MipLevels = 1;
    td.ArraySize = 1;
    td.Format = DXGI_FORMAT_NV12;
    td.SampleDesc.Count = 1;
    td.Usage = D3D11_USAGE_DEFAULT;
    td.BindFlags = bind_flags;

    gpu_ring_.resize(6);
    bool ring_ok = true;
    for (size_t i = 0; i < gpu_ring_.size(); ++i) {
      if (FAILED(d3d11_device->CreateTexture2D(&td, nullptr, &gpu_ring_[i]))) {
        gpu_ring_.clear();
        ring_ok = false;
        break;
      }
    }
    if (ring_ok) {
      created = true;
      break;
    }
  }
  if (!created) {
    return false;
  }

  if (need_upload_staging) {
    D3D11_TEXTURE2D_DESC st{};
    st.Width = width_;
    st.Height = height_;
    st.MipLevels = 1;
    st.ArraySize = 1;
    st.Format = DXGI_FORMAT_NV12;
    st.SampleDesc.Count = 1;
    st.Usage = D3D11_USAGE_STAGING;
    st.BindFlags = 0;
    st.CPUAccessFlags = D3D11_CPU_ACCESS_WRITE;
    if (FAILED(d3d11_device->CreateTexture2D(&st, nullptr, &gpu_upload_staging_)) || !gpu_upload_staging_) {
      gpu_ring_.clear();
      gpu_upload_staging_.Reset();
      return false;
    }
  }
  gpu_ring_idx_ = 0;
  return true;
}

void MfEncoder::set_bitrate(uint32_t bitrate_bps) {
  bitrate_bps_ = std::clamp<uint32_t>(bitrate_bps, 500000, 200000000);
  apply_rate_control_limits(bitrate_bps_);
}

void MfEncoder::request_idr() {
  pending_idr_ = true;
}

bool MfEncoder::create_input_sample(ID3D11Texture2D* d3d11_nv12_tex,
                                    DxgiCapturer* cpu_fallback_capturer,
                                    int64_t pts_100ns,
                                    ComPtr<IMFSample>& out_sample) {
  ComPtr<IMFSample> sample;
  if (FAILED(::MFCreateSample(&sample))) return false;

  if (d3d11_input_mode_ == D3D11InputMode::kZeroCopy) {
    if (!d3d11_nv12_tex || gpu_ring_.empty() || !d3d11_ctx_ || !d3d11_dev_) return false;
    ComPtr<ID3D11Device> src_dev;
    d3d11_nv12_tex->GetDevice(&src_dev);
    D3D11_TEXTURE2D_DESC src_desc{};
    d3d11_nv12_tex->GetDesc(&src_desc);
    // Guard against CopyResource silent no-ops across devices or resolutions (zeroed NV12 = solid green).
    if (src_dev.Get() != d3d11_dev_.Get() ||
        src_desc.Width != width_ ||
        src_desc.Height != height_ ||
        src_desc.Format != DXGI_FORMAT_NV12) {
      if (!logged_mismatch_) {
        logged_mismatch_ = true;
        std::fprintf(stderr,
                     "[mf] rejecting mismatched NV12 texture (dev_match=%d src=%ux%u fmt=%u expected=%ux%u)\n",
                     src_dev.Get() == d3d11_dev_.Get() ? 1 : 0,
                     src_desc.Width,
                     src_desc.Height,
                     static_cast<unsigned>(src_desc.Format),
                     width_,
                     height_);
      }
      return false;
    }
    logged_mismatch_ = false;
    ID3D11Texture2D* dst_tex = gpu_ring_[gpu_ring_idx_].Get();
    gpu_ring_idx_ = (gpu_ring_idx_ + 1) % gpu_ring_.size();
    d3d11_ctx_->CopyResource(dst_tex, d3d11_nv12_tex);
    // Flush GPU command buffer immediately so VideoProcessorBlt + CopyResource start
    // executing before NVENC ProcessInput submits its fence wait.
    d3d11_ctx_->Flush();

    ComPtr<IMFMediaBuffer> buf;
    HRESULT hr = ::MFCreateDXGISurfaceBuffer(__uuidof(ID3D11Texture2D), dst_tex, 0, FALSE, &buf);
    if (FAILED(hr) || !buf) {
      std::fprintf(stderr, "[mf] MFCreateDXGISurfaceBuffer failed: 0x%08lX\n", static_cast<unsigned long>(hr));
      return false;
    }
    DWORD cur_len = 0;
    DWORD max_len = 0;
    if (SUCCEEDED(buf->GetCurrentLength(&cur_len)) && cur_len == 0 && SUCCEEDED(buf->GetMaxLength(&max_len)) && max_len > 0) {
      buf->SetCurrentLength(max_len);
    }
    sample->AddBuffer(buf.Get());
  } else if (d3d11_input_mode_ == D3D11InputMode::kUpload) {
    if (!cpu_fallback_capturer || !gpu_upload_staging_ || !d3d11_ctx_ || gpu_ring_.empty()) {
      return false;
    }
    D3D11_MAPPED_SUBRESOURCE mapped{};
    HRESULT map_hr = d3d11_ctx_->Map(gpu_upload_staging_.Get(), 0, D3D11_MAP_WRITE, 0, &mapped);
    if (FAILED(map_hr) || !mapped.pData) {
      return false;
    }
    uint8_t* dst_base = static_cast<uint8_t*>(mapped.pData);
    uint8_t* dst_uv = dst_base + static_cast<size_t>(height_) * mapped.RowPitch;
    bool direct_ok = cpu_fallback_capturer->copy_nv12_to_mapped_surface(dst_base, dst_uv, mapped.RowPitch);
    if (!direct_ok) {
      if (!cpu_fallback_capturer->copy_nv12_to_cpu(cpu_nv12_buf_) ||
          cpu_nv12_buf_.size() != static_cast<size_t>(width_) * height_ * 3 / 2) {
        d3d11_ctx_->Unmap(gpu_upload_staging_.Get(), 0);
        return false;
      }
      const uint8_t* src_y = cpu_nv12_buf_.data();
      for (uint32_t row = 0; row < height_; ++row) {
        std::memcpy(dst_base + static_cast<size_t>(row) * mapped.RowPitch,
                    src_y + static_cast<size_t>(row) * width_,
                    width_);
      }
      const uint8_t* src_uv = src_y + static_cast<size_t>(width_) * height_;
      const uint32_t uv_h = height_ / 2;
      for (uint32_t row = 0; row < uv_h; ++row) {
        std::memcpy(dst_uv + static_cast<size_t>(row) * mapped.RowPitch,
                    src_uv + static_cast<size_t>(row) * width_,
                    width_);
      }
    }
    d3d11_ctx_->Unmap(gpu_upload_staging_.Get(), 0);

    ID3D11Texture2D* dst_tex = gpu_ring_[gpu_ring_idx_].Get();
    gpu_ring_idx_ = (gpu_ring_idx_ + 1) % gpu_ring_.size();
    d3d11_ctx_->CopyResource(dst_tex, gpu_upload_staging_.Get());
    d3d11_ctx_->Flush();

    ComPtr<IMFMediaBuffer> buf;
    HRESULT hr = ::MFCreateDXGISurfaceBuffer(__uuidof(ID3D11Texture2D), dst_tex, 0, FALSE, &buf);
    if (FAILED(hr) || !buf) {
      std::fprintf(stderr, "[mf] MFCreateDXGISurfaceBuffer(upload) failed: 0x%08lX\n", static_cast<unsigned long>(hr));
      return false;
    }
    DWORD cur_len = 0;
    DWORD max_len = 0;
    if (SUCCEEDED(buf->GetCurrentLength(&cur_len)) && cur_len == 0 && SUCCEEDED(buf->GetMaxLength(&max_len)) && max_len > 0) {
      buf->SetCurrentLength(max_len);
    }
    sample->AddBuffer(buf.Get());
  } else {
    if (!cpu_fallback_capturer || !cpu_fallback_capturer->copy_nv12_to_cpu(cpu_nv12_buf_)) {
      return false;
    }
    ComPtr<IMFMediaBuffer> buf;
    HRESULT hr = ::MFCreateMemoryBuffer(static_cast<DWORD>(cpu_nv12_buf_.size()), &buf);
    if (FAILED(hr) || !buf) return false;
    BYTE* dst = nullptr;
    if (FAILED(buf->Lock(&dst, nullptr, nullptr))) return false;
    std::memcpy(dst, cpu_nv12_buf_.data(), cpu_nv12_buf_.size());
    buf->Unlock();
    buf->SetCurrentLength(static_cast<DWORD>(cpu_nv12_buf_.size()));
    sample->AddBuffer(buf.Get());
  }

  sample->SetSampleTime(pts_100ns);
  sample->SetSampleDuration(10000000LL / static_cast<int64_t>(fps_));
  out_sample = sample;
  return true;
}

bool MfEncoder::check_annexb_idr(const uint8_t* data, size_t len) const {
  if (!data || len < 5) return false;
  for (size_t i = 0; i + 4 < len;) {
    size_t sc_len = 0;
    if (data[i] == 0 && data[i + 1] == 0 && data[i + 2] == 1) {
      sc_len = 3;
    } else if (i + 5 <= len && data[i] == 0 && data[i + 1] == 0 && data[i + 2] == 0 && data[i + 3] == 1) {
      sc_len = 4;
    }
    if (sc_len > 0) {
      uint8_t nal_hdr = data[i + sc_len];
      if (is_hevc_) {
        uint8_t nal_type = static_cast<uint8_t>((nal_hdr >> 1) & 0x3F);
        if ((nal_type >= 16 && nal_type <= 21) || nal_type == 32 || nal_type == 33) {
          return true;
        }
      } else {
        uint8_t nal_type = static_cast<uint8_t>(nal_hdr & 0x1F);
        if (nal_type == 5 || nal_type == 7) {
          return true;
        }
      }
      i += sc_len + 1;
    } else {
      ++i;
    }
  }
  return false;
}

bool MfEncoder::drain_output_sample(EncodedPacket& out_pkt) {
  MFT_OUTPUT_DATA_BUFFER odb{};
  ComPtr<IMFSample> allocated_sample;
  if ((out_stream_flags_ & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES) == 0) {
    if (FAILED(::MFCreateSample(&allocated_sample))) return false;
    ComPtr<IMFMediaBuffer> out_buf;
    if (FAILED(::MFCreateMemoryBuffer(out_min_size_, &out_buf))) return false;
    allocated_sample->AddBuffer(out_buf.Get());
    odb.pSample = allocated_sample.Get();
  }

  DWORD status = 0;
  HRESULT hr = transform_->ProcessOutput(0, 1, &odb, &status);
  if (odb.pEvents) odb.pEvents->Release();

  if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) {
    return false;
  }
  if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
    if (odb.pSample && odb.pSample != allocated_sample.Get()) {
      odb.pSample->Release();
    }
    ComPtr<IMFMediaType> new_out;
    if (SUCCEEDED(transform_->GetOutputAvailableType(0, 0, &new_out)) && new_out) {
      transform_->SetOutputType(0, new_out.Get(), 0);
    }
    MFT_OUTPUT_STREAM_INFO osi{};
    if (SUCCEEDED(transform_->GetOutputStreamInfo(0, &osi))) {
      out_stream_flags_ = osi.dwFlags;
      out_min_size_ = std::max<DWORD>(osi.cbSize, 1024 * 1024);
    }
    return drain_output_sample(out_pkt);
  }
  if (FAILED(hr) || !odb.pSample) {
    std::fprintf(stderr, "[mf] ProcessOutput failed: 0x%08lX (sample=%p)\n",
                 static_cast<unsigned long>(hr), odb.pSample);
    if (odb.pSample && odb.pSample != allocated_sample.Get()) {
      odb.pSample->Release();
    }
    return false;
  }

  ComPtr<IMFSample> sample_guard;
  if (odb.pSample == allocated_sample.Get()) {
    sample_guard = allocated_sample;
  } else {
    sample_guard.Attach(odb.pSample);
  }

  ComPtr<IMFMediaBuffer> flat;
  if (SUCCEEDED(sample_guard->ConvertToContiguousBuffer(&flat)) && flat) {
    BYTE* ptr = nullptr;
    DWORD cur_len = 0;
    if (SUCCEEDED(flat->Lock(&ptr, nullptr, &cur_len)) && ptr && cur_len > 0) {
      size_t prev = out_pkt.data.size();
      out_pkt.data.resize(prev + cur_len);
      std::memcpy(out_pkt.data.data() + prev, ptr, cur_len);
      flat->Unlock();
    }
  }

  LONGLONG st = 0;
  if (SUCCEEDED(sample_guard->GetSampleTime(&st))) {
    out_pkt.pts_100ns = st;
  }
  UINT32 clean = 0;
  if (SUCCEEDED(sample_guard->GetUINT32(MFSampleExtension_CleanPoint, &clean)) && clean != 0) {
    out_pkt.is_idr = true;
  }
  return true;
}

bool MfEncoder::process_output_sync(EncodedPacket& out_pkt) {
  bool got_any = false;
  for (;;) {
    if (!drain_output_sample(out_pkt)) {
      break;
    }
    got_any = true;
  }
  if (!out_pkt.is_idr && !out_pkt.data.empty()) {
    out_pkt.is_idr = check_annexb_idr(out_pkt.data.data(), out_pkt.data.size());
  }
  return got_any;
}

void MfEncoder::pump_async_events_nowait() {
  if (!is_async_ || !event_gen_) return;
  for (;;) {
    ComPtr<IMFMediaEvent> ev;
    HRESULT ehr = event_gen_->GetEvent(MF_EVENT_FLAG_NO_WAIT, &ev);
    if (FAILED(ehr) || !ev) break;
    MediaEventType met = MEUnknown;
    ev->GetType(&met);
    if (met == METransformNeedInput) {
      ++need_input_credits_;
    } else if (met == METransformHaveOutput) {
      EncodedPacket ready;
      if (drain_output_sample(ready) && !ready.data.empty()) {
        if (!ready.is_idr) {
          ready.is_idr = check_annexb_idr(ready.data.data(), ready.data.size());
        }
        ready_packets_.push_back(std::move(ready));
      }
      if (in_flight_outputs_ > 0) {
        --in_flight_outputs_;
        if (in_flight_outputs_ > 0) {
          first_in_flight_at_ = std::chrono::steady_clock::now();
        }
      }
    } else {
      std::fprintf(stderr, "[mf] async other event: %lu\n", static_cast<unsigned long>(met));
    }
  }
  if (in_flight_outputs_ > 0 && ready_packets_.empty() &&
      std::chrono::steady_clock::now() - first_in_flight_at_ > std::chrono::milliseconds(400)) {
    in_flight_outputs_ = 0;
  }
}

bool MfEncoder::pop_ready_packet(EncodedPacket& out_pkt) {
  if (ready_packets_.empty()) return false;
  out_pkt = std::move(ready_packets_.front());
  ready_packets_.pop_front();
  return !out_pkt.data.empty();
}

bool MfEncoder::poll_encoded_packet(EncodedPacket& out_pkt) {
  out_pkt.data.clear();
  out_pkt.is_idr = false;
  out_pkt.pts_100ns = 0;
  if (!initialized_ || !transform_ || !is_async_) return false;
  pump_async_events_nowait();
  return pop_ready_packet(out_pkt);
}

bool MfEncoder::encode_frame(ID3D11Texture2D* d3d11_nv12_tex,
                             DxgiCapturer* cpu_fallback_capturer,
                             int64_t pts_100ns,
                             EncodedPacket& out_pkt) {
  out_pkt.data.clear();
  out_pkt.is_idr = false;
  out_pkt.pts_100ns = pts_100ns;
  if (!initialized_ || !transform_) return false;

  if (pending_idr_) {
    if (codec_api_) {
      set_variant_ui4(codec_api_.Get(), CODECAPI_AVEncVideoForceKeyFrame, 1);
    }
    pending_idr_ = false;
  }

  auto st_0 = std::chrono::steady_clock::now();
  if (is_async_) {
    // Wait for METransformNeedInput before CopyResource/Flush so an unready 1-in-1-out MFT
    // never triggers useless GPU texture copies that would be discarded on timeout.
    auto need_deadline = st_0 + std::chrono::milliseconds(20);
    for (;;) {
      pump_async_events_nowait();
      if (need_input_credits_ > 0) {
        consecutive_needin_timeouts_ = 0;
        break;
      }
      if (std::chrono::steady_clock::now() >= need_deadline) {
        pop_ready_packet(out_pkt);
        double wait_need_ms = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - st_0).count();
        std::fprintf(stderr, "[mf-slow] waitNeedIn timeout %.1fms (inFlight=%d ready=%zu)\n",
                     wait_need_ms, in_flight_outputs_, ready_packets_.size());
        if (in_flight_outputs_ == 0 && ready_packets_.empty()) {
          if (++consecutive_needin_timeouts_ >= 12) {
            std::fprintf(stderr, "[mf] encoder stalled with no input credits; triggering recovery\n");
            return false;
          }
        } else {
          consecutive_needin_timeouts_ = 0;
        }
        return true;
      }
      std::this_thread::sleep_for(std::chrono::milliseconds(1));
    }
    auto st_needin = std::chrono::steady_clock::now();

    ComPtr<IMFSample> in_sample;
    if (!create_input_sample(d3d11_nv12_tex, cpu_fallback_capturer, pts_100ns, in_sample)) {
      return false;
    }
    auto st_copy = std::chrono::steady_clock::now();

    --need_input_credits_;
    HRESULT hr = transform_->ProcessInput(0, in_sample.Get(), 0);
    if (FAILED(hr)) {
      std::fprintf(stderr, "[mf] async ProcessInput failed: 0x%08lX\n",
                   static_cast<unsigned long>(hr));
      return false;
    }
    auto st_procin = std::chrono::steady_clock::now();
    if (in_flight_outputs_ == 0) {
      first_in_flight_at_ = st_procin;
    }
    ++in_flight_outputs_;

    // Wait boundedly only for DXGI ZeroCopy MFTs (which typically finish within 3-4ms). CrossGPU
    // pipelines encode asynchronously while capture runs in parallel; returning immediately lets poll_encoded_packet()
    // drain on 1ms ticks without stalling cursor polling or the next capture cycle.
    const int wait_ms = (d3d11_input_mode_ == D3D11InputMode::kZeroCopy)
                            ? std::clamp<int>(1000 / std::max<int>(static_cast<int>(fps_), 30) + 6, 14, 22)
                            : 0;
    if (wait_ms > 0) {
      auto wait_deadline = st_procin + std::chrono::milliseconds(wait_ms);
      for (;;) {
        pump_async_events_nowait();
        if (pop_ready_packet(out_pkt)) {
          break;
        }
        if (std::chrono::steady_clock::now() >= wait_deadline) {
          break;
        }
        std::this_thread::sleep_for(std::chrono::milliseconds(1));
      }
    } else {
      pump_async_events_nowait();
      pop_ready_packet(out_pkt);
    }
    auto st_end = std::chrono::steady_clock::now();
    double total_ms = std::chrono::duration<double, std::milli>(st_end - st_0).count();
    if (total_ms > 40.0) {
      double need_ms = std::chrono::duration<double, std::milli>(st_needin - st_0).count();
      double copy_ms = std::chrono::duration<double, std::milli>(st_copy - st_needin).count();
      double in_ms = std::chrono::duration<double, std::milli>(st_procin - st_copy).count();
      double out_ms = std::chrono::duration<double, std::milli>(st_end - st_procin).count();
      std::fprintf(stderr, "[mf-slow] total=%.1fms copy=%.1f waitNeedIn=%.1f procIn=%.1f waitOut=%.1f bytes=%zu\n",
                   total_ms, copy_ms, need_ms, in_ms, out_ms, out_pkt.data.size());
    }
    return true;
  }

  ComPtr<IMFSample> in_sample;
  if (!create_input_sample(d3d11_nv12_tex, cpu_fallback_capturer, pts_100ns, in_sample)) {
    return false;
  }

  HRESULT hr = transform_->ProcessInput(0, in_sample.Get(), 0);
  if (hr == MF_E_NOTACCEPTING) {
    process_output_sync(out_pkt);
    hr = transform_->ProcessInput(0, in_sample.Get(), 0);
  }
  if (FAILED(hr)) {
    std::fprintf(stderr, "[mf] sync ProcessInput failed: 0x%08lX\n",
                 static_cast<unsigned long>(hr));
    return false;
  }

  process_output_sync(out_pkt);
  return true;
}

}  // namespace ldq
