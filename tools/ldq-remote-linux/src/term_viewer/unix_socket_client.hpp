#pragma once

#include <atomic>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq::termui {

inline void write_u16le(uint8_t* dst, uint16_t v) {
  dst[0] = static_cast<uint8_t>(v & 0xFFu);
  dst[1] = static_cast<uint8_t>((v >> 8) & 0xFFu);
}

inline void write_u32le(uint8_t* dst, uint32_t v) {
  dst[0] = static_cast<uint8_t>(v & 0xFFu);
  dst[1] = static_cast<uint8_t>((v >> 8) & 0xFFu);
  dst[2] = static_cast<uint8_t>((v >> 16) & 0xFFu);
  dst[3] = static_cast<uint8_t>((v >> 24) & 0xFFu);
}

inline uint32_t read_u32le(const uint8_t* src) {
  return static_cast<uint32_t>(src[0]) |
         (static_cast<uint32_t>(src[1]) << 8) |
         (static_cast<uint32_t>(src[2]) << 16) |
         (static_cast<uint32_t>(src[3]) << 24);
}

inline uint64_t read_u64le(const uint8_t* src) {
  return static_cast<uint64_t>(read_u32le(src)) |
         (static_cast<uint64_t>(read_u32le(src + 4)) << 32);
}

class UnixSocketClient {
 public:
  using FrameCallback = std::function<void(uint8_t msg_type, std::vector<uint8_t> payload)>;
  using DisconnectCallback = std::function<void(std::string reason)>;

  UnixSocketClient() = default;
  ~UnixSocketClient();

  UnixSocketClient(const UnixSocketClient&) = delete;
  UnixSocketClient& operator=(const UnixSocketClient&) = delete;

  void start(
      std::string sock_path,
      FrameCallback on_frame,
      DisconnectCallback on_disconnect,
      int timeout_ms = 12000);
  void stop();

  bool is_connected() const { return connected_.load(); }
  bool send_frame(uint8_t msg_type, const uint8_t* data, size_t len);
  bool send_frame(uint8_t msg_type, const std::vector<uint8_t>& data) {
    return send_frame(msg_type, data.data(), data.size());
  }
  bool send_json(uint8_t msg_type, const std::string& json);

 private:
  bool write_all(int fd, const uint8_t* data, size_t len);
  bool read_all(int fd, uint8_t* data, size_t len);
  void run_loop(std::string sock_path, int timeout_ms);

  std::mutex write_mu_;
  int fd_ = -1;
  std::atomic<bool> stop_flag_{false};
  std::atomic<bool> connected_{false};
  std::thread reader_;
  FrameCallback on_frame_;
  DisconnectCallback on_disconnect_;
};

}  // namespace ldq::termui
