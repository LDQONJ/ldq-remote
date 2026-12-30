#pragma once

#include "protocol.hpp"

#include <cstdint>
#include <functional>
#include <memory>
#include <vector>

namespace ldq::linux_streamer {

// Linux host virtual microphone sink for DirectStream microphone redirection.
// Wire-compatible with Windows MicrophoneSink (MSG_MIC_CONTROL/STATUS/FRAME,
// 16 kHz mono PCM16LE and 32 kbps VOIP Opus).
//
// Backend priority:
//  1. Native PipeWire virtual source (adapter support.null-audio-sink with
//     media.class=Audio/Source/Virtual + explicit link-factory feed): zero
//     Audio/Sink creation (cannot hijack @DEFAULT_SINK@ or @DEFAULT_MONITOR@)
//     and automatic kernel/daemon cleanup even on SIGKILL.
//  2. PulseAudio fallback (libpulse async API: module-null-sink +
//     module-remap-source with default-sink preservation and clean unload).
class MicrophoneSink {
 public:
  using StatusReply = std::function<void(uint32_t request, uint8_t status)>;

  MicrophoneSink();
  ~MicrophoneSink();
  MicrophoneSink(const MicrophoneSink&) = delete;
  MicrophoneSink& operator=(const MicrophoneSink&) = delete;

  bool active() const;
  const char* active_backend_name() const;
  void close();
  void expire(int64_t now_ms);

  // Called on the session receive thread.
  void receive(uint8_t type, const std::vector<uint8_t>& body, const StatusReply& reply);
  void receive_at(uint8_t type, const std::vector<uint8_t>& body, int64_t now_ms, const StatusReply& reply);

 private:
  struct Impl;
  std::unique_ptr<Impl> impl_;
};

int run_microphone_sink_self_test();

}  // namespace ldq::linux_streamer
