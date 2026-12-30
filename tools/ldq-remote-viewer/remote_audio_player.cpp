#include "remote_audio_player.hpp"
#include "viewer_log.hpp"

#include <audioclient.h>
#include <mfapi.h>
#include <mferror.h>
#include <mfidl.h>
#include <mftransform.h>
#include <mmdeviceapi.h>
#include <wrl/client.h>

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <cstring>
#include <string>
#include <vector>

using Microsoft::WRL::ComPtr;

namespace ldq_viewer::stream {

namespace {

// Windows SDK AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM / SRC_DEFAULT_QUALITY fallback defines for MinGW.
#ifndef AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM
#define AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM 0x80000000
#endif
#ifndef AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY
#define AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY 0x08000000
#endif

const CLSID kClsidMmDeviceEnumerator = __uuidof(MMDeviceEnumerator);
const IID kIidMmDeviceEnumerator = __uuidof(IMMDeviceEnumerator);
const IID kIidAudioClient = __uuidof(IAudioClient);
const IID kIidAudioRenderClient = __uuidof(IAudioRenderClient);

std::string wideToUtf8Audio(const wchar_t* ws) {
  if (!ws || !ws[0]) return {};
  int needed = ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, nullptr, 0, nullptr, nullptr);
  if (needed <= 1) return {};
  std::string out(static_cast<size_t>(needed - 1), '\0');
  ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, out.data(), needed - 1, nullptr, nullptr);
  return out;
}

std::wstring queryDefaultRenderDeviceId(IMMDeviceEnumerator* enumerator) {
  if (!enumerator) return {};
  ComPtr<IMMDevice> dev;
  if (FAILED(enumerator->GetDefaultAudioEndpoint(eRender, eConsole, &dev)) || !dev) {
    return {};
  }
  LPWSTR rawId = nullptr;
  if (FAILED(dev->GetId(&rawId)) || !rawId) {
    return {};
  }
  std::wstring id(rawId);
  ::CoTaskMemFree(rawId);
  return id;
}

std::string queryDeviceFriendlyNameUtf8(IMMDevice* dev) {
  if (!dev) return {};
  static const PROPERTYKEY kPkeyDeviceFriendlyName = {
      {0xa45c254e, 0xdf1c, 0x4efd, {0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 14};
  ComPtr<IPropertyStore> ps;
  if (FAILED(dev->OpenPropertyStore(STGM_READ, &ps)) || !ps) return {};
  PROPVARIANT pv;
  ::PropVariantInit(&pv);
  std::string name;
  if (SUCCEEDED(ps->GetValue(kPkeyDeviceFriendlyName, &pv)) && pv.vt == VT_LPWSTR && pv.pwszVal) {
    name = wideToUtf8Audio(pv.pwszVal);
  }
  ::PropVariantClear(&pv);
  return name;
}

class DefaultRenderDeviceNotifier final : public IMMNotificationClient {
 public:
  DefaultRenderDeviceNotifier(
      std::atomic<bool>& flag,
      std::mutex& mu,
      std::condition_variable& cv)
      : flag_(flag), mu_(mu), cv_(cv) {}

  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
    if (!ppv) return E_POINTER;
    if (::IsEqualIID(riid, IID_IUnknown) || ::IsEqualIID(riid, __uuidof(IMMNotificationClient))) {
      *ppv = static_cast<IMMNotificationClient*>(this);
      AddRef();
      return S_OK;
    }
    *ppv = nullptr;
    return E_NOINTERFACE;
  }

  ULONG STDMETHODCALLTYPE AddRef() override {
    return refCount_.fetch_add(1, std::memory_order_relaxed) + 1;
  }

  ULONG STDMETHODCALLTYPE Release() override {
    ULONG prev = refCount_.fetch_sub(1, std::memory_order_acq_rel);
    if (prev == 1) {
      delete this;
      return 0;
    }
    return prev - 1;
  }

  HRESULT STDMETHODCALLTYPE OnDeviceStateChanged(LPCWSTR, DWORD) override {
    trigger();
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OnDeviceAdded(LPCWSTR) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE OnDeviceRemoved(LPCWSTR) override {
    trigger();
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OnDefaultDeviceChanged(EDataFlow flow, ERole role, LPCWSTR) override {
    if (flow == eRender && (role == eConsole || role == eMultimedia)) {
      trigger();
    }
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OnPropertyValueChanged(LPCWSTR, const PROPERTYKEY) override { return S_OK; }

 private:
  void trigger() {
    flag_.store(true, std::memory_order_release);
    std::lock_guard<std::mutex> lk(mu_);
    cv_.notify_one();
  }

  std::atomic<ULONG> refCount_{1};
  std::atomic<bool>& flag_;
  std::mutex& mu_;
  std::condition_variable& cv_;
};

struct MfAacDecoder {
  ComPtr<IMFTransform> mft;
  MFT_OUTPUT_STREAM_INFO osi{};
  DWORD outMinSize = 16384;
  uint32_t sampleRate_ = 48000;
  uint8_t channels_ = 2;
  bool active = false;

  void reset() {
    if (mft) {
      mft->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
      mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
    }
    mft.Reset();
    active = false;
  }

  bool selectPcm16OutputType(uint32_t sampleRate, uint8_t channels) {
    if (!mft) return false;
    bool outOk = false;
    for (DWORD idx = 0;; ++idx) {
      ComPtr<IMFMediaType> avail;
      HRESULT ohr = mft->GetOutputAvailableType(0, idx, &avail);
      if (ohr == MF_E_NO_MORE_TYPES || FAILED(ohr)) break;
      GUID sub{};
      UINT32 ch = 0, sr = 0, bps = 0;
      avail->GetGUID(MF_MT_SUBTYPE, &sub);
      avail->GetUINT32(MF_MT_AUDIO_NUM_CHANNELS, &ch);
      avail->GetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, &sr);
      avail->GetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, &bps);
      if (sub == MFAudioFormat_PCM && ch == channels && sr == sampleRate && bps == 16) {
        if (SUCCEEDED(mft->SetOutputType(0, avail.Get(), 0))) {
          outOk = true;
          break;
        }
      }
    }
    if (!outOk) {
      ComPtr<IMFMediaType> outMt;
      if (SUCCEEDED(::MFCreateMediaType(&outMt)) && outMt) {
        outMt->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio);
        outMt->SetGUID(MF_MT_SUBTYPE, MFAudioFormat_PCM);
        outMt->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, channels);
        outMt->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, sampleRate);
        outMt->SetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, 16);
        outMt->SetUINT32(MF_MT_AUDIO_BLOCK_ALIGNMENT, channels * 2);
        outMt->SetUINT32(MF_MT_AUDIO_AVG_BYTES_PER_SECOND, sampleRate * channels * 2);
        outOk = SUCCEEDED(mft->SetOutputType(0, outMt.Get(), 0));
      }
    }
    if (outOk && SUCCEEDED(mft->GetOutputStreamInfo(0, &osi))) {
      outMinSize = std::max<DWORD>(osi.cbSize, 16384);
    }
    return outOk;
  }

  bool init(uint32_t sampleRate, uint8_t channels, const std::vector<uint8_t>& asc) {
    reset();
    sampleRate_ = sampleRate;
    channels_ = channels;
    MFT_REGISTER_TYPE_INFO inInfo{MFMediaType_Audio, MFAudioFormat_AAC};
    MFT_REGISTER_TYPE_INFO outInfo{MFMediaType_Audio, MFAudioFormat_PCM};
    IMFActivate** acts = nullptr;
    UINT32 count = 0;
    HRESULT hr = ::MFTEnumEx(
        MFT_CATEGORY_AUDIO_DECODER,
        MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_LOCALMFT | MFT_ENUM_FLAG_SORTANDFILTER,
        &inInfo,
        &outInfo,
        &acts,
        &count);
    if (FAILED(hr) || count == 0 || !acts) {
      if (acts) ::CoTaskMemFree(acts);
      return false;
    }

    for (UINT32 i = 0; i < count; ++i) {
      if (!mft) {
        if (FAILED(acts[i]->ActivateObject(IID_PPV_ARGS(&mft)))) {
          mft.Reset();
        }
      }
      acts[i]->Release();
    }
    ::CoTaskMemFree(acts);
    if (!mft) return false;

    ComPtr<IMFMediaType> inMt;
    if (FAILED(::MFCreateMediaType(&inMt)) || !inMt) return false;
    inMt->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio);
    inMt->SetGUID(MF_MT_SUBTYPE, MFAudioFormat_AAC);
    inMt->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, channels);
    inMt->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, sampleRate);
    inMt->SetUINT32(MF_MT_AAC_PAYLOAD_TYPE, 0);  // Raw AAC payload matching ldq-streamer audio_capture.cpp
    inMt->SetUINT32(MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION, 0x29);

    std::vector<uint8_t> effAsc = asc;
    if (effAsc.empty()) {
      effAsc = {0x11, 0x90};
    }
    std::vector<uint8_t> userData(12 + effAsc.size(), 0);
    userData[2] = 0x29;  // wAudioProfileLevelIndication low byte
    std::memcpy(userData.data() + 12, effAsc.data(), effAsc.size());
    inMt->SetBlob(MF_MT_USER_DATA, userData.data(), static_cast<UINT32>(userData.size()));

    if (FAILED(mft->SetInputType(0, inMt.Get(), 0))) {
      mft.Reset();
      return false;
    }

    if (!selectPcm16OutputType(sampleRate, channels)) {
      mft.Reset();
      return false;
    }
    mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
    mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
    active = true;
    return true;
  }

  bool decodeFrame(const uint8_t* data, size_t len, uint64_t ptsUs, std::vector<uint8_t>& outPcm) {
    outPcm.clear();
    if (!active || !mft || !data || len == 0) return false;

    ComPtr<IMFSample> inSample;
    if (FAILED(::MFCreateSample(&inSample)) || !inSample) return false;
    ComPtr<IMFMediaBuffer> inBuf;
    if (FAILED(::MFCreateMemoryBuffer(static_cast<DWORD>(len), &inBuf)) || !inBuf) return false;
    BYTE* dst = nullptr;
    if (FAILED(inBuf->Lock(&dst, nullptr, nullptr))) return false;
    std::memcpy(dst, data, len);
    inBuf->Unlock();
    inBuf->SetCurrentLength(static_cast<DWORD>(len));
    inSample->AddBuffer(inBuf.Get());
    inSample->SetSampleTime(static_cast<LONGLONG>(ptsUs) * 10LL);

    HRESULT hr = mft->ProcessInput(0, inSample.Get(), 0);
    if (hr == MF_E_NOTACCEPTING) {
      drainOutputs(outPcm);
      hr = mft->ProcessInput(0, inSample.Get(), 0);
    }
    if (FAILED(hr)) return false;
    drainOutputs(outPcm);
    return !outPcm.empty();
  }

  void drainOutputs(std::vector<uint8_t>& outPcm) {
    for (;;) {
      MFT_OUTPUT_DATA_BUFFER odb{};
      ComPtr<IMFSample> allocSample;
      if ((osi.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES)) == 0) {
        if (FAILED(::MFCreateSample(&allocSample)) || !allocSample) break;
        ComPtr<IMFMediaBuffer> buf;
        if (FAILED(::MFCreateMemoryBuffer(outMinSize, &buf)) || !buf) break;
        allocSample->AddBuffer(buf.Get());
        odb.pSample = allocSample.Get();
      }
      DWORD status = 0;
      HRESULT hr = mft->ProcessOutput(0, 1, &odb, &status);
      if (odb.pEvents) odb.pEvents->Release();
      if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
        if (odb.pSample && odb.pSample != allocSample.Get()) odb.pSample->Release();
        if (!selectPcm16OutputType(sampleRate_, channels_)) {
          break;
        }
        continue;
      }
      if (FAILED(hr) || !odb.pSample) {
        if (odb.pSample && odb.pSample != allocSample.Get()) odb.pSample->Release();
        break;
      }
      ComPtr<IMFSample> sg;
      if (odb.pSample == allocSample.Get()) sg = allocSample;
      else sg.Attach(odb.pSample);

      ComPtr<IMFMediaBuffer> flat;
      if (SUCCEEDED(sg->ConvertToContiguousBuffer(&flat)) && flat) {
        BYTE* ptr = nullptr;
        DWORD curLen = 0;
        if (SUCCEEDED(flat->Lock(&ptr, nullptr, &curLen)) && ptr && curLen > 0) {
          size_t prev = outPcm.size();
          outPcm.resize(prev + curLen);
          std::memcpy(outPcm.data() + prev, ptr, curLen);
          flat->Unlock();
        }
      }
    }
  }
};

struct WasapiSink {
  ComPtr<IAudioClient> client;
  ComPtr<IAudioRenderClient> render;
  std::wstring activeDeviceId;
  std::string activeDeviceName;
  UINT32 bufferFrames = 0;
  UINT32 frameBytes = 4;
  bool started = false;

  void close() {
    if (client && started) {
      client->Stop();
    }
    started = false;
    render.Reset();
    client.Reset();
    activeDeviceId.clear();
    activeDeviceName.clear();
    bufferFrames = 0;
  }

  bool init(uint32_t sampleRate, uint8_t channels, IMMDeviceEnumerator* sharedEnum = nullptr) {
    close();
    ComPtr<IMMDeviceEnumerator> enumerator(sharedEnum);
    if (!enumerator) {
      if (FAILED(::CoCreateInstance(kClsidMmDeviceEnumerator, nullptr, CLSCTX_ALL, kIidMmDeviceEnumerator,
                                    reinterpret_cast<void**>(enumerator.GetAddressOf()))) || !enumerator) {
        return false;
      }
    }
    ComPtr<IMMDevice> dev;
    if (FAILED(enumerator->GetDefaultAudioEndpoint(eRender, eConsole, &dev)) || !dev) {
      return false;
    }
    LPWSTR rawId = nullptr;
    if (SUCCEEDED(dev->GetId(&rawId)) && rawId) {
      activeDeviceId = rawId;
      ::CoTaskMemFree(rawId);
    }
    activeDeviceName = queryDeviceFriendlyNameUtf8(dev.Get());
    if (FAILED(dev->Activate(kIidAudioClient, CLSCTX_ALL, nullptr, reinterpret_cast<void**>(client.GetAddressOf()))) || !client) {
      close();
      return false;
    }

    WAVEFORMATEX wfx{};
    wfx.wFormatTag = WAVE_FORMAT_PCM;
    wfx.nChannels = channels;
    wfx.nSamplesPerSec = sampleRate;
    wfx.wBitsPerSample = 16;
    wfx.nBlockAlign = static_cast<WORD>(channels * 2);
    wfx.nAvgBytesPerSec = sampleRate * wfx.nBlockAlign;
    frameBytes = wfx.nBlockAlign;

    const REFERENCE_TIME bufferDur = 600000;  // 60ms low-latency shared buffer
    DWORD streamFlags = AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM | AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY;
    HRESULT hr = client->Initialize(AUDCLNT_SHAREMODE_SHARED, streamFlags, bufferDur, 0, &wfx, nullptr);
    if (FAILED(hr)) {
      hr = client->Initialize(AUDCLNT_SHAREMODE_SHARED, 0, bufferDur, 0, &wfx, nullptr);
    }
    if (FAILED(hr)) {
      logViewer("WASAPI Initialize failed on \"%s\": 0x%08lX",
                activeDeviceName.empty() ? "default" : activeDeviceName.c_str(),
                static_cast<unsigned long>(hr));
      close();
      return false;
    }
    if (FAILED(client->GetBufferSize(&bufferFrames)) || bufferFrames == 0) {
      close();
      return false;
    }
    if (FAILED(client->GetService(kIidAudioRenderClient, reinterpret_cast<void**>(render.GetAddressOf()))) || !render) {
      close();
      return false;
    }
    if (FAILED(client->Start())) {
      close();
      return false;
    }
    started = true;
    logViewer("WASAPI sink ready: dev=\"%s\" %uHz %uch bufFrames=%u",
              activeDeviceName.empty() ? "default" : activeDeviceName.c_str(),
              sampleRate, static_cast<unsigned>(channels), bufferFrames);
    return true;
  }

  bool writePcm(const uint8_t* pcm, size_t bytes, bool muted, float gain) {
    if (!started || !client || !render || !pcm || bytes < frameBytes) return false;
    const bool silent = muted || gain <= 0.0001f;
    const bool unity = !silent && gain >= 0.9999f;
    size_t offset = 0;
    int retries = 0;
    while (offset + frameBytes <= bytes && retries < 20) {
      UINT32 padding = 0;
      HRESULT hr = client->GetCurrentPadding(&padding);
      if (hr == AUDCLNT_E_DEVICE_INVALIDATED || FAILED(hr)) {
        return false;
      }
      UINT32 availFrames = (bufferFrames > padding) ? (bufferFrames - padding) : 0;
      if (availFrames == 0) {
        ::Sleep(4);
        ++retries;
        continue;
      }
      UINT32 remainFrames = static_cast<UINT32>((bytes - offset) / frameBytes);
      UINT32 toWrite = std::min(availFrames, remainFrames);
      BYTE* dst = nullptr;
      hr = render->GetBuffer(toWrite, &dst);
      if (hr == AUDCLNT_E_DEVICE_INVALIDATED || FAILED(hr) || !dst) {
        return false;
      }
      const size_t chunk = static_cast<size_t>(toWrite) * frameBytes;
      if (silent) {
        std::memset(dst, 0, chunk);
      } else if (unity) {
        std::memcpy(dst, pcm + offset, chunk);
      } else {
        const auto* src16 = reinterpret_cast<const int16_t*>(pcm + offset);
        auto* dst16 = reinterpret_cast<int16_t*>(dst);
        const size_t sampleCount = chunk / sizeof(int16_t);
        for (size_t i = 0; i < sampleCount; ++i) {
          const int scaled = static_cast<int>(std::lround(static_cast<float>(src16[i]) * gain));
          dst16[i] = static_cast<int16_t>(std::clamp(scaled, -32768, 32767));
        }
      }
      render->ReleaseBuffer(toWrite, silent ? AUDCLNT_BUFFERFLAGS_SILENT : 0);
      offset += chunk;
    }
    return true;
  }
};

}  // namespace

RemoteAudioPlayer::~RemoteAudioPlayer() {
  reset();
}

void RemoteAudioPlayer::configure(const AudioInfo& info) {
  std::lock_guard<std::mutex> lk(mu_);
  activeInfo_ = info;
  ++configGeneration_;
  queue_.clear();
  if (!running_) {
    running_ = true;
    playThread_ = std::thread([this]() { playbackLoop(); });
  }
  cv_.notify_all();
}

void RemoteAudioPlayer::enqueue(AudioFramePacket frame) {
  std::lock_guard<std::mutex> lk(mu_);
  if (!running_) return;
  if (frame.discontinuity) {
    queue_.clear();
  }
  while (queue_.size() >= kMaxQueueFrames) {
    queue_.pop_front();
  }
  queue_.push_back(std::move(frame));
  cv_.notify_one();
}

void RemoteAudioPlayer::setMuted(bool muted) {
  muted_.store(muted);
}

void RemoteAudioPlayer::setVolume(int percent) {
  volumePercent_.store(std::clamp(percent, 0, 100));
}

void RemoteAudioPlayer::reset() {
  std::thread toJoin;
  {
    std::lock_guard<std::mutex> lk(mu_);
    running_ = false;
    ++configGeneration_;
    queue_.clear();
    cv_.notify_all();
    if (playThread_.joinable() && playThread_.get_id() != std::this_thread::get_id()) {
      toJoin = std::move(playThread_);
    }
  }
  if (toJoin.joinable()) {
    toJoin.join();
  }
}

void RemoteAudioPlayer::playbackLoop() {
  ::SetThreadPriority(::GetCurrentThread(), THREAD_PRIORITY_ABOVE_NORMAL);
  HRESULT coHr = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  HRESULT mfHr = ::MFStartup(MF_VERSION, MFSTARTUP_NOSOCKET);

  ComPtr<IMMDeviceEnumerator> deviceEnumerator;
  ComPtr<DefaultRenderDeviceNotifier> deviceNotifier;
  bool notifierRegistered = false;
  if (SUCCEEDED(::CoCreateInstance(kClsidMmDeviceEnumerator, nullptr, CLSCTX_ALL, kIidMmDeviceEnumerator,
                                   reinterpret_cast<void**>(deviceEnumerator.GetAddressOf()))) && deviceEnumerator) {
    deviceNotifier.Attach(new DefaultRenderDeviceNotifier(defaultDeviceChanged_, mu_, cv_));
    if (SUCCEEDED(deviceEnumerator->RegisterEndpointNotificationCallback(deviceNotifier.Get()))) {
      notifierRegistered = true;
    } else {
      deviceNotifier.Reset();
    }
  }
  defaultDeviceChanged_.store(false, std::memory_order_release);

  uint64_t boundGen = 0;
  AudioInfo curInfo{};
  WasapiSink sink;
  MfAacDecoder aacDec;
  std::vector<uint8_t> pcmTemp;
  bool sinkReady = false;
  bool hasTriedSinkInit = false;
  std::chrono::steady_clock::time_point lastSinkInitAttempt{};

  for (;;) {
    AudioFramePacket frame;
    AudioInfo nextInfo;
    bool needInit = false;
    bool needDeviceCheck = false;
    {
      std::unique_lock<std::mutex> lk(mu_);
      cv_.wait(lk, [&]() {
        return !running_ || !queue_.empty() || configGeneration_ != boundGen ||
               defaultDeviceChanged_.load(std::memory_order_acquire);
      });
      if (!running_) break;
      if (configGeneration_ != boundGen) {
        boundGen = configGeneration_;
        nextInfo = activeInfo_;
        needInit = true;
        defaultDeviceChanged_.store(false, std::memory_order_release);
      } else if (defaultDeviceChanged_.exchange(false, std::memory_order_acq_rel)) {
        needDeviceCheck = true;
      } else {
        frame = std::move(queue_.front());
        queue_.pop_front();
      }
    }

    if (needInit) {
      curInfo = nextInfo;
      sink.close();
      aacDec.reset();
      hasTriedSinkInit = true;
      lastSinkInitAttempt = std::chrono::steady_clock::now();
      sinkReady = sink.init(curInfo.sampleRate, curInfo.channels, deviceEnumerator.Get());
      if (curInfo.codec == AUDIO_CODEC_AAC) {
        if (!aacDec.init(curInfo.sampleRate, curInfo.channels, curInfo.codecConfig)) {
          logViewer("RemoteAudioPlayer: MF AAC decoder init failed (sr=%u ch=%u asc=%zu)",
                    curInfo.sampleRate, static_cast<unsigned>(curInfo.channels), curInfo.codecConfig.size());
        }
      }
      continue;
    }

    if (needDeviceCheck && boundGen != 0) {
      const std::wstring curDefId = queryDefaultRenderDeviceId(deviceEnumerator.Get());
      if (!sinkReady || (!curDefId.empty() && curDefId != sink.activeDeviceId)) {
        logViewer("RemoteAudioPlayer: default audio endpoint changed; rebinding WASAPI sink");
        sink.close();
        hasTriedSinkInit = true;
        lastSinkInitAttempt = std::chrono::steady_clock::now();
        sinkReady = sink.init(curInfo.sampleRate, curInfo.channels, deviceEnumerator.Get());
        if (sinkReady && curInfo.codec == AUDIO_CODEC_AAC && !aacDec.active) {
          if (!aacDec.init(curInfo.sampleRate, curInfo.channels, curInfo.codecConfig)) {
            logViewer("RemoteAudioPlayer: MF AAC decoder init failed after endpoint rebind");
          }
        }
      }
      continue;
    }

    if (!sinkReady) {
      const auto now = std::chrono::steady_clock::now();
      if (hasTriedSinkInit && (now - lastSinkInitAttempt) < std::chrono::milliseconds(500)) {
        continue;
      }
      hasTriedSinkInit = true;
      lastSinkInitAttempt = now;
      sinkReady = sink.init(curInfo.sampleRate, curInfo.channels, deviceEnumerator.Get());
      if (!sinkReady) continue;
      if (curInfo.codec == AUDIO_CODEC_AAC && !aacDec.active) {
        if (!aacDec.init(curInfo.sampleRate, curInfo.channels, curInfo.codecConfig)) {
          logViewer("RemoteAudioPlayer: MF AAC decoder init failed on retry");
        }
      }
    }

    const bool isMuted = muted_.load();
    const float gain = audioVolumePercentToGain(volumePercent_.load());
    if (curInfo.codec == AUDIO_CODEC_PCM_S16) {
      if (!sink.writePcm(frame.data.data(), frame.data.size(), isMuted, gain)) {
        sink.close();
        sinkReady = false;
      }
    } else if (curInfo.codec == AUDIO_CODEC_AAC && aacDec.active) {
      if (aacDec.decodeFrame(frame.data.data(), frame.data.size(), frame.ptsUs, pcmTemp) && !pcmTemp.empty()) {
        if (!sink.writePcm(pcmTemp.data(), pcmTemp.size(), isMuted, gain)) {
          sink.close();
          sinkReady = false;
        }
      }
    }
  }

  sink.close();
  aacDec.reset();
  if (notifierRegistered && deviceEnumerator && deviceNotifier) {
    deviceEnumerator->UnregisterEndpointNotificationCallback(deviceNotifier.Get());
  }
  deviceNotifier.Reset();
  deviceEnumerator.Reset();
  if (SUCCEEDED(mfHr)) ::MFShutdown();
  if (SUCCEEDED(coHr)) ::CoUninitialize();
}

}  // namespace ldq_viewer::stream
