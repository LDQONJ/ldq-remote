#pragma once

#include "stream_protocol.hpp"
#include "../microphone_audio.hpp"

#include <opus.h>

#include <algorithm>
#include <cmath>
#include <deque>

namespace ldq_viewer::stream {

// Computes normalized [0.0, 1.0] speech loudness from a 16-bit mono PCM16LE frame
// using a -50 dBFS .. -6 dBFS logarithmic curve shared across all client platforms.
inline float computeMicLevelFromPcm16(const uint8_t* pcmBytes, size_t len) {
  if (!pcmBytes || len < 2) return 0.0f;
  const size_t sampleCount = len / 2;
  double sumSq = 0.0;
  for (size_t i = 0; i < sampleCount; ++i) {
    const int16_t s = static_cast<int16_t>(
        static_cast<uint16_t>(pcmBytes[i * 2]) |
        (static_cast<uint16_t>(pcmBytes[i * 2 + 1]) << 8));
    const double norm = static_cast<double>(s) / 32768.0;
    sumSq += norm * norm;
  }
  const double rms = std::sqrt(sumSq / static_cast<double>(sampleCount));
  if (rms <= 1e-6) return 0.0f;
  const double db = 20.0 * std::log10(rms);
  return static_cast<float>(std::clamp((db + 50.0) / 44.0, 0.0, 1.0));
}

// The request ID prevents a late reply to an earlier click from opening the mic.
struct MicrophoneSession {
  static constexpr size_t kMaxPendingFrames = 4;  // 80 ms cap: absorbs jitter without stalling input

  MicState state = MicState::Off;
  uint32_t request = 0;
  uint8_t codec = ldq::mic::CODEC_PCM;
  ULONGLONG deadline = 0;
  std::deque<std::vector<uint8_t>> pendingFrames;

  std::vector<uint8_t> control(
      bool enable,
      MicState stopped = MicState::Off,
      uint8_t requestedCodec = ldq::mic::CODEC_PCM) {
    if (enable) {
      ++request;
      codec = (requestedCodec == ldq::mic::CODEC_OPUS)
                  ? static_cast<uint8_t>(ldq::mic::CODEC_OPUS)
                  : static_cast<uint8_t>(ldq::mic::CODEC_PCM);
      state = MicState::Waiting;
      deadline = GetTickCount64() + ldq::mic::kTimeoutMs;
    } else {
      state = stopped;
    }
    pendingFrames.clear();
    // Send legacy 5-byte start for PCM so older hosts remain 100% compatible;
    // send 6-byte start with codec=1 for Opus.
    const bool includeCodec = enable && codec == ldq::mic::CODEC_OPUS;
    std::vector<uint8_t> packet(includeCodec ? 6 : 5);
    writeU32BE(packet.data(), request);
    packet[4] = enable ? 1 : 0;
    if (includeCodec) packet[5] = codec;
    return packet;
  }

  void expire(ULONGLONG now) {
    if (micEnabled(state) && now >= deadline) state = MicState::Timeout;
  }

  void onStatus(const std::vector<uint8_t>& packet) {
    expire(GetTickCount64());
    if (!micEnabled(state) || packet.size() != 5 || readU32BE(packet.data()) != request) return;
    switch (packet[4]) {
      case ldq::mic::READY:
        if (state == MicState::Waiting) state = MicState::Ready;
        deadline = GetTickCount64() + ldq::mic::kTimeoutMs;
        break;
      case ldq::mic::NO_CABLE: state = MicState::NoCable; break;
      case ldq::mic::BUSY: state = MicState::Busy; break;
      case ldq::mic::DEFAULT_SPEAKER: state = MicState::DefaultSpeaker; break;
      default: state = MicState::RemoteError; break;
    }
  }

  void queueFrame(const uint8_t* payload, size_t payloadBytes = ldq::mic::kFrameBytes) {
    if (state != MicState::Streaming || !payload || payloadBytes == 0) return;
    std::vector<uint8_t> pkt(4 + payloadBytes);
    writeU32BE(pkt.data(), request);
    std::memcpy(pkt.data() + 4, payload, payloadBytes);
    while (pendingFrames.size() >= kMaxPendingFrames) {
      pendingFrames.pop_front();
    }
    pendingFrames.push_back(std::move(pkt));
  }
};

class OpusMicEncoder {
 public:
  OpusMicEncoder() = default;
  ~OpusMicEncoder() { reset(); }
  OpusMicEncoder(const OpusMicEncoder&) = delete;
  OpusMicEncoder& operator=(const OpusMicEncoder&) = delete;

  bool init(int bitrateBps = ldq::mic::kOpusBitrateBps) {
    reset();
    int err = OPUS_OK;
    enc_ = opus_encoder_create(static_cast<opus_int32>(ldq::mic::kSampleRate), 1, OPUS_APPLICATION_VOIP, &err);
    if (err != OPUS_OK || !enc_) {
      enc_ = nullptr;
      return false;
    }
    opus_encoder_ctl(enc_, OPUS_SET_BITRATE(bitrateBps));
    opus_encoder_ctl(enc_, OPUS_SET_COMPLEXITY(5));
    opus_encoder_ctl(enc_, OPUS_SET_INBAND_FEC(0));
    opus_encoder_ctl(enc_, OPUS_SET_DTX(0));
    return true;
  }

  void reset() {
    if (enc_) {
      opus_encoder_destroy(enc_);
      enc_ = nullptr;
    }
  }

  int encode(const int16_t* pcm320, uint8_t* out, size_t outCap) {
    if (!enc_ || !pcm320 || !out || outCap == 0) return -1;
    return opus_encode(
        enc_,
        pcm320,
        static_cast<int>(ldq::mic::kFrameSamples),
        out,
        static_cast<opus_int32>(outCap));
  }

 private:
  OpusEncoder* enc_ = nullptr;
};

class MicrophoneCapture {
 public:
  MicrophoneCapture() = default;
  MicrophoneCapture(const MicrophoneCapture&) = delete;
  MicrophoneCapture& operator=(const MicrophoneCapture&) = delete;

  ~MicrophoneCapture() {
    if (client_) client_->Stop();
    capture_.Reset();
    client_.Reset();
    if (event_) CloseHandle(event_);
  }

  bool start() {
    event_ = CreateEventW(nullptr, FALSE, FALSE, nullptr);
    if (!event_) return false;
    Microsoft::WRL::ComPtr<IMMDeviceEnumerator> enumerator;
    Microsoft::WRL::ComPtr<IMMDevice> device;
    return SUCCEEDED(CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL,
                                      IID_PPV_ARGS(&enumerator))) &&
           SUCCEEDED(enumerator->GetDefaultAudioEndpoint(eCapture, eConsole, &device)) &&
           SUCCEEDED(ldq::mic::openClient(device.Get(), &client_, AUDCLNT_STREAMFLAGS_EVENTCALLBACK)) &&
           SUCCEEDED(client_->SetEventHandle(event_)) &&
           SUCCEEDED(client_->GetService(IID_PPV_ARGS(&capture_))) &&
           SUCCEEDED(client_->Start());
  }

  // WASAPI packet boundaries depend on the device, not the wire frame size.
  template <typename Emit>
  bool read(Emit emit) {
    DWORD wait = WaitForSingleObject(event_, 50);
    if (wait == WAIT_TIMEOUT) return true;
    if (wait != WAIT_OBJECT_0) return false;
    UINT32 samples = 0;
    while (true) {
      BYTE* data = nullptr;
      DWORD flags = 0;
      HRESULT hr = capture_->GetBuffer(&data, &samples, &flags, nullptr, nullptr);
      if (hr == AUDCLNT_S_BUFFER_EMPTY) return true;
      if (FAILED(hr)) return false;
      append(data, samples, flags, emit);
      if (FAILED(capture_->ReleaseBuffer(samples))) return false;
    }
  }

  template <typename Emit>
  void append(const BYTE* data, UINT32 samples, DWORD flags, Emit emit) {
    if (flags & AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY) used_ = 0;
    for (UINT32 offset = 0; offset < samples * 2;) {
      UINT32 count = std::min(ldq::mic::kFrameBytes - used_, samples * 2 - offset);
      if (flags & AUDCLNT_BUFFERFLAGS_SILENT) {
        std::memset(frame_ + used_, 0, count);
      } else {
        std::memcpy(frame_ + used_, data + offset, count);
      }
      used_ += count;
      offset += count;
      if (used_ == ldq::mic::kFrameBytes) {
        emit(frame_);
        used_ = 0;
      }
    }
  }

 private:
  Microsoft::WRL::ComPtr<IAudioClient> client_;
  Microsoft::WRL::ComPtr<IAudioCaptureClient> capture_;
  uint8_t frame_[ldq::mic::kFrameBytes]{};
  UINT32 used_ = 0;
  HANDLE event_ = nullptr;
};

}  // namespace ldq_viewer::stream
