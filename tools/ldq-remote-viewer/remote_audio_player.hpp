#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <windows.h>

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <deque>
#include <mutex>
#include <thread>

#include "stream_protocol.hpp"

namespace ldq_viewer::stream {

class RemoteAudioPlayer {
 public:
  static constexpr size_t kMaxQueueFrames = 6;

  RemoteAudioPlayer() = default;
  ~RemoteAudioPlayer();

  RemoteAudioPlayer(const RemoteAudioPlayer&) = delete;
  RemoteAudioPlayer& operator=(const RemoteAudioPlayer&) = delete;

  void configure(const AudioInfo& info);
  void enqueue(AudioFramePacket frame);
  void setMuted(bool muted);
  void setVolume(int percent);
  void reset();

 private:
  void playbackLoop();

  std::mutex mu_;
  std::condition_variable cv_;
  std::deque<AudioFramePacket> queue_;
  AudioInfo activeInfo_{};
  uint64_t configGeneration_ = 0;
  bool running_ = false;
  std::atomic<bool> muted_{false};
  std::atomic<int> volumePercent_{100};
  std::atomic<bool> defaultDeviceChanged_{false};
  std::thread playThread_;
};

}  // namespace ldq_viewer::stream
