#pragma once

#include <windows.h>
#include <audioclient.h>
#include <mmdeviceapi.h>
#include <wrl/client.h>

#include <cstdint>
#include <string>

// Fixed voice format in both Windows processes. Let the shared audio engine
// convert to/from the mix format of the selected endpoint.
namespace ldq::mic {

constexpr UINT32 kSampleRate = 16000;
constexpr UINT32 kFrameSamples = kSampleRate / 50;
constexpr UINT32 kFrameBytes = kFrameSamples * sizeof(int16_t);
constexpr ULONGLONG kTimeoutMs = 3000;
constexpr int kOpusBitrateBps = 32000;
constexpr size_t kMaxOpusFrameBytes = 1276;

enum MicrophoneStatus : uint8_t {
  READY = 1,
  NO_CABLE = 2,
  BUSY = 3,
  DEVICE_ERROR = 4,
  DEFAULT_SPEAKER = 5,
};

enum MicrophoneCodec : uint8_t {
  CODEC_PCM = 0,
  CODEC_OPUS = 1,
};

inline std::string normalizeCodecName(const std::string& raw) {
  if (raw == "opus" || raw == "OPUS" || raw == "Opus") return "opus";
  return "pcm";
}

inline uint8_t codecCodeFromName(const std::string& raw) {
  return normalizeCodecName(raw) == "opus" ? CODEC_OPUS : CODEC_PCM;
}

inline HRESULT openClient(IMMDevice* device, IAudioClient** client, DWORD flags = 0) {
  HRESULT hr = device->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr,
                                reinterpret_cast<void**>(client));
  if (FAILED(hr)) return hr;
  WAVEFORMATEX fmt{WAVE_FORMAT_PCM, 1, kSampleRate, kSampleRate * 2, 2, 16, 0};
  return (*client)->Initialize(AUDCLNT_SHAREMODE_SHARED, flags | AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM,
                               1000000, 0, &fmt, nullptr);
}

}  // namespace ldq::mic
