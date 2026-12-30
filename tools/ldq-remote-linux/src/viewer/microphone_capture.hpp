#pragma once

#include <pulse/pulseaudio.h>

#include <array>
#include <atomic>
#include <cstdint>
#include <functional>
#include <vector>

struct OpusEncoder;

namespace ldq_viewer {

class OpusMicEncoder {
 public:
  OpusMicEncoder() = default;
  ~OpusMicEncoder();
  OpusMicEncoder(const OpusMicEncoder&) = delete;
  OpusMicEncoder& operator=(const OpusMicEncoder&) = delete;

  bool init(int bitrateBps = 32000);
  void reset();
  bool encodeFrame(const uint8_t* pcmBytes, size_t pcmSize, std::vector<uint8_t>& outPacket);

 private:
  OpusEncoder* enc_ = nullptr;
};

// Capture microphone audio on PulseAudio's dedicated threaded mainloop so GTK
// rendering stalls never delay 20 ms voice packets.
class MicrophoneCapture {
 public:
  using Frame = std::array<uint8_t, 640>;  // 20 ms mono PCM16LE at 16 kHz
  using Emit = std::function<void(const Frame&)>;

  MicrophoneCapture() = default;
  ~MicrophoneCapture();
  MicrophoneCapture(const MicrophoneCapture&) = delete;
  MicrophoneCapture& operator=(const MicrophoneCapture&) = delete;

  bool start(Emit emit);
  void stop();
  bool isHealthy() const { return !failed_.load(); }

 private:
  static void onContextState(pa_context* ctx, void* userdata);
  static void onStreamState(pa_stream* stream, void* userdata);
  static void onStreamRead(pa_stream* stream, size_t nbytes, void* userdata);

  void handleContextState(pa_context* ctx);
  void handleStreamState(pa_stream* stream);
  void handleStreamRead(pa_stream* stream);

  pa_threaded_mainloop* loop_ = nullptr;
  pa_context* context_ = nullptr;
  pa_stream* stream_ = nullptr;
  Emit emit_;
  Frame frame_{};
  size_t used_ = 0;
  std::atomic<bool> failed_{false};
  bool started_ = false;
};

}  // namespace ldq_viewer
