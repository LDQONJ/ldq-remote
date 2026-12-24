#pragma once

#include <atomic>
#include <cstdint>
#include <functional>
#include <thread>
#include <vector>

namespace ldq::linux_streamer {

class AudioCapture {
 public:
  using PacketCallback = std::function<void(uint8_t msg_type, const uint8_t* payload, size_t len)>;

  AudioCapture() = default;
  ~AudioCapture();

  AudioCapture(const AudioCapture&) = delete;
  AudioCapture& operator=(const AudioCapture&) = delete;

  bool start(PacketCallback cb);
  void stop();
  bool is_running() const { return running_.load(); }

 private:
  void run_loop();

  PacketCallback cb_;
  std::atomic<bool> stop_{false};
  std::atomic<bool> running_{false};
  std::thread thread_;
};

}  // namespace ldq::linux_streamer
