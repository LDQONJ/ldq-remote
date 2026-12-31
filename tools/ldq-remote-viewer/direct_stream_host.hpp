#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <winsock2.h>
#include <windows.h>

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <deque>
#include <functional>
#include <list>
#include <mutex>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

#include "mf_video_decoder.hpp"
#include "microphone_capture.hpp"
#include "remote_audio_player.hpp"
#include "remote_cursor.hpp"
#include "stream_protocol.hpp"
#include "stream_renderer.hpp"
#include "viewer_protocol.hpp"

namespace ldq_viewer {

struct DirectStreamCallbacks {
  std::function<void(int width, int height, int captureW, int captureH, const std::string& codecTag, bool discreteResolution)> onConnected;
  std::function<void(int width, int height)> onResolutionChanging;
  std::function<void()> onHostUpdating;
  std::function<void(const std::string& hostName, int timeoutSec)> onAwaitingConsent;
  std::function<void(const std::string& reason, const std::string& by)> onSessionEnded;
  std::function<void()> onDisconnected;
  std::function<void(const std::string& message)> onFatalError;
  std::function<void(double fps, double rxMbps, const std::string& codecTag, const stream::TunnelMetrics& tm)> onStats;
  std::function<void(const std::wstring& compText, int cursorPos, int clientX, int clientY)> onImeCompositionChanged;
  std::function<void(bool imeShown)> onRemoteImeShownChanged;
  std::function<void(const stream::HostDisplayList& list)> onDisplayListUpdated;
  std::function<void(const stream::HostEncoderList& list)> onEncoderListUpdated;
};

class DirectStreamHost {
 public:
  DirectStreamHost() = default;
  ~DirectStreamHost();

  DirectStreamHost(const DirectStreamHost&) = delete;
  DirectStreamHost& operator=(const DirectStreamHost&) = delete;

  bool createAndConnect(
      HWND hwnd,
      const ViewerConfig& cfg,
      DirectStreamCallbacks callbacks,
      std::string& errOut);

  void reconnect(const std::string& host, int port);
  void disconnect(bool sendLockIfConfigured = true);

  void updateDisplaySettings(int width, int height, int scalePercent);
  void updateAndroidResolutionMode(const std::string& mode);
  void updateLinuxScaleMode(const std::string& mode);
  void selectDisplay(const std::string& displayId, int width = 0, int height = 0, int scalePercent = 0, bool followWindow = false);
  void setVideoEncoder(const std::string& encoderPref);
  bool isActiveDisplayPhysical() const;
  bool isActivePhysicalDisplayFollowWindow() const;
  void updateStreamSettings(
      int fps,
      int bitrateMbps,
      bool preferHevc,
      bool useVirtualDisplay,
      bool privacyScreen,
      bool redirectAudio,
      bool redirectClipboard,
      bool lockOnDisconnect,
      bool blockHostInput);
  void applyControlStreamConfig(const ControlMessage& msg);
  void setLocalAudioMuted(bool muted);
  void setAudioVolume(int percent);
  void setMicrophoneCodec(const std::string& codec);
  void setRedirectClipboard(bool enabled);

  void onWindowResized(int clientW, int clientH, bool syncDynamicNow = false);
  bool syncWindowResolutionIfDynamic(bool forceResync = false);
  void noteAspectSnappedClientSize(int clientW, int clientH);
  void setFullscreen(bool fullscreen) { cfg_.fullscreen = fullscreen; }
  void onPaint();
  void onFocusChanged(bool focused);
  void syncLocalImeState(bool panelOpen);
  void onHookScanCode(uint16_t scanCode, bool extended, bool isDown);
  bool handleWindowMessage(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp, LRESULT& lres, bool panelOpen);

  void sendCtrlAltDel();
  void sendWinKeyTap();
  void sendSpecialAction(uint8_t action);
  void sendBottomNavSwipe(int phase, int downXPx, int downYPx, int curXPx, int curYPx);
  void setBottomReservePx(uint32_t px, bool repaint = true);
  void setBottomNavBgra(const uint8_t* bgra, uint32_t w, uint32_t h, bool repaint = true);
  stream::AspectFitRect currentFitRect() const;
  void setViewOnly(bool viewOnly);
  void setMicrophoneEnabled(bool enabled);
  stream::MicState microphoneState();
  float currentMicLevel() const { return micRawLevel_.load(std::memory_order_relaxed); }
  bool isViewOnly() const { return viewOnly_.load(); }
  void requestIdr();
  bool syncClipboardNow();
  void releaseAllHeldKeys();
  void invalidateUiCursorCacheAndNotify();

  int currentWidth() const { return streamW_.load(); }
  int currentHeight() const { return streamH_.load(); }
  int currentCaptureWidth() const { return captureW_.load(); }
  int currentCaptureHeight() const { return captureH_.load(); }
  bool isDiscreteResolutionHost() const { return discreteResolutionMode_.load(); }
  bool hasVideoInfo() const { return videoInfoReceived_.load(); }
  bool isVideoReady() const { return videoInfoReceived_.load(); }
  std::string currentCodecTag() const;

  static bool shouldHandleSetCursor(UINT hitTest, bool captured, bool panelOpen, bool videoReady, bool viewOnly = false) {
    return ((hitTest == HTCLIENT) || captured) && !panelOpen && videoReady && !viewOnly;
  }

 private:
  struct OutboundPacket {
    uint8_t type = 0;
    std::vector<uint8_t> payload;
  };

  struct CachedCursorShape {
    uint16_t w = 0;
    uint16_t h = 0;
    uint16_t hotX = 0;
    uint16_t hotY = 0;
    uint64_t uiKey = 0;
    std::vector<uint8_t> rgba;
  };

  static constexpr UINT kMsgSyncRemoteCursor = WM_APP + 65;
  static constexpr UINT kMsgRemoteCaretUpdated = WM_APP + 66;
  static constexpr UINT kMsgSyncControllerImeState = WM_APP + 67;
  static constexpr UINT kMsgToggleControllerIme = WM_APP + 68;
  static constexpr UINT_PTR kTimerImeToggleVerify = 0x4C44;
  static constexpr UINT_PTR kTimerClipboardRetry = 0x4C45;

  bool connectSocket(const std::string& host, int port, std::string& errOut);
  void stopNetworkThreads(bool sendLockIfConfigured);
  void startNetworkThreads();
  void sendThreadLoop();
  void recvThreadLoop();

  void enqueuePacket(uint8_t type, std::vector<uint8_t> payload);
  void enqueueMouseMove(uint16_t x, uint16_t y);
  void enqueueKeyEvent(uint16_t scan, bool isDown, bool extended);
  bool releaseHeldKeyIfPresent(uint16_t scan, bool extended);
  void releaseAndroidLeftDragIfActive();
  void releaseMouseCaptureIfNoButtons(WPARAM wp);
  void recordLocalCursorTarget(uint16_t sx, uint16_t sy);
  void enqueueTextInput(const std::string& utf8);
  static bool canForwardWindowKeyboard(HWND hwnd, bool panelOpen);
  bool ensureControllerTsf();
  void releaseControllerTsf();
  void syncControllerImeState(HWND hwnd, bool focused);
  void toggleControllerImeState(HWND hwnd, uint8_t requestedMode, bool panelOpen);
  stream::AndroidImePopupLayout updateImeCandidateWindowPosition(HWND hwnd);
  std::vector<uint8_t> buildVideoConfigPayload(bool hevcAllowed) const;

  void handleCursorPacket(const stream::CursorPacket& cur);
  HCURSOR resolveActiveUiCursor(bool panelOpen);
  void applyCursorIfInsideClient(bool panelOpen);
  void resetRemoteCursorState();
  void handleRemoteClipboardPacket(const uint8_t* data, size_t len);
  bool syncLocalClipboardToRemote(bool force);
  bool readLocalClipboardUtf8(std::string& out, bool* outLocked = nullptr, DWORD* outErr = nullptr,
                              int maxAttempts = 3, DWORD retrySleepMs = 4);
  bool writeLocalClipboardUtf8(const std::string& utf8, DWORD* outErr = nullptr);
  void maybeEmitStatsTick();
  void computeTargetStreamDimensions(uint32_t& outW, uint32_t& outH) const;
  void computeCurrentViewportDimensions(uint32_t& outW, uint32_t& outH) const;
  void fallbackToH264();

  HWND hwnd_ = nullptr;
  ViewerConfig cfg_{};
  DirectStreamCallbacks callbacks_{};
  bool wsaStarted_ = false;
  bool clipboardRegistered_ = false;
  bool hevcSupported_ = false;

  stream::StreamRenderer renderer_;
  stream::MfVideoDecoder decoder_;
  stream::RemoteAudioPlayer audioPlayer_;
  std::mutex audioInfoMu_;
  bool hasLastAudioInfo_ = false;
  stream::AudioInfo lastAudioInfo_{};

  std::mutex sockMu_;
  SOCKET sock_ = INVALID_SOCKET;
  std::atomic<bool> stopRequested_{false};
  std::atomic<uint64_t> connGeneration_{0};
  std::thread recvThread_;
  std::thread sendThread_;

  std::mutex sendMu_;
  std::condition_variable sendCv_;
  std::deque<OutboundPacket> sendQueue_;
  stream::MicrophoneSession mic_;  // guarded by sendMu_
  std::atomic<float> micRawLevel_{0.0f};
  std::condition_variable micCv_;
  std::thread micThread_;
  void microphoneLoop();
  stream::MouseMoveCoalesceState moveState_{};
  std::atomic<uint16_t> latestTunnelRttMs_{0};
  std::atomic<bool> localFocusMuted_{false};
  std::atomic<bool> viewOnly_{false};

  void syncAudioMuteState();

  std::atomic<uint32_t> streamW_{1920};
  std::atomic<uint32_t> streamH_{1080};
  std::atomic<uint32_t> captureW_{1920};
  std::atomic<uint32_t> captureH_{1080};
  std::atomic<uint32_t> remoteCursorRefHeightPx_{0};
  std::atomic<uint32_t> remoteHostScalePercent_{0};
  std::atomic<bool> videoInfoReceived_{false};
  std::atomic<bool> discreteResolutionMode_{false};
  std::atomic<bool> activeIsHevc_{false};
  uint32_t lastDynTargetW_ = 0;
  uint32_t lastDynTargetH_ = 0;
  bool needIdrAfterConfig_ = true;
  bool hasLastFedSeq_ = false;
  uint32_t lastFedSeq_ = 0;
  bool h264FallbackAttempted_ = false;

  std::mutex statsMu_;
  stream::TunnelMetrics lastTunnelMetrics_{};
  std::atomic<uint64_t> rxBytes_{0};
  std::atomic<uint64_t> decodedFrames_{0};
  uint64_t lastStatsTickMs_ = 0;
  uint64_t lastStatsBytes_ = 0;
  uint64_t lastStatsFrames_ = 0;
  uint64_t lastIdrReqMs_ = 0;

  std::mutex keyMu_;
  std::vector<uint32_t> heldKeys_;  // encoded as (scan << 1) | (ext ? 1 : 0)

  std::mutex clipMu_;
  std::atomic<bool> redirectClipboard_{true};
  std::atomic<DWORD> lastLocalClipSeq_{0};
  int clipRetryCount_ = 0;
  std::string lastRemoteClipKey_;
  std::string lastSyncedLocalClipKey_;

  std::mutex caretMu_;
  bool remoteCaretValid_ = false;
  bool remoteImeShown_ = false;
  bool lastNotifiedRemoteImeShown_ = false;
  uint16_t remoteCaretX_ = 0;
  uint16_t remoteCaretY_ = 0;
  uint16_t remoteCaretH_ = 0;

  std::mutex cursorMu_;
  std::unordered_map<uint32_t, CachedCursorShape> cursorCache_;
  std::list<uint32_t> cursorLru_;
  CachedCursorShape activeCursor_{};
  uint64_t activeCursorKey_ = 0;
  uint64_t activeCursorVersion_ = 0;
  bool hasActiveCursorShape_ = false;
  bool cursorVisible_ = true;
  bool hasCursorUpdate_ = false;
  int cursorX_ = 0;
  int cursorY_ = 0;
  int latestCursorShapeSeq_ = -1;
  uint32_t pendingMissingHash_ = 0;
  bool hasLocalMove_ = false;
  bool awaitingLocalEchoSync_ = false;
  int lastLocalTargetX_ = 0;
  int lastLocalTargetY_ = 0;
  int64_t lastLocalMoveMs_ = 0;
  int64_t lastFastPosMs_ = 0;
  int64_t lastRxPacketMs_ = 0;
  double rxSpikeMs_ = 0.0;
  int64_t rxSpikeAtMs_ = 0;
  bool mouseCaptured_ = false;
  bool pointerInsideCanvas_ = false;
  stream::AndroidLeftDragBoundsFilter androidLeftDragFilter_{};

  // UI-thread-only native HCURSOR state (replaces SetCursor(nullptr) + D3D11 software cursor).
  UiRemoteCursorCache uiCursorCache_;
  HCURSOR uiActiveHcursor_ = nullptr;
  HCURSOR uiBlankHcursor_ = nullptr;
  uint64_t uiSyncedCursorVersion_ = 0;
  bool uiSyncedCursorBlank_ = false;
  bool uiClearedSoftwareCursor_ = false;
  std::atomic<bool> uiNativeCursorFailed_{false};
  stream::Utf16TextAccumulator uiTextInputAcc_{};
  bool uiImeComposing_ = false;
  bool uiHasImeAnchor_ = false;
  int uiImeAnchorX_ = 0;
  int uiImeAnchorY_ = 0;
  std::wstring uiLastCompText_;
  int uiLastCursorPos_ = 0;
  bool hasSentControllerIme_ = false;
  uint8_t lastSentControllerImeMode_ = stream::IME_MODE_UNKNOWN;
  uint8_t lastSentControllerImeFlags_ = 0;
  HKL lastChineseControllerHkl_ = nullptr;
  void* controllerTfThreadMgr_ = nullptr;
  unsigned long controllerTfClientId_ = 0;
  bool pendingImeToggleVerify_ = false;
  uint8_t pendingImeToggleDesired_ = stream::IME_MODE_UNKNOWN;

  mutable std::mutex displayListMu_;
  stream::HostDisplayList activeDisplayList_{};
  mutable std::mutex encoderListMu_;
  stream::HostEncoderList activeEncoderList_{};
};

}  // namespace ldq_viewer
