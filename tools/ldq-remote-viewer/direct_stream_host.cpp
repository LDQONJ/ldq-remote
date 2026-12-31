#include "direct_stream_host.hpp"
#include "hud_format.hpp"
#include "viewer_log.hpp"

#include <ws2tcpip.h>
#include <imm.h>
#include <msctf.h>

#ifndef TF_CLIENTID_NULL
#define TF_CLIENTID_NULL ((TfClientId)0)
#endif
#ifndef TF_CONVERSIONMODE_ALPHANUMERIC
#define TF_CONVERSIONMODE_ALPHANUMERIC 0x0000
#endif
#ifndef TF_CONVERSIONMODE_NATIVE
#define TF_CONVERSIONMODE_NATIVE 0x0001
#endif
#ifndef TF_CONVERSIONMODE_SYMBOL
#define TF_CONVERSIONMODE_SYMBOL 0x0400
#endif
#if defined(__MINGW32__) && !defined(GUID_COMPARTMENT_KEYBOARD_INPUTMODE_CONVERSION)
// MinGW/Zig msctf.h and libuuid omit GUID_COMPARTMENT_KEYBOARD_INPUTMODE_CONVERSION.
static const GUID kCompatGuidCompartmentKeyboardInputModeConversion = {
    0xCCF05DD8, 0x4A87, 0x11D7, {0xA6, 0xE2, 0x00, 0x06, 0x5B, 0x84, 0x43, 0x5C}};
#define GUID_COMPARTMENT_KEYBOARD_INPUTMODE_CONVERSION kCompatGuidCompartmentKeyboardInputModeConversion
#endif

#include <algorithm>
#include <chrono>
#include <cstring>

namespace ldq_viewer {

namespace {

int64_t steadyMsNow() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

int64_t steadyUsNow() {
  return std::chrono::duration_cast<std::chrono::microseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

// Keep 1ms timer resolution active on the send thread so 4-8ms move coalescing
// waits do not quantize to 15.6ms Windows system ticks when audio redirection is off.
struct ScopedViewerTimerRes {
  using FnPeriod = UINT(WINAPI*)(UINT);
  HMODULE winmm = nullptr;
  FnPeriod endPeriod = nullptr;
  UINT periodMs = 0;

  explicit ScopedViewerTimerRes(UINT ms) {
    winmm = ::LoadLibraryW(L"winmm.dll");
    if (!winmm) return;
    auto beginPeriod = reinterpret_cast<FnPeriod>(::GetProcAddress(winmm, "timeBeginPeriod"));
    endPeriod = reinterpret_cast<FnPeriod>(::GetProcAddress(winmm, "timeEndPeriod"));
    if (beginPeriod && endPeriod && beginPeriod(ms) == 0) {
      periodMs = ms;
    }
  }
  ~ScopedViewerTimerRes() {
    if (periodMs != 0 && endPeriod) endPeriod(periodMs);
    if (winmm) ::FreeLibrary(winmm);
  }
};

double computeDecayedSpikeMs(double baseMs, int64_t atMs, int64_t nowMs) {
  if (baseMs <= 0.0 || atMs <= 0) return 0.0;
  int64_t ageMs = nowMs - atMs;
  if (ageMs <= 0) return baseMs;
  if (ageMs >= 4000) return 0.0;
  return baseMs * (1.0 - static_cast<double>(ageMs) / 4000.0);
}

int64_t computeCursorHoldMs(double rttMs) {
  double holdMs = std::clamp(std::max(0.0, rttMs) * 2.0 + 400.0, 1200.0, 3500.0);
  return static_cast<int64_t>(holdMs);
}

int64_t computeMinConfirmMs(double rttMs) {
  double ms = std::clamp(std::max(0.0, rttMs) * 0.9, 25.0, 1200.0);
  return static_cast<int64_t>(ms);
}

int64_t computeFastGuardMs(double rttMs) {
  double ms = std::clamp(std::max(0.0, rttMs) * 1.5, 250.0, 2000.0);
  return static_cast<int64_t>(ms);
}

uint16_t extractScanCode(WPARAM vk, LPARAM lp, bool& outExtended) {
  outExtended = (lp & (1LL << 24)) != 0;
  uint16_t sc = static_cast<uint16_t>((lp >> 16) & 0xFF);
  if (sc == 0) {
    sc = static_cast<uint16_t>(::MapVirtualKeyW(static_cast<UINT>(vk), MAPVK_VK_TO_VSC));
  }
  return sc;
}

int queryWindowDpiLocal(HWND hwnd) {
  if (!hwnd) return 96;
  using GetDpiForWindowFn = UINT(WINAPI*)(HWND);
  static GetDpiForWindowFn fn = reinterpret_cast<GetDpiForWindowFn>(
      ::GetProcAddress(::GetModuleHandleW(L"user32.dll"), "GetDpiForWindow"));
  if (fn) {
    UINT d = fn(hwnd);
    if (d >= 96U) return static_cast<int>(d);
  }
  return 96;
}

}  // namespace

DirectStreamHost::~DirectStreamHost() {
  disconnect(false);
  if (wsaStarted_) {
    ::WSACleanup();
    wsaStarted_ = false;
  }
}

void DirectStreamHost::computeTargetStreamDimensions(uint32_t& outW, uint32_t& outH) const {
  int monW = 1920;
  int monH = 1080;
  int clientW = 0;
  int clientH = 0;
  if (hwnd_) {
    if (cfg_.fullscreen) {
      HMONITOR hm = ::MonitorFromWindow(hwnd_, MONITOR_DEFAULTTONEAREST);
      MONITORINFO mi{sizeof(mi)};
      if (::GetMonitorInfoW(hm, &mi)) {
        monW = mi.rcMonitor.right - mi.rcMonitor.left;
        monH = mi.rcMonitor.bottom - mi.rcMonitor.top;
      }
    } else {
      RECT rc{};
      if (::GetClientRect(hwnd_, &rc)) {
        clientW = rc.right - rc.left;
        clientH = rc.bottom - rc.top;
      }
    }
  }
  if (cfg_.isAndroidHost()) {
    const std::string mode = stream::normalizeAndroidResolutionMode(cfg_.androidResolutionMode);
    if (mode == "auto") {
      int vw = cfg_.fullscreen ? monW : clientW;
      int vh = cfg_.fullscreen ? monH : clientH;
      if (vw <= 0 || vh <= 0) {
        vw = monW;
        vh = monH;
      }
      outW = static_cast<uint32_t>(std::clamp(vw & ~1, 256, 3840));
      outH = static_cast<uint32_t>(std::clamp(vh & ~1, 256, 3840));
      return;
    }
    const int effSW = videoInfoReceived_.load() ? static_cast<int>(captureW_.load()) : cfg_.hostScreenWidth;
    const int effSH = videoInfoReceived_.load() ? static_cast<int>(captureH_.load()) : cfg_.hostScreenHeight;
    auto dims = stream::computeAndroidTierDimensions(effSW, effSH, mode);
    outW = static_cast<uint32_t>(std::clamp(dims.first, 256, 3840));
    outH = static_cast<uint32_t>(std::clamp(dims.second, 256, 3840));
    return;
  }
  int fallbackW = 1920;
  int fallbackH = 1080;
  stream::resolveWindowFallbackDimensions(cfg_.fullscreen, monW, monH, clientW, clientH, fallbackW, fallbackH);
  stream::resolveStreamDimensions(cfg_.width, cfg_.height, fallbackW, fallbackH, outW, outH);
}

void DirectStreamHost::computeCurrentViewportDimensions(uint32_t& outW, uint32_t& outH) const {
  int monW = 1920;
  int monH = 1080;
  int clientW = 0;
  int clientH = 0;
  if (hwnd_) {
    if (cfg_.fullscreen) {
      HMONITOR hm = ::MonitorFromWindow(hwnd_, MONITOR_DEFAULTTONEAREST);
      MONITORINFO mi{sizeof(mi)};
      if (::GetMonitorInfoW(hm, &mi)) {
        monW = mi.rcMonitor.right - mi.rcMonitor.left;
        monH = mi.rcMonitor.bottom - mi.rcMonitor.top;
      }
    } else {
      RECT rc{};
      if (::GetClientRect(hwnd_, &rc)) {
        clientW = rc.right - rc.left;
        clientH = rc.bottom - rc.top;
      }
    }
  }
  int fallbackW = 1920;
  int fallbackH = 1080;
  stream::resolveWindowFallbackDimensions(cfg_.fullscreen, monW, monH, clientW, clientH, fallbackW, fallbackH);
  stream::resolveStreamDimensions(0, 0, fallbackW, fallbackH, outW, outH);
}

std::vector<uint8_t> DirectStreamHost::buildVideoConfigPayload(bool hevcAllowed) const {
  uint32_t tw = 1920, th = 1080;
  computeTargetStreamDimensions(tw, th);
  const int effBps = stream::effectiveBitrateMbps(cfg_.targetBitrateMbps);
  const bool wantHevc = hevcAllowed && cfg_.preferHevc && hevcSupported_;
  const int androidWireMode = cfg_.isAndroidHost()
      ? stream::wireCodeForAndroidResolutionMode(cfg_.androidResolutionMode)
      : stream::ANDROID_RES_MODE_NONE;
  const int linuxWireMode = cfg_.isLinuxHost()
      ? stream::wireCodeForLinuxScaleMode(cfg_.linuxScaleMode)
      : stream::LINUX_SCALE_MODE_NONE;
  return stream::encodeVideoConfig(
      tw,
      th,
      cfg_.streamFps,
      effBps,
      wantHevc,
      cfg_.useVirtualDisplay,
      cfg_.privacyScreen,
      true,  // cursor cache
      cfg_.redirectAudio,
      cfg_.lockOnDisconnect,
      cfg_.scalePercent,
      cfg_.blockHostInput,
      androidWireMode,
      linuxWireMode);
}

bool DirectStreamHost::createAndConnect(
    HWND hwnd,
    const ViewerConfig& cfg,
    DirectStreamCallbacks callbacks,
    std::string& errOut) {
  disconnect(false);

  hwnd_ = hwnd;
  cfg_ = cfg;
  redirectClipboard_.store(cfg_.redirectClipboard);
  callbacks_ = std::move(callbacks);
  h264FallbackAttempted_ = false;
  uiTextInputAcc_.reset();
  uiImeComposing_ = false;
  uiHasImeAnchor_ = false;
  uiImeAnchorX_ = 0;
  uiImeAnchorY_ = 0;
  uiLastCompText_.clear();
  uiLastCursorPos_ = 0;
  hasSentControllerIme_ = false;
  lastSentControllerImeMode_ = stream::IME_MODE_UNKNOWN;
  lastSentControllerImeFlags_ = 0;
  pendingImeToggleVerify_ = false;
  pendingImeToggleDesired_ = stream::IME_MODE_UNKNOWN;
  if (hwnd_) {
    ::KillTimer(hwnd_, kTimerImeToggleVerify);
    ::KillTimer(hwnd_, kTimerClipboardRetry);
  }
  clipRetryCount_ = 0;
  lastLocalClipSeq_.store(0);
  {
    std::lock_guard<std::mutex> lk(caretMu_);
    remoteCaretValid_ = false;
    remoteImeShown_ = false;
    remoteCaretX_ = 0;
    remoteCaretY_ = 0;
    remoteCaretH_ = 0;
  }
  lastNotifiedRemoteImeShown_ = false;

  if (!wsaStarted_) {
    WSADATA wsa{};
    if (::WSAStartup(MAKEWORD(2, 2), &wsa) != 0) {
      errOut = "初始化网络子系统 WSAStartup 失败";
      return false;
    }
    wsaStarted_ = true;
  }

  RECT rc{};
  ::GetClientRect(hwnd_, &rc);
  uint32_t cw = static_cast<uint32_t>(std::max<LONG>(1, rc.right - rc.left));
  uint32_t ch = static_cast<uint32_t>(std::max<LONG>(1, rc.bottom - rc.top));
  if (!renderer_.initialize(hwnd_, cw, ch)) {
    errOut = "初始化 Direct3D11 视频渲染器失败";
    return false;
  }

  hevcSupported_ = stream::MfVideoDecoder::isHevcHardwareSupported(
      renderer_.device(), renderer_.dxgiManager(), renderer_.isSoftwareAdapter());
  logViewer("DirectStreamHost: adapter=\"%s\" software=%d hevcHwSupported=%d preferHevc=%d",
            renderer_.adapterName().c_str(),
            renderer_.isSoftwareAdapter() ? 1 : 0,
            hevcSupported_ ? 1 : 0,
            cfg_.preferHevc ? 1 : 0);

  if (hwnd_ && !clipboardRegistered_) {
    clipboardRegistered_ = (::AddClipboardFormatListener(hwnd_) == TRUE);
  }

  if (!connectSocket(cfg_.host, cfg_.port, errOut)) {
    if (clipboardRegistered_ && hwnd_) {
      ::RemoveClipboardFormatListener(hwnd_);
      clipboardRegistered_ = false;
    }
    renderer_.shutdown();
    return false;
  }

  startNetworkThreads();
  return true;
}

bool DirectStreamHost::connectSocket(const std::string& host, int port, std::string& errOut) {
  std::string cleanHost = host;
  if (!cleanHost.empty() && cleanHost.front() == '[' && cleanHost.back() == ']') {
    cleanHost = cleanHost.substr(1, cleanHost.size() - 2);
  }
  if (cleanHost.empty()) {
    errOut = "目标串流主机地址为空";
    return false;
  }
  int p = (port > 0 && port <= 65535) ? port : 34890;
  char portBuf[16];
  std::snprintf(portBuf, sizeof(portBuf), "%d", p);

  addrinfo hints{};
  hints.ai_family = AF_UNSPEC;
  hints.ai_socktype = SOCK_STREAM;
  hints.ai_protocol = IPPROTO_TCP;
  addrinfo* res = nullptr;
  if (::getaddrinfo(cleanHost.c_str(), portBuf, &hints, &res) != 0 || !res) {
    errOut = "无法解析串流目标地址: " + cleanHost;
    return false;
  }

  SOCKET s = INVALID_SOCKET;
  for (addrinfo* cur = res; cur != nullptr; cur = cur->ai_next) {
    s = ::socket(cur->ai_family, cur->ai_socktype, cur->ai_protocol);
    if (s == INVALID_SOCKET) continue;
    int nodelay = 1;
    ::setsockopt(s, IPPROTO_TCP, TCP_NODELAY, reinterpret_cast<const char*>(&nodelay), sizeof(nodelay));
    int rcvBuf = 2 * 1024 * 1024;
    ::setsockopt(s, SOL_SOCKET, SO_RCVBUF, reinterpret_cast<const char*>(&rcvBuf), sizeof(rcvBuf));
    DWORD timeoutMs = 0;
    ::setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&timeoutMs), sizeof(timeoutMs));
    if (::connect(s, cur->ai_addr, static_cast<int>(cur->ai_addrlen)) == 0) {
      break;
    }
    ::closesocket(s);
    s = INVALID_SOCKET;
  }
  ::freeaddrinfo(res);

  if (s == INVALID_SOCKET) {
    errOut = "连接串流失败";
    return false;
  }

  std::lock_guard<std::mutex> lk(sockMu_);
  sock_ = s;
  return true;
}

void DirectStreamHost::startNetworkThreads() {
  stopRequested_.store(false);
  videoInfoReceived_.store(false);
  discreteResolutionMode_.store(false);
  needIdrAfterConfig_ = true;
  hasLastFedSeq_ = false;
  lastFedSeq_ = 0;
  rxBytes_.store(0);
  decodedFrames_.store(0);
  {
    std::lock_guard<std::mutex> lk(statsMu_);
    lastStatsTickMs_ = steadyMsNow();
    lastStatsBytes_ = 0;
    lastStatsFrames_ = 0;
    lastTunnelMetrics_ = {};
  }
  latestTunnelRttMs_.store(0);
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    moveState_.reset();
  }

  // Enqueue initial HELLO (+ optional Windows unlock password) right at start.
  uint32_t initW = 1920, initH = 1080;
  computeTargetStreamDimensions(initW, initH);
  streamW_.store(initW);
  streamH_.store(initH);
  lastDynTargetW_ = (cfg_.width == 0 && cfg_.height == 0) ? initW : 0;
  lastDynTargetH_ = (cfg_.width == 0 && cfg_.height == 0) ? initH : 0;
  enqueuePacket(stream::MSG_HELLO, buildVideoConfigPayload(true));
  if (!cfg_.isAndroidHost()) {
    std::string initDispId = cfg_.selectedDisplayId;
    if (cfg_.useVirtualDisplay && cfg_.privacyScreen) {
      initDispId = "vdd";
    } else if (!cfg_.useVirtualDisplay && initDispId == "vdd") {
      initDispId.clear();
    }
    const bool targetsVirtual = cfg_.useVirtualDisplay && (initDispId.empty() || initDispId == "vdd");
    int selW = 0, selH = 0, selScale = 0;
    bool selFollow = false;
    if (targetsVirtual) {
      selW = static_cast<int>(initW);
      selH = static_cast<int>(initH);
      selScale = cfg_.scalePercent;
    } else {
      auto ov = cfg_.overrideForDisplay(initDispId);
      selScale = ov.scalePercent;
      selFollow = ov.followWindow;
      if (ov.followWindow) {
        uint32_t vw = 1920, vh = 1080;
        computeCurrentViewportDimensions(vw, vh);
        selW = static_cast<int>(vw);
        selH = static_cast<int>(vh);
        lastDynTargetW_ = vw;
        lastDynTargetH_ = vh;
      } else {
        selW = ov.width;
        selH = ov.height;
      }
    }
    enqueuePacket(stream::MSG_SELECT_DISPLAY, stream::encodeSelectDisplay(initDispId, selW, selH, selScale, selFollow));
  }
  if (!cfg_.isAndroidHost() && !cfg_.isMacHost()) {
    const std::string normEnc = stream::normalizeStreamEncoderPreference(cfg_.videoEncoder);
    cfg_.videoEncoder = normEnc;
    if (!normEnc.empty()) {
      enqueuePacket(stream::MSG_SET_VIDEO_ENCODER, stream::encodeSetVideoEncoder(normEnc));
    }
  }
  if (cfg_.autoUnlockWindows && !cfg_.unlockPassword.empty()) {
    auto pw = stream::encodeUnlockPayload(cfg_.unlockPassword);
    if (!pw.empty()) {
      enqueuePacket(stream::MSG_UNLOCK_SESSION, std::move(pw));
    }
  }

  sendThread_ = std::thread([this]() { sendThreadLoop(); });
  recvThread_ = std::thread([this]() { recvThreadLoop(); });
}

void DirectStreamHost::stopNetworkThreads(bool sendLockIfConfigured) {
  setMicrophoneEnabled(false);
  if (sendLockIfConfigured && cfg_.lockOnDisconnect && videoInfoReceived_.load()) {
    SOCKET s = INVALID_SOCKET;
    {
      std::lock_guard<std::mutex> lk(sockMu_);
      s = sock_;
    }
    if (s != INVALID_SOCKET) {
      const uint8_t act = stream::SPECIAL_DISCONNECT_LOCK;
      stream::sendFramedPacket(s, stream::MSG_SPECIAL_ACTION, &act, 1);
      ::Sleep(50);
    }
  }

  stopRequested_.store(true);
  sendCv_.notify_all();
  {
    std::lock_guard<std::mutex> lk(sockMu_);
    if (sock_ != INVALID_SOCKET) {
      ::shutdown(sock_, SD_BOTH);
      ::closesocket(sock_);
      sock_ = INVALID_SOCKET;
    }
  }

  if (recvThread_.joinable() && recvThread_.get_id() != std::this_thread::get_id()) {
    recvThread_.join();
  }
  if (sendThread_.joinable() && sendThread_.get_id() != std::this_thread::get_id()) {
    sendThread_.join();
  }

  std::lock_guard<std::mutex> lk(sendMu_);
  sendQueue_.clear();
  moveState_.reset();
  androidLeftDragFilter_.reset();
}

void DirectStreamHost::reconnect(const std::string& host, int port) {
  logViewer("DirectStreamHost: reconnect target=%s:%d", host.c_str(), port);
  ++connGeneration_;
  hasSentControllerIme_ = false;
  lastSentControllerImeMode_ = stream::IME_MODE_UNKNOWN;
  lastSentControllerImeFlags_ = 0;
  pendingImeToggleVerify_ = false;
  pendingImeToggleDesired_ = stream::IME_MODE_UNKNOWN;
  if (hwnd_) {
    ::KillTimer(hwnd_, kTimerImeToggleVerify);
    ::KillTimer(hwnd_, kTimerClipboardRetry);
  }
  clipRetryCount_ = 0;
  lastLocalClipSeq_.store(0);
  releaseAllHeldKeys();
  stopNetworkThreads(false);
  videoInfoReceived_.store(false);
  discreteResolutionMode_.store(false);
  lastDynTargetW_ = 0;
  lastDynTargetH_ = 0;
  {
    std::lock_guard<std::mutex> lk(caretMu_);
    remoteCaretValid_ = false;
    remoteImeShown_ = false;
    remoteCaretX_ = 0;
    remoteCaretY_ = 0;
    remoteCaretH_ = 0;
  }
  if (lastNotifiedRemoteImeShown_ && callbacks_.onRemoteImeShownChanged) {
    lastNotifiedRemoteImeShown_ = false;
    callbacks_.onRemoteImeShownChanged(false);
  } else {
    lastNotifiedRemoteImeShown_ = false;
  }
  resetRemoteCursorState();
  {
    std::lock_guard<std::mutex> lk(audioInfoMu_);
    hasLastAudioInfo_ = false;
  }
  audioPlayer_.reset();
  decoder_.shutdown();
  cfg_.host = host;
  cfg_.port = port;
  std::string err;
  if (!connectSocket(cfg_.host, cfg_.port, err)) {
    if (callbacks_.onDisconnected) callbacks_.onDisconnected();
    return;
  }
  startNetworkThreads();
}

void DirectStreamHost::disconnect(bool sendLockIfConfigured) {
  ++connGeneration_;
  const bool wasComposing = uiImeComposing_;
  uiImeComposing_ = false;
  uiLastCompText_.clear();
  uiLastCursorPos_ = 0;
  hasSentControllerIme_ = false;
  lastSentControllerImeMode_ = stream::IME_MODE_UNKNOWN;
  lastSentControllerImeFlags_ = 0;
  pendingImeToggleVerify_ = false;
  pendingImeToggleDesired_ = stream::IME_MODE_UNKNOWN;
  if (hwnd_) {
    ::KillTimer(hwnd_, kTimerImeToggleVerify);
    ::KillTimer(hwnd_, kTimerClipboardRetry);
  }
  clipRetryCount_ = 0;
  lastLocalClipSeq_.store(0);
  {
    std::lock_guard<std::mutex> lk(caretMu_);
    remoteCaretValid_ = false;
    remoteImeShown_ = false;
    remoteCaretX_ = 0;
    remoteCaretY_ = 0;
    remoteCaretH_ = 0;
  }
  if (lastNotifiedRemoteImeShown_ && callbacks_.onRemoteImeShownChanged) {
    lastNotifiedRemoteImeShown_ = false;
    callbacks_.onRemoteImeShownChanged(false);
  } else {
    lastNotifiedRemoteImeShown_ = false;
  }
  if (wasComposing && callbacks_.onImeCompositionChanged) {
    callbacks_.onImeCompositionChanged(L"", 0, 0, 0);
  }
  releaseAllHeldKeys();
  if (mouseCaptured_) {
    ::ReleaseCapture();
    mouseCaptured_ = false;
  }
  if (clipboardRegistered_ && hwnd_) {
    ::RemoveClipboardFormatListener(hwnd_);
    clipboardRegistered_ = false;
  }
  if (hwnd_) {
    ::KillTimer(hwnd_, kTimerImeToggleVerify);
    ::KillTimer(hwnd_, kTimerClipboardRetry);
  }
  clipRetryCount_ = 0;
  lastLocalClipSeq_.store(0);
  pendingImeToggleVerify_ = false;
  pendingImeToggleDesired_ = stream::IME_MODE_UNKNOWN;
  releaseControllerTsf();
  stopNetworkThreads(sendLockIfConfigured);
  videoInfoReceived_.store(false);
  discreteResolutionMode_.store(false);
  lastDynTargetW_ = 0;
  lastDynTargetH_ = 0;
  resetRemoteCursorState();
  {
    std::lock_guard<std::mutex> lk(audioInfoMu_);
    hasLastAudioInfo_ = false;
  }
  audioPlayer_.reset();
  decoder_.shutdown();
  renderer_.shutdown();
}

void DirectStreamHost::enqueuePacket(uint8_t type, std::vector<uint8_t> payload) {
  if (stopRequested_.load()) return;
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    if (type == stream::MSG_MOUSE_BUTTON) {
      // Button events carry the current stream coordinates; drop any stale move before clicking.
      moveState_.clearPending();
    } else if (type == stream::MSG_MOUSE_SCROLL || type == stream::MSG_KEY_EVENT) {
      uint16_t mx = 0, my = 0;
      if (moveState_.takePending(mx, my)) {
        while (sendQueue_.size() >= 256) {
          sendQueue_.pop_front();
        }
        sendQueue_.push_back(OutboundPacket{stream::MSG_MOUSE_MOVE, stream::encodeMouseMove(mx, my)});
      }
    }
    while (sendQueue_.size() >= 256) {
      sendQueue_.pop_front();
    }
    sendQueue_.push_back(OutboundPacket{type, std::move(payload)});
  }
  sendCv_.notify_one();
}

void DirectStreamHost::enqueueMouseMove(uint16_t x, uint16_t y) {
  if (stopRequested_.load()) return;
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    moveState_.setPending(x, y);
  }
  sendCv_.notify_one();
}

void DirectStreamHost::enqueueKeyEvent(uint16_t scan, bool isDown, bool extended) {
  if (scan == 0) return;
  const uint32_t keyTag = (static_cast<uint32_t>(scan) << 1) | (extended ? 1U : 0U);
  {
    std::lock_guard<std::mutex> lk(keyMu_);
    if (isDown) {
      if (std::find(heldKeys_.begin(), heldKeys_.end(), keyTag) == heldKeys_.end()) {
        heldKeys_.push_back(keyTag);
      }
    } else {
      heldKeys_.erase(std::remove(heldKeys_.begin(), heldKeys_.end(), keyTag), heldKeys_.end());
    }
  }
  const bool hasNumLock = isDown && stream::isNumpadDigitOrDecimalScancode(scan, extended);
  const bool numLockOn = hasNumLock && ((::GetKeyState(VK_NUMLOCK) & 0x0001) != 0);
  enqueuePacket(
      stream::MSG_KEY_EVENT,
      stream::encodeKeyEvent(scan, isDown, extended, hasNumLock, numLockOn));
}

void DirectStreamHost::enqueueTextInput(const std::string& utf8) {
  auto payload = stream::encodeTextInput(utf8);
  if (payload.empty()) return;
  enqueuePacket(stream::MSG_TEXT_INPUT, std::move(payload));
}

void DirectStreamHost::releaseAllHeldKeys() {
  std::vector<uint32_t> snapshot;
  {
    std::lock_guard<std::mutex> lk(keyMu_);
    snapshot.swap(heldKeys_);
  }
  for (uint32_t tag : snapshot) {
    uint16_t scan = static_cast<uint16_t>(tag >> 1);
    bool ext = (tag & 1U) != 0;
    enqueuePacket(stream::MSG_KEY_EVENT, stream::encodeKeyEvent(scan, false, ext));
  }
}

bool DirectStreamHost::releaseHeldKeyIfPresent(uint16_t scan, bool extended) {
  if (scan == 0) return false;
  const uint32_t keyTag = (static_cast<uint32_t>(scan) << 1) | (extended ? 1U : 0U);
  bool removed = false;
  {
    std::lock_guard<std::mutex> lk(keyMu_);
    auto it = std::remove(heldKeys_.begin(), heldKeys_.end(), keyTag);
    if (it != heldKeys_.end()) {
      heldKeys_.erase(it, heldKeys_.end());
      removed = true;
    }
  }
  if (removed) {
    enqueuePacket(stream::MSG_KEY_EVENT, stream::encodeKeyEvent(scan, false, extended));
  }
  return removed;
}

bool DirectStreamHost::canForwardWindowKeyboard(HWND hwnd, bool panelOpen) {
  const HWND fg = ::GetForegroundWindow();
  const HWND focus = ::GetFocus();
  return stream::shouldForwardWindowKeyboardInput(
      panelOpen,
      hwnd && ::IsWindow(hwnd),
      hwnd && ::IsWindowVisible(hwnd),
      hwnd && ::IsIconic(hwnd),
      hwnd && ::IsWindowEnabled(hwnd),
      fg == hwnd,
      focus == hwnd);
}

void DirectStreamHost::sendThreadLoop() {
  ScopedViewerTimerRes timerRes1Ms(1);
  for (;;) {
    OutboundPacket pkt;
    bool hasQueuedPkt = false;
    bool hasMove = false;
    uint16_t moveX = 0, moveY = 0;

    {
      std::unique_lock<std::mutex> lk(sendMu_);
      for (;;) {
        if (stopRequested_.load()) break;
        if (!sendQueue_.empty()) {
          pkt = std::move(sendQueue_.front());
          sendQueue_.pop_front();
          if (pkt.type == stream::MSG_MOUSE_MOVE) {
            moveState_.noteMoveSent(steadyUsNow());
          }
          hasQueuedPkt = true;
          break;
        }
        int64_t waitUs = 0;
        const double rttMs = static_cast<double>(latestTunnelRttMs_.load());
        if (moveState_.pollReadyToSend(steadyUsNow(), rttMs, moveX, moveY, waitUs)) {
          hasMove = true;
          break;
        }
        if (mic_.state == stream::MicState::Streaming && !mic_.pendingFrames.empty()) {
          pkt.type = stream::MSG_MIC_FRAME;
          pkt.payload = std::move(mic_.pendingFrames.front());
          mic_.pendingFrames.pop_front();
          hasQueuedPkt = true;
          break;
        }
        if (waitUs > 0) {
          sendCv_.wait_for(lk, std::chrono::microseconds(waitUs));
        } else {
          sendCv_.wait(lk);
        }
      }
      if (stopRequested_.load()) break;
    }

    SOCKET s = INVALID_SOCKET;
    {
      std::lock_guard<std::mutex> lk(sockMu_);
      s = sock_;
    }
    if (s == INVALID_SOCKET) break;

    if (hasQueuedPkt) {
      if (!stream::sendFramedPacket(s, pkt.type, pkt.payload.data(), pkt.payload.size())) {
        break;
      }
    } else if (hasMove) {
      auto mv = stream::encodeMouseMove(moveX, moveY);
      if (!stream::sendFramedPacket(s, stream::MSG_MOUSE_MOVE, mv.data(), mv.size())) {
        break;
      }
    }
  }
}

void DirectStreamHost::fallbackToH264() {
  if (h264FallbackAttempted_) return;
  h264FallbackAttempted_ = true;
  cfg_.preferHevc = false;
  needIdrAfterConfig_ = true;
  hasLastFedSeq_ = false;
  lastFedSeq_ = 0;
  logViewer("DirectStreamHost: falling back from HEVC to H.264");
  enqueuePacket(stream::MSG_SET_VIDEO_CONFIG, buildVideoConfigPayload(false));
}

void DirectStreamHost::recvThreadLoop() {
  const uint64_t myGen = connGeneration_.load();
  HRESULT coHr = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);

  SOCKET s = INVALID_SOCKET;
  {
    std::lock_guard<std::mutex> lk(sockMu_);
    s = sock_;
  }

  uint8_t msgType = 0;
  std::vector<uint8_t> body;
  std::vector<stream::DecodedVideoFrame> decodedBatch;
  bool everGotVideoInfo = false;
  bool hostUpdatingSeen = false;
  bool sessionEndedSeen = false;
  int64_t lastPresentMs = 0;
  int skippedPresentStreak = 0;
  int64_t handshakeDeadlineMs = steadyMsNow() + 12000;

  while (!stopRequested_.load() && !sessionEndedSeen && s != INVALID_SOCKET) {
    fd_set rfds{};
    FD_ZERO(&rfds);
    FD_SET(s, &rfds);
    timeval tv{0, 500000};
    int sel = ::select(0, &rfds, nullptr, nullptr, &tv);
    if (sel < 0) {
      break;
    }
    if (sel == 0) {
      if (!everGotVideoInfo && steadyMsNow() >= handshakeDeadlineMs) {
        logViewer("DirectStreamHost: initial handshake timed out waiting for MSG_VIDEO_INFO");
        break;
      }
      maybeEmitStatsTick();
      continue;
    }

    if (!stream::recvFramedPacket(s, msgType, body)) {
      break;
    }
    rxBytes_.fetch_add(5ULL + body.size(), std::memory_order_relaxed);
    if (everGotVideoInfo) {
      const int64_t pktNowMs = steadyMsNow();
      std::lock_guard<std::mutex> lk(cursorMu_);
      if (lastRxPacketMs_ > 0) {
        const int64_t gapMs = pktNowMs - lastRxPacketMs_;
        if (gapMs >= 260) {
          const double curDecayed = computeDecayedSpikeMs(rxSpikeMs_, rxSpikeAtMs_, pktNowMs);
          rxSpikeMs_ = std::max(curDecayed, static_cast<double>(std::min<int64_t>(gapMs, 2500)));
          rxSpikeAtMs_ = pktNowMs;
        }
      }
      lastRxPacketMs_ = pktNowMs;
    }

    switch (msgType) {
      case stream::MSG_VIDEO_INFO: {
        stream::VideoInfo info{};
        if (!stream::parseVideoInfo(body.data(), body.size(), info)) break;

        logViewer("DirectStreamHost: recv MSG_VIDEO_INFO cap=%ux%u stream=%ux%u fps=%u codec=%s",
                  info.captureWidth, info.captureHeight, info.streamWidth, info.streamHeight,
                  info.fps, info.isHevc ? "HEVC" : "H264");

        const bool firstInfo = !everGotVideoInfo;
        everGotVideoInfo = true;
        discreteResolutionMode_.store(info.discreteResolution);
        videoInfoReceived_.store(true);
        streamW_.store(info.streamWidth);
        streamH_.store(info.streamHeight);
        captureW_.store(info.captureWidth);
        captureH_.store(info.captureHeight);
        const uint32_t prevRef = remoteCursorRefHeightPx_.exchange(info.cursorRefHeightPx);
        const uint32_t prevScale = remoteHostScalePercent_.exchange(info.hostScalePercent);
        if (prevRef != info.cursorRefHeightPx || prevScale != info.hostScalePercent) {
          invalidateUiCursorCacheAndNotify();
        }
        activeIsHevc_.store(info.isHevc);
        needIdrAfterConfig_ = true;
        hasLastFedSeq_ = false;
        lastFedSeq_ = 0;
        {
          // Allow a migrated/rebound streamer process to restart shapeSeq from 0 cleanly.
          std::lock_guard<std::mutex> lk(cursorMu_);
          latestCursorShapeSeq_ = -1;
          pendingMissingHash_ = 0;
        }

        if (!decoder_.init(renderer_.device(), renderer_.dxgiManager(), info.streamWidth, info.streamHeight, info.isHevc)) {
          if (info.isHevc && !h264FallbackAttempted_) {
            fallbackToH264();
            break;
          }
        } else if (info.isHevc && renderer_.isSoftwareAdapter() && !decoder_.usesD3D11() && !h264FallbackAttempted_) {
          logViewer("DirectStreamHost: software adapter with CPU HEVC decoder detected, switching to H.264");
          decoder_.shutdown();
          fallbackToH264();
          break;
        }

        if (callbacks_.onConnected) {
          callbacks_.onConnected(static_cast<int>(info.streamWidth),
                                 static_cast<int>(info.streamHeight),
                                 static_cast<int>(info.captureWidth),
                                 static_cast<int>(info.captureHeight),
                                 info.isHevc ? "HEVC" : "H.264",
                                 info.discreteResolution);
        }
        if (firstInfo && redirectClipboard_.load()) {
          std::string initClip;
          bool locked = false;
          if (readLocalClipboardUtf8(initClip, &locked)) {
            lastLocalClipSeq_.store(::GetClipboardSequenceNumber());
            if (!initClip.empty()) {
              std::string key = stream::normalizeClipboardLf(initClip);
              {
                std::lock_guard<std::mutex> lk(clipMu_);
                lastSyncedLocalClipKey_ = key;
              }
            }
          }
        }
        if (cfg_.isAndroidHost() && hwnd_) {
          ::PostMessageW(hwnd_, kMsgSyncControllerImeState, 0, 0);
        }
        break;
      }

      case stream::MSG_VIDEO_FRAME: {
        stream::VideoFrameView vf{};
        if (!stream::parseVideoFrame(body.data(), body.size(), vf)) break;
        if (h264FallbackAttempted_ && vf.isHevc) {
          break;
        }
        if (!decoder_.isInitialized()) {
          if (!decoder_.init(renderer_.device(), renderer_.dxgiManager(),
                             streamW_.load(), streamH_.load(), vf.isHevc)) {
            if (vf.isHevc && !h264FallbackAttempted_) {
              fallbackToH264();
            }
            break;
          }
          if (vf.isHevc && renderer_.isSoftwareAdapter() && !decoder_.usesD3D11() && !h264FallbackAttempted_) {
            logViewer("DirectStreamHost: software adapter with CPU HEVC stream detected, switching to H.264");
            decoder_.shutdown();
            fallbackToH264();
            break;
          }
        }
        if (vf.isIdr) {
          needIdrAfterConfig_ = false;
          hasLastFedSeq_ = true;
          lastFedSeq_ = vf.seq;
        } else if (needIdrAfterConfig_) {
          int64_t nowMs = steadyMsNow();
          if (nowMs - static_cast<int64_t>(lastIdrReqMs_) >= 450) {
            lastIdrReqMs_ = static_cast<uint64_t>(nowMs);
            enqueuePacket(stream::MSG_REQUEST_IDR, {});
          }
          break;
        } else if (hasLastFedSeq_ && vf.seq != static_cast<uint32_t>(lastFedSeq_ + 1U)) {
          logViewer("DirectStreamHost: frame seq gap (expected=%u got=%u), requesting IDR",
                    static_cast<unsigned>(lastFedSeq_ + 1U),
                    static_cast<unsigned>(vf.seq));
          needIdrAfterConfig_ = true;
          int64_t nowMs = steadyMsNow();
          if (nowMs - static_cast<int64_t>(lastIdrReqMs_) >= 280) {
            lastIdrReqMs_ = static_cast<uint64_t>(nowMs);
            enqueuePacket(stream::MSG_REQUEST_IDR, {});
          }
          break;
        } else {
          hasLastFedSeq_ = true;
          lastFedSeq_ = vf.seq;
        }
        const auto decT0 = std::chrono::steady_clock::now();
        size_t decodedThisPkt = 0;
        if (!decoder_.decodeFrame(vf.bitstream, vf.bitstreamLen, vf.ptsUs, vf.isIdr, decodedBatch, &decodedThisPkt)) {
          decodedBatch.clear();
          if (vf.isHevc && !h264FallbackAttempted_) {
            fallbackToH264();
            break;
          }
          needIdrAfterConfig_ = true;
          hasLastFedSeq_ = false;
          enqueuePacket(stream::MSG_REQUEST_IDR, {});
          break;
        }
        const double decMs =
            std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - decT0).count();
        if (!decodedBatch.empty()) {
          const size_t addFrames = (decodedThisPkt > 0) ? decodedThisPkt : decodedBatch.size();
          const uint64_t totalDec = decodedFrames_.fetch_add(addFrames, std::memory_order_relaxed) + addFrames;
          const bool iconic = (hwnd_ && ::IsIconic(hwnd_));
          u_long queuedBytes = 0;
          if (!iconic) {
            ::ioctlsocket(s, FIONREAD, &queuedBytes);
          }
          const int64_t nowMs = steadyMsNow();
          const bool skipStalePresent =
              iconic ||
              (queuedBytes >= 4096 && skippedPresentStreak < 2 &&
               lastPresentMs > 0 && (nowMs - lastPresentMs) < 35);
          if (skipStalePresent) {
            if (!iconic) {
              ++skippedPresentStreak;
            }
          } else {
            skippedPresentStreak = 0;
            const auto& latest = decodedBatch.back();
            const auto presT0 = std::chrono::steady_clock::now();
            bool rendered = renderer_.presentFrame(latest, streamW_.load(), streamH_.load(), captureW_.load(), captureH_.load());
            const double presentMs =
                std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - presT0).count();
            lastPresentMs = steadyMsNow();
            if (totalDec <= 5) {
              logViewer("DirectStreamHost: decoded frame #%llu (%ux%u batch=%zu gpu=%d sw=%d) decMs=%.2f presentMs=%.2f present=%d",
                        static_cast<unsigned long long>(totalDec),
                        latest.visibleWidth, latest.visibleHeight,
                        decodedBatch.size(),
                        latest.gpuTex ? 1 : 0,
                        renderer_.isSoftwareAdapter() ? 1 : 0,
                        decMs, presentMs,
                        rendered ? 1 : 0);
            }
          }
          decodedBatch.clear();
        }
        break;
      }

      case stream::MSG_CURSOR_STATE: {
        stream::CursorPacket cur{};
        if (stream::parseCursorState(body.data(), body.size(), cur)) {
          handleCursorPacket(cur);
        }
        break;
      }

      case stream::MSG_MIC_STATUS: {
        std::lock_guard<std::mutex> lk(sendMu_);
        mic_.onStatus(body);
        micCv_.notify_one();
        break;
      }
      case stream::MSG_AUDIO_INFO: {
        stream::AudioInfo ainfo{};
        if (stream::parseAudioInfo(body.data(), body.size(), ainfo)) {
          {
            std::lock_guard<std::mutex> lk(audioInfoMu_);
            lastAudioInfo_ = ainfo;
            hasLastAudioInfo_ = true;
          }
          syncAudioMuteState();
          if (cfg_.redirectAudio) {
            audioPlayer_.configure(ainfo);
          }
        }
        break;
      }

      case stream::MSG_AUDIO_FRAME: {
        if (!cfg_.redirectAudio) break;
        stream::AudioFramePacket aframe{};
        if (stream::parseAudioFrame(body.data(), body.size(), aframe)) {
          audioPlayer_.enqueue(std::move(aframe));
        }
        break;
      }

      case stream::MSG_CLIPBOARD_TEXT: {
        if (redirectClipboard_.load() && !body.empty()) {
          handleRemoteClipboardPacket(body.data(), body.size());
        }
        break;
      }

      case stream::MSG_CARET_POS: {
        stream::CaretPosPacket cp{};
        if (stream::parseCaretPos(body.data(), body.size(), cp)) {
          {
            std::lock_guard<std::mutex> lk(caretMu_);
            remoteCaretValid_ = cp.valid;
            remoteImeShown_ = cp.imeShown;
            remoteCaretX_ = cp.x;
            remoteCaretY_ = cp.y;
            remoteCaretH_ = cp.height;
          }
          if (hwnd_ && cfg_.isAndroidHost()) {
            ::PostMessageW(hwnd_, kMsgRemoteCaretUpdated, 0, 0);
          }
        }
        break;
      }

      case stream::MSG_IME_TOGGLE: {
        if (hwnd_ && cfg_.isAndroidHost()) {
          const uint8_t reqMode = body.empty() ? stream::IME_MODE_UNKNOWN : body[0];
          ::PostMessageW(hwnd_, kMsgToggleControllerIme, static_cast<WPARAM>(reqMode), 0);
        }
        break;
      }

      case stream::MSG_TUNNEL_METRICS: {
        stream::TunnelMetrics tm{};
        if (stream::parseTunnelMetrics(body.data(), body.size(), tm)) {
          latestTunnelRttMs_.store(tm.rttMs);
          std::lock_guard<std::mutex> lk(statsMu_);
          if (tm.hostRetransTotal < 0 && lastTunnelMetrics_.hostRetransTotal >= 0) {
            tm.hostRetransTotal = lastTunnelMetrics_.hostRetransTotal;
          }
          lastTunnelMetrics_ = tm;
        }
        break;
      }

      case stream::MSG_HOST_UPDATING: {
        if (!hostUpdatingSeen) {
          hostUpdatingSeen = true;
          logViewer("DirectStreamHost: recv MSG_HOST_UPDATING");
          if (callbacks_.onHostUpdating) {
            callbacks_.onHostUpdating();
          }
        }
        break;
      }

      case stream::MSG_HOST_AWAITING_CONSENT: {
        stream::HostAwaitingConsentInfo consentInfo{};
        stream::parseHostAwaitingConsent(body.data(), body.size(), consentInfo);
        const int64_t extendUntil = steadyMsNow() + static_cast<int64_t>(consentInfo.timeoutSec) * 1000 + 5000;
        if (extendUntil > handshakeDeadlineMs) {
          handshakeDeadlineMs = extendUntil;
        }
        logViewer("DirectStreamHost: recv MSG_HOST_AWAITING_CONSENT host=%s timeoutSec=%d",
                  consentInfo.hostName.c_str(), consentInfo.timeoutSec);
        if (!everGotVideoInfo && callbacks_.onAwaitingConsent) {
          callbacks_.onAwaitingConsent(consentInfo.hostName, consentInfo.timeoutSec);
        }
        break;
      }

      case stream::MSG_SESSION_ENDED: {
        if (!sessionEndedSeen) {
          sessionEndedSeen = true;
          stream::SessionEndedInfo ended{};
          stream::parseSessionEnded(body.data(), body.size(), ended);
          logViewer("DirectStreamHost: recv MSG_SESSION_ENDED reason=%s by=%s",
                    ended.reason.c_str(), ended.by.c_str());
          if (callbacks_.onSessionEnded) {
            callbacks_.onSessionEnded(ended.reason, ended.by);
          }
        }
        break;
      }

      case stream::MSG_CURSOR_METRICS: {
        stream::CursorMetricsPacket cm{};
        if (stream::parseCursorMetrics(body.data(), body.size(), cm)) {
          const uint32_t prevRef = remoteCursorRefHeightPx_.exchange(cm.cursorRefHeightPx);
          const uint32_t prevScale = remoteHostScalePercent_.exchange(cm.hostScalePercent);
          if (prevRef != cm.cursorRefHeightPx || prevScale != cm.hostScalePercent) {
            invalidateUiCursorCacheAndNotify();
          }
        }
        break;
      }

      case stream::MSG_DISPLAY_LIST: {
        stream::HostDisplayList parsed{};
        if (stream::parseDisplayList(body.data(), body.size(), parsed)) {
          {
            std::lock_guard<std::mutex> lk(displayListMu_);
            activeDisplayList_ = parsed;
          }
          if (callbacks_.onDisplayListUpdated) {
            callbacks_.onDisplayListUpdated(parsed);
          }
        }
        break;
      }

      case stream::MSG_ENCODER_LIST: {
        stream::HostEncoderList parsed{};
        if (stream::parseEncoderList(body.data(), body.size(), parsed)) {
          {
            std::lock_guard<std::mutex> lk(encoderListMu_);
            activeEncoderList_ = parsed;
          }
          if (callbacks_.onEncoderListUpdated) {
            callbacks_.onEncoderListUpdated(parsed);
          }
        }
        break;
      }

      default:
        break;
    }

    if (sessionEndedSeen) {
      break;
    }
    maybeEmitStatsTick();
  }

  {
    std::lock_guard<std::mutex> lk(sendMu_);
    mic_.state = stream::MicState::Off;
    mic_.pendingFrames.clear();
    micCv_.notify_one();
  }

  // Also check if recv failed on SO_RCVTIMEO (WSAETIMEDOUT) after videoInfoReceived_ — in Windows a blocking recv timeout closes or returns -1 and marks socket! Wait: if SO_RCVTIMEO triggers on idle static desktop with zero frames/cursor/stats!
  // WAIT: Windows Winsock marks nothing bad on SO_RCVTIMEO unless we break! Handle WSAETIMEDOUT cleanly above!
  if (SUCCEEDED(coHr)) {
    ::CoUninitialize();
  }

  if (!stopRequested_.load() && myGen == connGeneration_.load()) {
    if (sessionEndedSeen) {
      return;
    }
    if (hostUpdatingSeen) {
      if (callbacks_.onHostUpdating) {
        callbacks_.onHostUpdating();
      }
      return;
    }
    if (!everGotVideoInfo) {
      if (callbacks_.onFatalError) {
        callbacks_.onFatalError("视频编码器响应超时");
      }
    } else {
      if (callbacks_.onDisconnected) {
        callbacks_.onDisconnected();
      }
    }
  }
}

void DirectStreamHost::maybeEmitStatsTick() {
  int64_t nowMs = steadyMsNow();
  uint64_t dtMs = 0;
  uint64_t curBytes = rxBytes_.load(std::memory_order_relaxed);
  uint64_t curFrames = decodedFrames_.load(std::memory_order_relaxed);
  uint64_t dBytes = 0;
  uint64_t dFrames = 0;
  stream::TunnelMetrics tm{};
  {
    std::lock_guard<std::mutex> lk(statsMu_);
    if (lastStatsTickMs_ == 0 || static_cast<uint64_t>(nowMs) <= lastStatsTickMs_) return;
    dtMs = static_cast<uint64_t>(nowMs) - lastStatsTickMs_;
    if (dtMs < 1000) return;
    dBytes = curBytes - lastStatsBytes_;
    dFrames = curFrames - lastStatsFrames_;
    lastStatsTickMs_ = static_cast<uint64_t>(nowMs);
    lastStatsBytes_ = curBytes;
    lastStatsFrames_ = curFrames;
    tm = lastTunnelMetrics_;
  }
  double dtSec = static_cast<double>(dtMs) / 1000.0;
  double fps = static_cast<double>(dFrames) / dtSec;
  double mbps = (static_cast<double>(dBytes) * 8.0 / dtSec) / 1000000.0;
  if (callbacks_.onStats) {
    callbacks_.onStats(fps, mbps, currentCodecTag(), tm);
  }
}

void DirectStreamHost::resetRemoteCursorState() {
  {
    std::lock_guard<std::mutex> lk(cursorMu_);
    cursorCache_.clear();
    cursorLru_.clear();
    activeCursor_ = {};
    activeCursorKey_ = 0;
    activeCursorVersion_ = 0;
    hasActiveCursorShape_ = false;
    cursorVisible_ = true;
    hasCursorUpdate_ = false;
    cursorX_ = 0;
    cursorY_ = 0;
    latestCursorShapeSeq_ = -1;
    pendingMissingHash_ = 0;
    remoteCursorRefHeightPx_.store(0);
    remoteHostScalePercent_.store(0);
    hasLocalMove_ = false;
    awaitingLocalEchoSync_ = false;
    lastLocalTargetX_ = 0;
    lastLocalTargetY_ = 0;
    lastLocalMoveMs_ = 0;
    lastFastPosMs_ = 0;
    lastRxPacketMs_ = 0;
    rxSpikeMs_ = 0.0;
    rxSpikeAtMs_ = 0;
  }
  const DWORD wndTid = (hwnd_ && ::IsWindow(hwnd_)) ? ::GetWindowThreadProcessId(hwnd_, nullptr) : 0;
  if (wndTid == 0 || ::GetCurrentThreadId() == wndTid) {
    uiCursorCache_.clear();
    if (uiBlankHcursor_) {
      ::DestroyIcon(uiBlankHcursor_);
      uiBlankHcursor_ = nullptr;
    }
    uiActiveHcursor_ = nullptr;
    uiSyncedCursorVersion_ = 0;
    uiSyncedCursorBlank_ = false;
    uiClearedSoftwareCursor_ = false;
  }
  uiNativeCursorFailed_.store(false);
}

void DirectStreamHost::invalidateUiCursorCacheAndNotify() {
  uiNativeCursorFailed_.store(false);
  if (hwnd_) {
    ::PostMessageW(hwnd_, kMsgSyncRemoteCursor, 1, 0);
  }
}

HCURSOR DirectStreamHost::resolveActiveUiCursor(bool panelOpen) {
  if (!videoInfoReceived_.load() || panelOpen || uiNativeCursorFailed_.load()) {
    return nullptr;
  }

  CachedCursorShape shapeCopy;
  uint64_t shapeKey = 0;
  uint64_t shapeVer = 0;
  bool hasShape = false;
  bool visible = true;
  {
    std::lock_guard<std::mutex> lk(cursorMu_);
    hasShape = hasActiveCursorShape_ && !activeCursor_.rgba.empty() && activeCursor_.w > 0 && activeCursor_.h > 0;
    visible = cursorVisible_;
    if (hasShape) {
      shapeKey = activeCursorKey_;
      shapeVer = activeCursorVersion_;
      if (shapeVer != uiSyncedCursorVersion_ || !uiActiveHcursor_) {
        shapeCopy = activeCursor_;
      }
    }
  }

  if (!hasShape) {
    return nullptr;
  }

  // Respect remote cursor visibility strictly so DWM-baked drag/game cursors never leave a duplicate local HCURSOR.
  const bool effectiveVisible = visible;
  if (!effectiveVisible) {
    if (!uiBlankHcursor_) {
      uiBlankHcursor_ = createTransparentBlankCursor();
    }
    if (uiBlankHcursor_) {
      uiSyncedCursorBlank_ = true;
      if (!uiClearedSoftwareCursor_) {
        renderer_.updateCursorShape(nullptr, 0, 0);
        uiClearedSoftwareCursor_ = true;
      }
      return uiBlankHcursor_;
    }
    uiNativeCursorFailed_.store(true);
    return nullptr;
  }
  uiSyncedCursorBlank_ = false;

  if (shapeVer != uiSyncedCursorVersion_ || !uiActiveHcursor_) {
    const UINT localDpi = queryWindowDpiOrDefault(hwnd_);
    const int localSmCursor = queryLocalCursorMetricForWindow(hwnd_);
    const uint32_t localCursorBase = queryLocalCursorBaseSize();
    const uint16_t localArrowVis = measureLocalArrowVisibleHeightPx(localDpi, localSmCursor, localCursorBase);
    const uint32_t hostScale = remoteHostScalePercent_.load();
    const uint32_t remoteScale = (hostScale > 0) ? hostScale : ((cfg_.scalePercent > 0) ? static_cast<uint32_t>(cfg_.scalePercent) : 0U);
    const uint16_t remoteRefPx = static_cast<uint16_t>(std::min<uint32_t>(65535U, remoteCursorRefHeightPx_.load()));
    HCURSOR hc = uiCursorCache_.getOrCreate(
        shapeKey,
        shapeCopy.rgba.data(),
        shapeCopy.w,
        shapeCopy.h,
        shapeCopy.hotX,
        shapeCopy.hotY,
        remoteScale,
        localDpi,
        localSmCursor,
        localCursorBase,
        remoteRefPx,
        localArrowVis);
    if (hc) {
      uiActiveHcursor_ = hc;
      uiSyncedCursorVersion_ = shapeVer;
    } else {
      uiActiveHcursor_ = nullptr;
      uiSyncedCursorVersion_ = 0;
      uiNativeCursorFailed_.store(true);
      if (!shapeCopy.rgba.empty()) {
        uiClearedSoftwareCursor_ = false;
        renderer_.updateCursorShape(shapeCopy.rgba.data(), shapeCopy.w, shapeCopy.h);
      }
      return nullptr;
    }
  }

  if (uiActiveHcursor_ && !uiClearedSoftwareCursor_) {
    renderer_.updateCursorShape(nullptr, 0, 0);
    uiClearedSoftwareCursor_ = true;
  }
  return uiActiveHcursor_;
}

void DirectStreamHost::applyCursorIfInsideClient(bool panelOpen) {
  if (!hwnd_ || panelOpen) return;
  POINT pt{};
  if (!::GetCursorPos(&pt)) return;
  const bool captured = (::GetCapture() == hwnd_);
  const HWND under = ::WindowFromPoint(pt);
  const LRESULT hit = ::SendMessageW(hwnd_, WM_NCHITTEST, 0, MAKELPARAM(pt.x, pt.y));
  if (captured || (under == hwnd_ && hit == HTCLIENT)) {
    if (HCURSOR hc = resolveActiveUiCursor(panelOpen)) {
      ::SetCursor(hc);
    }
  }
}

void DirectStreamHost::handleCursorPacket(const stream::CursorPacket& cur) {
  const int64_t nowMs = steadyMsNow();
  double tunnelRttMs = 0.0;
  {
    std::lock_guard<std::mutex> lk(statsMu_);
    tunnelRttMs = static_cast<double>(lastTunnelMetrics_.rttMs);
  }
  bool shapeChangedForRenderer = false;
  bool uiCursorDirty = false;
  CachedCursorShape shapeToApply{};
  int outX = 0, outY = 0, outHotX = 0, outHotY = 0;
  bool outVisible = true;

  {
    std::lock_guard<std::mutex> lk(cursorMu_);
    if (stream::shouldIgnoreIdleOriginCursor(cur, hasCursorUpdate_, hasActiveCursorShape_, cursorX_, cursorY_)) {
      return;
    }

    const bool hadPrevActive = hasActiveCursorShape_;
    const bool prevVisible = cursorVisible_;
    cursorVisible_ = cur.visible;
    hasCursorUpdate_ = true;

    const double effRttMs = std::max(tunnelRttMs, computeDecayedSpikeMs(rxSpikeMs_, rxSpikeAtMs_, nowMs));
    const int64_t holdMs = computeCursorHoldMs(effRttMs);
    const int64_t minConfirmMs = computeMinConfirmMs(effRttMs);
    const int64_t fastGuardMs = computeFastGuardMs(effRttMs);

    const bool isFastPos = !cur.hasShape;
    const bool fastRecentlyActive = (nowMs - lastFastPosMs_) < fastGuardMs;
    if (cur.hasPosition) {
      if (isFastPos) {
        lastFastPosMs_ = nowMs;
      }
      bool applyPos = false;
      if (!hasLocalMove_) {
        applyPos = true;
      } else if (awaitingLocalEchoSync_) {
        const int64_t elapsedMs = std::max<int64_t>(0, nowMs - lastLocalMoveMs_);
        const bool converged =
            std::abs(static_cast<int>(cur.x) - lastLocalTargetX_) <= 4 &&
            std::abs(static_cast<int>(cur.y) - lastLocalTargetY_) <= 4;
        if (converged && elapsedMs >= minConfirmMs) {
          awaitingLocalEchoSync_ = false;
        } else if (elapsedMs >= holdMs) {
          awaitingLocalEchoSync_ = false;
          applyPos = isFastPos || !fastRecentlyActive;
        }
      } else {
        applyPos = isFastPos || !fastRecentlyActive;
      }
      if (applyPos) {
        cursorX_ = cur.x;
        cursorY_ = cur.y;
      }
    }

    if (cur.hasShape || cur.shapeRef) {
      const bool cachedProto = cur.shapeRef || cur.cacheStore;
      if (cur.hasShape && cur.cacheStore && cur.shapeHash != 0 && cur.rgba && cur.rgbaLen > 0) {
        CachedCursorShape entry{};
        entry.w = cur.shapeWidth;
        entry.h = cur.shapeHeight;
        entry.hotX = cur.hotX;
        entry.hotY = cur.hotY;
        entry.rgba.assign(cur.rgba, cur.rgba + cur.rgbaLen);
        entry.uiKey = computeCursorRgbaCacheKey(entry.rgba, entry.w, entry.h, entry.hotX, entry.hotY);
        if (cursorCache_.find(cur.shapeHash) == cursorCache_.end() && cursorLru_.size() >= 32) {
          uint32_t evictKey = cursorLru_.back();
          cursorLru_.pop_back();
          cursorCache_.erase(evictKey);
        } else {
          cursorLru_.remove(cur.shapeHash);
        }
        cursorLru_.push_front(cur.shapeHash);
        cursorCache_[cur.shapeHash] = std::move(entry);
      }

      if (!cachedProto) {
        if (cur.hasShape && cur.rgba && cur.rgbaLen > 0) {
          activeCursor_.w = cur.shapeWidth;
          activeCursor_.h = cur.shapeHeight;
          activeCursor_.hotX = cur.hotX;
          activeCursor_.hotY = cur.hotY;
          activeCursor_.rgba.assign(cur.rgba, cur.rgba + cur.rgbaLen);
          activeCursor_.uiKey = computeCursorRgbaCacheKey(
              activeCursor_.rgba, activeCursor_.w, activeCursor_.h, activeCursor_.hotX, activeCursor_.hotY);
          activeCursorKey_ = activeCursor_.uiKey;
          ++activeCursorVersion_;
          hasActiveCursorShape_ = true;
          shapeChangedForRenderer = true;
          shapeToApply = activeCursor_;
        }
      } else {
        const bool seqNewer = latestCursorShapeSeq_ < 0 || stream::seqDiffU8(cur.shapeSeq, latestCursorShapeSeq_) > 0;
        if (seqNewer) {
          latestCursorShapeSeq_ = cur.shapeSeq;
          if (cur.hasShape && cur.rgba && cur.rgbaLen > 0) {
            activeCursor_.w = cur.shapeWidth;
            activeCursor_.h = cur.shapeHeight;
            activeCursor_.hotX = cur.hotX;
            activeCursor_.hotY = cur.hotY;
            activeCursor_.rgba.assign(cur.rgba, cur.rgba + cur.rgbaLen);
            activeCursor_.uiKey = computeCursorRgbaCacheKey(
                activeCursor_.rgba, activeCursor_.w, activeCursor_.h, activeCursor_.hotX, activeCursor_.hotY);
            activeCursorKey_ = activeCursor_.uiKey;
            ++activeCursorVersion_;
            hasActiveCursorShape_ = true;
            pendingMissingHash_ = 0;
            shapeChangedForRenderer = true;
            shapeToApply = activeCursor_;
          } else if (cur.shapeRef && cur.shapeHash != 0) {
            auto it = cursorCache_.find(cur.shapeHash);
            if (it != cursorCache_.end()) {
              activeCursor_ = it->second;
              if (activeCursor_.uiKey == 0) {
                activeCursor_.uiKey = computeCursorRgbaCacheKey(
                    activeCursor_.rgba, activeCursor_.w, activeCursor_.h, activeCursor_.hotX, activeCursor_.hotY);
              }
              activeCursorKey_ = activeCursor_.uiKey;
              ++activeCursorVersion_;
              hasActiveCursorShape_ = true;
              pendingMissingHash_ = 0;
              shapeChangedForRenderer = true;
              shapeToApply = activeCursor_;
            } else {
              pendingMissingHash_ = cur.shapeHash;
            }
          }
        } else if (cur.hasShape && cur.rgba && pendingMissingHash_ != 0 && cur.shapeHash == pendingMissingHash_) {
          activeCursor_.w = cur.shapeWidth;
          activeCursor_.h = cur.shapeHeight;
          activeCursor_.hotX = cur.hotX;
          activeCursor_.hotY = cur.hotY;
          activeCursor_.rgba.assign(cur.rgba, cur.rgba + cur.rgbaLen);
          activeCursor_.uiKey = computeCursorRgbaCacheKey(
              activeCursor_.rgba, activeCursor_.w, activeCursor_.h, activeCursor_.hotX, activeCursor_.hotY);
          activeCursorKey_ = activeCursor_.uiKey;
          ++activeCursorVersion_;
          hasActiveCursorShape_ = true;
          pendingMissingHash_ = 0;
          shapeChangedForRenderer = true;
          shapeToApply = activeCursor_;
        }
      }
    }

    uiCursorDirty = shapeChangedForRenderer || (prevVisible != cursorVisible_) || (hasActiveCursorShape_ && !hadPrevActive);
    outX = cursorX_;
    outY = cursorY_;
    outHotX = activeCursor_.hotX;
    outHotY = activeCursor_.hotY;
    outVisible = cursorVisible_;
  }

  if (!uiNativeCursorFailed_.load()) {
    if (uiCursorDirty && hwnd_) {
      ::PostMessageW(hwnd_, kMsgSyncRemoteCursor, 0, 0);
    }
    return;
  }

  if (shapeChangedForRenderer) {
    renderer_.updateCursorShape(shapeToApply.rgba.data(), shapeToApply.w, shapeToApply.h);
  }
  renderer_.setCursorState(outX, outY, outHotX, outHotY, outVisible,
                           streamW_.load(), streamH_.load(), captureW_.load(), captureH_.load());
  renderer_.presentCursorOrRepaint();
}

void DirectStreamHost::updateDisplaySettings(int width, int height, int scalePercent) {
  const bool scaleChanged = (cfg_.scalePercent != scalePercent);
  cfg_.width = width;
  cfg_.height = height;
  if (width == 0 && height == 0) {
    cfg_.dynamicResolution = true;
  }
  cfg_.scalePercent = scalePercent;
  if (scaleChanged) {
    invalidateUiCursorCacheAndNotify();
  }
  uint32_t tw = 1920, th = 1080;
  computeTargetStreamDimensions(tw, th);
  if (cfg_.width == 0 && cfg_.height == 0) {
    lastDynTargetW_ = tw;
    lastDynTargetH_ = th;
  } else {
    lastDynTargetW_ = 0;
    lastDynTargetH_ = 0;
  }
  const bool resChanged =
      (tw != streamW_.load() || th != streamH_.load() || tw != captureW_.load() || th != captureH_.load());
  enqueuePacket(stream::MSG_SET_VIDEO_CONFIG, buildVideoConfigPayload(true));
  if (resChanged && videoInfoReceived_.load() && callbacks_.onResolutionChanging) {
    callbacks_.onResolutionChanging(static_cast<int>(tw), static_cast<int>(th));
  }
}

void DirectStreamHost::updateAndroidResolutionMode(const std::string& mode) {
  cfg_.androidResolutionMode = stream::normalizeAndroidResolutionMode(mode);
  if (cfg_.androidResolutionMode == "auto") {
    cfg_.width = 0;
    cfg_.height = 0;
  } else {
    const int effSW = videoInfoReceived_.load() ? static_cast<int>(captureW_.load()) : cfg_.hostScreenWidth;
    const int effSH = videoInfoReceived_.load() ? static_cast<int>(captureH_.load()) : cfg_.hostScreenHeight;
    auto dims = stream::computeAndroidTierDimensions(effSW, effSH, cfg_.androidResolutionMode);
    cfg_.width = dims.first;
    cfg_.height = dims.second;
  }
  uint32_t tw = 1920, th = 1080;
  computeTargetStreamDimensions(tw, th);
  if (cfg_.androidResolutionMode == "auto") {
    lastDynTargetW_ = tw;
    lastDynTargetH_ = th;
  } else {
    lastDynTargetW_ = 0;
    lastDynTargetH_ = 0;
  }
  enqueuePacket(stream::MSG_SET_VIDEO_CONFIG, buildVideoConfigPayload(true));
  if (videoInfoReceived_.load() && callbacks_.onResolutionChanging) {
    if (cfg_.androidResolutionMode == "auto" ||
        tw != streamW_.load() || th != streamH_.load()) {
      callbacks_.onResolutionChanging(static_cast<int>(tw), static_cast<int>(th));
    }
  }
}

void DirectStreamHost::updateLinuxScaleMode(const std::string& mode) {
  cfg_.linuxScaleMode = stream::normalizeLinuxScaleMode(mode);
  enqueuePacket(stream::MSG_SET_VIDEO_CONFIG, buildVideoConfigPayload(true));
  if (videoInfoReceived_.load() && callbacks_.onResolutionChanging) {
    uint32_t tw = 1920, th = 1080;
    computeTargetStreamDimensions(tw, th);
    callbacks_.onResolutionChanging(static_cast<int>(tw), static_cast<int>(th));
  }
}

void DirectStreamHost::selectDisplay(
    const std::string& displayId, int width, int height, int scalePercent, bool followWindow) {
  if (cfg_.isAndroidHost()) return;
  const bool follow = followWindow || width < 0 || height < 0;
  cfg_.selectedDisplayId = displayId;
  cfg_.setDisplayOverride(displayId, follow ? 0 : width, follow ? 0 : height, scalePercent, follow);
  invalidateUiCursorCacheAndNotify();
  int reqW = width;
  int reqH = height;
  if (follow) {
    uint32_t vw = 1920, vh = 1080;
    computeCurrentViewportDimensions(vw, vh);
    reqW = static_cast<int>(vw);
    reqH = static_cast<int>(vh);
    lastDynTargetW_ = vw;
    lastDynTargetH_ = vh;
  } else {
    lastDynTargetW_ = 0;
    lastDynTargetH_ = 0;
  }
  enqueuePacket(stream::MSG_SELECT_DISPLAY, stream::encodeSelectDisplay(displayId, reqW, reqH, scalePercent, follow));
  if (videoInfoReceived_.load() && callbacks_.onResolutionChanging) {
    callbacks_.onResolutionChanging(reqW > 0 ? reqW : static_cast<int>(streamW_.load()),
                                    reqH > 0 ? reqH : static_cast<int>(streamH_.load()));
  }
}

void DirectStreamHost::setVideoEncoder(const std::string& encoderPref) {
  if (cfg_.isAndroidHost() || cfg_.isMacHost()) return;
  cfg_.videoEncoder = stream::normalizeStreamEncoderPreference(encoderPref);
  enqueuePacket(
      stream::MSG_SET_VIDEO_ENCODER,
      stream::encodeSetVideoEncoder(cfg_.videoEncoder));
}

bool DirectStreamHost::isActiveDisplayPhysical() const {
  if (cfg_.isAndroidHost()) return false;
  if (cfg_.useVirtualDisplay && cfg_.privacyScreen) return false;
  std::lock_guard<std::mutex> lk(displayListMu_);
  const auto* active = activeDisplayList_.findActive();
  if (active) {
    return !active->isVirtual;
  }
  if (!cfg_.useVirtualDisplay) return true;
  return !cfg_.selectedDisplayId.empty() && cfg_.selectedDisplayId != "vdd";
}

bool DirectStreamHost::isActivePhysicalDisplayFollowWindow() const {
  if (!isActiveDisplayPhysical()) return false;
  std::string dispId = cfg_.selectedDisplayId;
  if (dispId.empty()) {
    std::lock_guard<std::mutex> lk(displayListMu_);
    if (const auto* active = activeDisplayList_.findActive()) {
      dispId = active->id;
    }
  }
  if (dispId.empty() || dispId == "vdd") return false;
  return cfg_.overrideForDisplay(dispId).followWindow;
}

void DirectStreamHost::updateStreamSettings(
    int fps,
    int bitrateMbps,
    bool preferHevc,
    bool useVirtualDisplay,
    bool privacyScreen,
    bool redirectAudio,
    bool redirectClipboard,
    bool lockOnDisconnect,
    bool blockHostInput) {
  cfg_.streamFps = std::clamp(fps, 15, 120);
  cfg_.targetBitrateMbps = std::clamp(bitrateMbps, 0, 200);
  cfg_.preferHevc = preferHevc;
  cfg_.useVirtualDisplay = useVirtualDisplay;
  cfg_.privacyScreen = useVirtualDisplay && privacyScreen;
  const bool prevRedirectAudio = cfg_.redirectAudio;
  cfg_.redirectAudio = redirectAudio;
  const bool prevRedirectClip = redirectClipboard_.exchange(redirectClipboard);
  cfg_.redirectClipboard = redirectClipboard;
  if (redirectClipboard && !prevRedirectClip) {
    std::string initClip;
    if (readLocalClipboardUtf8(initClip) && !initClip.empty()) {
      std::lock_guard<std::mutex> lk(clipMu_);
      lastSyncedLocalClipKey_ = stream::normalizeClipboardLf(initClip);
    }
  }
  cfg_.lockOnDisconnect = lockOnDisconnect;
  cfg_.blockHostInput = blockHostInput;
  syncAudioMuteState();
  if (!cfg_.redirectAudio) {
    audioPlayer_.reset();
  } else if (!prevRedirectAudio) {
    stream::AudioInfo cached{};
    bool hasCached = false;
    {
      std::lock_guard<std::mutex> lk(audioInfoMu_);
      if (hasLastAudioInfo_) {
        cached = lastAudioInfo_;
        hasCached = true;
      }
    }
    if (hasCached) {
      audioPlayer_.configure(cached);
    }
  }
  enqueuePacket(stream::MSG_SET_VIDEO_CONFIG, buildVideoConfigPayload(true));
}

void DirectStreamHost::syncAudioMuteState() {
  audioPlayer_.setMuted(!cfg_.redirectAudio || localFocusMuted_.load());
  audioPlayer_.setVolume(cfg_.audioVolume);
}

void DirectStreamHost::setLocalAudioMuted(bool muted) {
  if (localFocusMuted_.exchange(muted) != muted) {
    syncAudioMuteState();
  }
}

void DirectStreamHost::setAudioVolume(int percent) {
  cfg_.audioVolume = clampViewerAudioVolume(percent);
  audioPlayer_.setVolume(cfg_.audioVolume);
}

void DirectStreamHost::setMicrophoneCodec(const std::string& codec) {
  const std::string norm = normalizeViewerMicrophoneCodec(codec);
  if (cfg_.microphoneCodec == norm) return;
  cfg_.microphoneCodec = norm;
  if (stream::micEnabled(microphoneState())) {
    setMicrophoneEnabled(false);
    setMicrophoneEnabled(true);
  }
}

void DirectStreamHost::applyControlStreamConfig(const ControlMessage& msg) {
  const bool prevUseVdd = cfg_.useVirtualDisplay;
  if (msg.hasSelectedDisplayId) {
    cfg_.selectedDisplayId = msg.selectedDisplayId;
  }
  if (msg.hasDisplayOverrides) {
    cfg_.displayOverrides = msg.displayOverrides;
  }
  if (msg.hostScreenWidth > 0 && msg.hostScreenHeight > 0) {
    cfg_.hostScreenWidth = msg.hostScreenWidth;
    cfg_.hostScreenHeight = msg.hostScreenHeight;
  }
  if (!msg.androidResolutionMode.empty()) {
    cfg_.androidResolutionMode = stream::normalizeAndroidResolutionMode(msg.androidResolutionMode);
  }
  if (!msg.linuxScaleMode.empty()) {
    cfg_.linuxScaleMode = stream::normalizeLinuxScaleMode(msg.linuxScaleMode);
  }
  if (msg.width >= 0 && msg.height >= 0) {
    cfg_.width = msg.width;
    cfg_.height = msg.height;
    if (cfg_.width == 0 && cfg_.height == 0) {
      cfg_.dynamicResolution = true;
      uint32_t tw = 1920, th = 1080;
      computeTargetStreamDimensions(tw, th);
      lastDynTargetW_ = tw;
      lastDynTargetH_ = th;
    } else {
      lastDynTargetW_ = 0;
      lastDynTargetH_ = 0;
    }
  }
  if (msg.scalePercent >= 0 && cfg_.scalePercent != msg.scalePercent) {
    cfg_.scalePercent = msg.scalePercent;
    invalidateUiCursorCacheAndNotify();
  }
  if (msg.hasAudioVolume) {
    setAudioVolume(msg.audioVolume);
  }
  if (msg.hasMicrophoneCodec) {
    setMicrophoneCodec(msg.microphoneCodec);
  }
  updateStreamSettings(
      msg.streamFps > 0 ? msg.streamFps : cfg_.streamFps,
      msg.targetBitrateMbps,
      msg.preferHevc,
      msg.useVirtualDisplay,
      msg.privacyScreen,
      msg.redirectAudio,
      msg.hasRedirectClipboard ? msg.redirectClipboard : cfg_.redirectClipboard,
      msg.lockOnDisconnect,
      msg.blockHostInput);
  if (!cfg_.isAndroidHost() &&
      (msg.hasSelectedDisplayId || msg.hasDisplayOverrides || prevUseVdd != cfg_.useVirtualDisplay)) {
    std::string dispId = cfg_.selectedDisplayId;
    if (cfg_.useVirtualDisplay && cfg_.privacyScreen) {
      dispId = "vdd";
    } else if (!prevUseVdd && cfg_.useVirtualDisplay) {
      dispId = "vdd";
    } else if (prevUseVdd && !cfg_.useVirtualDisplay && dispId == "vdd") {
      dispId.clear();
    }
    const bool targetsVirtual = cfg_.useVirtualDisplay && (dispId.empty() || dispId == "vdd");
    int selW = 0, selH = 0, selScale = 0;
    bool selFollow = false;
    if (targetsVirtual) {
      uint32_t tw = 1920, th = 1080;
      computeTargetStreamDimensions(tw, th);
      selW = static_cast<int>(tw);
      selH = static_cast<int>(th);
      selScale = cfg_.scalePercent;
    } else {
      auto ov = cfg_.overrideForDisplay(dispId);
      selScale = ov.scalePercent;
      selFollow = ov.followWindow;
      if (ov.followWindow) {
        uint32_t vw = 1920, vh = 1080;
        computeCurrentViewportDimensions(vw, vh);
        selW = static_cast<int>(vw);
        selH = static_cast<int>(vh);
        lastDynTargetW_ = vw;
        lastDynTargetH_ = vh;
      } else {
        selW = ov.width;
        selH = ov.height;
      }
    }
    enqueuePacket(stream::MSG_SELECT_DISPLAY, stream::encodeSelectDisplay(dispId, selW, selH, selScale, selFollow));
  }
  if (!cfg_.isAndroidHost() && !cfg_.isMacHost() && msg.hasVideoEncoder) {
    const std::string nextEnc = stream::normalizeStreamEncoderPreference(msg.videoEncoder);
    if (nextEnc != cfg_.videoEncoder) {
      setVideoEncoder(nextEnc);
    }
  }
}

bool DirectStreamHost::syncWindowResolutionIfDynamic(bool forceResync) {
  if (stopRequested_.load() || !videoInfoReceived_.load()) {
    return false;
  }
  if (cfg_.isAndroidHost()) {
    if (stream::normalizeAndroidResolutionMode(cfg_.androidResolutionMode) != "auto") {
      return false;
    }
    uint32_t wantW = 1920, wantH = 1080;
    computeTargetStreamDimensions(wantW, wantH);
    if (wantW == 0 || wantH == 0) return false;
    if (!forceResync &&
        std::abs(static_cast<int>(wantW) - static_cast<int>(lastDynTargetW_)) < 16 &&
        std::abs(static_cast<int>(wantH) - static_cast<int>(lastDynTargetH_)) < 16) {
      return false;
    }
    lastDynTargetW_ = wantW;
    lastDynTargetH_ = wantH;
    enqueuePacket(stream::MSG_SET_VIDEO_CONFIG, buildVideoConfigPayload(true));
    return true;
  }
  if (isActiveDisplayPhysical()) {
    std::string dispId = cfg_.selectedDisplayId;
    if (dispId.empty()) {
      std::lock_guard<std::mutex> lk(displayListMu_);
      if (const auto* active = activeDisplayList_.findActive()) {
        dispId = active->id;
      }
    }
    if (dispId.empty() || dispId == "vdd") {
      return false;
    }
    auto ov = cfg_.overrideForDisplay(dispId);
    if (!ov.followWindow) {
      return false;
    }
    uint32_t wantW = 1920, wantH = 1080;
    computeCurrentViewportDimensions(wantW, wantH);
    const uint32_t prevReqW = forceResync ? 0U : lastDynTargetW_;
    const uint32_t prevReqH = forceResync ? 0U : lastDynTargetH_;
    if (!forceResync && prevReqW > 0 && prevReqH > 0 &&
        std::abs(static_cast<int>(wantW) - static_cast<int>(prevReqW)) < 24 &&
        std::abs(static_cast<int>(wantH) - static_cast<int>(prevReqH)) < 24) {
      return false;
    }
    lastDynTargetW_ = wantW;
    lastDynTargetH_ = wantH;
    enqueuePacket(
        stream::MSG_SELECT_DISPLAY,
        stream::encodeSelectDisplay(dispId, static_cast<int>(wantW), static_cast<int>(wantH), ov.scalePercent, true));
    return true;
  }
  if (cfg_.width != 0 || cfg_.height != 0 || !cfg_.dynamicResolution) {
    return false;
  }
  uint32_t wantW = 1920, wantH = 1080;
  computeTargetStreamDimensions(wantW, wantH);
  const uint32_t prevReqW = forceResync ? 0U : lastDynTargetW_;
  const uint32_t prevReqH = forceResync ? 0U : lastDynTargetH_;
  if (!stream::shouldSyncDynamicStreamResize(
          true,
          true,
          wantW,
          wantH,
          streamW_.load(),
          streamH_.load(),
          captureW_.load(),
          captureH_.load(),
          prevReqW,
          prevReqH)) {
    return false;
  }
  lastDynTargetW_ = wantW;
  lastDynTargetH_ = wantH;
  enqueuePacket(stream::MSG_SET_VIDEO_CONFIG, buildVideoConfigPayload(true));
  if (callbacks_.onResolutionChanging) {
    callbacks_.onResolutionChanging(static_cast<int>(wantW), static_cast<int>(wantH));
  }
  return true;
}

void DirectStreamHost::onWindowResized(int clientW, int clientH, bool syncDynamicNow) {
  if (clientW <= 0 || clientH <= 0) return;
  renderer_.resizeSwapChain(static_cast<uint32_t>(clientW), static_cast<uint32_t>(clientH));
  if (syncDynamicNow) {
    syncWindowResolutionIfDynamic();
  }
}

void DirectStreamHost::noteAspectSnappedClientSize(int clientW, int clientH) {
  if (clientW <= 0 || clientH <= 0) return;
  lastDynTargetW_ = static_cast<uint32_t>(clientW);
  lastDynTargetH_ = static_cast<uint32_t>(clientH);
}

void DirectStreamHost::onPaint() {
  renderer_.presentCursorOrRepaint();
}

void DirectStreamHost::releaseMouseCaptureIfNoButtons(WPARAM wp) {
  if ((wp & (MK_LBUTTON | MK_RBUTTON | MK_MBUTTON | MK_XBUTTON1 | MK_XBUTTON2)) == 0 && mouseCaptured_) {
    if (hwnd_ && ::GetCapture() == hwnd_) {
      ::ReleaseCapture();
    }
    mouseCaptured_ = false;
  }
}

void DirectStreamHost::recordLocalCursorTarget(uint16_t sx, uint16_t sy) {
  std::lock_guard<std::mutex> lk(cursorMu_);
  const int64_t nowMoveMs = steadyMsNow();
  hasLocalMove_ = true;
  awaitingLocalEchoSync_ = true;
  lastLocalTargetX_ = sx;
  lastLocalTargetY_ = sy;
  lastLocalMoveMs_ = nowMoveMs;
  lastFastPosMs_ = nowMoveMs;
  cursorX_ = sx;
  cursorY_ = sy;
  hasCursorUpdate_ = true;
}

void DirectStreamHost::releaseAndroidLeftDragIfActive() {
  if (cfg_.isAndroidHost() && androidLeftDragFilter_.isActive()) {
    const uint16_t sx = androidLeftDragFilter_.lastStreamX();
    const uint16_t sy = androidLeftDragFilter_.lastStreamY();
    androidLeftDragFilter_.reset();
    enqueuePacket(stream::MSG_MOUSE_BUTTON, stream::encodeMouseButton(1, false, sx, sy));
  } else {
    androidLeftDragFilter_.reset();
  }
}

void DirectStreamHost::onFocusChanged(bool focused) {
  if (!focused) {
    pendingImeToggleVerify_ = false;
    if (hwnd_) {
      ::KillTimer(hwnd_, kTimerImeToggleVerify);
    }
    releaseAndroidLeftDragIfActive();
    uiTextInputAcc_.reset();
    const bool wasComposing = uiImeComposing_;
    uiImeComposing_ = false;
    uiLastCompText_.clear();
    uiLastCursorPos_ = 0;
    if (wasComposing && callbacks_.onImeCompositionChanged) {
      callbacks_.onImeCompositionChanged(L"", 0, 0, 0);
    }
    if (hwnd_ && ::GetCapture() == hwnd_) {
      ::ReleaseCapture();
    }
    mouseCaptured_ = false;
    releaseAllHeldKeys();
  }
  if (cfg_.isAndroidHost()) {
    syncControllerImeState(hwnd_, focused && !viewOnly_.load());
  }
  if (focused && redirectClipboard_.load() && videoInfoReceived_.load()) {
    if (::GetClipboardSequenceNumber() != lastLocalClipSeq_.load()) {
      syncLocalClipboardToRemote(false);
    }
  }
}

bool DirectStreamHost::ensureControllerTsf() {
  if (controllerTfThreadMgr_ && controllerTfClientId_ != TF_CLIENTID_NULL) {
    return true;
  }
  ITfThreadMgr* tm = nullptr;
  if (!controllerTfThreadMgr_) {
    if (FAILED(::CoCreateInstance(CLSID_TF_ThreadMgr, nullptr, CLSCTX_INPROC_SERVER,
                                  IID_ITfThreadMgr, reinterpret_cast<void**>(&tm))) || !tm) {
      return false;
    }
    controllerTfThreadMgr_ = tm;
  } else {
    tm = static_cast<ITfThreadMgr*>(controllerTfThreadMgr_);
  }
  TfClientId cid = TF_CLIENTID_NULL;
  if (FAILED(tm->Activate(&cid)) || cid == TF_CLIENTID_NULL) {
    tm->Release();
    controllerTfThreadMgr_ = nullptr;
    controllerTfClientId_ = TF_CLIENTID_NULL;
    return false;
  }
  controllerTfClientId_ = static_cast<unsigned long>(cid);
  return true;
}

void DirectStreamHost::releaseControllerTsf() {
  auto* tm = static_cast<ITfThreadMgr*>(controllerTfThreadMgr_);
  controllerTfThreadMgr_ = nullptr;
  const TfClientId cid = static_cast<TfClientId>(controllerTfClientId_);
  controllerTfClientId_ = 0;
  if (tm) {
    if (cid != TF_CLIENTID_NULL) {
      tm->Deactivate();
    }
    tm->Release();
  }
}

void DirectStreamHost::syncLocalImeState(bool panelOpen) {
  if (!cfg_.isAndroidHost()) return;
  syncControllerImeState(hwnd_, canForwardWindowKeyboard(hwnd_, panelOpen || viewOnly_.load()));
}

void DirectStreamHost::syncControllerImeState(HWND hwnd, bool focused) {
  if (!cfg_.isAndroidHost() || !videoInfoReceived_.load()) return;

  uint8_t mode = stream::IME_MODE_UNKNOWN;
  bool capsLock = false;
  bool conversionOpen = false;

  if (focused && hwnd && ::IsWindow(hwnd)) {
    HKL hkl = ::GetKeyboardLayout(0);
    const uint16_t primaryLang = PRIMARYLANGID(LOWORD(reinterpret_cast<ULONG_PTR>(hkl)));
    const bool isImeHkl = (hkl != nullptr) && (::ImmIsIME(hkl) != FALSE);
    capsLock = (::GetKeyState(VK_CAPITAL) & 0x0001) != 0;

    bool hasOpenStatus = false;
    bool openStatus = false;
    bool hasConvMode = false;
    DWORD convMode = 0;

    if (primaryLang == LANG_CHINESE) {
      lastChineseControllerHkl_ = hkl;

      if (ensureControllerTsf()) {
        auto* tm = static_cast<ITfThreadMgr*>(controllerTfThreadMgr_);
        ITfCompartmentMgr* cm = nullptr;
        if (tm && SUCCEEDED(tm->QueryInterface(IID_ITfCompartmentMgr, reinterpret_cast<void**>(&cm))) && cm) {
          ITfCompartment* cOpen = nullptr;
          if (SUCCEEDED(cm->GetCompartment(GUID_COMPARTMENT_KEYBOARD_OPENCLOSE, &cOpen)) && cOpen) {
            VARIANT v{};
            ::VariantInit(&v);
            if (SUCCEEDED(cOpen->GetValue(&v)) && v.vt == VT_I4) {
              hasOpenStatus = true;
              openStatus = (v.lVal != 0);
            }
            ::VariantClear(&v);
            cOpen->Release();
          }
          ITfCompartment* cConv = nullptr;
          if (SUCCEEDED(cm->GetCompartment(GUID_COMPARTMENT_KEYBOARD_INPUTMODE_CONVERSION, &cConv)) && cConv) {
            VARIANT v{};
            ::VariantInit(&v);
            if (SUCCEEDED(cConv->GetValue(&v)) && v.vt == VT_I4) {
              hasConvMode = true;
              convMode = static_cast<DWORD>(v.lVal);
            }
            ::VariantClear(&v);
            cConv->Release();
          }
          cm->Release();
        }
      }

      if (!hasOpenStatus || !hasConvMode) {
        if (HIMC himc = ::ImmGetContext(hwnd)) {
          if (!hasOpenStatus) {
            openStatus = (::ImmGetOpenStatus(himc) != FALSE);
            hasOpenStatus = true;
          }
          if (!hasConvMode) {
            DWORD immConv = 0;
            DWORD sent = 0;
            if (::ImmGetConversionStatus(himc, &immConv, &sent) != FALSE) {
              hasConvMode = true;
              convMode = immConv;
            }
          }
          ::ImmReleaseContext(hwnd, himc);
        }
      }
      if (!hasOpenStatus || !hasConvMode) {
        if (HWND imeWnd = ::ImmGetDefaultIMEWnd(hwnd); imeWnd && ::IsWindow(imeWnd)) {
          constexpr UINT kImcGetConversionMode = 0x0001;
          constexpr UINT kImcGetOpenStatus = 0x0005;
          if (!hasOpenStatus) {
            DWORD_PTR openRes = 0;
            if (::SendMessageTimeoutW(
                    imeWnd, WM_IME_CONTROL, kImcGetOpenStatus, 0,
                    SMTO_ABORTIFHUNG | SMTO_BLOCK, 20, &openRes) != 0) {
              hasOpenStatus = true;
              openStatus = (openRes != 0);
            }
          }
          if (!hasConvMode) {
            DWORD_PTR convRes = 0;
            if (::SendMessageTimeoutW(
                    imeWnd, WM_IME_CONTROL, kImcGetConversionMode, 0,
                    SMTO_ABORTIFHUNG | SMTO_BLOCK, 20, &convRes) != 0) {
              hasConvMode = true;
              convMode = static_cast<DWORD>(convRes);
            }
          }
        }
      }
    }

    conversionOpen = openStatus;
    mode = stream::classifyWindowsViewerImeMode(
        primaryLang,
        isImeHkl,
        hasOpenStatus,
        openStatus,
        hasConvMode,
        static_cast<uint32_t>(convMode),
        capsLock);
  }

  const uint8_t flags = static_cast<uint8_t>(
      (capsLock ? stream::IME_FLAG_CAPS_LOCK : 0) |
      (conversionOpen ? stream::IME_FLAG_CONVERSION_OPEN : 0));

  if (!hasSentControllerIme_ && mode == stream::IME_MODE_UNKNOWN) {
    return;
  }
  if (hasSentControllerIme_ &&
      lastSentControllerImeMode_ == mode &&
      lastSentControllerImeFlags_ == flags) {
    return;
  }
  hasSentControllerIme_ = true;
  lastSentControllerImeMode_ = mode;
  lastSentControllerImeFlags_ = flags;
  enqueuePacket(stream::MSG_IME_STATE, stream::encodeImeState(mode, capsLock, conversionOpen));
}

void DirectStreamHost::toggleControllerImeState(HWND hwnd, uint8_t requestedMode, bool panelOpen) {
  if (!cfg_.isAndroidHost() || !videoInfoReceived_.load() || !hwnd || !::IsWindow(hwnd)) return;
  if (!canForwardWindowKeyboard(hwnd, panelOpen || viewOnly_.load())) return;

  const uint8_t curMode = lastSentControllerImeMode_;
  const uint8_t desired = stream::resolveImeToggleTargetMode(requestedMode, curMode);

  HKL hkl = ::GetKeyboardLayout(0);
  uint16_t primaryLang = PRIMARYLANGID(LOWORD(reinterpret_cast<ULONG_PTR>(hkl)));
  const bool capsLock = (::GetKeyState(VK_CAPITAL) & 0x0001) != 0;

  if (desired == stream::IME_MODE_CHINESE) {
    if (capsLock) {
      INPUT cap[2]{};
      cap[0].type = INPUT_KEYBOARD;
      cap[0].ki.wVk = VK_CAPITAL;
      cap[0].ki.wScan = static_cast<WORD>(::MapVirtualKeyW(VK_CAPITAL, MAPVK_VK_TO_VSC));
      cap[1] = cap[0];
      cap[1].ki.dwFlags = KEYEVENTF_KEYUP;
      ::SendInput(2, cap, sizeof(INPUT));
    }
    if (primaryLang != LANG_CHINESE) {
      HKL targetHkl = lastChineseControllerHkl_;
      const int cnt = ::GetKeyboardLayoutList(0, nullptr);
      if (cnt > 0) {
        std::vector<HKL> list(static_cast<size_t>(cnt));
        const int got = ::GetKeyboardLayoutList(cnt, list.data());
        bool savedValid = false;
        HKL firstZh = nullptr;
        for (int i = 0; i < got; ++i) {
          HKL cand = list[static_cast<size_t>(i)];
          if (!cand) continue;
          if (targetHkl && cand == targetHkl) savedValid = true;
          const uint16_t pl = PRIMARYLANGID(LOWORD(reinterpret_cast<ULONG_PTR>(cand)));
          if (!firstZh && pl == LANG_CHINESE) {
            firstZh = cand;
          }
        }
        if (!savedValid) {
          targetHkl = firstZh;
        }
      }
      if (targetHkl) {
        ::ActivateKeyboardLayout(targetHkl, KLF_SETFORPROCESS);
        ::SendMessageW(hwnd, WM_INPUTLANGCHANGEREQUEST, 0, reinterpret_cast<LPARAM>(targetHkl));
        hkl = ::GetKeyboardLayout(0);
        primaryLang = PRIMARYLANGID(LOWORD(reinterpret_cast<ULONG_PTR>(hkl)));
      }
    }
    if (primaryLang == LANG_CHINESE) {
      bool tsfOk = false;
      if (ensureControllerTsf()) {
        auto* tm = static_cast<ITfThreadMgr*>(controllerTfThreadMgr_);
        const TfClientId cid = static_cast<TfClientId>(controllerTfClientId_);
        ITfCompartmentMgr* cm = nullptr;
        if (tm && cid != TF_CLIENTID_NULL &&
            SUCCEEDED(tm->QueryInterface(IID_ITfCompartmentMgr, reinterpret_cast<void**>(&cm))) && cm) {
          ITfCompartment* cOpen = nullptr;
          if (SUCCEEDED(cm->GetCompartment(GUID_COMPARTMENT_KEYBOARD_OPENCLOSE, &cOpen)) && cOpen) {
            VARIANT v{};
            v.vt = VT_I4;
            v.lVal = 1;
            if (SUCCEEDED(cOpen->SetValue(cid, &v))) {
              tsfOk = true;
            }
            cOpen->Release();
          }
          ITfCompartment* cConv = nullptr;
          if (SUCCEEDED(cm->GetCompartment(GUID_COMPARTMENT_KEYBOARD_INPUTMODE_CONVERSION, &cConv)) && cConv) {
            VARIANT curVar{};
            ::VariantInit(&curVar);
            LONG curConv = 0;
            if (SUCCEEDED(cConv->GetValue(&curVar)) && curVar.vt == VT_I4) {
              curConv = curVar.lVal;
            }
            ::VariantClear(&curVar);
            VARIANT v{};
            v.vt = VT_I4;
            v.lVal = curConv | TF_CONVERSIONMODE_NATIVE | TF_CONVERSIONMODE_SYMBOL;
            if (SUCCEEDED(cConv->SetValue(cid, &v))) {
              tsfOk = true;
            }
            cConv->Release();
          }
          cm->Release();
        }
      }
      if (!tsfOk) {
        if (HIMC himc = ::ImmGetContext(hwnd)) {
          ::ImmSetOpenStatus(himc, TRUE);
          ::ImmSetConversionStatus(himc, IME_CMODE_NATIVE | IME_CMODE_SYMBOL, 0);
          ::ImmReleaseContext(hwnd, himc);
        }
      }
    }
  } else {
    if (primaryLang == LANG_CHINESE) {
      lastChineseControllerHkl_ = hkl;
      bool tsfOk = false;
      if (ensureControllerTsf()) {
        auto* tm = static_cast<ITfThreadMgr*>(controllerTfThreadMgr_);
        const TfClientId cid = static_cast<TfClientId>(controllerTfClientId_);
        ITfCompartmentMgr* cm = nullptr;
        if (tm && cid != TF_CLIENTID_NULL &&
            SUCCEEDED(tm->QueryInterface(IID_ITfCompartmentMgr, reinterpret_cast<void**>(&cm))) && cm) {
          ITfCompartment* cConv = nullptr;
          if (SUCCEEDED(cm->GetCompartment(GUID_COMPARTMENT_KEYBOARD_INPUTMODE_CONVERSION, &cConv)) && cConv) {
            VARIANT v{};
            v.vt = VT_I4;
            // Windows Microsoft Pinyin rejects partial 0x400 (SYMBOL without NATIVE) and reverts to 0x401;
            // setting explicit TF_CONVERSIONMODE_ALPHANUMERIC (0) keeps English mode stable.
            v.lVal = TF_CONVERSIONMODE_ALPHANUMERIC;
            if (SUCCEEDED(cConv->SetValue(cid, &v))) {
              tsfOk = true;
            }
            cConv->Release();
          }
          cm->Release();
        }
      }
      if (!tsfOk) {
        if (HIMC himc = ::ImmGetContext(hwnd)) {
          ::ImmSetConversionStatus(himc, 0, 0);
          ::ImmReleaseContext(hwnd, himc);
        }
      }
    }
  }

  syncControllerImeState(hwnd, true);
  if (lastSentControllerImeMode_ != desired && primaryLang == LANG_CHINESE) {
    // TSF/IMM could not switch synchronously: fall back once to LShift with hardware scancode.
    INPUT shift[2]{};
    shift[0].type = INPUT_KEYBOARD;
    shift[0].ki.wVk = VK_LSHIFT;
    shift[0].ki.wScan = static_cast<WORD>(::MapVirtualKeyW(VK_LSHIFT, MAPVK_VK_TO_VSC));
    shift[1] = shift[0];
    shift[1].ki.dwFlags = KEYEVENTF_KEYUP;
    ::SendInput(2, shift, sizeof(INPUT));
    pendingImeToggleVerify_ = false;
    ::KillTimer(hwnd, kTimerImeToggleVerify);
  } else {
    // Verify shortly after message pump runs in case a third-party IME overrides TSF asynchronously.
    pendingImeToggleVerify_ = true;
    pendingImeToggleDesired_ = desired;
    ::SetTimer(hwnd, kTimerImeToggleVerify, 120, nullptr);
  }
}

stream::AndroidImePopupLayout DirectStreamHost::updateImeCandidateWindowPosition(HWND hwnd) {
  stream::AndroidImePopupLayout layout{};
  if (!hwnd || !cfg_.isAndroidHost()) return layout;
  RECT rc{};
  if (!::GetClientRect(hwnd, &rc)) return layout;
  const int cw = std::max<int>(1, rc.right - rc.left);
  const int ch = std::max<int>(1, rc.bottom - rc.top);
  const int dpi = queryWindowDpiLocal(hwnd);
  const auto fit = renderer_.currentFitRect();

  bool caretValid = false;
  uint16_t caretX = 0;
  uint16_t caretY = 0;
  uint16_t caretH = 0;
  {
    std::lock_guard<std::mutex> lk(caretMu_);
    caretValid = remoteCaretValid_;
    caretX = remoteCaretX_;
    caretY = remoteCaretY_;
    caretH = remoteCaretH_;
  }

  int anchorX = 0;
  int caretTopY = 0;
  int caretBottomY = 0;
  bool hasAnchor = false;
  if (caretValid && videoInfoReceived_.load()) {
    stream::mapStreamCaretToClient(
        caretX, caretY, caretH, fit, streamW_.load(), streamH_.load(),
        anchorX, caretTopY, caretBottomY);
    hasAnchor = true;
  } else if (uiHasImeAnchor_) {
    const int halfLine = (18 * dpi + 48) / 96;
    anchorX = uiImeAnchorX_;
    caretTopY = uiImeAnchorY_ - halfLine;
    caretBottomY = uiImeAnchorY_ + halfLine;
    hasAnchor = true;
  }

  layout = stream::computeAndroidImePopupLayout(
      cw, ch, anchorX, caretTopY, caretBottomY, hasAnchor, fit, dpi);

  HIMC himc = ::ImmGetContext(hwnd);
  if (!himc) return layout;
  COMPOSITIONFORM cf{};
  cf.dwStyle = CFS_POINT;
  cf.ptCurrentPos = POINT{layout.pillX, layout.pillY};
  ::ImmSetCompositionWindow(himc, &cf);

  CANDIDATEFORM cand{};
  cand.dwIndex = 0;
  cand.dwStyle = CFS_EXCLUDE;
  cand.ptCurrentPos = POINT{layout.candX, layout.candY};
  cand.rcArea = RECT{layout.pillX, layout.pillY, layout.pillX + layout.estCandW, layout.candY};
  ::ImmSetCandidateWindow(himc, &cand);
  ::ImmReleaseContext(hwnd, himc);
  return layout;
}

void DirectStreamHost::onHookScanCode(uint16_t scanCode, bool extended, bool isDown) {
  if (viewOnly_.load()) {
    if (!isDown) {
      releaseHeldKeyIfPresent(scanCode, extended);
    }
    return;
  }
  enqueueKeyEvent(scanCode, isDown, extended);
}

void DirectStreamHost::sendCtrlAltDel() {
  if (viewOnly_.load()) return;
  enqueuePacket(stream::MSG_SPECIAL_ACTION, {stream::SPECIAL_CTRL_ALT_DEL});
}

void DirectStreamHost::sendWinKeyTap() {
  if (viewOnly_.load()) return;
  sendSpecialAction(stream::SPECIAL_WIN_TAP);
}

void DirectStreamHost::sendSpecialAction(uint8_t action) {
  if (viewOnly_.load()) {
    const bool allowDisplayToggle =
        action == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON ||
        action == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF ||
        action == stream::SPECIAL_ANDROID_DIM_SCREEN_ON ||
        action == stream::SPECIAL_ANDROID_DIM_SCREEN_OFF;
    if (!allowDisplayToggle) return;
  }
  enqueuePacket(stream::MSG_SPECIAL_ACTION, {action});
}

void DirectStreamHost::sendBottomNavSwipe(int phase, int downXPx, int downYPx, int curXPx, int curYPx) {
  if (viewOnly_.load() || !cfg_.isAndroidHost() || !videoInfoReceived_.load()) return;
  const auto fit = renderer_.currentFitRect();
  const uint32_t sw = streamW_.load();
  const uint32_t sh = streamH_.load();
  if (fit.w <= 0 || fit.h <= 0 || sw == 0 || sh == 0) return;
  double lx = 0.0, ly = 0.0;
  hud_fmt::computeAndroidBottomNavCanvasSwipePoint(
      phase == 0,
      static_cast<double>(downXPx),
      static_cast<double>(downYPx),
      static_cast<double>(curXPx),
      static_cast<double>(curYPx),
      fit.w,
      fit.h,
      lx,
      ly);
  uint16_t sx = 0, sy = 0;
  stream::mapClientFloatToStreamCoords(
      static_cast<double>(fit.x) + lx,
      static_cast<double>(fit.y) + ly,
      fit,
      sw,
      sh,
      sx,
      sy);
  if (phase == 0) {
    enqueuePacket(stream::MSG_MOUSE_BUTTON, stream::encodeMouseButton(1, true, sx, sy));
  } else if (phase == 1) {
    enqueueMouseMove(sx, sy);
  } else if (phase == 2 || phase == 3) {
    enqueuePacket(stream::MSG_MOUSE_BUTTON, stream::encodeMouseButton(1, false, sx, sy));
  }
}

void DirectStreamHost::setBottomReservePx(uint32_t px, bool repaint) {
  renderer_.setBottomReservePx(px, repaint);
}

void DirectStreamHost::setBottomNavBgra(const uint8_t* bgra, uint32_t w, uint32_t h, bool repaint) {
  renderer_.setBottomNavBgra(bgra, w, h, repaint);
}

stream::AspectFitRect DirectStreamHost::currentFitRect() const {
  return renderer_.currentFitRect();
}

stream::MicState DirectStreamHost::microphoneState() {
  std::lock_guard<std::mutex> lk(sendMu_);
  return mic_.state;
}

void DirectStreamHost::setMicrophoneEnabled(bool enabled) {
  if (enabled) {
    if (viewOnly_.load() || !hasVideoInfo() || stopRequested_.load() ||
        stream::micEnabled(microphoneState())) return;
    // Join a failed attempt before publishing a new request to the worker.
    if (micThread_.joinable()) micThread_.join();
  }
  std::vector<uint8_t> control;
  const uint8_t desiredCodec = ldq::mic::codecCodeFromName(cfg_.microphoneCodec);
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    if (enabled || stream::micEnabled(mic_.state)) {
      control = mic_.control(enabled, stream::MicState::Off, desiredCodec);
    }
    if (!enabled) mic_.state = stream::MicState::Off;
  }
  if (!control.empty()) enqueuePacket(stream::MSG_MIC_CONTROL, std::move(control));
  if (enabled) {
    micRawLevel_.store(0.0f, std::memory_order_relaxed);
    micThread_ = std::thread([this]() { microphoneLoop(); });
  } else {
    micRawLevel_.store(0.0f, std::memory_order_relaxed);
    micCv_.notify_one();
    if (micThread_.joinable()) micThread_.join();
  }
}

void DirectStreamHost::microphoneLoop() {
  using stream::MicState;
  // No device access before an explicit request and a matching host reply.
  uint8_t activeCodec = ldq::mic::CODEC_PCM;
  {
    std::unique_lock<std::mutex> lk(sendMu_);
    micCv_.wait_for(lk, std::chrono::milliseconds(ldq::mic::kTimeoutMs),
                    [this] { return mic_.state != MicState::Waiting; });
    mic_.expire(GetTickCount64());
    if (mic_.state != MicState::Ready) return;
    activeCodec = mic_.codec;
  }

  HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  {
    stream::MicrophoneCapture capture;
    stream::OpusMicEncoder opusEnc;
    uint8_t opusBuf[ldq::mic::kMaxOpusFrameBytes]{};
    const bool codecReady = (activeCodec != ldq::mic::CODEC_OPUS) || opusEnc.init(ldq::mic::kOpusBitrateBps);
    const bool started = SUCCEEDED(hr) && codecReady && capture.start();
    {
      std::lock_guard<std::mutex> lk(sendMu_);
      if (mic_.state == MicState::Ready) mic_.state = started ? MicState::Streaming : MicState::LocalError;
    }
    while (microphoneState() == MicState::Streaming) {
      bool ok = capture.read([&](const uint8_t* pcm) {
        micRawLevel_.store(
            stream::computeMicLevelFromPcm16(pcm, ldq::mic::kFrameBytes),
            std::memory_order_relaxed);
        if (activeCodec == ldq::mic::CODEC_OPUS) {
          const int n = opusEnc.encode(reinterpret_cast<const int16_t*>(pcm), opusBuf, sizeof(opusBuf));
          if (n <= 0) return;
          std::lock_guard<std::mutex> lk(sendMu_);
          mic_.queueFrame(opusBuf, static_cast<size_t>(n));
          sendCv_.notify_one();
        } else {
          std::lock_guard<std::mutex> lk(sendMu_);
          mic_.queueFrame(pcm, ldq::mic::kFrameBytes);
          sendCv_.notify_one();
        }
      });
      std::lock_guard<std::mutex> lk(sendMu_);
      mic_.expire(GetTickCount64());
      if (!ok && mic_.state == MicState::Streaming) mic_.state = MicState::LocalError;
    }
  }
  micRawLevel_.store(0.0f, std::memory_order_relaxed);
  if (SUCCEEDED(hr)) CoUninitialize();
  std::vector<uint8_t> stop;
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    if (mic_.state == MicState::LocalError || mic_.state == MicState::Timeout) {
      stop = mic_.control(false, mic_.state);
    }
  }
  if (!stop.empty()) enqueuePacket(stream::MSG_MIC_CONTROL, std::move(stop));
}

void DirectStreamHost::setViewOnly(bool viewOnly) {
  if (viewOnly) setMicrophoneEnabled(false);
  const bool prev = viewOnly_.exchange(viewOnly);
  if (viewOnly) {
    onFocusChanged(false);
  }
  if (prev != viewOnly && hwnd_ && ::IsWindow(hwnd_)) {
    if (viewOnly) {
      ::SetCursor(::LoadCursorW(nullptr, IDC_ARROW));
    } else {
      applyCursorIfInsideClient(false);
    }
  }
}

void DirectStreamHost::requestIdr() {
  needIdrAfterConfig_ = true;
  enqueuePacket(stream::MSG_REQUEST_IDR, {});
}

bool DirectStreamHost::syncClipboardNow() {
  return syncLocalClipboardToRemote(true);
}

std::string DirectStreamHost::currentCodecTag() const {
  return activeIsHevc_.load() ? "HEVC" : "H.264";
}

static bool openClipboardWithRetry(HWND owner, int maxAttempts, DWORD retrySleepMs, DWORD* outErr) {
  DWORD lastErr = 0;
  const int attempts = std::max(1, maxAttempts);
  for (int i = 0; i < attempts; ++i) {
    if (::OpenClipboard(owner)) {
      if (outErr) *outErr = 0;
      return true;
    }
    lastErr = ::GetLastError();
    if (i + 1 < attempts && retrySleepMs > 0) {
      ::Sleep(retrySleepMs);
    }
  }
  if (outErr) *outErr = lastErr;
  return false;
}

bool DirectStreamHost::readLocalClipboardUtf8(
    std::string& out,
    bool* outLocked,
    DWORD* outErr,
    int maxAttempts,
    DWORD retrySleepMs) {
  out.clear();
  if (outLocked) *outLocked = false;
  if (outErr) *outErr = 0;
  DWORD err = 0;
  if (!openClipboardWithRetry(hwnd_, maxAttempts, retrySleepMs, &err)) {
    if (outErr) *outErr = err;
    logViewer("[clipboard] OpenClipboard(read) failed err=%lu attempts=%d",
              static_cast<unsigned long>(err), maxAttempts);
    return false;
  }
  if (outLocked) *outLocked = true;
  HANDLE hMem = ::GetClipboardData(CF_UNICODETEXT);
  bool ok = false;
  if (hMem) {
    const auto* ws = static_cast<const wchar_t*>(::GlobalLock(hMem));
    if (ws) {
      int n = ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, nullptr, 0, nullptr, nullptr);
      if (n > 1) {
        out.resize(static_cast<size_t>(n - 1));
        ::WideCharToMultiByte(CP_UTF8, 0, ws, -1, out.data(), n, nullptr, nullptr);
      }
      ::GlobalUnlock(hMem);
      ok = true;
    }
  }
  ::CloseClipboard();
  return ok;
}

bool DirectStreamHost::writeLocalClipboardUtf8(const std::string& utf8, DWORD* outErr) {
  if (outErr) *outErr = 0;
  std::string crlf = stream::normalizeClipboardCrLf(utf8);
  int wlen = ::MultiByteToWideChar(CP_UTF8, 0, crlf.data(), static_cast<int>(crlf.size()), nullptr, 0);
  if (wlen < 0) return false;
  HGLOBAL hMem = ::GlobalAlloc(GMEM_MOVEABLE, static_cast<SIZE_T>(wlen + 1) * sizeof(wchar_t));
  if (!hMem) return false;
  auto* dst = static_cast<wchar_t*>(::GlobalLock(hMem));
  if (!dst) {
    ::GlobalFree(hMem);
    return false;
  }
  if (wlen > 0) {
    ::MultiByteToWideChar(CP_UTF8, 0, crlf.data(), static_cast<int>(crlf.size()), dst, wlen);
  }
  dst[wlen] = L'\0';
  ::GlobalUnlock(hMem);

  DWORD err = 0;
  if (!openClipboardWithRetry(hwnd_, 6, 10, &err)) {
    if (outErr) *outErr = err;
    logViewer("[clipboard] OpenClipboard(write) failed err=%lu", static_cast<unsigned long>(err));
    ::GlobalFree(hMem);
    return false;
  }
  ::EmptyClipboard();
  if (!::SetClipboardData(CF_UNICODETEXT, hMem)) {
    err = ::GetLastError();
    if (outErr) *outErr = err;
    ::CloseClipboard();
    ::GlobalFree(hMem);
    return false;
  }
  ::CloseClipboard();
  return true;
}

void DirectStreamHost::handleRemoteClipboardPacket(const uint8_t* data, size_t len) {
  std::string text(reinterpret_cast<const char*>(data), len);
  std::string key = stream::normalizeClipboardLf(text);
  if (key.empty()) return;
  std::string prevRemote;
  std::string prevLocal;
  {
    std::lock_guard<std::mutex> lk(clipMu_);
    if (key == lastRemoteClipKey_) return;
    prevRemote = lastRemoteClipKey_;
    prevLocal = lastSyncedLocalClipKey_;
    lastRemoteClipKey_ = key;
    lastSyncedLocalClipKey_ = key;
  }
  if (!writeLocalClipboardUtf8(text)) {
    std::lock_guard<std::mutex> lk(clipMu_);
    if (lastRemoteClipKey_ == key) lastRemoteClipKey_ = prevRemote;
    if (lastSyncedLocalClipKey_ == key) lastSyncedLocalClipKey_ = prevLocal;
    return;
  }
  lastLocalClipSeq_.store(::GetClipboardSequenceNumber());
}

bool DirectStreamHost::syncLocalClipboardToRemote(bool force) {
  if ((!force && !redirectClipboard_.load()) || !videoInfoReceived_.load()) return false;
  std::string text;
  bool locked = false;
  DWORD clipErr = 0;
  const bool gotText = readLocalClipboardUtf8(text, &locked, &clipErr, force ? 5 : 3, 4);
  if (!locked) {
    // Another viewer/streamer/app transiently holds the exclusive Win32 clipboard lock.
    // Retry asynchronously so multi-window WM_CLIPBOARDUPDATE broadcasts never drop a copy.
    if (!force && hwnd_ && ::IsWindow(hwnd_) && clipRetryCount_ < 12) {
      ++clipRetryCount_;
      ::SetTimer(hwnd_, kTimerClipboardRetry, 25, nullptr);
    }
    return false;
  }
  clipRetryCount_ = 0;
  if (hwnd_ && ::IsWindow(hwnd_)) {
    ::KillTimer(hwnd_, kTimerClipboardRetry);
  }
  lastLocalClipSeq_.store(::GetClipboardSequenceNumber());
  if (!gotText || text.empty()) return false;
  std::string key = stream::normalizeClipboardLf(text);
  if (key.empty()) return false;
  {
    std::lock_guard<std::mutex> lk(clipMu_);
    if (!force && (key == lastRemoteClipKey_ || key == lastSyncedLocalClipKey_)) return false;
    lastSyncedLocalClipKey_ = key;
  }
  enqueuePacket(stream::MSG_CLIPBOARD_TEXT, stream::encodeClipboardPayload(text));
  return true;
}

void DirectStreamHost::setRedirectClipboard(bool enabled) {
  const bool prev = redirectClipboard_.exchange(enabled);
  cfg_.redirectClipboard = enabled;
  if (enabled && !prev) {
    // Seed baseline on false -> true so text copied while disabled is not pushed immediately.
    std::string initClip;
    if (readLocalClipboardUtf8(initClip) && !initClip.empty()) {
      std::lock_guard<std::mutex> lk(clipMu_);
      lastSyncedLocalClipKey_ = stream::normalizeClipboardLf(initClip);
    }
  }
}

bool DirectStreamHost::handleWindowMessage(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp, LRESULT& lres, bool panelOpen) {
  const bool inputBlocked = panelOpen || viewOnly_.load();
  switch (msg) {
    case WM_CLIPBOARDUPDATE:
      syncLocalClipboardToRemote(false);
      lres = 0;
      return true;

    case WM_KEYDOWN:
    case WM_SYSKEYDOWN: {
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      if (wp == VK_PACKET) {
        lres = 0;
        return true;
      }
      if (cfg_.isAndroidHost()) {
        const bool ctrlDown = (::GetKeyState(VK_CONTROL) & 0x8000) != 0;
        const bool altDown = (::GetKeyState(VK_MENU) & 0x8000) != 0;
        if (!stream::shouldForwardAndroidLocalImeKeyDown(
                static_cast<uint32_t>(wp & 0xFFFFU), ctrlDown, altDown, uiImeComposing_)) {
          if (msg == WM_SYSKEYDOWN) {
            return false;
          }
          lres = 0;
          return true;
        }
      }
      bool ext = false;
      uint16_t scan = extractScanCode(wp, lp, ext);
      enqueueKeyEvent(scan, true, ext);
      lres = 0;
      return true;
    }

    case WM_KEYUP:
    case WM_SYSKEYUP: {
      const bool canForward = canForwardWindowKeyboard(hwnd, inputBlocked);
      if (wp == VK_PACKET) {
        if (!canForward) return false;
        lres = 0;
        return true;
      }
      bool ext = false;
      uint16_t scan = extractScanCode(wp, lp, ext);
      if (!canForward) {
        // Release cleanly if held locally while backgrounding/opening HUD, without emitting spurious ups.
        releaseHeldKeyIfPresent(scan, ext);
        return false;
      }
      if (cfg_.isAndroidHost()) {
        releaseHeldKeyIfPresent(scan, ext);
        syncControllerImeState(hwnd, canForward);
        lres = 0;
        return true;
      }
      enqueueKeyEvent(scan, false, ext);
      lres = 0;
      return true;
    }

    case WM_INPUTLANGCHANGE:
      if (cfg_.isAndroidHost()) {
        syncControllerImeState(hwnd, canForwardWindowKeyboard(hwnd, inputBlocked));
      }
      return false;

    case WM_CHAR:
    case WM_IME_CHAR: {
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      const uint16_t unit = static_cast<uint16_t>(wp & 0xFFFFU);
      if (cfg_.isAndroidHost() && (unit < 0x20U || unit == 0x7FU)) {
        uiTextInputAcc_.reset();
        lres = 0;
        return true;
      }
      std::string utf8;
      if (uiTextInputAcc_.pushUtf16Unit(unit, utf8)) {
        enqueueTextInput(utf8);
      }
      lres = 0;
      return true;
    }

    case WM_UNICHAR: {
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
#ifndef UNICODE_NOCHAR
      constexpr WPARAM kUnicodeNoChar = 0xFFFF;
#else
      constexpr WPARAM kUnicodeNoChar = UNICODE_NOCHAR;
#endif
      if (wp == kUnicodeNoChar) {
        lres = TRUE;
        return true;
      }
      if (cfg_.isAndroidHost() && !stream::shouldAcceptAndroidLocalImeTextCodePoint(static_cast<uint32_t>(wp))) {
        uiTextInputAcc_.reset();
        lres = 0;
        return true;
      }
      std::string utf8;
      if (uiTextInputAcc_.pushCodePoint(static_cast<uint32_t>(wp), utf8)) {
        enqueueTextInput(utf8);
      }
      lres = 0;
      return true;
    }

    case WM_SYSCHAR:
    case WM_SYSDEADCHAR:
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      lres = 0;
      return true;

    case WM_DEADCHAR:
      if (cfg_.isAndroidHost()) return false;
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      lres = 0;
      return true;

    case WM_IME_STARTCOMPOSITION:
      if (cfg_.isAndroidHost()) {
        if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
        uiImeComposing_ = true;
        updateImeCandidateWindowPosition(hwnd);
        lres = 0;
        return true;
      }
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      lres = 0;
      return true;

    case WM_IME_COMPOSITION:
      if (cfg_.isAndroidHost()) {
        if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
        if (lp == 0) {
          uiImeComposing_ = false;
          uiLastCompText_.clear();
          uiLastCursorPos_ = 0;
          if (callbacks_.onImeCompositionChanged) {
            callbacks_.onImeCompositionChanged(L"", 0, 0, 0);
          }
          lres = 0;
          return true;
        }
        const auto layout = updateImeCandidateWindowPosition(hwnd);
        HIMC himc = ::ImmGetContext(hwnd);
        if ((lp & GCS_RESULTSTR) != 0 && himc) {
          LONG bytes = ::ImmGetCompositionStringW(himc, GCS_RESULTSTR, nullptr, 0);
          if (bytes > 0) {
            std::wstring buf(static_cast<size_t>(bytes) / sizeof(wchar_t), L'\0');
            LONG got = ::ImmGetCompositionStringW(himc, GCS_RESULTSTR, buf.data(), bytes);
            if (got > 0) {
              std::string utf8 = stream::convertImeResultUtf16ToUtf8(
                  buf.data(), static_cast<size_t>(got) / sizeof(wchar_t));
              if (!utf8.empty()) {
                enqueueTextInput(utf8);
              }
            }
          }
        }
        if ((lp & GCS_COMPSTR) != 0 && himc) {
          LONG bytes = ::ImmGetCompositionStringW(himc, GCS_COMPSTR, nullptr, 0);
          std::wstring compStr;
          if (bytes > 0) {
            compStr.resize(static_cast<size_t>(bytes) / sizeof(wchar_t), L'\0');
            LONG got = ::ImmGetCompositionStringW(himc, GCS_COMPSTR, compStr.data(), bytes);
            if (got > 0) {
              compStr.resize(static_cast<size_t>(got) / sizeof(wchar_t));
              while (!compStr.empty() && compStr.back() == L'\0') {
                compStr.pop_back();
              }
            } else {
              compStr.clear();
            }
          }
          LONG rawCursor = ::ImmGetCompositionStringW(himc, GCS_CURSORPOS, nullptr, 0);
          int curPos = (rawCursor >= 0)
              ? std::clamp<int>(static_cast<int>(rawCursor & 0xFFFF), 0, static_cast<int>(compStr.size()))
              : static_cast<int>(compStr.size());
          uiImeComposing_ = !compStr.empty();
          uiLastCompText_ = compStr;
          uiLastCursorPos_ = curPos;
          if (callbacks_.onImeCompositionChanged) {
            callbacks_.onImeCompositionChanged(compStr, curPos, layout.pillX, layout.pillY);
          }
        } else if ((lp & GCS_RESULTSTR) != 0) {
          uiImeComposing_ = false;
          uiLastCompText_.clear();
          uiLastCursorPos_ = 0;
          if (callbacks_.onImeCompositionChanged) {
            callbacks_.onImeCompositionChanged(L"", 0, 0, 0);
          }
        }
        if (himc) {
          ::ImmReleaseContext(hwnd, himc);
        }
        lres = 0;
        return true;
      }
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      lres = 0;
      return true;

    case WM_IME_ENDCOMPOSITION:
      if (cfg_.isAndroidHost()) {
        uiImeComposing_ = false;
        uiLastCompText_.clear();
        uiLastCursorPos_ = 0;
        if (callbacks_.onImeCompositionChanged) {
          callbacks_.onImeCompositionChanged(L"", 0, 0, 0);
        }
        lres = 0;
        return true;
      }
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      lres = 0;
      return true;

    case WM_IME_NOTIFY:
      if (cfg_.isAndroidHost()) {
        syncControllerImeState(hwnd, canForwardWindowKeyboard(hwnd, inputBlocked));
        return false;
      }
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      lres = 0;
      return true;

    case WM_IME_REQUEST:
      if (cfg_.isAndroidHost()) return false;
      if (!canForwardWindowKeyboard(hwnd, inputBlocked)) return false;
      lres = 0;
      return true;

    case WM_IME_SETCONTEXT:
      if (cfg_.isAndroidHost()) {
        lres = ::DefWindowProcW(
            hwnd, msg, wp, lp & ~static_cast<LPARAM>(ISC_SHOWUICOMPOSITIONWINDOW));
        syncControllerImeState(hwnd, canForwardWindowKeyboard(hwnd, inputBlocked));
        return true;
      }
      lres = ::DefWindowProcW(
          hwnd, msg, wp, lp & ~static_cast<LPARAM>(ISC_SHOWUIALL));
      return true;

    case kMsgSyncRemoteCursor:
      if (wp != 0) {
        uiCursorCache_.clear();
        uiActiveHcursor_ = nullptr;
        uiSyncedCursorVersion_ = 0;
      }
      applyCursorIfInsideClient(inputBlocked);
      lres = 0;
      return true;

    case kMsgRemoteCaretUpdated:
      if (cfg_.isAndroidHost()) {
        bool imeShownNow = false;
        {
          std::lock_guard<std::mutex> lk(caretMu_);
          imeShownNow = remoteImeShown_;
        }
        if (imeShownNow != lastNotifiedRemoteImeShown_) {
          lastNotifiedRemoteImeShown_ = imeShownNow;
          if (callbacks_.onRemoteImeShownChanged) {
            callbacks_.onRemoteImeShownChanged(imeShownNow);
          }
        }
        if (uiImeComposing_ && !uiLastCompText_.empty() &&
            canForwardWindowKeyboard(hwnd, inputBlocked)) {
          const auto layout = updateImeCandidateWindowPosition(hwnd);
          if (callbacks_.onImeCompositionChanged) {
            callbacks_.onImeCompositionChanged(uiLastCompText_, uiLastCursorPos_, layout.pillX, layout.pillY);
          }
        }
      }
      lres = 0;
      return true;

    case kMsgSyncControllerImeState:
      if (cfg_.isAndroidHost()) {
        syncControllerImeState(hwnd, canForwardWindowKeyboard(hwnd, inputBlocked));
      }
      lres = 0;
      return true;

    case kMsgToggleControllerIme:
      if (cfg_.isAndroidHost()) {
        toggleControllerImeState(hwnd, static_cast<uint8_t>(wp & 0xFFU), inputBlocked);
      }
      lres = 0;
      return true;

    case WM_TIMER:
      if (wp == kTimerClipboardRetry) {
        ::KillTimer(hwnd, kTimerClipboardRetry);
        syncLocalClipboardToRemote(false);
        lres = 0;
        return true;
      }
      if (wp == kTimerImeToggleVerify) {
        ::KillTimer(hwnd, kTimerImeToggleVerify);
        if (pendingImeToggleVerify_) {
          const uint8_t desired = pendingImeToggleDesired_;
          pendingImeToggleVerify_ = false;
          if (cfg_.isAndroidHost() && canForwardWindowKeyboard(hwnd, inputBlocked)) {
            syncControllerImeState(hwnd, true);
            const HKL curHkl = ::GetKeyboardLayout(0);
            const uint16_t pl = PRIMARYLANGID(LOWORD(reinterpret_cast<ULONG_PTR>(curHkl)));
            if (lastSentControllerImeMode_ != desired && pl == LANG_CHINESE) {
              INPUT shift[2]{};
              shift[0].type = INPUT_KEYBOARD;
              shift[0].ki.wVk = VK_LSHIFT;
              shift[0].ki.wScan = static_cast<WORD>(::MapVirtualKeyW(VK_LSHIFT, MAPVK_VK_TO_VSC));
              shift[1] = shift[0];
              shift[1].ki.dwFlags = KEYEVENTF_KEYUP;
              ::SendInput(2, shift, sizeof(INPUT));
            }
          }
        }
        lres = 0;
        return true;
      }
      return false;

    case WM_DPICHANGED:
      uiCursorCache_.clear();
      uiActiveHcursor_ = nullptr;
      uiSyncedCursorVersion_ = 0;
      applyCursorIfInsideClient(inputBlocked);
      return false;

    case WM_SETTINGCHANGE:
      if (wp == SPI_SETCURSORS || wp == 0) {
        invalidateUiCursorCacheAndNotify();
      }
      return false;

    case WM_SETCURSOR: {
      const bool captured = mouseCaptured_ || (::GetCapture() == hwnd);
      if (shouldHandleSetCursor(LOWORD(lp), captured, panelOpen, videoInfoReceived_.load(), viewOnly_.load())) {
        if (HCURSOR hc = resolveActiveUiCursor(inputBlocked)) {
          ::SetCursor(hc);
          lres = TRUE;
          return true;
        }
        std::lock_guard<std::mutex> lk(cursorMu_);
        if (hasActiveCursorShape_ && uiNativeCursorFailed_.load()) {
          ::SetCursor(nullptr);
          lres = TRUE;
          return true;
        }
      }
      return false;
    }

    case WM_MOUSEMOVE: {
      if (inputBlocked) {
        releaseAndroidLeftDragIfActive();
        return false;
      }
      int cx = static_cast<short>(LOWORD(lp));
      int cy = static_cast<short>(HIWORD(lp));
      uint16_t sx = 0, sy = 0;
      uint32_t sw = streamW_.load();
      uint32_t sh = streamH_.load();
      auto fit = renderer_.currentFitRect();
      if (cfg_.isAndroidHost()) {
        const auto dragRes = androidLeftDragFilter_.onMouseMove(
            (wp & MK_LBUTTON) != 0, cx, cy, fit, sw, sh);
        if (dragRes.action == stream::AndroidLeftDragResult::Action::EmitBoundaryUp) {
          releaseMouseCaptureIfNoButtons(wp & ~static_cast<WPARAM>(MK_LBUTTON));
          recordLocalCursorTarget(dragRes.streamX, dragRes.streamY);
          enqueuePacket(
              stream::MSG_MOUSE_BUTTON,
              stream::encodeMouseButton(1, false, dragRes.streamX, dragRes.streamY));
          lres = 0;
          return true;
        }
        if (dragRes.action == stream::AndroidLeftDragResult::Action::DropAfterExit) {
          lres = 0;
          return true;
        }
      }
      stream::mapClientToStreamCoords(cx, cy, fit, sw, sh, sx, sy);

      bool shouldRenderLocalCursor = false;
      int hotX = 0, hotY = 0;
      bool vis = true;
      bool remoteVis = true;
      {
        std::lock_guard<std::mutex> lk(cursorMu_);
        const int64_t nowMoveMs = steadyMsNow();
        hasLocalMove_ = true;
        awaitingLocalEchoSync_ = true;
        lastLocalTargetX_ = sx;
        lastLocalTargetY_ = sy;
        lastLocalMoveMs_ = nowMoveMs;
        lastFastPosMs_ = nowMoveMs;
        cursorX_ = sx;
        cursorY_ = sy;
        hasCursorUpdate_ = true;
        remoteVis = cursorVisible_;
        if (uiNativeCursorFailed_.load()) {
          shouldRenderLocalCursor = hasActiveCursorShape_;
          hotX = activeCursor_.hotX;
          hotY = activeCursor_.hotY;
          vis = cursorVisible_;
        }
      }
      enqueueMouseMove(sx, sy);
      if (mouseCaptured_ || uiSyncedCursorBlank_ || !remoteVis) {
        if (HCURSOR hc = resolveActiveUiCursor(panelOpen)) {
          ::SetCursor(hc);
        }
      }
      if (shouldRenderLocalCursor) {
        renderer_.setCursorState(sx, sy, hotX, hotY, vis, sw, sh, captureW_.load(), captureH_.load());
        renderer_.presentCursorOrRepaint();
      }
      lres = 0;
      return true;
    }

    case WM_LBUTTONDOWN:
    case WM_LBUTTONDBLCLK:
    case WM_LBUTTONUP:
    case WM_RBUTTONDOWN:
    case WM_RBUTTONDBLCLK:
    case WM_RBUTTONUP:
    case WM_MBUTTONDOWN:
    case WM_MBUTTONDBLCLK:
    case WM_MBUTTONUP:
    case WM_XBUTTONDOWN:
    case WM_XBUTTONUP: {
      if (inputBlocked) {
        releaseAndroidLeftDragIfActive();
        return false;
      }
      bool isDown = (msg == WM_LBUTTONDOWN || msg == WM_LBUTTONDBLCLK ||
                     msg == WM_RBUTTONDOWN || msg == WM_RBUTTONDBLCLK ||
                     msg == WM_MBUTTONDOWN || msg == WM_MBUTTONDBLCLK ||
                     msg == WM_XBUTTONDOWN);
      uint8_t btn = 1;
      if (msg == WM_RBUTTONDOWN || msg == WM_RBUTTONDBLCLK || msg == WM_RBUTTONUP) btn = 2;
      else if (msg == WM_MBUTTONDOWN || msg == WM_MBUTTONDBLCLK || msg == WM_MBUTTONUP) btn = 3;
      else if (msg == WM_XBUTTONDOWN || msg == WM_XBUTTONUP) btn = (GET_XBUTTON_WPARAM(wp) == XBUTTON2) ? 5 : 4;

      int cx = static_cast<short>(LOWORD(lp));
      int cy = static_cast<short>(HIWORD(lp));
      const auto fit = renderer_.currentFitRect();
      const uint32_t sw = streamW_.load();
      const uint32_t sh = streamH_.load();
      uint16_t sx = 0, sy = 0;
      stream::mapClientToStreamCoords(cx, cy, fit, sw, sh, sx, sy);

      if (cfg_.isAndroidHost() && btn == 1) {
        if (isDown) {
          androidLeftDragFilter_.onLeftButtonDown(cx, cy, fit, sx, sy);
        } else {
          const auto upRes = androidLeftDragFilter_.onLeftButtonUp();
          if (upRes.action == stream::AndroidLeftDragResult::Action::DropAfterExit) {
            releaseMouseCaptureIfNoButtons(wp);
            lres = 0;
            return true;
          }
        }
      }

      if (isDown) {
        ::SetFocus(hwnd);
        if (!mouseCaptured_) {
          ::SetCapture(hwnd);
          mouseCaptured_ = true;
        }
      } else {
        releaseMouseCaptureIfNoButtons(wp);
      }

      if (isDown && (msg == WM_LBUTTONDOWN || msg == WM_LBUTTONDBLCLK)) {
        uiHasImeAnchor_ = true;
        uiImeAnchorX_ = cx;
        uiImeAnchorY_ = cy;
      }
      recordLocalCursorTarget(sx, sy);
      enqueuePacket(stream::MSG_MOUSE_BUTTON, stream::encodeMouseButton(btn, isDown, sx, sy));
      if (msg == WM_XBUTTONDOWN || msg == WM_XBUTTONUP) {
        lres = TRUE;
      } else {
        lres = 0;
      }
      return true;
    }

    case WM_CANCELMODE:
      onFocusChanged(false);
      return false;

    case WM_CAPTURECHANGED:
      if (cfg_.isAndroidHost() && androidLeftDragFilter_.isActive()) {
        releaseAndroidLeftDragIfActive();
      }
      mouseCaptured_ = false;
      return false;

    case WM_MOUSEWHEEL: {
      if (inputBlocked) return false;
      int16_t dy = static_cast<int16_t>(GET_WHEEL_DELTA_WPARAM(wp));
      if (dy != 0) {
        enqueuePacket(stream::MSG_MOUSE_SCROLL, stream::encodeMouseScroll(0, dy));
      }
      lres = 0;
      return true;
    }

    case WM_MOUSEHWHEEL: {
      if (inputBlocked) return false;
      int16_t dx = static_cast<int16_t>(GET_WHEEL_DELTA_WPARAM(wp));
      if (dx != 0) {
        enqueuePacket(stream::MSG_MOUSE_SCROLL, stream::encodeMouseScroll(dx, 0));
      }
      lres = 0;
      return true;
    }

    default:
      return false;
  }
}

}  // namespace ldq_viewer
