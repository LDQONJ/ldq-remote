#pragma once

#include "protocol.hpp"
#include "../microphone_audio.hpp"
#include <functiondiscoverykeys_devpkey.h>
#include <opus.h>

namespace ldq {

class MicrophoneSink {
 public:
  MicrophoneSink() = default;
  ~MicrophoneSink() { close(); }
  MicrophoneSink(const MicrophoneSink&) = delete;
  MicrophoneSink& operator=(const MicrophoneSink&) = delete;

  bool active() const { return client_ != nullptr; }

  void close() {
    if (client_) client_->Stop();
    render_.Reset();
    client_.Reset();
    if (opus_dec_) {
      opus_decoder_destroy(opus_dec_);
      opus_dec_ = nullptr;
    }
    if (lease_) CloseHandle(lease_);
    lease_ = nullptr;
    codec_ = mic::CODEC_PCM;
    last_sample_ = 0;
  }

  void expire(ULONGLONG now) {
    if (active() && now >= deadline_) close();
  }

  // Called only on the session's receive thread. No fallback to a speaker.
  template <typename Reply>
  void receive(uint8_t type, const std::vector<uint8_t>& body, Reply reply) {
    if (body.size() < 4) return;
    const uint32_t request = read_u32be(body.data());
    const ULONGLONG now = GetTickCount64();
    expire(now);
    if (type == MSG_MIC_CONTROL) {
      if ((body.size() != 5 && body.size() != 6) || body[4] > 1) return;
      if (!body[4]) {
        if (request == request_) close();
        return;
      }
      const uint8_t requested_codec = (body.size() == 6) ? body[5] : static_cast<uint8_t>(mic::CODEC_PCM);
      if (requested_codec != mic::CODEC_PCM && requested_codec != mic::CODEC_OPUS) {
        reply(request, mic::DEVICE_ERROR);
        return;
      }
      if (active() && request == request_) return;
      close();
      request_ = request;
      codec_ = requested_codec;
      const auto result = open();
      if (result != mic::READY) close();
      last_reply_ = GetTickCount64();
      deadline_ = last_reply_ + mic::kTimeoutMs;
      reply(request, result);
      return;
    }
    if (type != MSG_MIC_FRAME || !active() || request != request_) return;
    const uint8_t* pcm_data = nullptr;
    if (codec_ == mic::CODEC_OPUS) {
      const size_t payload_len = body.size() - 4;
      if (!opus_dec_ || payload_len == 0 || payload_len > mic::kMaxOpusFrameBytes) return;
      const int decoded = opus_decode(
          opus_dec_,
          body.data() + 4,
          static_cast<opus_int32>(payload_len),
          opus_pcm_,
          static_cast<int>(mic::kFrameSamples),
          0);
      if (decoded != static_cast<int>(mic::kFrameSamples)) return;
      pcm_data = reinterpret_cast<const uint8_t*>(opus_pcm_);
    } else {
      if (body.size() != 4 + mic::kFrameBytes) return;
      pcm_data = body.data() + 4;
    }
    if (!write(pcm_data)) {
      close();
      reply(request, mic::DEVICE_ERROR);
      return;
    }
    deadline_ = now + mic::kTimeoutMs;
    if (now - last_reply_ >= 500) {
      last_reply_ = now;
      reply(request, mic::READY);
    }
  }

 private:
  using Device = Microsoft::WRL::ComPtr<IMMDevice>;

  static bool matches(IPropertyStore* props, const PROPERTYKEY& key, const wchar_t* value) {
    PROPVARIANT name{};
    props->GetValue(key, &name);
    bool match = name.vt == VT_LPWSTR && name.pwszVal && _wcsicmp(name.pwszVal, value) == 0;
    PropVariantClear(&name);
    return match;
  }

  static Device find_cable(IMMDeviceEnumerator* devices, EDataFlow flow) {
    Microsoft::WRL::ComPtr<IMMDeviceCollection> list;
    UINT count = 0;
    if (FAILED(devices->EnumAudioEndpoints(flow, DEVICE_STATE_ACTIVE, &list)) ||
        FAILED(list->GetCount(&count))) return {};
    for (UINT i = 0; i < count; ++i) {
      Device device;
      Microsoft::WRL::ComPtr<IPropertyStore> props;
      if (FAILED(list->Item(i, &device)) || FAILED(device->OpenPropertyStore(STGM_READ, &props))) continue;
      // Match the driver and its stereo pair, not a renamed speaker or CABLE In 16 Ch.
      if (matches(props.Get(), PKEY_DeviceInterface_FriendlyName, L"VB-Audio Virtual Cable") &&
          matches(props.Get(), PKEY_Device_DeviceDesc, flow == eRender ? L"CABLE Input" : L"CABLE Output")) {
        return device;
      }
    }
    return {};
  }

  mic::MicrophoneStatus open() {
    lease_ = CreateMutexW(nullptr, FALSE, L"Local\\LDQRemoteMicrophone");
    if (!lease_ || GetLastError() == ERROR_ALREADY_EXISTS) return mic::BUSY;
    Microsoft::WRL::ComPtr<IMMDeviceEnumerator> devices;
    if (FAILED(CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL,
                                IID_PPV_ARGS(&devices)))) return mic::DEVICE_ERROR;
    auto device = find_cable(devices.Get(), eRender);
    if (!device || !find_cable(devices.Get(), eCapture)) return mic::NO_CABLE;
    // The existing playback path mutes default speakers. A cable used as
    // the system output would also mix the remote desktop into the mic.
    for (ERole role : {eConsole, eMultimedia, eCommunications}) {
      Device speaker;
      Microsoft::WRL::ComPtr<IPropertyStore> props;
      if (SUCCEEDED(devices->GetDefaultAudioEndpoint(eRender, role, &speaker)) &&
          SUCCEEDED(speaker->OpenPropertyStore(STGM_READ, &props)) &&
          matches(props.Get(), PKEY_DeviceInterface_FriendlyName, L"VB-Audio Virtual Cable")) {
        return mic::DEFAULT_SPEAKER;
      }
    }
    if (codec_ == mic::CODEC_OPUS) {
      int err = OPUS_OK;
      opus_dec_ = opus_decoder_create(static_cast<opus_int32>(mic::kSampleRate), 1, &err);
      if (err != OPUS_OK || !opus_dec_) {
        opus_dec_ = nullptr;
        return mic::DEVICE_ERROR;
      }
    }
    if (FAILED(mic::openClient(device.Get(), &client_)) ||
        FAILED(client_->GetService(IID_PPV_ARGS(&render_))) ||
        FAILED(client_->GetBufferSize(&capacity_)) || capacity_ < mic::kFrameSamples ||
        FAILED(client_->Start())) return mic::DEVICE_ERROR;
    return mic::READY;
  }

  bool write(const uint8_t* pcm) {
    UINT32 padding = 0;
    if (FAILED(client_->GetCurrentPadding(&padding))) return false;
    // Allow brief burst headroom while still dropping excess audio under congestion.
    if (padding > 3 * mic::kFrameSamples || padding + mic::kFrameSamples > capacity_) return true;
    // On underrun, prime one frame with a short fade-out/fade-in to avoid audible clicks/buzz.
    const bool prime = padding == 0 && capacity_ >= 2 * mic::kFrameSamples;
    const UINT32 samples = prime ? 2 * mic::kFrameSamples : mic::kFrameSamples;
    BYTE* dest = nullptr;
    if (FAILED(render_->GetBuffer(samples, &dest))) return false;
    constexpr UINT32 kFadeSamples = 64;  // 4 ms at 16 kHz
    if (prime) {
      std::memset(dest, 0, mic::kFrameBytes);
      auto* silence = reinterpret_cast<int16_t*>(dest);
      for (UINT32 i = 0; i < kFadeSamples && i < mic::kFrameSamples; ++i) {
        const float gain = 1.0f - static_cast<float>(i + 1) / static_cast<float>(kFadeSamples);
        silence[i] = static_cast<int16_t>(static_cast<float>(last_sample_) * gain);
      }
      dest += mic::kFrameBytes;
    }
    std::memcpy(dest, pcm, mic::kFrameBytes);
    auto* out = reinterpret_cast<int16_t*>(dest);
    if (prime) {
      for (UINT32 i = 0; i < kFadeSamples && i < mic::kFrameSamples; ++i) {
        const float gain = static_cast<float>(i + 1) / static_cast<float>(kFadeSamples);
        out[i] = static_cast<int16_t>(static_cast<float>(out[i]) * gain);
      }
    }
    last_sample_ = out[mic::kFrameSamples - 1];
    return SUCCEEDED(render_->ReleaseBuffer(samples, 0));
  }

  Microsoft::WRL::ComPtr<IAudioClient> client_;
  Microsoft::WRL::ComPtr<IAudioRenderClient> render_;
  OpusDecoder* opus_dec_ = nullptr;
  int16_t opus_pcm_[mic::kFrameSamples]{};
  HANDLE lease_ = nullptr;
  UINT32 capacity_ = 0;
  uint32_t request_ = 0;
  uint8_t codec_ = mic::CODEC_PCM;
  ULONGLONG deadline_ = 0;
  ULONGLONG last_reply_ = 0;
  int16_t last_sample_ = 0;
};

}  // namespace ldq
