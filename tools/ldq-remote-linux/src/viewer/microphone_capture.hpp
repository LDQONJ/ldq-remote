#pragma once

#include <pulse/pulseaudio.h>

#include <array>
#include <cstdint>
#include <functional>

namespace ldq_viewer {

// Pump PulseAudio without blocking the GTK thread. No capture object exists
// until the host has acknowledged the current request.
class MicrophoneCapture {
 public:
  using Frame = std::array<uint8_t, 640>;  // 20 ms mono PCM16LE at 16 kHz

  MicrophoneCapture() = default;
  ~MicrophoneCapture();
  MicrophoneCapture(const MicrophoneCapture&) = delete;
  MicrophoneCapture& operator=(const MicrophoneCapture&) = delete;

  bool start();
  bool poll(const std::function<void(const Frame&)>& emit);

 private:
  pa_mainloop* loop_ = nullptr;
  pa_context* context_ = nullptr;
  pa_stream* stream_ = nullptr;
  Frame frame_{};
  size_t used_ = 0;
};

}  // namespace ldq_viewer
