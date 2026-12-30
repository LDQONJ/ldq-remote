#pragma once

#include "stream_protocol.hpp"
#include "../microphone_audio.hpp"

namespace ldq_viewer::stream {

// The request ID prevents a late reply to an earlier click from opening the mic.
struct MicrophoneSession {
  MicState state = MicState::Off;
  uint32_t request = 0;
  ULONGLONG deadline = 0;
  std::vector<uint8_t> pending;

  std::vector<uint8_t> control(bool enable, MicState stopped = MicState::Off) {
    if (enable) {
      ++request;
      state = MicState::Waiting;
      deadline = GetTickCount64() + ldq::mic::kTimeoutMs;
    } else {
      state = stopped;
    }
    pending.clear();
    std::vector<uint8_t> packet(5);
    writeU32BE(packet.data(), request);
    packet[4] = enable ? 1 : 0;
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

  void queueFrame(const uint8_t* pcm) {
    if (state != MicState::Streaming) return;
    // Keep only the newest frame. Audio must not evict keyboard/mouse packets.
    pending.resize(4 + ldq::mic::kFrameBytes);
    writeU32BE(pending.data(), request);
    std::memcpy(pending.data() + 4, pcm, ldq::mic::kFrameBytes);
  }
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
