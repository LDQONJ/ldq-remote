#pragma once

#include <pulse/pulseaudio.h>

#include <algorithm>
#include <array>
#include <atomic>
#include <cmath>
#include <cstdint>
#include <functional>
#include <vector>

struct OpusEncoder;

namespace ldq_viewer {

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
