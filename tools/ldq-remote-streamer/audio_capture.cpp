#include "audio_capture.hpp"
#include "protocol.hpp"

#include <windows.h>
#include <audioclient.h>
#if defined(__has_include)
#if __has_include(<audioclientactivationparams.h>)
#include <audioclientactivationparams.h>
#define LDQ_HAS_AUDIO_ACTIVATION_HEADER 1
#endif
#endif
#if !defined(LDQ_HAS_AUDIO_ACTIVATION_HEADER)
#ifndef VIRTUAL_AUDIO_DEVICE_PROCESS_LOOPBACK
#define VIRTUAL_AUDIO_DEVICE_PROCESS_LOOPBACK L"VAD\\Process_Loopback"
typedef enum PROCESS_LOOPBACK_MODE {
  PROCESS_LOOPBACK_MODE_INCLUDE_TARGET_PROCESS_TREE = 0,
  PROCESS_LOOPBACK_MODE_EXCLUDE_TARGET_PROCESS_TREE = 1
} PROCESS_LOOPBACK_MODE;
typedef struct AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS {
  DWORD TargetProcessId;
  PROCESS_LOOPBACK_MODE ProcessLoopbackMode;
} AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS;
typedef enum AUDIOCLIENT_ACTIVATION_TYPE {
  AUDIOCLIENT_ACTIVATION_TYPE_DEFAULT = 0,
  AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK = 1
} AUDIOCLIENT_ACTIVATION_TYPE;
typedef struct AUDIOCLIENT_ACTIVATION_PARAMS {
  AUDIOCLIENT_ACTIVATION_TYPE ActivationType;
  union {
    AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS ProcessLoopbackParams;
  };
} AUDIOCLIENT_ACTIVATION_PARAMS;
#endif
#endif
#include <endpointvolume.h>
#include <mfapi.h>
#include <mferror.h>
#include <mfidl.h>
#include <mftransform.h>
#include <mmdeviceapi.h>
#include <wrl/client.h>
#if defined(__has_include)
#if __has_include(<wrl/implements.h>)
#include <wrl/implements.h>
#define LDQ_HAS_WRL_IMPLEMENTS 1
#endif
#endif

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <memory>
#include <set>
#include <string>
#include <vector>

#pragma comment(lib, "ole32.lib")
#pragma comment(lib, "mfplat.lib")
#pragma comment(lib, "mfuuid.lib")
#pragma comment(lib, "mf.lib")
#pragma comment(lib, "mmdevapi.lib")

namespace ldq {

namespace {

using Microsoft::WRL::ComPtr;

constexpr uint32_t kTargetSampleRate = 48000;
constexpr uint16_t kTargetChannels = 2;
constexpr uint16_t kTargetBits = 16;
constexpr size_t kAacFrameSamples = 1024;
constexpr size_t kAacFrameBytes = kAacFrameSamples * kTargetChannels * (kTargetBits / 8);
constexpr size_t kPcmFallbackFrameBytes = 480 * kTargetChannels * (kTargetBits / 8);  // 10ms @ 48kHz
constexpr int kSilenceHangFrames = 16;

#if defined(LDQ_HAS_WRL_IMPLEMENTS)
class ProcessLoopbackActivationHandler
    : public Microsoft::WRL::RuntimeClass<
          Microsoft::WRL::RuntimeClassFlags<Microsoft::WRL::ClassicCom>,
          Microsoft::WRL::FtmBase,
          IActivateAudioInterfaceCompletionHandler> {
#else
class ProcessLoopbackActivationHandler final : public IActivateAudioInterfaceCompletionHandler {
#endif
 public:
  HANDLE ready_event = nullptr;
  HRESULT activation_hr = E_FAIL;
  ComPtr<IAudioClient> audio_client;

  ProcessLoopbackActivationHandler() {
    ready_event = ::CreateEventW(nullptr, TRUE, FALSE, nullptr);
  }
#if defined(LDQ_HAS_WRL_IMPLEMENTS)
  ~ProcessLoopbackActivationHandler() override {
#else
  virtual ~ProcessLoopbackActivationHandler() {
#endif
    if (ready_event) {
      ::CloseHandle(ready_event);
      ready_event = nullptr;
    }
  }

#if !defined(LDQ_HAS_WRL_IMPLEMENTS)
  STDMETHODIMP QueryInterface(REFIID riid, void** ppv) override {
    if (!ppv) return E_POINTER;
    static constexpr IID kIidAgile = {0x94ea2b94, 0xe9cc, 0x49e0, {0xc0, 0xff, 0xee, 0x64, 0xca, 0x8f, 0x5b, 0x90}};
    if (::IsEqualIID(riid, IID_IUnknown) ||
        ::IsEqualIID(riid, __uuidof(IActivateAudioInterfaceCompletionHandler)) ||
        ::IsEqualIID(riid, kIidAgile)) {
      *ppv = static_cast<IActivateAudioInterfaceCompletionHandler*>(this);
      AddRef();
      return S_OK;
    }
    *ppv = nullptr;
    return E_NOINTERFACE;
  }

  STDMETHODIMP_(ULONG) AddRef() override {
    return ref_count_.fetch_add(1, std::memory_order_relaxed) + 1;
  }

  STDMETHODIMP_(ULONG) Release() override {
    ULONG prev = ref_count_.fetch_sub(1, std::memory_order_acq_rel);
    if (prev == 1) {
      delete this;
      return 0;
    }
    return prev - 1;
  }
#endif

  STDMETHODIMP ActivateCompleted(IActivateAudioInterfaceAsyncOperation* operation) override {
    ComPtr<IUnknown> unk;
    HRESULT op_hr = E_FAIL;
    activation_hr = operation->GetActivateResult(&op_hr, &unk);
    if (SUCCEEDED(activation_hr)) {
      activation_hr = op_hr;
    }
    if (SUCCEEDED(activation_hr) && unk) {
      activation_hr = unk.As(&audio_client);
    }
    if (ready_event) {
      ::SetEvent(ready_event);
    }
    return S_OK;
  }

#if !defined(LDQ_HAS_WRL_IMPLEMENTS)
 private:
  std::atomic<ULONG> ref_count_{1};
#endif
};

std::string utf16_to_utf8(const std::wstring& ws) {
  if (ws.empty()) return {};
  int needed = ::WideCharToMultiByte(CP_UTF8, 0, ws.data(), static_cast<int>(ws.size()), nullptr, 0, nullptr, nullptr);
  if (needed <= 0) return {};
  std::string out(static_cast<size_t>(needed), '\0');
  ::WideCharToMultiByte(CP_UTF8, 0, ws.data(), static_cast<int>(ws.size()), out.data(), needed, nullptr, nullptr);
  return out;
}

std::wstring utf8_to_utf16(const std::string& s) {
  if (s.empty()) return {};
  int needed = ::MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), nullptr, 0);
  if (needed <= 0) return {};
  std::wstring out(static_cast<size_t>(needed), L'\0');
  ::MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), out.data(), needed);
  return out;
}

void elevate_audio_thread_priority(HANDLE& out_avrt_handle) {
  out_avrt_handle = nullptr;
  using AvSetMmThreadFn = HANDLE(WINAPI*)(LPCWSTR, LPDWORD);
  HMODULE avrt = ::LoadLibraryW(L"avrt.dll");
  if (avrt) {
    auto fn = reinterpret_cast<AvSetMmThreadFn>(::GetProcAddress(avrt, "AvSetMmThreadCharacteristicsW"));
    if (fn) {
      DWORD task_idx = 0;
      out_avrt_handle = fn(L"Pro Audio", &task_idx);
    }
  }
  if (!out_avrt_handle) {
    ::SetThreadPriority(::GetCurrentThread(), THREAD_PRIORITY_ABOVE_NORMAL);
  }
}

void revert_audio_thread_priority(HANDLE avrt_handle) {
  if (!avrt_handle) return;
  using AvRevertFn = BOOL(WINAPI*)(HANDLE);
  HMODULE avrt = ::GetModuleHandleW(L"avrt.dll");
  if (avrt) {
    auto fn = reinterpret_cast<AvRevertFn>(::GetProcAddress(avrt, "AvRevertMmThreadCharacteristics"));
    if (fn) fn(avrt_handle);
  }
}

bool set_device_mute_by_id(IMMDeviceEnumerator* enumerator, const std::wstring& dev_id, BOOL mute, bool* out_changed = nullptr) {
  if (!enumerator || dev_id.empty()) return false;
  ComPtr<IMMDevice> dev;
  if (FAILED(enumerator->GetDevice(dev_id.c_str(), &dev)) || !dev) {
    return false;
  }
  ComPtr<IAudioEndpointVolume> epv;
  if (FAILED(dev->Activate(__uuidof(IAudioEndpointVolume), CLSCTX_ALL, nullptr, reinterpret_cast<void**>(epv.GetAddressOf()))) || !epv) {
    return false;
  }
  BOOL cur_muted = FALSE;
  if (FAILED(epv->GetMute(&cur_muted))) {
    return false;
  }
  if (cur_muted == mute) {
    if (out_changed) *out_changed = false;
    return true;
  }
  if (SUCCEEDED(epv->SetMute(mute, nullptr))) {
    if (out_changed) *out_changed = true;
    return true;
  }
  return false;
}

std::vector<std::wstring> collect_default_render_endpoint_ids(IMMDeviceEnumerator* enumerator) {
  std::vector<std::wstring> ids;
  if (!enumerator) return ids;
  const ERole roles[] = {eConsole, eMultimedia, eCommunications};
  std::set<std::wstring> seen;
  for (ERole role : roles) {
    ComPtr<IMMDevice> dev;
    if (FAILED(enumerator->GetDefaultAudioEndpoint(eRender, role, &dev)) || !dev) {
      continue;
    }
    LPWSTR raw_id = nullptr;
    if (SUCCEEDED(dev->GetId(&raw_id)) && raw_id) {
      std::wstring id(raw_id);
      ::CoTaskMemFree(raw_id);
      if (seen.insert(id).second) {
        ids.push_back(std::move(id));
      }
    }
  }
  return ids;
}

bool format_is_float(const WAVEFORMATEX* fmt) {
  if (!fmt) return false;
  if (fmt->wFormatTag == WAVE_FORMAT_IEEE_FLOAT) return true;
  if (fmt->wFormatTag == WAVE_FORMAT_EXTENSIBLE && fmt->cbSize >= 22) {
    const auto* ext = reinterpret_cast<const WAVEFORMATEXTENSIBLE*>(fmt);
    return ::IsEqualGUID(ext->SubFormat, KSDATAFORMAT_SUBTYPE_IEEE_FLOAT) != FALSE;
  }
  return false;
}

bool format_is_pcm16(const WAVEFORMATEX* fmt) {
  if (!fmt || fmt->wBitsPerSample != 16) return false;
  if (fmt->wFormatTag == WAVE_FORMAT_PCM) return true;
  if (fmt->wFormatTag == WAVE_FORMAT_EXTENSIBLE && fmt->cbSize >= 22) {
    const auto* ext = reinterpret_cast<const WAVEFORMATEXTENSIBLE*>(fmt);
    return ::IsEqualGUID(ext->SubFormat, KSDATAFORMAT_SUBTYPE_PCM) != FALSE;
  }
  return false;
}

inline int16_t float_to_i16(float v) {
  float clamped = std::clamp(v, -1.0f, 1.0f);
  int32_t scaled = static_cast<int32_t>(std::lrintf(clamped * 32767.0f));
  return static_cast<int16_t>(std::clamp<int32_t>(scaled, -32768, 32767));
}

void convert_and_resample_to_48k_stereo_s16(
    const uint8_t* src,
    uint32_t frames,
    const WAVEFORMATEX* fmt,
    bool is_silent,
    std::vector<uint8_t>& out_pcm,
    bool& out_has_nonzero) {
  out_has_nonzero = false;
  if (frames == 0 || !fmt) return;

  if (is_silent || !src) {
    uint32_t out_frames = (fmt->nSamplesPerSec == kTargetSampleRate)
                              ? frames
                              : static_cast<uint32_t>((static_cast<uint64_t>(frames) * kTargetSampleRate + fmt->nSamplesPerSec - 1) / fmt->nSamplesPerSec);
    out_pcm.insert(out_pcm.end(), static_cast<size_t>(out_frames) * 4, 0);
    return;
  }

  // Fast path: already 48kHz stereo 16-bit PCM (standard for Process Loopback).
  if (fmt->nSamplesPerSec == kTargetSampleRate && fmt->nChannels == 2 && format_is_pcm16(fmt)) {
    const size_t bytes = static_cast<size_t>(frames) * 4;
    const int16_t* s = reinterpret_cast<const int16_t*>(src);
    for (size_t i = 0; i < static_cast<size_t>(frames) * 2; ++i) {
      if (s[i] != 0) {
        out_has_nonzero = true;
        break;
      }
    }
    out_pcm.insert(out_pcm.end(), src, src + bytes);
    return;
  }

  // General conversion from device mix format (float32 / s16, mono/multi-ch, any sample rate).
  const uint16_t ch = std::max<uint16_t>(1, fmt->nChannels);
  const bool is_f32 = format_is_float(fmt);
  const bool is_s16 = format_is_pcm16(fmt);
  if (!is_f32 && !is_s16) {
    uint32_t out_frames = static_cast<uint32_t>((static_cast<uint64_t>(frames) * kTargetSampleRate) / std::max<DWORD>(1, fmt->nSamplesPerSec));
    out_pcm.insert(out_pcm.end(), static_cast<size_t>(out_frames) * 4, 0);
    return;
  }

  auto read_lr = [&](uint32_t idx, float& l, float& r) {
    if (is_f32) {
      const float* f = reinterpret_cast<const float*>(src) + static_cast<size_t>(idx) * ch;
      l = f[0];
      r = (ch > 1) ? f[1] : f[0];
    } else {
      const int16_t* s = reinterpret_cast<const int16_t*>(src) + static_cast<size_t>(idx) * ch;
      l = static_cast<float>(s[0]) / 32768.0f;
      r = static_cast<float>((ch > 1) ? s[1] : s[0]) / 32768.0f;
    }
  };

  const uint32_t src_rate = std::max<uint32_t>(1, fmt->nSamplesPerSec);
  const uint32_t out_frames = (src_rate == kTargetSampleRate)
                                  ? frames
                                  : std::max<uint32_t>(1, static_cast<uint32_t>((static_cast<uint64_t>(frames) * kTargetSampleRate + src_rate / 2) / src_rate));
  const size_t base_off = out_pcm.size();
  out_pcm.resize(base_off + static_cast<size_t>(out_frames) * 4);
  int16_t* dst = reinterpret_cast<int16_t*>(out_pcm.data() + base_off);

  for (uint32_t i = 0; i < out_frames; ++i) {
    float l = 0.0f, r = 0.0f;
    if (src_rate == kTargetSampleRate || frames == 1) {
      read_lr(std::min(i, frames - 1), l, r);
    } else {
      double pos = (static_cast<double>(i) * static_cast<double>(frames - 1)) / std::max<uint32_t>(1, out_frames - 1);
      uint32_t idx0 = static_cast<uint32_t>(pos);
      uint32_t idx1 = std::min(idx0 + 1, frames - 1);
      float frac = static_cast<float>(pos - idx0);
      float l0 = 0.0f, r0 = 0.0f, l1 = 0.0f, r1 = 0.0f;
      read_lr(idx0, l0, r0);
      read_lr(idx1, l1, r1);
      l = l0 + (l1 - l0) * frac;
      r = r0 + (r1 - r0) * frac;
    }
    int16_t sl = float_to_i16(l);
    int16_t sr = float_to_i16(r);
    if (sl != 0 || sr != 0) out_has_nonzero = true;
    dst[i * 2] = sl;
    dst[i * 2 + 1] = sr;
  }
}

struct MfAacEncoder {
  ComPtr<IMFTransform> mft;
  MFT_OUTPUT_STREAM_INFO osi{};
  std::vector<uint8_t> asc{0x11, 0x90};
  int64_t pts_100ns = 0;
  bool active = false;

  bool init() {
    MFT_REGISTER_TYPE_INFO in_info{MFMediaType_Audio, MFAudioFormat_PCM};
    MFT_REGISTER_TYPE_INFO out_info{MFMediaType_Audio, MFAudioFormat_AAC};
    IMFActivate** acts = nullptr;
    UINT32 count = 0;
    HRESULT hr = ::MFTEnumEx(
        MFT_CATEGORY_AUDIO_ENCODER,
        MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER,
        &in_info,
        &out_info,
        &acts,
        &count);
    if (FAILED(hr) || count == 0 || !acts) {
      return false;
    }

    hr = acts[0]->ActivateObject(IID_PPV_ARGS(&mft));
    for (UINT32 i = 0; i < count; ++i) {
      acts[i]->Release();
    }
    ::CoTaskMemFree(acts);
    if (FAILED(hr) || !mft) {
      mft.Reset();
      return false;
    }

    ComPtr<IMFMediaType> in_mt;
    ::MFCreateMediaType(&in_mt);
    in_mt->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio);
    in_mt->SetGUID(MF_MT_SUBTYPE, MFAudioFormat_PCM);
    in_mt->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, kTargetChannels);
    in_mt->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, kTargetSampleRate);
    in_mt->SetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, kTargetBits);
    in_mt->SetUINT32(MF_MT_AUDIO_BLOCK_ALIGNMENT, kTargetChannels * (kTargetBits / 8));
    in_mt->SetUINT32(MF_MT_AUDIO_AVG_BYTES_PER_SECOND, kTargetSampleRate * kTargetChannels * (kTargetBits / 8));
    if (FAILED(mft->SetInputType(0, in_mt.Get(), 0))) {
      mft.Reset();
      return false;
    }

    ComPtr<IMFMediaType> out_mt;
    ::MFCreateMediaType(&out_mt);
    out_mt->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio);
    out_mt->SetGUID(MF_MT_SUBTYPE, MFAudioFormat_AAC);
    out_mt->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, kTargetChannels);
    out_mt->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, kTargetSampleRate);
    out_mt->SetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, kTargetBits);
    out_mt->SetUINT32(MF_MT_AUDIO_AVG_BYTES_PER_SECOND, 24000);  // 192 kbps
    out_mt->SetUINT32(MF_MT_AAC_PAYLOAD_TYPE, 0);
    out_mt->SetUINT32(MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION, 0x29);
    if (FAILED(mft->SetOutputType(0, out_mt.Get(), 0))) {
      mft.Reset();
      return false;
    }

    ComPtr<IMFMediaType> neg_out;
    if (SUCCEEDED(mft->GetOutputCurrentType(0, &neg_out)) && neg_out) {
      UINT8 ud[64]{};
      UINT32 ud_len = 0;
      if (SUCCEEDED(neg_out->GetBlob(MF_MT_USER_DATA, ud, sizeof(ud), &ud_len)) && ud_len > 12) {
        // HEAACWAVEINFO is 12 bytes followed by MPEG-4 AudioSpecificConfig bytes.
        asc.assign(ud + 12, ud + ud_len);
      } else if (ud_len >= 2) {
        asc.assign(ud + ud_len - 2, ud + ud_len);
      }
    }

    mft->GetOutputStreamInfo(0, &osi);
    mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
    mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
    active = true;
    return true;
  }

  bool encode_frame(const uint8_t* pcm_bytes, size_t len, std::vector<std::vector<uint8_t>>& out_frames) {
    if (!active || !mft || len != kAacFrameBytes) return false;
    ComPtr<IMFSample> in_s;
    ComPtr<IMFMediaBuffer> in_b;
    if (FAILED(::MFCreateMemoryBuffer(static_cast<DWORD>(len), &in_b)) || !in_b) return false;
    BYTE* dst = nullptr;
    if (FAILED(in_b->Lock(&dst, nullptr, nullptr))) return false;
    std::memcpy(dst, pcm_bytes, len);
    in_b->Unlock();
    in_b->SetCurrentLength(static_cast<DWORD>(len));
    if (FAILED(::MFCreateSample(&in_s)) || !in_s) return false;
    in_s->AddBuffer(in_b.Get());

    const LONGLONG dur = static_cast<LONGLONG>(kAacFrameSamples) * 10000000LL / kTargetSampleRate;
    in_s->SetSampleTime(pts_100ns);
    in_s->SetSampleDuration(dur);
    pts_100ns += dur;

    HRESULT hr = mft->ProcessInput(0, in_s.Get(), 0);
    if (FAILED(hr)) return false;

    for (;;) {
      MFT_OUTPUT_DATA_BUFFER odb{};
      ComPtr<IMFSample> out_s;
      const bool mft_allocates = (osi.dwFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES) != 0;
      if (!mft_allocates) {
        ComPtr<IMFMediaBuffer> out_b;
        DWORD alloc_bytes = osi.cbSize > 0 ? osi.cbSize : 4096;
        if (FAILED(::MFCreateMemoryBuffer(alloc_bytes, &out_b)) || FAILED(::MFCreateSample(&out_s))) {
          return false;
        }
        out_s->AddBuffer(out_b.Get());
        odb.pSample = out_s.Get();
      }
      DWORD status = 0;
      HRESULT po = mft->ProcessOutput(0, 1, &odb, &status);
      if (odb.pEvents) odb.pEvents->Release();
      if (po == MF_E_TRANSFORM_NEED_MORE_INPUT) {
        if (mft_allocates && odb.pSample) odb.pSample->Release();
        break;
      }
      if (FAILED(po) || !odb.pSample) {
        if (mft_allocates && odb.pSample) odb.pSample->Release();
        break;
      }
      ComPtr<IMFMediaBuffer> flat;
      if (SUCCEEDED(odb.pSample->ConvertToContiguousBuffer(&flat)) && flat) {
        BYTE* ptr = nullptr;
        DWORD out_len = 0;
        if (SUCCEEDED(flat->Lock(&ptr, nullptr, &out_len)) && ptr && out_len > 0) {
          out_frames.emplace_back(ptr, ptr + out_len);
          flat->Unlock();
        }
      }
      if (mft_allocates) {
        odb.pSample->Release();
      }
    }
    return true;
  }
};

struct WasapiCapturer {
  ComPtr<IAudioClient> client;
  ComPtr<IAudioCaptureClient> capture;
  HANDLE event_handle = nullptr;
  WAVEFORMATEX* mix_fmt = nullptr;
  WAVEFORMATEX pcm_fmt{};
  bool is_process_loopback = false;

  ~WasapiCapturer() {
    close();
  }

  void close() {
    if (client) {
      client->Stop();
    }
    capture.Reset();
    client.Reset();
    if (mix_fmt) {
      ::CoTaskMemFree(mix_fmt);
      mix_fmt = nullptr;
    }
    if (event_handle) {
      ::CloseHandle(event_handle);
      event_handle = nullptr;
    }
  }

  bool init_process_loopback() {
    AUDIOCLIENT_ACTIVATION_PARAMS params{};
    params.ActivationType = AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK;
    params.ProcessLoopbackParams.ProcessLoopbackMode = PROCESS_LOOPBACK_MODE_EXCLUDE_TARGET_PROCESS_TREE;
    params.ProcessLoopbackParams.TargetProcessId = ::GetCurrentProcessId();

    PROPVARIANT pv{};
    pv.vt = VT_BLOB;
    pv.blob.cbSize = sizeof(params);
    pv.blob.pBlobData = reinterpret_cast<BYTE*>(&params);

#if defined(LDQ_HAS_WRL_IMPLEMENTS)
    auto handler = Microsoft::WRL::Make<ProcessLoopbackActivationHandler>();
#else
    ComPtr<ProcessLoopbackActivationHandler> handler;
    handler.Attach(new ProcessLoopbackActivationHandler());
#endif
    ComPtr<IActivateAudioInterfaceAsyncOperation> async_op;
    HRESULT hr = ::ActivateAudioInterfaceAsync(
        VIRTUAL_AUDIO_DEVICE_PROCESS_LOOPBACK,
        __uuidof(IAudioClient),
        &pv,
        handler.Get(),
        &async_op);
    if (FAILED(hr) || !handler->ready_event) {
      return false;
    }
    if (::WaitForSingleObject(handler->ready_event, 3000) != WAIT_OBJECT_0 ||
        FAILED(handler->activation_hr) ||
        !handler->audio_client) {
      return false;
    }

    pcm_fmt = {};
    pcm_fmt.wFormatTag = WAVE_FORMAT_PCM;
    pcm_fmt.nChannels = kTargetChannels;
    pcm_fmt.nSamplesPerSec = kTargetSampleRate;
    pcm_fmt.wBitsPerSample = kTargetBits;
    pcm_fmt.nBlockAlign = kTargetChannels * (kTargetBits / 8);
    pcm_fmt.nAvgBytesPerSec = kTargetSampleRate * pcm_fmt.nBlockAlign;

    hr = handler->audio_client->Initialize(
        AUDCLNT_SHAREMODE_SHARED,
        AUDCLNT_STREAMFLAGS_LOOPBACK | AUDCLNT_STREAMFLAGS_EVENTCALLBACK,
        200000,  // 20ms
        0,
        &pcm_fmt,
        nullptr);
    if (FAILED(hr)) {
      return false;
    }

    event_handle = ::CreateEventW(nullptr, FALSE, FALSE, nullptr);
    if (!event_handle || FAILED(handler->audio_client->SetEventHandle(event_handle))) {
      close();
      return false;
    }
    if (FAILED(handler->audio_client->GetService(IID_PPV_ARGS(&capture))) || !capture) {
      close();
      return false;
    }
    if (FAILED(handler->audio_client->Start())) {
      close();
      return false;
    }
    client = handler->audio_client;
    is_process_loopback = true;
    return true;
  }

  bool init_standard_loopback(IMMDeviceEnumerator* enumerator) {
    if (!enumerator) return false;
    ComPtr<IMMDevice> dev;
    if (FAILED(enumerator->GetDefaultAudioEndpoint(eRender, eConsole, &dev)) || !dev) {
      return false;
    }
    if (FAILED(dev->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr, reinterpret_cast<void**>(client.GetAddressOf()))) || !client) {
      close();
      return false;
    }
    if (FAILED(client->GetMixFormat(&mix_fmt)) || !mix_fmt) {
      close();
      return false;
    }
    HRESULT hr = client->Initialize(
        AUDCLNT_SHAREMODE_SHARED,
        AUDCLNT_STREAMFLAGS_LOOPBACK,
        200000,
        0,
        mix_fmt,
        nullptr);
    if (FAILED(hr)) {
      close();
      return false;
    }
    if (FAILED(client->GetService(IID_PPV_ARGS(&capture))) || !capture) {
      close();
      return false;
    }
    if (FAILED(client->Start())) {
      close();
      return false;
    }
    is_process_loopback = false;
    return true;
  }

  bool init(IMMDeviceEnumerator* enumerator) {
    close();
    if (init_process_loopback()) {
      return true;
    }
    return init_standard_loopback(enumerator);
  }

  const WAVEFORMATEX* active_format() const {
    return is_process_loopback ? &pcm_fmt : mix_fmt;
  }
};

}  // namespace

std::wstring HostAudioMuteGuard::backup_file_path() {
  wchar_t prog_data[MAX_PATH]{};
  DWORD len = ::GetEnvironmentVariableW(L"ProgramData", prog_data, MAX_PATH);
  if (len > 0 && len < MAX_PATH - 32) {
    std::wstring dir = std::wstring(prog_data) + L"\\ldq-remote";
    ::CreateDirectoryW(dir.c_str(), nullptr);
    return dir + L"\\audio_mute_backup.txt";
  }
  wchar_t tmp[MAX_PATH]{};
  ::GetTempPathW(MAX_PATH, tmp);
  return std::wstring(tmp) + L"ldq-audio-mute-backup.txt";
}

void HostAudioMuteGuard::delete_backup_file() {
  ::DeleteFileW(backup_file_path().c_str());
}

void HostAudioMuteGuard::persist_backup() {
  if (muted_ids_.empty()) {
    delete_backup_file();
    return;
  }
  std::string body;
  for (const auto& id : muted_ids_) {
    std::string u8 = utf16_to_utf8(id);
    if (!u8.empty()) {
      body += u8;
      body.push_back('\n');
    }
  }
  std::wstring path = backup_file_path();
  std::wstring tmp = path + L".tmp";
  HANDLE hf = ::CreateFileW(
      tmp.c_str(),
      GENERIC_WRITE,
      0,
      nullptr,
      CREATE_ALWAYS,
      FILE_ATTRIBUTE_NORMAL | FILE_FLAG_WRITE_THROUGH,
      nullptr);
  if (hf == INVALID_HANDLE_VALUE) return;
  DWORD written = 0;
  BOOL ok = body.empty() || ::WriteFile(hf, body.data(), static_cast<DWORD>(body.size()), &written, nullptr);
  if (ok) ::FlushFileBuffers(hf);
  ::CloseHandle(hf);
  if (!ok) {
    ::DeleteFileW(tmp.c_str());
    return;
  }
  if (!::MoveFileExW(tmp.c_str(), path.c_str(), MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH)) {
    ::DeleteFileW(tmp.c_str());
  }
}

void HostAudioMuteGuard::restore_backup_if_present() {
  std::wstring path = backup_file_path();
  HANDLE hf = ::CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ, nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (hf == INVALID_HANDLE_VALUE) {
    return;
  }
  std::string data;
  char buf[1024];
  DWORD nread = 0;
  while (::ReadFile(hf, buf, sizeof(buf), &nread, nullptr) && nread > 0) {
    data.append(buf, buf + nread);
    if (data.size() > 65536) break;
  }
  ::CloseHandle(hf);

  ComPtr<IMMDeviceEnumerator> enumerator;
  if (SUCCEEDED(::CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, IID_PPV_ARGS(&enumerator))) && enumerator) {
    size_t pos = 0;
    while (pos < data.size()) {
      size_t end = data.find('\n', pos);
      if (end == std::string::npos) end = data.size();
      std::string line = data.substr(pos, end - pos);
      while (!line.empty() && (line.back() == '\r' || line.back() == ' ')) line.pop_back();
      if (!line.empty()) {
        std::wstring dev_id = utf8_to_utf16(line);
        bool changed = false;
        if (set_device_mute_by_id(enumerator.Get(), dev_id, FALSE, &changed) && changed) {
          std::printf("[audio] restored unmuted speaker from backup: %s\n", line.c_str());
        }
      }
      pos = end + 1;
    }
  }
  delete_backup_file();
}

HostAudioMuteGuard::~HostAudioMuteGuard() {
  restore_all();
}

void HostAudioMuteGuard::set_muted_for_remote(bool enabled) {
  if (!enabled) {
    restore_all();
    return;
  }
  enabled_ = true;
  sync_active_endpoints();
}

void HostAudioMuteGuard::sync_active_endpoints() {
  if (!enabled_) return;
  ComPtr<IMMDeviceEnumerator> enumerator;
  if (FAILED(::CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, IID_PPV_ARGS(&enumerator))) || !enumerator) {
    return;
  }

  std::vector<std::wstring> active_ids = collect_default_render_endpoint_ids(enumerator.Get());
  std::set<std::wstring> active_set(active_ids.begin(), active_ids.end());
  std::set<std::wstring> tracked_set(muted_ids_.begin(), muted_ids_.end());

  bool list_changed = false;
  // Unmute devices that are no longer default playback endpoints (e.g. topology changed mid-session).
  for (auto it = muted_ids_.begin(); it != muted_ids_.end();) {
    if (active_set.find(*it) == active_set.end()) {
      set_device_mute_by_id(enumerator.Get(), *it, FALSE);
      it = muted_ids_.erase(it);
      list_changed = true;
    } else {
      ++it;
    }
  }

  // Mute any newly active unmuted default endpoints and back up our ownership before muting.
  for (const auto& id : active_ids) {
    if (tracked_set.find(id) != tracked_set.end()) {
      continue;
    }
    ComPtr<IMMDevice> dev;
    ComPtr<IAudioEndpointVolume> epv;
    if (FAILED(enumerator->GetDevice(id.c_str(), &dev)) || !dev) continue;
    if (FAILED(dev->Activate(__uuidof(IAudioEndpointVolume), CLSCTX_ALL, nullptr, reinterpret_cast<void**>(epv.GetAddressOf()))) || !epv) continue;
    BOOL cur_muted = FALSE;
    if (FAILED(epv->GetMute(&cur_muted)) || cur_muted == TRUE) {
      // User already muted this endpoint before remote session; do not claim or later unmute it.
      continue;
    }
    muted_ids_.push_back(id);
    list_changed = true;
    persist_backup();
    if (SUCCEEDED(epv->SetMute(TRUE, nullptr))) {
      std::printf("[audio] muted Windows default speaker for remote session (%s)\n", utf16_to_utf8(id).c_str());
      std::fflush(stdout);
    } else {
      muted_ids_.pop_back();
      persist_backup();
    }
  }

  if (list_changed) {
    persist_backup();
  }
}

void HostAudioMuteGuard::restore_all() {
  enabled_ = false;
  if (muted_ids_.empty()) {
    delete_backup_file();
    return;
  }
  ComPtr<IMMDeviceEnumerator> enumerator;
  if (SUCCEEDED(::CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, IID_PPV_ARGS(&enumerator))) && enumerator) {
    for (const auto& id : muted_ids_) {
      bool changed = false;
      if (set_device_mute_by_id(enumerator.Get(), id, FALSE, &changed) && changed) {
        std::printf("[audio] unmuted Windows speaker (%s)\n", utf16_to_utf8(id).c_str());
        std::fflush(stdout);
      }
    }
  }
  muted_ids_.clear();
  delete_backup_file();
}

AudioStreamSession::~AudioStreamSession() {
  stop();
}

void AudioStreamSession::start(SendPacketFn send_fn) {
  std::lock_guard<std::mutex> lk(lifecycle_mu_);
  if (running_.load()) {
    return;
  }
  stop_requested_.store(false);
  running_.store(true);
  worker_ = std::thread([this, fn = std::move(send_fn)]() mutable {
    worker_loop(std::move(fn));
    running_.store(false);
  });
}

void AudioStreamSession::stop() {
  std::thread to_join;
  {
    std::lock_guard<std::mutex> lk(lifecycle_mu_);
    stop_requested_.store(true);
    if (worker_.joinable()) {
      to_join = std::move(worker_);
    }
  }
  if (to_join.joinable()) {
    to_join.join();
  }
  running_.store(false);
}

void AudioStreamSession::worker_loop(SendPacketFn send_fn) {
  HRESULT co_hr = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  const bool com_init = (co_hr == S_OK || co_hr == S_FALSE);
  const bool mf_init = SUCCEEDED(::MFStartup(MF_VERSION));
  HANDLE avrt_handle = nullptr;
  elevate_audio_thread_priority(avrt_handle);

  {
    HostAudioMuteGuard mute_guard;
    mute_guard.set_muted_for_remote(true);

    ComPtr<IMMDeviceEnumerator> enumerator;
    ::CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, IID_PPV_ARGS(&enumerator));

    MfAacEncoder aac_enc;
    const bool use_aac = mf_init && aac_enc.init();
    const uint8_t codec = use_aac ? AUDIO_CODEC_AAC : AUDIO_CODEC_PCM_S16;

    // Send MSG_AUDIO_INFO cleanly so Android prepares MediaCodec + AudioTrack immediately.
    std::vector<uint8_t> info_pkt;
    const std::vector<uint8_t>& cfg = use_aac ? aac_enc.asc : std::vector<uint8_t>{};
    info_pkt.resize(8 + cfg.size());
    info_pkt[0] = codec;
    write_u32be(info_pkt.data() + 1, kTargetSampleRate);
    info_pkt[5] = static_cast<uint8_t>(kTargetChannels);
    info_pkt[6] = static_cast<uint8_t>(kTargetBits);
    info_pkt[7] = static_cast<uint8_t>(cfg.size());
    if (!cfg.empty()) {
      std::memcpy(info_pkt.data() + 8, cfg.data(), cfg.size());
    }
    if (!send_fn(MSG_AUDIO_INFO, info_pkt.data(), info_pkt.size())) {
      stop_requested_.store(true);
    }
    std::printf("[audio] stream started (codec=%s, 48kHz stereo, asc=%zu bytes)\n",
                use_aac ? "AAC-LC" : "PCM-S16", cfg.size());
    std::fflush(stdout);

    WasapiCapturer capturer;
    bool cap_ready = capturer.init(enumerator.Get());
    if (!cap_ready) {
      std::fprintf(stderr, "[audio] initial WASAPI loopback init failed; retrying...\n");
    }

    const size_t chunk_bytes = use_aac ? kAacFrameBytes : kPcmFallbackFrameBytes;
    std::vector<uint8_t> pcm_acc;
    pcm_acc.reserve(chunk_bytes * 4);
    std::vector<std::vector<uint8_t>> encoded_frames;
    uint32_t audio_seq = 0;
    int hang_frames = 0;
    bool was_silent = true;
    bool pending_discontinuity = false;

    auto start_tp = std::chrono::steady_clock::now();
    auto last_mute_sync = start_tp;

    while (!stop_requested_.load()) {
      auto now = std::chrono::steady_clock::now();
      if (now - last_mute_sync >= std::chrono::milliseconds(400)) {
        last_mute_sync = now;
        mute_guard.sync_active_endpoints();
      }

      if (!cap_ready) {
        std::this_thread::sleep_for(std::chrono::milliseconds(200));
        cap_ready = capturer.init(enumerator.Get());
        continue;
      }

      if (capturer.event_handle) {
        ::WaitForSingleObject(capturer.event_handle, 20);
      } else {
        std::this_thread::sleep_for(std::chrono::milliseconds(10));
      }
      if (stop_requested_.load()) break;

      UINT32 packet_frames = 0;
      HRESULT next_hr = capturer.capture->GetNextPacketSize(&packet_frames);
      if (next_hr == AUDCLNT_E_DEVICE_INVALIDATED || FAILED(next_hr)) {
        capturer.close();
        cap_ready = false;
        continue;
      }

      while (!stop_requested_.load() && packet_frames > 0) {
        BYTE* raw_data = nullptr;
        UINT32 num_frames = 0;
        DWORD flags = 0;
        HRESULT gb_hr = capturer.capture->GetBuffer(&raw_data, &num_frames, &flags, nullptr, nullptr);
        if (gb_hr == AUDCLNT_E_DEVICE_INVALIDATED) {
          capturer.close();
          cap_ready = false;
          break;
        }
        if (FAILED(gb_hr)) {
          break;
        }

        const bool is_silent_flag = (flags & AUDCLNT_BUFFERFLAGS_SILENT) != 0;
        if (num_frames > 0) {
          std::vector<uint8_t> temp;
          bool has_nonzero = false;
          convert_and_resample_to_48k_stereo_s16(
              raw_data, num_frames, capturer.active_format(), is_silent_flag, temp, has_nonzero);
          if (has_nonzero) {
            if (was_silent) {
              pcm_acc.clear();
              pending_discontinuity = true;
              was_silent = false;
            }
            hang_frames = kSilenceHangFrames;
            pcm_acc.insert(pcm_acc.end(), temp.begin(), temp.end());
          } else if (hang_frames > 0) {
            pcm_acc.insert(pcm_acc.end(), temp.begin(), temp.end());
          } else {
            was_silent = true;
            pcm_acc.clear();
          }
        }

        capturer.capture->ReleaseBuffer(num_frames);
        if (FAILED(capturer.capture->GetNextPacketSize(&packet_frames))) {
          break;
        }
      }

      while (!stop_requested_.load() && pcm_acc.size() >= chunk_bytes) {
        const bool keep_sending = !was_silent || hang_frames > 0;
        if (keep_sending && use_aac) {
          encoded_frames.clear();
          aac_enc.encode_frame(pcm_acc.data(), chunk_bytes, encoded_frames);
          for (const auto& frame : encoded_frames) {
            uint64_t pts_us = static_cast<uint64_t>(
                std::chrono::duration_cast<std::chrono::microseconds>(
                    std::chrono::steady_clock::now() - start_tp)
                    .count());
            std::vector<uint8_t> pkt(13 + frame.size());
            write_u64be(pkt.data() + 0, pts_us);
            write_u32be(pkt.data() + 8, ++audio_seq);
            pkt[12] = pending_discontinuity ? AUDIO_FLAG_DISCONTINUITY : 0;
            pending_discontinuity = false;
            std::memcpy(pkt.data() + 13, frame.data(), frame.size());
            if (!send_fn(MSG_AUDIO_FRAME, pkt.data(), pkt.size())) {
              stop_requested_.store(true);
              break;
            }
          }
        } else if (keep_sending) {
          uint64_t pts_us = static_cast<uint64_t>(
              std::chrono::duration_cast<std::chrono::microseconds>(
                  std::chrono::steady_clock::now() - start_tp)
                  .count());
          std::vector<uint8_t> pkt(13 + chunk_bytes);
          write_u64be(pkt.data() + 0, pts_us);
          write_u32be(pkt.data() + 8, ++audio_seq);
          pkt[12] = pending_discontinuity ? AUDIO_FLAG_DISCONTINUITY : 0;
          pending_discontinuity = false;
          std::memcpy(pkt.data() + 13, pcm_acc.data(), chunk_bytes);
          if (!send_fn(MSG_AUDIO_FRAME, pkt.data(), pkt.size())) {
            stop_requested_.store(true);
          }
        }

        if (hang_frames > 0) {
          --hang_frames;
          if (hang_frames == 0) {
            was_silent = true;
          }
        }
        pcm_acc.erase(pcm_acc.begin(), pcm_acc.begin() + static_cast<ptrdiff_t>(chunk_bytes));
      }
    }

    capturer.close();
    mute_guard.restore_all();
    std::printf("[audio] stream stopped\n");
    std::fflush(stdout);
  }

  revert_audio_thread_priority(avrt_handle);
  if (mf_init) ::MFShutdown();
  if (com_init) ::CoUninitialize();
}

int AudioStreamSession::run_self_test() {
  HRESULT co_hr = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  const bool com_init = (co_hr == S_OK || co_hr == S_FALSE);
  const bool mf_init = SUCCEEDED(::MFStartup(MF_VERSION));
  int rc = 0;

  {
    ComPtr<IMMDeviceEnumerator> enumerator;
    HRESULT en_hr = ::CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, IID_PPV_ARGS(&enumerator));
    WasapiCapturer cap;
    bool cap_ok = SUCCEEDED(en_hr) && cap.init(enumerator.Get());
    MfAacEncoder enc;
    bool enc_ok = mf_init && enc.init();
    std::vector<std::vector<uint8_t>> out;
    if (enc_ok) {
      std::vector<uint8_t> zeros(kAacFrameBytes, 0);
      for (int i = 0; i < 4; ++i) {
        enc.encode_frame(zeros.data(), zeros.size(), out);
      }
    }
    if (!cap_ok || !enc_ok || out.empty()) {
      std::fprintf(stderr, "[audio-test] FAILED cap=%d proc_loopback=%d enc=%d out_frames=%zu\n",
                   cap_ok ? 1 : 0, cap.is_process_loopback ? 1 : 0, enc_ok ? 1 : 0, out.size());
      rc = 1;
    } else {
      std::printf("[audio-test] PASS proc_loopback=%d aac_frames=%zu asc_len=%zu\n",
                  cap.is_process_loopback ? 1 : 0, out.size(), enc.asc.size());
    }
  }

  if (mf_init) ::MFShutdown();
  if (com_init) ::CoUninitialize();
  return rc;
}

}  // namespace ldq
