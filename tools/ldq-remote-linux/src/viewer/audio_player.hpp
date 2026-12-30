#pragma once

#include "stream_protocol.hpp"

#include <atomic>
#include <condition_variable>
#include <deque>
#include <mutex>
#include <thread>
#include <vector>

struct AVCodecContext;
struct AVFrame;
struct AVPacket;
struct SwrContext;
struct pa_simple;

namespace ldq_viewer {

class RemoteAudioPlayer {
 public:
  RemoteAudioPlayer() = default;
  ~RemoteAudioPlayer();

  RemoteAudioPlayer(const RemoteAudioPlayer&) = delete;
  RemoteAudioPlayer& operator=(const RemoteAudioPlayer&) = delete;

  void setEnabled(bool enabled);
  void setVolume(int percent);
  void configure(const stream::AudioInfo& info);
  void enqueue(stream::AudioFramePacket&& pkt);
  void stop();

 private:
  void ensureWorkerStartedLocked();
  void workerLoop();
  void teardownAudio();
  bool setupAudio(const stream::AudioInfo& info);
  bool decodeAacToS16(const std::vector<uint8_t>& data, std::vector<uint8_t>& outPcm);

  static constexpr size_t kMaxQueueFrames = 6;

  std::mutex mu_;
  std::condition_variable cv_;
  std::atomic<int> volumePercent_{100};
  bool enabled_ = true;
  bool stopWorker_ = false;
  bool hasInfo_ = false;
  bool needReconfigure_ = false;
  bool flushRequested_ = false;
  stream::AudioInfo pendingInfo_{};
  std::deque<stream::AudioFramePacket> queue_;
  std::thread worker_;

  // Worker-thread-only playback state
  stream::AudioInfo activeInfo_{};
  bool hasSeq_ = false;
  uint32_t lastSeq_ = 0;
  pa_simple* pa_ = nullptr;
  AVCodecContext* aacCtx_ = nullptr;
  AVFrame* aacFrame_ = nullptr;
  AVPacket* aacPkt_ = nullptr;
  SwrContext* swr_ = nullptr;
  int swrSrcRate_ = 0;
  int swrSrcFmt_ = -1;
  int swrSrcCh_ = 0;
};

}  // namespace ldq_viewer
