#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <winsock2.h>
#include <windows.h>

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <string>
#include <string_view>
#include <vector>

namespace ldq_viewer::stream {

constexpr size_t kMaxPacketBytes = 16U * 1024U * 1024U;
constexpr size_t kMaxClipboardUtf8Bytes = 512U * 1024U;
constexpr size_t kMaxUnlockPasswordBytes = 512U;
constexpr size_t kMaxTextInputUtf8Bytes = 64U * 1024U;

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
};

enum VideoFlags : uint8_t {
  VIDEO_FLAG_IDR = 0x01,
  VIDEO_FLAG_HEVC = 0x02,
};

enum ConfigFlags : uint8_t {
  CFG_FLAG_HEVC = 0x01,
  CFG_FLAG_VIRTUAL_DISPLAY = 0x02,
  CFG_FLAG_PRIVACY_SCREEN = 0x04,
  CFG_FLAG_CURSOR_CACHE = 0x08,
  CFG_FLAG_AUDIO_REDIRECT = 0x10,
  CFG_FLAG_LOCK_ON_DISCONNECT = 0x20,
  CFG_FLAG_EXTEND_DISPLAY = 0x40,
  CFG_FLAG_BLOCK_HOST_INPUT = 0x80,
};

enum CursorFlags : uint8_t {
  CURSOR_FLAG_VISIBLE = 0x01,
  CURSOR_FLAG_HAS_SHAPE = 0x02,
  CURSOR_FLAG_SHAPE_REF = 0x04,
  CURSOR_FLAG_CACHE_STORE = 0x08,
  CURSOR_FLAG_NO_POS = 0x10,
};

enum AudioCodec : uint8_t {
  AUDIO_CODEC_AAC = 1,
  AUDIO_CODEC_PCM_S16 = 2,
};

enum AudioFlags : uint8_t {
  AUDIO_FLAG_DISCONTINUITY = 0x01,
};

enum SpecialAction : uint8_t {
  SPECIAL_WIN_TAP = 1,
  SPECIAL_CTRL_ALT_DEL = 2,
  SPECIAL_DISCONNECT_LOCK = 3,
};

inline uint16_t readU16BE(const uint8_t* p) {
  return static_cast<uint16_t>((static_cast<uint16_t>(p[0]) << 8) | static_cast<uint16_t>(p[1]));
}

inline int16_t readI16BE(const uint8_t* p) {
  return static_cast<int16_t>(readU16BE(p));
}

inline uint32_t readU32BE(const uint8_t* p) {
  return (static_cast<uint32_t>(p[0]) << 24) |
         (static_cast<uint32_t>(p[1]) << 16) |
         (static_cast<uint32_t>(p[2]) << 8) |
         static_cast<uint32_t>(p[3]);
}

inline uint64_t readU64BE(const uint8_t* p) {
  return (static_cast<uint64_t>(readU32BE(p)) << 32) | static_cast<uint64_t>(readU32BE(p + 4));
}

inline void writeU16BE(uint8_t* p, uint16_t v) {
  p[0] = static_cast<uint8_t>((v >> 8) & 0xFF);
  p[1] = static_cast<uint8_t>(v & 0xFF);
}

inline void writeI16BE(uint8_t* p, int16_t v) {
  writeU16BE(p, static_cast<uint16_t>(v));
}

inline void writeU32BE(uint8_t* p, uint32_t v) {
  p[0] = static_cast<uint8_t>((v >> 24) & 0xFF);
  p[1] = static_cast<uint8_t>((v >> 16) & 0xFF);
  p[2] = static_cast<uint8_t>((v >> 8) & 0xFF);
  p[3] = static_cast<uint8_t>(v & 0xFF);
}

struct VideoInfo {
  uint32_t captureWidth = 1920;
  uint32_t captureHeight = 1080;
  uint32_t streamWidth = 1920;
  uint32_t streamHeight = 1080;
  uint8_t fps = 60;
  bool isHevc = false;
  uint16_t cursorRefHeightPx = 0;
  uint16_t hostScalePercent = 0;
};

struct CursorMetricsPacket {
  uint16_t cursorRefHeightPx = 0;
  uint16_t hostScalePercent = 0;
};

struct VideoFrameView {
  bool isIdr = false;
  bool isHevc = false;
  uint64_t ptsUs = 0;
  uint32_t seq = 0;
  const uint8_t* bitstream = nullptr;
  size_t bitstreamLen = 0;
};

struct CursorPacket {
  bool visible = true;
  bool hasPosition = true;
  bool hasShape = false;
  bool shapeRef = false;
  bool cacheStore = false;
  uint16_t x = 0;
  uint16_t y = 0;
  uint16_t shapeWidth = 0;
  uint16_t shapeHeight = 0;
  uint16_t hotX = 0;
  uint16_t hotY = 0;
  uint32_t shapeHash = 0;
  uint8_t shapeSeq = 0;
  const uint8_t* rgba = nullptr;
  size_t rgbaLen = 0;
};

struct AudioInfo {
  uint8_t codec = AUDIO_CODEC_AAC;
  uint32_t sampleRate = 48000;
  uint8_t channels = 2;
  uint8_t bitsPerSample = 16;
  std::vector<uint8_t> codecConfig;
};

struct AudioFramePacket {
  uint64_t ptsUs = 0;
  uint32_t seq = 0;
  bool discontinuity = false;
  std::vector<uint8_t> data;
};

struct TunnelMetrics {
  double hostLossPercent = 0.0;
  uint16_t hostCwndKB = 0;
  uint16_t rttMs = 0;
  uint32_t hostCapKbps = 0;
  int64_t hostRetransTotal = -1;
};

inline int effectiveBitrateMbps(int configuredMbps) {
  return (configuredMbps <= 0) ? 15 : std::clamp(configuredMbps, 1, 80);
}

inline void clampSymmetricStreamEnvelope(int rw, int rh, uint32_t& outW, uint32_t& outH) {
  const bool portrait = (rh > rw && rw <= 2400);
  const int minW = 640;
  const int maxW = portrait ? 2400 : 3840;
  const int minH = portrait ? 640 : 480;
  const int maxH = portrait ? 3840 : 2400;
  int cw = std::clamp(rw & ~1, minW, maxW);
  int ch = std::clamp(rh & ~1, minH, maxH);
  if (portrait && static_cast<uint64_t>(cw) * static_cast<uint64_t>(ch) > 3840ULL * 2400ULL) {
    ch = std::clamp(static_cast<int>((3840ULL * 2400ULL) / static_cast<uint64_t>(cw)) & ~1, minH, maxH);
  }
  outW = static_cast<uint32_t>(cw);
  outH = static_cast<uint32_t>(ch);
}

inline void resolveStreamDimensions(int cfgW, int cfgH, int fallbackW, int fallbackH, uint32_t& outW, uint32_t& outH) {
  int rw = (cfgW > 0 && cfgH > 0) ? cfgW : fallbackW;
  int rh = (cfgW > 0 && cfgH > 0) ? cfgH : fallbackH;
  if (rw <= 0 || rh <= 0) {
    rw = 1920;
    rh = 1080;
  }
  const int maxSideW = (rh > rw && rw <= 2400) ? 2400 : 3840;
  const int maxSideH = (rh > rw && rw <= 2400) ? 3840 : 2400;
  if (rw > maxSideW || rh > maxSideH) {
    double s = std::min(static_cast<double>(maxSideW) / rw, static_cast<double>(maxSideH) / rh);
    rw = static_cast<int>(std::lround(rw * s));
    rh = static_cast<int>(std::lround(rh * s));
  }
  clampSymmetricStreamEnvelope(rw, rh, outW, outH);
}

inline void resolveWindowFallbackDimensions(
    bool fullscreen,
    int monitorW,
    int monitorH,
    int clientW,
    int clientH,
    int& outFallbackW,
    int& outFallbackH) {
  if (fullscreen && monitorW > 0 && monitorH > 0) {
    outFallbackW = std::max<int>(640, monitorW);
    outFallbackH = std::max<int>(480, monitorH);
    return;
  }
  if (!fullscreen && clientW > 0 && clientH > 0) {
    outFallbackW = clientW;
    outFallbackH = clientH;
    return;
  }
  outFallbackW = 1920;
  outFallbackH = 1080;
}

inline bool shouldSyncDynamicStreamResize(
    bool dynamicFollowWindow,
    bool videoInfoReady,
    uint32_t wantW,
    uint32_t wantH,
    uint32_t curStreamW,
    uint32_t curStreamH,
    uint32_t curCaptureW,
    uint32_t curCaptureH,
    uint32_t lastRequestedW,
    uint32_t lastRequestedH) {
  if (!dynamicFollowWindow || !videoInfoReady || wantW == 0 || wantH == 0) {
    return false;
  }
  if (wantW == lastRequestedW && wantH == lastRequestedH) {
    return false;
  }
  return (wantW != curStreamW || wantH != curStreamH ||
          wantW != curCaptureW || wantH != curCaptureH);
}

inline void fitClientSizeToAspectInBounds(
    int desiredClientW,
    int desiredClientH,
    int aspectW,
    int aspectH,
    int maxClientW,
    int maxClientH,
    int& outClientW,
    int& outClientH,
    int minClientW = 320,
    int minClientH = 240) {
  if (aspectW <= 0 || aspectH <= 0) {
    outClientW = std::clamp(desiredClientW, minClientW, std::max(minClientW, maxClientW));
    outClientH = std::clamp(desiredClientH, minClientH, std::max(minClientH, maxClientH));
    return;
  }
  const double ratio = static_cast<double>(aspectW) / static_cast<double>(aspectH);
  const int capW = std::max(minClientW, maxClientW);
  const int capH = std::max(minClientH, maxClientH);
  const int effMinW = std::max(minClientW, static_cast<int>(std::ceil(static_cast<double>(minClientH) * ratio)));
  const int effMaxW = std::max(effMinW, std::min(capW, static_cast<int>(std::floor(static_cast<double>(capH) * ratio))));

  int cw = desiredClientW;
  if (cw <= 0 && desiredClientH > 0) {
    cw = static_cast<int>(std::lround(static_cast<double>(desiredClientH) * ratio));
  }
  if (cw <= 0) {
    cw = aspectW;
  }
  cw = std::clamp(cw, effMinW, effMaxW);
  int ch = std::max(1, static_cast<int>(std::lround(static_cast<double>(cw) * aspectH / aspectW)));
  if (ch > capH) {
    ch = capH;
    cw = std::max(1, static_cast<int>(std::lround(static_cast<double>(ch) * aspectW / aspectH)));
  }
  outClientW = cw;
  outClientH = ch;
}

// Adjust outer window RECT during Win32 WM_SIZING (edge=1..8) so client area locks to aspectW:aspectH.
// Corner gestures lock inOutCornerWidthDrives (-1=undecided, 0=height, 1=width) once movement passes a 4px threshold
// relative to the drag-start client dimensions so WM_SIZING never oscillates back and forth between snapped axes.
inline void adjustWindowRectForAspectRatio(
    int wmszEdge,
    long& left,
    long& top,
    long& right,
    long& bottom,
    int aspectW,
    int aspectH,
    int frameW,
    int frameH,
    int startClientW,
    int startClientH,
    int& inOutCornerWidthDrives,
    int maxWorkW,
    int maxWorkH,
    int minClientW = 320,
    int minClientH = 240) {
  if (aspectW <= 0 || aspectH <= 0) return;

  const long fw = std::max<int>(0, frameW);
  const long fh = std::max<int>(0, frameH);
  const long dragCW = std::max<long>(1, (right - left) - fw);
  const long dragCH = std::max<long>(1, (bottom - top) - fh);
  const double ratio = static_cast<double>(aspectW) / static_cast<double>(aspectH);

  const long minCW = std::max<long>(minClientW, static_cast<long>(std::ceil(static_cast<double>(minClientH) * ratio)));
  const long minCH = std::max<long>(minClientH, static_cast<long>(std::ceil(static_cast<double>(minClientW) / ratio)));
  long maxCW = 16384;
  long maxCH = 16384;
  if (maxWorkW > fw && maxWorkH > fh) {
    const long availCW = maxWorkW - fw;
    const long availCH = maxWorkH - fh;
    maxCW = std::max<long>(minCW, std::min<long>(availCW, static_cast<long>(std::floor(static_cast<double>(availCH) * ratio))));
    maxCH = std::max<long>(minCH, std::min<long>(availCH, static_cast<long>(std::floor(static_cast<double>(availCW) / ratio))));
  }

  bool widthDrives = true;
  if (wmszEdge == 1 || wmszEdge == 2) {  // WMSZ_LEFT / WMSZ_RIGHT
    widthDrives = true;
  } else if (wmszEdge == 3 || wmszEdge == 6) {  // WMSZ_TOP / WMSZ_BOTTOM
    widthDrives = false;
  } else {
    if (inOutCornerWidthDrives == 1) {
      widthDrives = true;
    } else if (inOutCornerWidthDrives == 0) {
      widthDrives = false;
    } else if (startClientW > 0 && startClientH > 0) {
      const long dW = std::abs(dragCW - static_cast<long>(startClientW));
      const long dH = std::abs(dragCH - static_cast<long>(startClientH));
      widthDrives = (static_cast<long long>(dW) * startClientH >= static_cast<long long>(dH) * startClientW);
      if (dW >= 4 || dH >= 4) {
        inOutCornerWidthDrives = widthDrives ? 1 : 0;
      }
    }
  }

  long newCW = dragCW;
  long newCH = dragCH;
  if (widthDrives) {
    newCW = std::clamp<long>(dragCW, minCW, maxCW);
    newCH = std::max<long>(1, static_cast<long>(std::lround(static_cast<double>(newCW) / ratio)));
  } else {
    newCH = std::clamp<long>(dragCH, minCH, maxCH);
    newCW = std::max<long>(1, static_cast<long>(std::lround(static_cast<double>(newCH) * ratio)));
  }

  const long outWinW = newCW + fw;
  const long outWinH = newCH + fh;
  const bool anchorRight = (wmszEdge == 1 || wmszEdge == 4 || wmszEdge == 7);
  const bool anchorBottom = (wmszEdge == 3 || wmszEdge == 4 || wmszEdge == 5);
  if (anchorRight) left = right - outWinW;
  else right = left + outWinW;
  if (anchorBottom) top = bottom - outWinH;
  else bottom = top + outWinH;
}

inline std::vector<uint8_t> encodeVideoConfig(
    uint32_t width,
    uint32_t height,
    int fps,
    int bitrateMbps,
    bool preferHevc,
    bool useVirtualDisplay,
    bool privacyScreen,
    bool enableCursorCache,
    bool redirectAudio,
    bool lockOnDisconnect,
    int streamScalePercent,
    bool blockHostInput = false) {
  uint32_t cw = 0;
  uint32_t ch = 0;
  clampSymmetricStreamEnvelope(static_cast<int>(width), static_cast<int>(height), cw, ch);
  const uint8_t cfps = static_cast<uint8_t>(std::clamp(fps, 15, 120));
  const uint8_t cbps = static_cast<uint8_t>(std::clamp(bitrateMbps, 1, 80));
  const uint16_t cscale = (streamScalePercent <= 0) ? 0 : static_cast<uint16_t>(std::clamp(streamScalePercent, 100, 300));
  const bool effPriv = useVirtualDisplay && privacyScreen;

  uint8_t flags = 0;
  if (preferHevc) flags |= CFG_FLAG_HEVC;
  if (useVirtualDisplay) flags |= CFG_FLAG_VIRTUAL_DISPLAY;
  if (effPriv) flags |= CFG_FLAG_PRIVACY_SCREEN;
  if (enableCursorCache) flags |= CFG_FLAG_CURSOR_CACHE;
  if (redirectAudio) flags |= CFG_FLAG_AUDIO_REDIRECT;
  if (lockOnDisconnect) flags |= CFG_FLAG_LOCK_ON_DISCONNECT;
  if (blockHostInput) flags |= CFG_FLAG_BLOCK_HOST_INPUT;

  std::vector<uint8_t> out(9);
  writeU16BE(out.data() + 0, static_cast<uint16_t>(cw));
  writeU16BE(out.data() + 2, static_cast<uint16_t>(ch));
  out[4] = cfps;
  out[5] = cbps;
  out[6] = flags;
  writeU16BE(out.data() + 7, cscale);
  return out;
}

inline bool parseVideoInfo(const uint8_t* p, size_t len, VideoInfo& out) {
  if (!p || len < 10) return false;
  out.captureWidth = std::max<uint32_t>(1, readU16BE(p + 0));
  out.captureHeight = std::max<uint32_t>(1, readU16BE(p + 2));
  out.streamWidth = std::max<uint32_t>(1, readU16BE(p + 4));
  out.streamHeight = std::max<uint32_t>(1, readU16BE(p + 6));
  out.fps = p[8];
  out.isHevc = (p[9] & 0x01) != 0;
  if (len >= 14) {
    out.cursorRefHeightPx = readU16BE(p + 10);
    out.hostScalePercent = readU16BE(p + 12);
  } else {
    out.cursorRefHeightPx = 0;
    out.hostScalePercent = 0;
  }
  return true;
}

inline bool parseCursorMetrics(const uint8_t* p, size_t len, CursorMetricsPacket& out) {
  if (!p || len < 4) return false;
  out.cursorRefHeightPx = readU16BE(p + 0);
  out.hostScalePercent = readU16BE(p + 2);
  return true;
}

inline bool parseVideoFrame(const uint8_t* p, size_t len, VideoFrameView& out) {
  if (!p || len <= 13) return false;
  out.isIdr = (p[0] & VIDEO_FLAG_IDR) != 0;
  out.isHevc = (p[0] & VIDEO_FLAG_HEVC) != 0;
  out.ptsUs = readU64BE(p + 1);
  out.seq = readU32BE(p + 9);
  out.bitstream = p + 13;
  out.bitstreamLen = len - 13;
  return true;
}

inline bool parseCursorState(const uint8_t* p, size_t len, CursorPacket& out) {
  if (!p || len < 13) return false;
  const uint8_t flags = p[0];
  out.visible = (flags & CURSOR_FLAG_VISIBLE) != 0;
  out.hasPosition = (flags & CURSOR_FLAG_NO_POS) == 0;
  out.hasShape = (flags & CURSOR_FLAG_HAS_SHAPE) != 0;
  out.shapeRef = (flags & CURSOR_FLAG_SHAPE_REF) != 0;
  out.cacheStore = (flags & CURSOR_FLAG_CACHE_STORE) != 0;
  out.x = readU16BE(p + 1);
  out.y = readU16BE(p + 3);
  out.shapeWidth = readU16BE(p + 5);
  out.shapeHeight = readU16BE(p + 7);
  out.hotX = readU16BE(p + 9);
  out.hotY = readU16BE(p + 11);
  out.shapeHash = 0;
  out.shapeSeq = 0;
  out.rgba = nullptr;
  out.rgbaLen = 0;

  size_t off = 13;
  if (out.shapeRef || out.cacheStore) {
    if (len < 18) return false;
    out.shapeHash = readU32BE(p + 13);
    out.shapeSeq = p[17];
    off = 18;
  }
  if (out.hasShape) {
    const size_t expectedRgba = static_cast<size_t>(out.shapeWidth) * static_cast<size_t>(out.shapeHeight) * 4U;
    if (expectedRgba == 0 || len < off + expectedRgba) return false;
    out.rgba = p + off;
    out.rgbaLen = expectedRgba;
  }
  return true;
}

inline bool parseAudioInfo(const uint8_t* p, size_t len, AudioInfo& out) {
  if (!p || len < 8) return false;
  out.codec = p[0];
  out.sampleRate = readU32BE(p + 1);
  if (out.sampleRate < 8000 || out.sampleRate > 192000) out.sampleRate = 48000;
  out.channels = (p[5] == 1) ? 1 : 2;
  out.bitsPerSample = p[6] ? p[6] : 16;
  const size_t cfgLen = p[7];
  if (len < 8 + cfgLen) return false;
  out.codecConfig.assign(p + 8, p + 8 + cfgLen);
  return true;
}

inline bool parseAudioFrame(const uint8_t* p, size_t len, AudioFramePacket& out) {
  if (!p || len <= 13) return false;
  out.ptsUs = readU64BE(p + 0);
  out.seq = readU32BE(p + 8);
  out.discontinuity = (p[12] & AUDIO_FLAG_DISCONTINUITY) != 0;
  out.data.assign(p + 13, p + len);
  return true;
}

inline bool parseTunnelMetrics(const uint8_t* p, size_t len, TunnelMetrics& out) {
  if (!p || len < 10) return false;
  out.hostLossPercent = static_cast<double>(readU16BE(p + 0)) / 100.0;
  out.hostCwndKB = readU16BE(p + 2);
  out.rttMs = readU16BE(p + 4);
  out.hostCapKbps = readU32BE(p + 6);
  // Bytes 10..11 hold effLossX100; bytes 12..15 hold host NACK retransmit count.
  out.hostRetransTotal = (len >= 16) ? static_cast<int64_t>(readU32BE(p + 12)) : -1;
  return true;
}

constexpr uint8_t KEY_FLAG_DOWN = 0x01;
constexpr uint8_t KEY_FLAG_EXTENDED = 0x02;
constexpr uint8_t KEY_FLAG_HAS_NUMLOCK = 0x04;
constexpr uint8_t KEY_FLAG_NUMLOCK_ON = 0x08;

inline bool isNumpadDigitOrDecimalScancode(uint16_t scancode, bool extended) {
  if (extended) return false;
  switch (scancode) {
    case 0x47:  // Keypad 7 / Home
    case 0x48:  // Keypad 8 / Up
    case 0x49:  // Keypad 9 / PgUp
    case 0x4B:  // Keypad 4 / Left
    case 0x4C:  // Keypad 5 / Clear
    case 0x4D:  // Keypad 6 / Right
    case 0x4F:  // Keypad 1 / End
    case 0x50:  // Keypad 2 / Down
    case 0x51:  // Keypad 3 / PgDn
    case 0x52:  // Keypad 0 / Insert
    case 0x53:  // Keypad . / Delete
      return true;
    default:
      return false;
  }
}

inline std::vector<uint8_t> encodeKeyEvent(
    uint16_t scancode,
    bool isDown,
    bool extended,
    bool hasNumLock = false,
    bool numLockOn = false) {
  std::vector<uint8_t> out(3);
  writeU16BE(out.data(), scancode);
  uint8_t flags = static_cast<uint8_t>((isDown ? KEY_FLAG_DOWN : 0x00) | (extended ? KEY_FLAG_EXTENDED : 0x00));
  if (hasNumLock) {
    flags |= KEY_FLAG_HAS_NUMLOCK;
    if (numLockOn) flags |= KEY_FLAG_NUMLOCK_ON;
  }
  out[2] = flags;
  return out;
}

inline std::vector<uint8_t> encodeMouseMove(uint16_t x, uint16_t y) {
  std::vector<uint8_t> out(4);
  writeU16BE(out.data() + 0, x);
  writeU16BE(out.data() + 2, y);
  return out;
}

inline std::vector<uint8_t> encodeMouseButton(uint8_t button, bool isDown, uint16_t x, uint16_t y) {
  std::vector<uint8_t> out(6);
  out[0] = button;
  out[1] = isDown ? 1 : 0;
  writeU16BE(out.data() + 2, x);
  writeU16BE(out.data() + 4, y);
  return out;
}

inline std::vector<uint8_t> encodeMouseScroll(int16_t dx, int16_t dy) {
  std::vector<uint8_t> out(4);
  writeI16BE(out.data() + 0, dx);
  writeI16BE(out.data() + 2, dy);
  return out;
}

inline std::vector<uint8_t> encodeUnlockPayload(const std::string& passwordUtf8) {
  size_t n = std::min(passwordUtf8.size(), kMaxUnlockPasswordBytes);
  return std::vector<uint8_t>(passwordUtf8.begin(), passwordUtf8.begin() + static_cast<ptrdiff_t>(n));
}

inline std::vector<uint8_t> encodeClipboardPayload(const std::string& utf8) {
  size_t n = std::min(utf8.size(), kMaxClipboardUtf8Bytes);
  return std::vector<uint8_t>(utf8.begin(), utf8.begin() + static_cast<ptrdiff_t>(n));
}

inline std::string_view truncateUtf8Prefix(std::string_view utf8, size_t maxBytes) {
  if (utf8.size() <= maxBytes) return utf8;
  size_t cut = maxBytes;
  while (cut > 0 && (static_cast<uint8_t>(utf8[cut]) & 0xC0U) == 0x80U) {
    --cut;
  }
  return utf8.substr(0, cut);
}

inline std::vector<uint8_t> encodeTextInput(const std::string& utf8) {
  const std::string_view bounded = truncateUtf8Prefix(utf8, kMaxTextInputUtf8Bytes);
  return std::vector<uint8_t>(bounded.begin(), bounded.end());
}

inline bool shouldTranslateStreamMessage(bool isDirectStream, bool panelOpen, UINT message, WPARAM wParam) {
  if (!isDirectStream || panelOpen) return true;
  const bool isKeyMsg =
      (message == WM_KEYDOWN || message == WM_KEYUP ||
       message == WM_SYSKEYDOWN || message == WM_SYSKEYUP);
  if (!isKeyMsg) return true;
  // Regular scancode keys bypass TranslateMessage to suppress local IMM/IME/Alt chimes,
  // while VK_PACKET (SendInput KEYEVENTF_UNICODE) must be translated so WM_CHAR arrives.
  return static_cast<uint32_t>(wParam & 0xFFFFU) == 0xE7U;
}

// Guard window-message keyboard forwarding so background/minimized/unfocused viewer windows never leak local typing.
inline bool shouldForwardWindowKeyboardInput(
    bool panelOpen,
    bool hwndValid,
    bool hwndVisible,
    bool hwndIconic,
    bool hwndEnabled,
    bool isForeground,
    bool hasFocus) {
  return !panelOpen && hwndValid && hwndVisible && !hwndIconic && hwndEnabled &&
         isForeground && hasFocus;
}

inline void computeRotatedStreamDimensions(int curW, int curH, bool wantPortrait, int& outW, int& outH) {
  const int safeW = (curW > 0) ? curW : 1920;
  const int safeH = (curH > 0) ? curH : 1080;
  const int shortSide = std::max(320, std::min(safeW, safeH) & ~1);
  const int longSide = std::max(shortSide, std::max(safeW, safeH) & ~1);
  if (wantPortrait) {
    outW = shortSide;
    outH = longSide;
  } else {
    outW = longSide;
    outH = shortSide;
  }
}

inline void computeFloatingWindowSize(
    int workW,
    int workH,
    int dpi,
    int remoteW,
    int remoteH,
    bool large,
    int& outW,
    int& outH) {
  const int safeWorkW = std::max(320, workW);
  const int safeWorkH = std::max(240, workH);
  const double density = std::max(1.0, static_cast<double>(dpi > 0 ? dpi : 96) / 96.0);
  const bool landscapeWork = safeWorkW >= safeWorkH;

  const int minW = static_cast<int>(std::lround((large ? 280.0 : 200.0) * density));
  const int maxW = landscapeWork
      ? std::min(
            static_cast<int>(std::lround((large ? 860.0 : 560.0) * density)),
            static_cast<int>(std::lround(safeWorkW * (large ? 0.72 : 0.50))))
      : static_cast<int>(std::lround(safeWorkW * (large ? 0.92 : 0.74)));
  const double ratio = landscapeWork ? (large ? 0.54 : 0.34) : (large ? 0.86 : 0.58);

  int w = std::clamp(static_cast<int>(std::lround(safeWorkW * ratio)), std::min(minW, maxW), std::max(120, maxW));
  const double aspect = static_cast<double>(std::max(1, remoteW)) / static_cast<double>(std::max(1, remoteH));
  int h = std::max(80, static_cast<int>(std::lround(static_cast<double>(w) / aspect)));

  const int maxH = std::max(120, static_cast<int>(std::lround(safeWorkH * (large ? 0.78 : 0.52))));
  if (h > maxH) {
    h = maxH;
    w = std::clamp(static_cast<int>(std::lround(static_cast<double>(h) * aspect)), 120, safeWorkW);
  }
  outW = std::max(120, w);
  outH = std::max(80, h);
}

inline void clampFloatingPosition(
    int x,
    int y,
    int winW,
    int winH,
    int workX,
    int workY,
    int workW,
    int workH,
    int marginPx,
    int snapThresholdPx,
    int& outX,
    int& outY) {
  const int margin = std::max(0, marginPx);
  const int minX = workX + margin;
  const int maxX = std::max(minX, workX + workW - winW - margin);
  const int minY = workY + margin;
  const int maxY = std::max(minY, workY + workH - winH - margin);
  int nx = std::clamp(x, minX, maxX);
  int ny = std::clamp(y, minY, maxY);
  if (snapThresholdPx > 0) {
    if (nx - minX <= snapThresholdPx) nx = minX;
    else if (maxX - nx <= snapThresholdPx) nx = maxX;
    if (ny - minY <= snapThresholdPx) ny = minY;
    else if (maxY - ny <= snapThresholdPx) ny = maxY;
  }
  outX = nx;
  outY = ny;
}

enum class FloatingDockEdge {
  NONE = 0,
  LEFT = 1,
  RIGHT = 2,
};

struct FloatingDockDecision {
  int targetX = 0;
  int targetY = 0;
  FloatingDockEdge dockEdge = FloatingDockEdge::NONE;
};

inline int computeFloatingDockPeekWidthPx(int dpi) {
  const double density = std::max(1.0, static_cast<double>(dpi > 0 ? dpi : 96) / 96.0);
  return static_cast<int>(std::lround(30.0 * density));
}

inline int computeFloatingDockedX(
    FloatingDockEdge edge,
    int winW,
    int workX,
    int workW,
    int peekWidthPx) {
  const int safePeek = std::clamp(peekWidthPx, 16, std::max(16, winW / 2));
  switch (edge) {
    case FloatingDockEdge::LEFT:
      return workX - (winW - safePeek);
    case FloatingDockEdge::RIGHT:
      return workX + workW - safePeek;
    case FloatingDockEdge::NONE:
    default:
      return workX;
  }
}

inline void clampFloatingDragPosition(
    int x,
    int y,
    int winW,
    int winH,
    int workX,
    int workY,
    int workW,
    int workH,
    int marginPx,
    int peekWidthPx,
    bool allowLeftDock,
    bool allowRightDock,
    int& outX,
    int& outY) {
  const int margin = std::max(0, marginPx);
  const int safePeek = std::clamp(peekWidthPx, 16, std::max(16, winW / 2));
  const int minX = allowLeftDock ? (workX - (winW - safePeek)) : (workX + margin);
  const int maxX = allowRightDock
      ? std::max(minX, workX + workW - safePeek)
      : std::max(minX, workX + workW - winW - margin);
  const int minY = workY + margin;
  const int maxY = std::max(minY, workY + workH - winH - margin);
  outX = std::clamp(x, minX, maxX);
  outY = std::clamp(y, minY, maxY);
}

inline FloatingDockDecision decideFloatingReleaseTarget(
    int currentX,
    int currentY,
    float velocityX,
    FloatingDockEdge wasDocked,
    int winW,
    int winH,
    int workX,
    int workY,
    int workW,
    int workH,
    int peekWidthPx,
    int marginPx,
    int dpi,
    bool allowLeftDock,
    bool allowRightDock) {
  const double density = std::max(1.0, static_cast<double>(dpi > 0 ? dpi : 96) / 96.0);
  const int safePeek = std::clamp(peekWidthPx, 16, std::max(16, winW / 2));
  const int margin = std::max(0, marginPx);
  const int minY = workY + margin;
  const int maxY = std::max(minY, workY + workH - winH - margin);
  const int clampedY = std::clamp(currentY, minY, maxY);

  const int minInsideX = workX + margin;
  const int maxInsideX = std::max(minInsideX, workX + workW - winW - margin);
  const int restLeftX = computeFloatingDockedX(FloatingDockEdge::LEFT, winW, workX, workW, safePeek);
  const int restRightX = computeFloatingDockedX(FloatingDockEdge::RIGHT, winW, workX, workW, safePeek);
  const int pullOutDist = std::min(
      static_cast<int>(std::lround(winW * 0.22)),
      static_cast<int>(std::lround(56.0 * density)));
  const float popOutVelocity = static_cast<float>(450.0 * density);

  if (wasDocked == FloatingDockEdge::LEFT) {
    const bool pulledInward = currentX >= restLeftX + pullOutDist;
    const bool flickedInward = velocityX >= popOutVelocity && currentX > restLeftX + static_cast<int>(std::lround(8.0 * density));
    if (pulledInward || flickedInward) {
      return {std::clamp(currentX, minInsideX, maxInsideX), clampedY, FloatingDockEdge::NONE};
    }
    return {restLeftX, clampedY, FloatingDockEdge::LEFT};
  }
  if (wasDocked == FloatingDockEdge::RIGHT) {
    const bool pulledInward = currentX <= restRightX - pullOutDist;
    const bool flickedInward = velocityX <= -popOutVelocity && currentX < restRightX - static_cast<int>(std::lround(8.0 * density));
    if (pulledInward || flickedInward) {
      return {std::clamp(currentX, minInsideX, maxInsideX), clampedY, FloatingDockEdge::NONE};
    }
    return {restRightX, clampedY, FloatingDockEdge::RIGHT};
  }

  const int hideOverlap = static_cast<int>(std::lround(winW * 0.20));
  const float flickDockVel = static_cast<float>(620.0 * density);
  if (allowLeftDock &&
      (currentX <= workX - hideOverlap ||
       (velocityX <= -flickDockVel && currentX <= workX + static_cast<int>(std::lround(workW * 0.16))))) {
    return {restLeftX, clampedY, FloatingDockEdge::LEFT};
  }
  if (allowRightDock &&
      ((currentX + winW) >= (workX + workW + hideOverlap) ||
       (velocityX >= flickDockVel && (currentX + winW) >= (workX + static_cast<int>(std::lround(workW * 0.84)))))) {
    return {restRightX, clampedY, FloatingDockEdge::RIGHT};
  }

  const int snapThreshold = static_cast<int>(std::lround(24.0 * density));
  int targetX = std::clamp(currentX, minInsideX, maxInsideX);
  if (targetX - minInsideX <= snapThreshold) {
    targetX = minInsideX;
  } else if (maxInsideX - targetX <= snapThreshold) {
    targetX = maxInsideX;
  }
  return {targetX, clampedY, FloatingDockEdge::NONE};
}

class Utf16TextAccumulator {
 public:
  void reset() { pendingHighSurrogate_ = 0; }

  bool pushUtf16Unit(uint16_t unit, std::string& outUtf8) {
    outUtf8.clear();
    if (unit >= 0xD800U && unit <= 0xDBFFU) {
      pendingHighSurrogate_ = unit;
      return false;
    }
    if (unit >= 0xDC00U && unit <= 0xDFFFU) {
      if (pendingHighSurrogate_ == 0) return false;
      const uint32_t cp =
          0x10000U +
          ((static_cast<uint32_t>(pendingHighSurrogate_ - 0xD800U) << 10) |
           static_cast<uint32_t>(unit - 0xDC00U));
      pendingHighSurrogate_ = 0;
      return appendCodePointUtf8(cp, outUtf8);
    }
    pendingHighSurrogate_ = 0;
    return pushCodePoint(unit, outUtf8);
  }

  bool pushCodePoint(uint32_t cp, std::string& outUtf8) {
    outUtf8.clear();
    pendingHighSurrogate_ = 0;
    if (cp > 0x10FFFFU || (cp >= 0xD800U && cp <= 0xDFFFU)) return false;
    if ((cp < 0x20U && cp != '\r' && cp != '\n' && cp != '\t') || cp == 0x7FU) {
      return false;
    }
    return appendCodePointUtf8(cp, outUtf8);
  }

 private:
  static bool appendCodePointUtf8(uint32_t cp, std::string& outUtf8) {
    if (cp <= 0x7FU) {
      outUtf8.push_back(static_cast<char>(cp));
    } else if (cp <= 0x7FFU) {
      outUtf8.push_back(static_cast<char>(0xC0U | (cp >> 6)));
      outUtf8.push_back(static_cast<char>(0x80U | (cp & 0x3FU)));
    } else if (cp <= 0xFFFFU) {
      outUtf8.push_back(static_cast<char>(0xE0U | (cp >> 12)));
      outUtf8.push_back(static_cast<char>(0x80U | ((cp >> 6) & 0x3FU)));
      outUtf8.push_back(static_cast<char>(0x80U | (cp & 0x3FU)));
    } else {
      outUtf8.push_back(static_cast<char>(0xF0U | (cp >> 18)));
      outUtf8.push_back(static_cast<char>(0x80U | ((cp >> 12) & 0x3FU)));
      outUtf8.push_back(static_cast<char>(0x80U | ((cp >> 6) & 0x3FU)));
      outUtf8.push_back(static_cast<char>(0x80U | (cp & 0x3FU)));
    }
    return true;
  }

  uint16_t pendingHighSurrogate_ = 0;
};

inline std::string normalizeClipboardLf(const std::string& raw) {
  std::string out;
  out.reserve(raw.size());
  for (size_t i = 0; i < raw.size(); ++i) {
    if (raw[i] == '\r') {
      if (i + 1 < raw.size() && raw[i + 1] == '\n') {
        ++i;
      }
      out.push_back('\n');
    } else {
      out.push_back(raw[i]);
    }
  }
  return out;
}

inline std::string normalizeClipboardCrLf(const std::string& raw) {
  std::string lf = normalizeClipboardLf(raw);
  std::string out;
  out.reserve(lf.size() + 16);
  for (char c : lf) {
    if (c == '\n') {
      out.push_back('\r');
    }
    out.push_back(c);
  }
  return out;
}

struct AspectFitRect {
  int x = 0;
  int y = 0;
  int w = 1;
  int h = 1;
};

inline AspectFitRect computeAspectFitRect(int clientW, int clientH, int streamW, int streamH) {
  AspectFitRect r{};
  if (clientW <= 0 || clientH <= 0 || streamW <= 0 || streamH <= 0) {
    r.w = std::max(1, clientW);
    r.h = std::max(1, clientH);
    return r;
  }
  double scale = std::min(static_cast<double>(clientW) / streamW, static_cast<double>(clientH) / streamH);
  r.w = std::max(1, static_cast<int>(std::lround(streamW * scale)));
  r.h = std::max(1, static_cast<int>(std::lround(streamH * scale)));
  if (std::abs(clientW - r.w) <= 2 && std::abs(clientH - r.h) <= 2) {
    r.w = clientW;
    r.h = clientH;
    r.x = 0;
    r.y = 0;
    return r;
  }
  r.x = (clientW - r.w) / 2;
  r.y = (clientH - r.h) / 2;
  return r;
}

inline bool shouldUseRdpSmartSizing(int cfgWidth, int cfgHeight, bool dynamicResolution) {
  return (cfgWidth > 0 && cfgHeight > 0) || !dynamicResolution;
}

inline AspectFitRect computeRdpViewportRect(
    int clientW,
    int clientH,
    int desktopW,
    int desktopH,
    bool smartSizing) {
  if (clientW <= 0 || clientH <= 0) {
    return AspectFitRect{0, 0, std::max(1, clientW), std::max(1, clientH)};
  }
  if (!smartSizing || desktopW <= 0 || desktopH <= 0) {
    return AspectFitRect{0, 0, clientW, clientH};
  }
  return computeAspectFitRect(clientW, clientH, desktopW, desktopH);
}

inline bool shouldUpscaleRdpViewport(
    const AspectFitRect& fit,
    int desktopW,
    int desktopH,
    bool smartSizing) {
  return smartSizing &&
         desktopW > 0 &&
         desktopH > 0 &&
         fit.w > desktopW &&
         fit.h > desktopH &&
         (fit.w > desktopW + 2 || fit.h > desktopH + 2);
}

inline AspectFitRect computeRdpActiveXBounds(
    const AspectFitRect& fit,
    int desktopW,
    int desktopH,
    bool smartSizing) {
  if (!smartSizing || desktopW <= 0 || desktopH <= 0) {
    return fit;
  }
  if (shouldUpscaleRdpViewport(fit, desktopW, desktopH, smartSizing)) {
    return AspectFitRect{0, 0, desktopW, desktopH};
  }
  if (fit.w > desktopW || fit.h > desktopH) {
    const int cappedW = std::min(fit.w, desktopW);
    const int cappedH = std::min(fit.h, desktopH);
    return AspectFitRect{
        fit.x + (fit.w - cappedW) / 2,
        fit.y + (fit.h - cappedH) / 2,
        cappedW,
        cappedH};
  }
  return fit;
}

inline void mapClientToStreamCoords(
    int clientX,
    int clientY,
    const AspectFitRect& fit,
    uint32_t streamW,
    uint32_t streamH,
    uint16_t& outX,
    uint16_t& outY) {
  const int sw = std::max<int>(1, static_cast<int>(streamW));
  const int sh = std::max<int>(1, static_cast<int>(streamH));
  const int denomX = std::max(1, fit.w - 1);
  const int denomY = std::max(1, fit.h - 1);
  double u = std::clamp(static_cast<double>(clientX - fit.x) / static_cast<double>(denomX), 0.0, 1.0);
  double v = std::clamp(static_cast<double>(clientY - fit.y) / static_cast<double>(denomY), 0.0, 1.0);
  outX = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(u * (sw - 1))), 0, sw - 1));
  outY = static_cast<uint16_t>(std::clamp<int>(static_cast<int>(std::lround(v * (sh - 1))), 0, sh - 1));
}

inline int seqDiffU8(uint8_t nextSeq, int prevSeq) {
  if (prevSeq < 0) return 1;
  int d = (static_cast<int>(nextSeq) - (prevSeq & 0xFF)) & 0xFF;
  return (d >= 128) ? (d - 256) : d;
}

inline bool shouldIgnoreIdleOriginCursor(
    const CursorPacket& pkt,
    bool hadCursorUpdate,
    bool hasCachedShape,
    int curX,
    int curY) {
  return !hadCursorUpdate &&
         !hasCachedShape &&
         !pkt.hasShape &&
         !pkt.shapeRef &&
         pkt.visible &&
         pkt.x == 0 &&
         pkt.y == 0 &&
         curX == 0 &&
         curY == 0;
}

inline uint32_t packMoveCoords(uint16_t x, uint16_t y) {
  return (static_cast<uint32_t>(x) << 16) | static_cast<uint32_t>(y);
}

inline uint16_t unpackMoveX(uint32_t packed) {
  return static_cast<uint16_t>((packed >> 16) & 0xFFFFU);
}

inline uint16_t unpackMoveY(uint32_t packed) {
  return static_cast<uint16_t>(packed & 0xFFFFU);
}

inline int64_t computeMouseMoveMinIntervalMs(double rttMs) {
  if (rttMs > 250.0) return 25;
  if (rttMs > 80.0) return 14;
  if (rttMs > 20.0) return 8;
  return 4;
}

struct MouseMoveCoalesceState {
  bool hasPending = false;
  uint32_t pendingPacked = 0;
  bool hasSentMove = false;
  int64_t lastMoveSentUs = 0;

  void reset() {
    hasPending = false;
    pendingPacked = 0;
    hasSentMove = false;
    lastMoveSentUs = 0;
  }

  void setPending(uint16_t x, uint16_t y) {
    pendingPacked = packMoveCoords(x, y);
    hasPending = true;
  }

  bool takePending(uint16_t& outX, uint16_t& outY) {
    if (!hasPending) return false;
    hasPending = false;
    outX = unpackMoveX(pendingPacked);
    outY = unpackMoveY(pendingPacked);
    return true;
  }

  void clearPending() {
    hasPending = false;
  }

  void noteMoveSent(int64_t nowUs) {
    hasSentMove = true;
    lastMoveSentUs = nowUs;
  }

  bool pollReadyToSend(
      int64_t nowUs,
      double rttMs,
      uint16_t& outX,
      uint16_t& outY,
      int64_t& outWaitUs) {
    if (!hasPending) {
      outWaitUs = 0;
      return false;
    }
    const int64_t minIntervalUs = computeMouseMoveMinIntervalMs(rttMs) * 1000LL;
    const int64_t elapsedUs = std::max<int64_t>(0, nowUs - lastMoveSentUs);
    if (!hasSentMove || elapsedUs >= minIntervalUs) {
      outWaitUs = 0;
      takePending(outX, outY);
      noteMoveSent(nowUs);
      return true;
    }
    outWaitUs = minIntervalUs - elapsedUs;
    return false;
  }
};

inline bool sendAll(SOCKET sock, const uint8_t* data, size_t len) {
  size_t off = 0;
  while (off < len) {
    int n = ::send(sock, reinterpret_cast<const char*>(data + off), static_cast<int>(len - off), 0);
    if (n <= 0) return false;
    off += static_cast<size_t>(n);
  }
  return true;
}

inline bool recvAll(SOCKET sock, uint8_t* data, size_t len) {
  size_t off = 0;
  while (off < len) {
    int n = ::recv(sock, reinterpret_cast<char*>(data + off), static_cast<int>(len - off), 0);
    if (n <= 0) return false;
    off += static_cast<size_t>(n);
  }
  return true;
}

inline bool sendFramedPacket(SOCKET sock, uint8_t msgType, const uint8_t* payload, size_t len) {
  if (sock == INVALID_SOCKET || 1 + len > kMaxPacketBytes) return false;
  uint8_t hdr[5]{};
  writeU32BE(hdr, static_cast<uint32_t>(1 + len));
  hdr[4] = msgType;
  if (!sendAll(sock, hdr, sizeof(hdr))) return false;
  if (len > 0 && payload != nullptr) {
    return sendAll(sock, payload, len);
  }
  return true;
}

inline bool recvFramedPacket(SOCKET sock, uint8_t& outType, std::vector<uint8_t>& outBody) {
  uint8_t hdr[5]{};
  if (!recvAll(sock, hdr, sizeof(hdr))) return false;
  uint32_t totalLen = readU32BE(hdr);
  if (totalLen == 0 || totalLen > kMaxPacketBytes) return false;
  outType = hdr[4];
  size_t bodyLen = totalLen - 1;
  outBody.resize(bodyLen);
  if (bodyLen > 0) {
    return recvAll(sock, outBody.data(), bodyLen);
  }
  return true;
}

struct SessionEndedInfo {
  std::string reason;
  std::string by;
};

namespace detail {

inline void skipJsonWs(const std::string& s, size_t& pos) {
  while (pos < s.size() && (s[pos] == ' ' || s[pos] == '\t' || s[pos] == '\r' || s[pos] == '\n')) {
    ++pos;
  }
}

inline void appendUtf8Codepoint(std::string& out, uint32_t cp) {
  if (cp <= 0x7FU) {
    out.push_back(static_cast<char>(cp));
  } else if (cp <= 0x7FFU) {
    out.push_back(static_cast<char>(0xC0U | ((cp >> 6) & 0x1FU)));
    out.push_back(static_cast<char>(0x80U | (cp & 0x3FU)));
  } else if (cp <= 0xFFFFU) {
    out.push_back(static_cast<char>(0xE0U | ((cp >> 12) & 0x0FU)));
    out.push_back(static_cast<char>(0x80U | ((cp >> 6) & 0x3FU)));
    out.push_back(static_cast<char>(0x80U | (cp & 0x3FU)));
  } else {
    out.push_back(static_cast<char>(0xF0U | ((cp >> 18) & 0x07U)));
    out.push_back(static_cast<char>(0x80U | ((cp >> 12) & 0x3FU)));
    out.push_back(static_cast<char>(0x80U | ((cp >> 6) & 0x3FU)));
    out.push_back(static_cast<char>(0x80U | (cp & 0x3FU)));
  }
}

inline bool parseHex4(const std::string& s, size_t pos, uint32_t& out) {
  if (pos + 4 > s.size()) return false;
  uint32_t val = 0;
  for (size_t i = 0; i < 4; ++i) {
    char c = s[pos + i];
    val <<= 4;
    if (c >= '0' && c <= '9') val |= static_cast<uint32_t>(c - '0');
    else if (c >= 'a' && c <= 'f') val |= static_cast<uint32_t>(10 + c - 'a');
    else if (c >= 'A' && c <= 'F') val |= static_cast<uint32_t>(10 + c - 'A');
    else return false;
  }
  out = val;
  return true;
}

inline bool readJsonString(const std::string& s, size_t& pos, std::string& out) {
  out.clear();
  if (pos >= s.size() || s[pos] != '"') return false;
  ++pos;
  while (pos < s.size()) {
    char c = s[pos++];
    if (c == '"') return true;
    if (c == '\\') {
      if (pos >= s.size()) return false;
      char esc = s[pos++];
      switch (esc) {
        case '"': out.push_back('"'); break;
        case '\\': out.push_back('\\'); break;
        case '/': out.push_back('/'); break;
        case 'n': out.push_back('\n'); break;
        case 'r': out.push_back('\r'); break;
        case 't': out.push_back('\t'); break;
        case 'b': out.push_back('\b'); break;
        case 'f': out.push_back('\f'); break;
        case 'u': {
          uint32_t cp = 0;
          if (parseHex4(s, pos, cp)) {
            pos += 4;
            appendUtf8Codepoint(out, cp);
          }
          break;
        }
        default: out.push_back(esc); break;
      }
    } else {
      out.push_back(c);
    }
  }
  return false;
}

inline bool skipJsonValue(const std::string& s, size_t& pos) {
  skipJsonWs(s, pos);
  if (pos >= s.size()) return false;
  if (s[pos] == '"') {
    std::string dummy;
    return readJsonString(s, pos, dummy);
  }
  if (s[pos] == '{' || s[pos] == '[') {
    char open = s[pos];
    char close = (open == '{') ? '}' : ']';
    int depth = 0;
    while (pos < s.size()) {
      char c = s[pos];
      if (c == '"') {
        std::string dummy;
        if (!readJsonString(s, pos, dummy)) return false;
        continue;
      }
      if (c == open) ++depth;
      else if (c == close) {
        --depth;
        ++pos;
        if (depth == 0) return true;
        continue;
      }
      ++pos;
    }
    return false;
  }
  while (pos < s.size() && s[pos] != ',' && s[pos] != '}' && s[pos] != ']' &&
         s[pos] != ' ' && s[pos] != '\t' && s[pos] != '\r' && s[pos] != '\n') {
    ++pos;
  }
  return true;
}

inline std::string extractJsonStringField(const std::string& json, const char* targetKey) {
  if (!targetKey || *targetKey == '\0') return {};
  size_t pos = 0;
  skipJsonWs(json, pos);
  if (pos >= json.size() || json[pos] != '{') return {};
  ++pos;
  while (pos < json.size()) {
    skipJsonWs(json, pos);
    if (pos < json.size() && json[pos] == '}') break;
    std::string k;
    if (!readJsonString(json, pos, k)) break;
    skipJsonWs(json, pos);
    if (pos >= json.size() || json[pos] != ':') break;
    ++pos;
    skipJsonWs(json, pos);
    if (pos < json.size() && json[pos] == '"') {
      std::string val;
      if (!readJsonString(json, pos, val)) break;
      if (k == targetKey) return val;
    } else {
      if (!skipJsonValue(json, pos)) break;
    }
    skipJsonWs(json, pos);
    if (pos < json.size() && json[pos] == ',') ++pos;
  }
  return {};
}

}  // namespace detail

inline bool parseSessionEnded(const uint8_t* data, size_t len, SessionEndedInfo& out) {
  out = {};
  std::string raw = (data && len > 0)
      ? std::string(reinterpret_cast<const char*>(data), len)
      : std::string{};
  std::string reason = detail::extractJsonStringField(raw, "reason");
  out.reason = (reason == "taken_over") ? "taken_over" : "kicked";
  out.by = detail::extractJsonStringField(raw, "by");
  return true;
}

inline std::string formatSessionEndedMessage(const std::string& reason, const std::string& by) {
  if (reason == "taken_over") {
    return !by.empty() ? ("当前远控已被 " + by + " 接管") : "当前远控已被其他设备接管";
  }
  return !by.empty() ? ("当前远控已被 " + by + " 远程断开") : "当前远控已被远程断开";
}

}  // namespace ldq_viewer::stream
