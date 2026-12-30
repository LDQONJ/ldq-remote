#pragma once

#include <cstdint>
#include <cstring>
#include <vector>
#include <winsock2.h>
#include <ws2tcpip.h>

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
  MSG_CURSOR_METRICS = 0x0C,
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
  MSG_UNLOCK_SESSION = 0x1A,
  MSG_TEXT_INPUT = 0x1B,
  MSG_TOUCH_INPUT = 0x1C,
  MSG_PEN_INPUT = 0x1D,
  MSG_SELECT_DISPLAY = 0x1E,
  MSG_AUTH = 0x1F,
  MSG_SET_VIDEO_ENCODER = 0x20,
  MSG_IME_STATE = 0x21,
  MSG_IME_TOGGLE = 0x22,
  MSG_MIC_CONTROL = 0x23,  // request ID (BE32), 1=start / 0=stop, optional codec (0=PCM, 1=Opus)
  MSG_MIC_STATUS = 0x24,   // request ID (BE32), MicrophoneStatus
  MSG_MIC_FRAME = 0x25,    // request ID (BE32), 20 ms 16 kHz mono PCM16LE or Opus packet
};

constexpr size_t kMaxTextInputUtf8Bytes = 64 * 1024;
constexpr uint8_t CARET_FLAG_VALID = 0x01;

constexpr uint8_t IME_MODE_UNKNOWN = 0;
constexpr uint8_t IME_MODE_ENGLISH = 1;
constexpr uint8_t IME_MODE_CHINESE = 2;
constexpr uint8_t IME_FLAG_CAPS_LOCK = 0x01;
constexpr uint8_t IME_FLAG_CONVERSION_OPEN = 0x02;

constexpr uint8_t KEY_FLAG_DOWN = 0x01;
constexpr uint8_t KEY_FLAG_EXTENDED = 0x02;
constexpr uint8_t KEY_FLAG_HAS_NUMLOCK = 0x04;
constexpr uint8_t KEY_FLAG_NUMLOCK_ON = 0x08;

inline bool is_numpad_digit_or_decimal_scancode(uint16_t scancode, bool extended) {
  if (extended) return false;
  switch (scancode) {
    case 0x47: // Keypad 7 / Home
    case 0x48: // Keypad 8 / Up
    case 0x49: // Keypad 9 / PgUp
    case 0x4B: // Keypad 4 / Left
    case 0x4C: // Keypad 5 / Clear
    case 0x4D: // Keypad 6 / Right
    case 0x4F: // Keypad 1 / End
    case 0x50: // Keypad 2 / Down
    case 0x51: // Keypad 3 / PgDn
    case 0x52: // Keypad 0 / Insert
    case 0x53: // Keypad . / Delete
      return true;
    default:
      return false;
  }
}

/**
 * Tracks recent synthetic NumLock toggles so rapid consecutive keypad presses
 * do not double-toggle before the OS input queue reflects the state change.
 */
struct NumLockSyncTracker {
  bool pending_sync = false;
  bool pending_target_on = false;
  int64_t pending_since_ms = 0;
  static constexpr int64_t kPendingGraceMs = 120;

  bool effective_host_numlock(bool raw_os_on, int64_t now_ms) {
    if (!pending_sync) {
      return raw_os_on;
    }
    if (raw_os_on == pending_target_on || (now_ms - pending_since_ms) >= kPendingGraceMs) {
      pending_sync = false;
      return raw_os_on;
    }
    return pending_target_on;
  }

  bool should_toggle_before_key(
      uint16_t scancode,
      bool extended,
      bool is_down,
      bool has_numlock,
      bool desired_numlock_on,
      bool raw_os_on,
      int64_t now_ms) {
    if (scancode == 0x45 && is_down) {
      // Explicit NumLock or Pause press invalidates synthetic pending assumptions.
      pending_sync = false;
      return false;
    }
    if (!has_numlock || !is_down || !is_numpad_digit_or_decimal_scancode(scancode, extended)) {
      return false;
    }
    const bool host_on = effective_host_numlock(raw_os_on, now_ms);
    if (host_on == desired_numlock_on) {
      return false;
    }
    pending_sync = true;
    pending_target_on = desired_numlock_on;
    pending_since_ms = now_ms;
    return true;
  }

  void cancel_pending() {
    pending_sync = false;
  }
};

constexpr uint8_t VIDEO_FLAG_IDR = 0x01;
constexpr uint8_t VIDEO_FLAG_HEVC = 0x02;

constexpr uint8_t CFG_FLAG_HEVC = 0x01;
constexpr uint8_t CFG_FLAG_VIRTUAL_DISPLAY = 0x02;
constexpr uint8_t CFG_FLAG_PRIVACY_SCREEN = 0x04;
constexpr uint8_t CFG_FLAG_CURSOR_CACHE = 0x08;
constexpr uint8_t CFG_FLAG_AUDIO_REDIRECT = 0x10;
constexpr uint8_t CFG_FLAG_LOCK_ON_DISCONNECT = 0x20;
constexpr uint8_t CFG_FLAG_EXTEND_DISPLAY = 0x40;
constexpr uint8_t CFG_FLAG_BLOCK_HOST_INPUT = 0x80;

constexpr uint8_t SPECIAL_WIN_TAP = 1;
constexpr uint8_t SPECIAL_CTRL_ALT_DEL = 2;
constexpr uint8_t SPECIAL_DISCONNECT_LOCK = 3;
constexpr uint8_t SPECIAL_EXTEND_DISCONNECT = 4;

constexpr uint8_t EXTEND_PLACEMENT_RIGHT = 0;
constexpr uint8_t EXTEND_PLACEMENT_LEFT = 1;
constexpr uint8_t EXTEND_PLACEMENT_TOP = 2;
constexpr uint8_t EXTEND_PLACEMENT_BOTTOM = 3;

constexpr uint8_t TOUCH_PHASE_DOWN = 0;
constexpr uint8_t TOUCH_PHASE_MOVE = 1;
constexpr uint8_t TOUCH_PHASE_UP = 2;
constexpr uint8_t TOUCH_PHASE_CANCEL = 3;

constexpr uint8_t PEN_PHASE_HOVER = 0;
constexpr uint8_t PEN_PHASE_DOWN = 1;
constexpr uint8_t PEN_PHASE_MOVE = 2;
constexpr uint8_t PEN_PHASE_UP = 3;
constexpr uint8_t PEN_PHASE_HOVER_EXIT = 4;
constexpr uint8_t PEN_PHASE_CANCEL = 5;

constexpr uint8_t PEN_WIRE_FLAG_BARREL = 0x01;
constexpr uint8_t PEN_WIRE_FLAG_ERASER = 0x02;
constexpr uint8_t PEN_WIRE_FLAG_INVERTED = 0x04;
constexpr uint8_t PEN_WIRE_FLAG_HAS_PRESSURE = 0x08;
constexpr uint8_t PEN_WIRE_FLAG_HAS_TILT = 0x10;
constexpr uint8_t PEN_WIRE_FLAG_HAS_ROTATION = 0x20;

constexpr uint8_t AUDIO_CODEC_AAC = 1;
constexpr uint8_t AUDIO_CODEC_PCM_S16 = 2;
constexpr uint8_t AUDIO_FLAG_DISCONTINUITY = 0x01;

constexpr uint8_t CURSOR_FLAG_VISIBLE = 0x01;
constexpr uint8_t CURSOR_FLAG_HAS_SHAPE = 0x02;
constexpr uint8_t CURSOR_FLAG_SHAPE_REF = 0x04;
constexpr uint8_t CURSOR_FLAG_CACHE_STORE = 0x08;
constexpr uint8_t CURSOR_FLAG_NO_POS = 0x10;

inline void write_u16be(uint8_t* dst, uint16_t v) {
  dst[0] = static_cast<uint8_t>((v >> 8) & 0xFF);
  dst[1] = static_cast<uint8_t>(v & 0xFF);
}

inline void write_i16be(uint8_t* dst, int16_t v) {
  write_u16be(dst, static_cast<uint16_t>(v));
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
  return (static_cast<uint16_t>(src[0]) << 8) | static_cast<uint16_t>(src[1]);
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

inline bool recv_exact(SOCKET s, uint8_t* buf, size_t len) {
  size_t off = 0;
  while (off < len) {
    int n = ::recv(s, reinterpret_cast<char*>(buf + off), static_cast<int>(len - off), 0);
    if (n <= 0) {
      return false;
    }
    off += static_cast<size_t>(n);
  }
  return true;
}

inline bool send_exact(SOCKET s, const uint8_t* buf, size_t len) {
  size_t off = 0;
  while (off < len) {
    int n = ::send(s, reinterpret_cast<const char*>(buf + off), static_cast<int>(len - off), 0);
    if (n <= 0) {
      return false;
    }
    off += static_cast<size_t>(n);
  }
  return true;
}

inline bool send_packet(SOCKET s, uint8_t type, const uint8_t* payload, size_t payload_len) {
  uint8_t hdr[5];
  write_u32be(hdr, static_cast<uint32_t>(1 + payload_len));
  hdr[4] = type;
  if (!send_exact(s, hdr, sizeof(hdr))) {
    return false;
  }
  if (payload_len > 0 && !send_exact(s, payload, payload_len)) {
    return false;
  }
  return true;
}

}  // namespace ldq
