#pragma once

#include "audio_player.hpp"
#include "stream_protocol.hpp"
#include "video_decoder.hpp"
#include "viewer_protocol.hpp"

#include <atomic>
#include <deque>
#include <functional>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq_viewer {

struct StreamClientCallbacks {
  std::function<void()> onFrameReady;
  std::function<void(uint32_t, uint8_t)> onMicrophoneStatus;
  std::function<void(const stream::VideoInfo&)> onVideoInfo;
  std::function<void(const stream::CursorPacket&, std::vector<uint8_t>&&)> onCursorState;
  std::function<void(const stream::CursorMetricsPacket&)> onCursorMetrics;
  std::function<void(const std::string&)> onClipboardText;
  std::function<void(const stream::CaretPosPacket&)> onCaretPos;
  std::function<void(const stream::HostDisplayList&)> onDisplayList;
  std::function<void(const stream::HostEncoderList&)> onEncoderList;
  std::function<void(const stream::TunnelMetrics&)> onTunnelMetrics;
  std::function<void(const stream::HostAwaitingConsentInfo&)> onAwaitingConsent;
  std::function<void()> onHostUpdating;
  std::function<void(const stream::SessionEndedInfo&)> onSessionEnded;
  std::function<void(uint8_t requestedMode)> onImeToggle;
  std::function<void(double fps, double rxMbps, const std::string& codecTag)> onStreamStats;
  std::function<void()> onHevcFallbackToH264;
  std::function<void(const std::string& reason)> onDisconnected;
};

class DirectStreamClient {
 public:
  DirectStreamClient();
  ~DirectStreamClient();

  DirectStreamClient(const DirectStreamClient&) = delete;
  DirectStreamClient& operator=(const DirectStreamClient&) = delete;

  void setCallbacks(StreamClientCallbacks cb);
  bool start(const ViewerConfig& cfg, uint32_t initialW, uint32_t initialH);
  void stop();

  bool isConnected() const { return connected_.load(); }
  bool hasVideoInfo() const { return hasVideoInfo_.load(); }

  void setRttMs(double rttMs) { rttMs_.store(rttMs); }
  void setAudioPlaybackEnabled(bool enabled) { audioPlayer_.setEnabled(enabled); }
  void setAudioVolume(int percent) { audioPlayer_.setVolume(percent); }
  void setMinimized(bool minimized) { minimized_.store(minimized); }

  // Copy latest decoded frame metadata/pixels for UI Cairo rendering.
  bool copyLatestFrame(DecodedVideoFrame& dst, uint64_t& lastCopiedSerial);

  // Thread-safe outbound commands
  void sendVideoConfig(
      uint32_t width,
      uint32_t height,
      int fps,
      int bitrateMbps,
      bool preferHevc,
      bool useVirtualDisplay,
      bool privacyScreen,
      bool redirectAudio,
      bool lockOnDisconnect,
      int scalePercent,
      bool blockHostInput,
      int androidResMode = stream::ANDROID_RES_MODE_NONE,
      int linuxScaleMode = stream::LINUX_SCALE_MODE_NONE);
  void sendRequestIdr();
  void sendMicrophoneControl(uint32_t request, bool enable, uint8_t codec = stream::MIC_CODEC_PCM);
  void queueMicrophoneFrame(uint32_t request, const uint8_t* pcm, size_t size);
  void sendKeyEvent(uint16_t scancode, bool isDown, bool extended, bool hasNumLock = false, bool numLockOn = false);
  void queueMouseMove(uint16_t x, uint16_t y);
  void flushMouseMove();
  void sendMouseButton(uint8_t button, bool isDown, uint16_t x, uint16_t y);
  void sendMouseScroll(int16_t dx, int16_t dy);
  void sendSpecialAction(uint8_t action);
  void sendClipboardText(const std::string& utf8);
  void sendUnlockSession(const std::string& passwordUtf8);
  void sendTextInput(const std::string& utf8);
  void sendSelectDisplay(
      const std::string& displayId, int width = 0, int height = 0, int scalePercent = 0, bool followWindow = false);
  void sendSetVideoEncoder(const std::string& encoderPref);
  void sendImeState(uint8_t mode, bool capsLock, bool conversionOpen, const std::string& label = {});

 private:
  void ioLoop(ViewerConfig cfg, uint32_t initialW, uint32_t initialH);
  bool sendPacketLocked(uint8_t type, const uint8_t* payload, size_t len);
  bool sendPacket(uint8_t type, const uint8_t* payload, size_t len);
  void wakeIoLoop();
  void requestIdrThrottled(int64_t minIntervalMs = 350);

  StreamClientCallbacks cb_;
  std::thread ioThread_;
  std::atomic<bool> stop_{false};
  std::atomic<bool> connected_{false};
  std::atomic<bool> hasVideoInfo_{false};
  std::atomic<bool> minimized_{false};
  std::atomic<double> rttMs_{15.0};

  int sock_ = -1;
  int wakeFd_ = -1;
  std::mutex sendMu_;

  std::mutex micMu_;
  std::deque<std::vector<uint8_t>> pendingMicFrames_;

  std::mutex moveMu_;
  stream::MouseMoveCoalesceState moveState_{};

  std::mutex frameMu_;
  DecodedVideoFrame latestFrame_{};
  uint64_t frameSerial_ = 0;

  std::atomic<int64_t> lastIdrReqMs_{0};
  RemoteAudioPlayer audioPlayer_;
};

}  // namespace ldq_viewer
