#pragma once

#include <arpa/inet.h>
#include <cerrno>
#include <cstdint>
#include <cstring>
#include <netinet/in.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <string>
#include <sys/socket.h>
#include <unistd.h>
#include <vector>

namespace ldq {

enum MsgType : uint8_t {
  MSG_VIDEO_FRAME = 0x01,
  MSG_VIDEO_INFO = 0x02,
  MSG_CURSOR_STATE = 0x03,
  MSG_STREAM_STATS = 0x04,
  MSG_AUDIO_INFO = 0x05,
  MSG_AUDIO_FRAME = 0x06,
  MSG_CLIPBOARD_TEXT = 0x07,
  MSG_CARET_POS = 0x08,
  MSG_HOST_UPDATING = 0x09,
  MSG_EXTEND_CONTROL = 0x0A,
  MSG_SESSION_ENDED = 0x0B,
  MSG_CURSOR_METRICS = 0x0C,
  MSG_HOST_AWAITING_CONSENT = 0x0D,
  MSG_DISPLAY_LIST = 0x0E,
  MSG_ENCODER_LIST = 0x0F,

  MSG_HELLO = 0x10,
  MSG_SET_VIDEO_CONFIG = 0x11,
  MSG_REQUEST_IDR = 0x12,
  MSG_KEY_EVENT = 0x13,
  MSG_MOUSE_MOVE = 0x14,
  MSG_MOUSE_BUTTON = 0x15,
  MSG_MOUSE_SCROLL = 0x16,
  MSG_SPECIAL_ACTION = 0x17,
  MSG_SET_BITRATE_CAP = 0x18,
  MSG_TUNNEL_METRICS = 0x19,
  MSG_UNLOCK_SESSION = 0x1A,
  MSG_TEXT_INPUT = 0x1B,
  MSG_TOUCH_INPUT = 0x1C,
  MSG_PEN_INPUT = 0x1D,
  MSG_SELECT_DISPLAY = 0x1E,
  MSG_AUTH = 0x1F,
  MSG_SET_VIDEO_ENCODER = 0x20,
  MSG_IME_STATE = 0x21,
  MSG_IME_TOGGLE = 0x22,
  MSG_MIC_CONTROL = 0x23,
  MSG_MIC_STATUS = 0x24,
  MSG_MIC_FRAME = 0x25,
};

namespace mic {

constexpr uint32_t kSampleRate = 16000;
constexpr uint32_t kFrameSamples = kSampleRate / 50;  // 320 samples (20 ms)
constexpr uint32_t kFrameBytes = kFrameSamples * sizeof(int16_t);  // 640 bytes
constexpr int64_t kTimeoutMs = 3000;
constexpr int64_t kHeartbeatIntervalMs = 500;
constexpr int kOpusBitrateBps = 32000;
constexpr size_t kMaxOpusFrameBytes = 1276;

enum MicrophoneStatus : uint8_t {
  READY = 1,
  NO_CABLE = 2,
  BUSY = 3,
  DEVICE_ERROR = 4,
  DEFAULT_SPEAKER = 5,
};

enum MicrophoneCodec : uint8_t {
  CODEC_PCM = 0,
  CODEC_OPUS = 1,
};

}  // namespace mic

constexpr size_t kMaxPacketBytes = 16U * 1024U * 1024U;
constexpr size_t kMaxClipboardUtf8Bytes = 512U * 1024U;
constexpr size_t kMaxTextInputUtf8Bytes = 64U * 1024U;
constexpr uint8_t CARET_FLAG_VALID = 0x01;

constexpr uint8_t IME_MODE_UNKNOWN = 0;
constexpr uint8_t IME_MODE_ENGLISH = 1;
constexpr uint8_t IME_MODE_CHINESE = 2;
constexpr uint8_t IME_FLAG_CAPS_LOCK = 0x01;
constexpr uint8_t IME_FLAG_CONVERSION_OPEN = 0x02;

constexpr uint8_t VIDEO_FLAG_IDR = 0x01;
constexpr uint8_t VIDEO_FLAG_HEVC = 0x02;

constexpr uint8_t VIDEO_INFO_FLAG_HEVC = 0x01;
constexpr uint8_t VIDEO_INFO_FLAG_DISCRETE_RESOLUTION = 0x02;

constexpr uint8_t CFG_FLAG_HEVC = 0x01;
constexpr uint8_t CFG_FLAG_VIRTUAL_DISPLAY = 0x02;
constexpr uint8_t CFG_FLAG_PRIVACY_SCREEN = 0x04;
constexpr uint8_t CFG_FLAG_CURSOR_CACHE = 0x08;
constexpr uint8_t CFG_FLAG_AUDIO_REDIRECT = 0x10;
constexpr uint8_t CFG_FLAG_LOCK_ON_DISCONNECT = 0x20;
constexpr uint8_t CFG_FLAG_EXTEND_DISPLAY = 0x40;
constexpr uint8_t CFG_FLAG_BLOCK_HOST_INPUT = 0x80;

// Optional byte 9 in MSG_HELLO / MSG_SET_VIDEO_CONFIG when targeting a Linux host
// (non-overlapping with Android resolution wire modes 1..5 and extend placement 1..4).
constexpr uint8_t LINUX_SCALE_MODE_WIRE_NONE = 0x00;
constexpr uint8_t LINUX_SCALE_MODE_WIRE_PROPORTIONAL = 0x10;
constexpr uint8_t LINUX_SCALE_MODE_WIRE_FRACTIONAL = 0x11;

constexpr uint8_t KEY_FLAG_DOWN = 0x01;
constexpr uint8_t KEY_FLAG_EXTENDED = 0x02;
constexpr uint8_t KEY_FLAG_HAS_NUMLOCK = 0x04;
constexpr uint8_t KEY_FLAG_NUMLOCK_ON = 0x08;

constexpr uint8_t SPECIAL_WIN_TAP = 1;
constexpr uint8_t SPECIAL_CTRL_ALT_DEL = 2;
constexpr uint8_t SPECIAL_DISCONNECT_LOCK = 3;
constexpr uint8_t SPECIAL_EXTEND_DISCONNECT = 4;

constexpr uint8_t CURSOR_FLAG_VISIBLE = 0x01;
constexpr uint8_t CURSOR_FLAG_HAS_SHAPE = 0x02;
constexpr uint8_t CURSOR_FLAG_SHAPE_REF = 0x04;
constexpr uint8_t CURSOR_FLAG_CACHE_STORE = 0x08;
constexpr uint8_t CURSOR_FLAG_NO_POS = 0x10;

inline void write_u16be(uint8_t* dst, uint16_t v) {
  dst[0] = static_cast<uint8_t>((v >> 8) & 0xFF);
  dst[1] = static_cast<uint8_t>(v & 0xFF);
}

inline void write_u32be(uint8_t* dst, uint32_t v) {
  dst[0] = static_cast<uint8_t>((v >> 24) & 0xFF);
  dst[1] = static_cast<uint8_t>((v >> 16) & 0xFF);
  dst[2] = static_cast<uint8_t>((v >> 8) & 0xFF);
  dst[3] = static_cast<uint8_t>(v & 0xFF);
}

inline void write_u64be(uint8_t* dst, uint64_t v) {
  for (int i = 0; i < 8; ++i) {
    dst[i] = static_cast<uint8_t>((v >> ((7 - i) * 8)) & 0xFF);
  }
}

inline uint16_t read_u16be(const uint8_t* src) {
  return static_cast<uint16_t>((static_cast<uint16_t>(src[0]) << 8) | static_cast<uint16_t>(src[1]));
}

inline int16_t read_i16be(const uint8_t* src) {
  return static_cast<int16_t>(read_u16be(src));
}

inline uint32_t read_u32be(const uint8_t* src) {
  return (static_cast<uint32_t>(src[0]) << 24) |
         (static_cast<uint32_t>(src[1]) << 16) |
         (static_cast<uint32_t>(src[2]) << 8) |
         static_cast<uint32_t>(src[3]);
}

inline bool wait_fd_readable(int fd, int timeout_ms) {
  struct pollfd pfd{};
  pfd.fd = fd;
  pfd.events = POLLIN;
  int rc = ::poll(&pfd, 1, timeout_ms);
  return rc > 0 && (pfd.revents & (POLLIN | POLLHUP | POLLERR)) != 0;
}

inline bool recv_exact(int fd, uint8_t* buf, size_t len) {
  size_t off = 0;
  while (off < len) {
    ssize_t n = ::recv(fd, buf + off, len - off, 0);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) return false;
    off += static_cast<size_t>(n);
  }
  return true;
}

inline bool send_exact(int fd, const uint8_t* buf, size_t len) {
  size_t off = 0;
  while (off < len) {
    ssize_t n = ::send(fd, buf + off, len - off, MSG_NOSIGNAL);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) return false;
    off += static_cast<size_t>(n);
  }
  return true;
}

inline bool send_packet(int fd, uint8_t type, const uint8_t* payload, size_t payload_len) {
  uint8_t hdr[5];
  write_u32be(hdr, static_cast<uint32_t>(1 + payload_len));
  hdr[4] = type;
  if (!send_exact(fd, hdr, sizeof(hdr))) {
    return false;
  }
  if (payload_len > 0 && !send_exact(fd, payload, payload_len)) {
    return false;
  }
  return true;
}

inline bool constant_time_equals(const std::string& a, const std::string& b) {
  if (a.size() != b.size()) return false;
  unsigned char diff = 0;
  for (size_t i = 0; i < a.size(); ++i) {
    diff |= static_cast<unsigned char>(a[i]) ^ static_cast<unsigned char>(b[i]);
  }
  return diff == 0;
}

}  // namespace ldq
