#include "direct_stream_client.hpp"

#include <arpa/inet.h>
#include <netdb.h>
#include <netinet/tcp.h>
#include <poll.h>
#include <sys/eventfd.h>
#include <sys/ioctl.h>
#include <sys/socket.h>
#include <unistd.h>

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cstring>

namespace ldq_viewer {

namespace {

int64_t nowMonotonicMs() {
  using namespace std::chrono;
  return duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count();
}

int64_t nowMonotonicUs() {
  using namespace std::chrono;
  return duration_cast<microseconds>(steady_clock::now().time_since_epoch()).count();
}

int connectTcpHostPort(const std::string& host, int port, int timeoutMs) {
  if (host.empty() || port <= 0 || port > 65535) return -1;
  addrinfo hints{};
  hints.ai_family = AF_UNSPEC;
  hints.ai_socktype = SOCK_STREAM;
  hints.ai_protocol = IPPROTO_TCP;
  char portBuf[16]{};
  std::snprintf(portBuf, sizeof(portBuf), "%d", port);

  addrinfo* res = nullptr;
  if (::getaddrinfo(host.c_str(), portBuf, &hints, &res) != 0 || !res) {
    return -1;
  }

  int sock = -1;
  for (addrinfo* p = res; p != nullptr; p = p->ai_next) {
    int s = ::socket(p->ai_family, p->ai_socktype | SOCK_NONBLOCK | SOCK_CLOEXEC, p->ai_protocol);
    if (s < 0) continue;
    int rc = ::connect(s, p->ai_addr, p->ai_addrlen);
    if (rc == 0) {
      sock = s;
      break;
    }
    if (errno == EINPROGRESS) {
      struct pollfd pfd{};
      pfd.fd = s;
      pfd.events = POLLOUT;
      int pr = ::poll(&pfd, 1, timeoutMs);
      if (pr > 0) {
        int soErr = 0;
        socklen_t len = sizeof(soErr);
        if (::getsockopt(s, SOL_SOCKET, SO_ERROR, &soErr, &len) == 0 && soErr == 0) {
          sock = s;
          break;
        }
      }
    }
    ::close(s);
  }
  ::freeaddrinfo(res);

  if (sock >= 0) {
    // Switch back to blocking mode for clean framed reads; poll() guards readiness.
    int flags = 0;
    ::ioctl(sock, FIONBIO, &flags);
    int one = 1;
    ::setsockopt(sock, IPPROTO_TCP, TCP_NODELAY, &one, sizeof(one));
    int rcvBuf = 2 * 1024 * 1024;
    ::setsockopt(sock, SOL_SOCKET, SO_RCVBUF, &rcvBuf, sizeof(rcvBuf));
  }
  return sock;
}

}  // namespace

DirectStreamClient::DirectStreamClient() {
  wakeFd_ = ::eventfd(0, EFD_NONBLOCK | EFD_CLOEXEC);
}

DirectStreamClient::~DirectStreamClient() {
  stop();
  if (wakeFd_ >= 0) {
    ::close(wakeFd_);
    wakeFd_ = -1;
  }
}

void DirectStreamClient::setCallbacks(StreamClientCallbacks cb) {
  cb_ = std::move(cb);
}

void DirectStreamClient::wakeIoLoop() {
  if (wakeFd_ >= 0) {
    uint64_t one = 1;
    if (::write(wakeFd_, &one, sizeof(one)) < 0) {}
  }
}

bool DirectStreamClient::start(const ViewerConfig& cfg, uint32_t initialW, uint32_t initialH) {
  stop();
  stop_.store(false);
  connected_.store(false);
  hasVideoInfo_.store(false);
  lastIdrReqMs_.store(0);
  {
    std::lock_guard<std::mutex> lk(moveMu_);
    moveState_.reset();
  }
  audioPlayer_.setVolume(cfg.audioVolume);
  audioPlayer_.setEnabled(cfg.redirectAudio);
  ioThread_ = std::thread([this, cfg, initialW, initialH]() {
    ioLoop(cfg, initialW, initialH);
  });
  return true;
}

void DirectStreamClient::stop() {
  stop_.store(true);
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    if (sock_ >= 0) {
      ::shutdown(sock_, SHUT_RDWR);
    }
  }
  wakeIoLoop();
  if (ioThread_.joinable()) {
    ioThread_.join();
  }
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    if (sock_ >= 0) {
      ::close(sock_);
      sock_ = -1;
    }
  }
  connected_.store(false);
  hasVideoInfo_.store(false);
  audioPlayer_.stop();
  std::lock_guard<std::mutex> lk(micMu_);
  pendingMicFrames_.clear();
}

bool DirectStreamClient::copyLatestFrame(DecodedVideoFrame& dst, uint64_t& lastCopiedSerial) {
  std::lock_guard<std::mutex> lk(frameMu_);
  if (frameSerial_ == 0 || frameSerial_ == lastCopiedSerial || latestFrame_.bgr0.empty()) {
    return false;
  }
  std::swap(dst.bgr0, latestFrame_.bgr0);
  dst.width = latestFrame_.width;
  dst.height = latestFrame_.height;
  dst.stride = latestFrame_.stride;
  dst.ptsUs = latestFrame_.ptsUs;
  lastCopiedSerial = frameSerial_;
  return true;
}

bool DirectStreamClient::sendPacketLocked(uint8_t type, const uint8_t* payload, size_t len) {
  if (sock_ < 0 || stop_.load()) return false;
  return stream::sendFramedPacket(sock_, type, payload, len);
}

bool DirectStreamClient::sendPacket(uint8_t type, const uint8_t* payload, size_t len) {
  std::lock_guard<std::mutex> lk(sendMu_);
  return sendPacketLocked(type, payload, len);
}

void DirectStreamClient::requestIdrThrottled(int64_t minIntervalMs) {
  int64_t now = nowMonotonicMs();
  int64_t prev = lastIdrReqMs_.load();
  if (now - prev < minIntervalMs) return;
  if (lastIdrReqMs_.compare_exchange_strong(prev, now)) {
    sendRequestIdr();
  }
}

void DirectStreamClient::sendVideoConfig(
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
    int androidResMode,
    int linuxScaleMode) {
  auto body = stream::encodeVideoConfig(
      width, height, fps, stream::effectiveBitrateMbps(bitrateMbps),
      preferHevc, useVirtualDisplay, privacyScreen, true /* enableCursorCache */,
      redirectAudio, lockOnDisconnect, scalePercent, blockHostInput, androidResMode, linuxScaleMode);
  sendPacket(stream::MSG_SET_VIDEO_CONFIG, body.data(), body.size());
}

void DirectStreamClient::sendMicrophoneControl(uint32_t request, bool enable, uint8_t codec) {
  {
    std::lock_guard<std::mutex> lk(micMu_);
    pendingMicFrames_.clear();
  }
  uint8_t body[6]{};
  stream::writeU32BE(body, request);
  body[4] = enable ? 1 : 0;
  size_t len = 5;
  if (enable && codec == stream::MIC_CODEC_OPUS) {
    body[5] = stream::MIC_CODEC_OPUS;
    len = 6;
  }
  sendPacket(stream::MSG_MIC_CONTROL, body, len);
}

void DirectStreamClient::queueMicrophoneFrame(uint32_t request, const uint8_t* pcm, size_t size) {
  constexpr size_t kMaxPendingMicFrames = 4;  // 80 ms cap to avoid overwriting bursts or stalling input
  std::vector<uint8_t> pkt(4 + size);
  stream::writeU32BE(pkt.data(), request);
  std::memcpy(pkt.data() + 4, pcm, size);
  {
    std::lock_guard<std::mutex> lk(micMu_);
    while (pendingMicFrames_.size() >= kMaxPendingMicFrames) {
      pendingMicFrames_.pop_front();
    }
    pendingMicFrames_.push_back(std::move(pkt));
  }
  wakeIoLoop();
}

void DirectStreamClient::sendRequestIdr() {
  sendPacket(stream::MSG_REQUEST_IDR, nullptr, 0);
}

void DirectStreamClient::sendKeyEvent(uint16_t scancode, bool isDown, bool extended, bool hasNumLock, bool numLockOn) {
  flushMouseMove();
  auto body = stream::encodeKeyEvent(scancode, isDown, extended, hasNumLock, numLockOn);
  sendPacket(stream::MSG_KEY_EVENT, body.data(), body.size());
}

void DirectStreamClient::queueMouseMove(uint16_t x, uint16_t y) {
  uint16_t sendX = 0, sendY = 0;
  bool sendNow = false;
  {
    std::lock_guard<std::mutex> lk(moveMu_);
    moveState_.setPending(x, y);
    int64_t waitUs = 0;
    sendNow = moveState_.pollReadyToSend(nowMonotonicUs(), rttMs_.load(), sendX, sendY, waitUs);
  }
  if (sendNow) {
    auto body = stream::encodeMouseMove(sendX, sendY);
    sendPacket(stream::MSG_MOUSE_MOVE, body.data(), body.size());
  } else {
    wakeIoLoop();
  }
}

void DirectStreamClient::flushMouseMove() {
  uint16_t x = 0, y = 0;
  bool has = false;
  {
    std::lock_guard<std::mutex> lk(moveMu_);
    has = moveState_.takePending(x, y);
    if (has) moveState_.noteMoveSent(nowMonotonicUs());
  }
  if (has) {
    auto body = stream::encodeMouseMove(x, y);
    sendPacket(stream::MSG_MOUSE_MOVE, body.data(), body.size());
  }
}

void DirectStreamClient::sendMouseButton(uint8_t button, bool isDown, uint16_t x, uint16_t y) {
  {
    std::lock_guard<std::mutex> lk(moveMu_);
    moveState_.clearPending();
    moveState_.noteMoveSent(nowMonotonicUs());
  }
  auto body = stream::encodeMouseButton(button, isDown, x, y);
  sendPacket(stream::MSG_MOUSE_BUTTON, body.data(), body.size());
}

void DirectStreamClient::sendMouseScroll(int16_t dx, int16_t dy) {
  flushMouseMove();
  auto body = stream::encodeMouseScroll(dx, dy);
  sendPacket(stream::MSG_MOUSE_SCROLL, body.data(), body.size());
}

void DirectStreamClient::sendSpecialAction(uint8_t action) {
  sendPacket(stream::MSG_SPECIAL_ACTION, &action, 1);
}

void DirectStreamClient::sendClipboardText(const std::string& utf8) {
  auto body = stream::encodeClipboardPayload(utf8);
  sendPacket(stream::MSG_CLIPBOARD_TEXT, body.data(), body.size());
}

void DirectStreamClient::sendUnlockSession(const std::string& passwordUtf8) {
  auto body = stream::encodeUnlockPayload(passwordUtf8);
  if (!body.empty()) {
    sendPacket(stream::MSG_UNLOCK_SESSION, body.data(), body.size());
  }
}

void DirectStreamClient::sendTextInput(const std::string& utf8) {
  auto body = stream::encodeTextInput(utf8);
  if (!body.empty()) {
    sendPacket(stream::MSG_TEXT_INPUT, body.data(), body.size());
  }
}

void DirectStreamClient::sendSelectDisplay(
    const std::string& displayId, int width, int height, int scalePercent, bool followWindow) {
  auto body = stream::encodeSelectDisplay(displayId, width, height, scalePercent, followWindow);
  sendPacket(stream::MSG_SELECT_DISPLAY, body.data(), body.size());
}

void DirectStreamClient::sendSetVideoEncoder(const std::string& encoderPref) {
  auto body = stream::encodeSetVideoEncoder(encoderPref);
  sendPacket(stream::MSG_SET_VIDEO_ENCODER, body.data(), body.size());
}

void DirectStreamClient::sendImeState(uint8_t mode, bool capsLock, bool conversionOpen, const std::string& label) {
  auto body = stream::encodeImeState(mode, capsLock, conversionOpen, label);
  sendPacket(stream::MSG_IME_STATE, body.data(), body.size());
}

void DirectStreamClient::ioLoop(ViewerConfig cfg, uint32_t initialW, uint32_t initialH) {
  int s = connectTcpHostPort(cfg.host, cfg.port, 8000);
  if (s < 0) {
    if (!stop_.load() && cb_.onDisconnected) {
      cb_.onDisconnected("无法连接到串流端口");
    }
    return;
  }

  {
    std::lock_guard<std::mutex> lk(sendMu_);
    if (stop_.load()) {
      ::close(s);
      return;
    }
    sock_ = s;
  }
  connected_.store(true);

  // 1. Optional direct-TCP auth
  if (!cfg.authToken.empty()) {
    sendPacket(stream::MSG_AUTH, reinterpret_cast<const uint8_t*>(cfg.authToken.data()), cfg.authToken.size());
  }

  // 2. MSG_HELLO
  const int androidResCode = cfg.isAndroidHost()
                                 ? stream::wireCodeForAndroidResolutionMode(cfg.androidResolutionMode)
                                 : stream::ANDROID_RES_MODE_NONE;
  const int linuxScaleCode = cfg.isLinuxHost()
                                 ? stream::wireCodeForLinuxScaleMode(cfg.linuxScaleMode)
                                 : stream::LINUX_SCALE_MODE_NONE;
  uint32_t helloW = initialW;
  uint32_t helloH = initialH;
  if (cfg.isAndroidHost()) {
    const std::string normMode = stream::normalizeAndroidResolutionMode(cfg.androidResolutionMode);
    if (normMode != "auto") {
      auto dims = stream::computeAndroidTierDimensions(cfg.hostScreenWidth, cfg.hostScreenHeight, normMode);
      helloW = static_cast<uint32_t>(dims.first);
      helloH = static_cast<uint32_t>(dims.second);
    }
  }
  auto helloBody = stream::encodeVideoConfig(
      helloW, helloH, cfg.streamFps, stream::effectiveBitrateMbps(cfg.targetBitrateMbps),
      cfg.preferHevc, cfg.useVirtualDisplay, cfg.privacyScreen, true /* cursorCache */,
      cfg.redirectAudio, cfg.lockOnDisconnect, cfg.scalePercent, cfg.blockHostInput, androidResCode, linuxScaleCode);
  if (!sendPacket(stream::MSG_HELLO, helloBody.data(), helloBody.size())) {
    if (!stop_.load() && cb_.onDisconnected) cb_.onDisconnected("发送握手消息失败");
    return;
  }

  // 3. Selected display (non-Android)
  if (!cfg.isAndroidHost() && !cfg.selectedDisplayId.empty()) {
    auto ov = cfg.overrideForDisplay(cfg.selectedDisplayId);
    if (ov.followWindow) {
      sendSelectDisplay(cfg.selectedDisplayId, static_cast<int>(initialW), static_cast<int>(initialH), ov.scalePercent, true);
    } else {
      sendSelectDisplay(cfg.selectedDisplayId, ov.width, ov.height, ov.scalePercent, false);
    }
  }

  // 4. Preferred video encoder (Windows / Linux host)
  if (cfg.supportsHostVideoEncoderSelection() && !cfg.videoEncoder.empty()) {
    sendSetVideoEncoder(cfg.videoEncoder);
  }

  // 5. Auto-unlock session
  if (!cfg.isAndroidHost() && cfg.autoUnlockWindows && !cfg.unlockPassword.empty()) {
    sendUnlockSession(cfg.unlockPassword);
  }

  VideoDecoder decoder;
  DecodedVideoFrame scratchFrame;
  bool awaitingIdr = true;
  bool hasFedSeq = false;
  uint32_t lastFedSeq = 0;
  int consecutiveHevcFail = 0;
  bool hevcFallbackSent = false;
  int64_t handshakeDeadlineMs = nowMonotonicMs() + 15000;

  int64_t statsWindowStartMs = nowMonotonicMs();
  uint64_t statsFrames = 0;
  uint64_t statsRxBytes = 0;
  std::string activeCodecTag = cfg.preferHevc ? "HEVC" : "H.264";

  std::vector<uint8_t> body;
  std::string disconnectReason;

  while (!stop_.load()) {
    // Check coalesced mouse move timer
    int pollTimeoutMs = 200;
    {
      uint16_t mx = 0, my = 0;
      int64_t waitUs = 0;
      bool ready = false;
      {
        std::lock_guard<std::mutex> lk(moveMu_);
        ready = moveState_.pollReadyToSend(nowMonotonicUs(), rttMs_.load(), mx, my, waitUs);
      }
      if (ready) {
        auto mb = stream::encodeMouseMove(mx, my);
        sendPacket(stream::MSG_MOUSE_MOVE, mb.data(), mb.size());
      } else if (waitUs > 0) {
        pollTimeoutMs = std::clamp<int>(static_cast<int>((waitUs + 999) / 1000), 1, 200);
      }
    }

    // Drain queued voice frames (bounded to 4 frames) without starving poll/input.
    std::vector<uint8_t> micFrame;
    bool moreMicFrames = false;
    {
      std::lock_guard<std::mutex> lk(micMu_);
      if (!pendingMicFrames_.empty()) {
        micFrame = std::move(pendingMicFrames_.front());
        pendingMicFrames_.pop_front();
        moreMicFrames = !pendingMicFrames_.empty();
      }
    }
    if (!micFrame.empty()) sendPacket(stream::MSG_MIC_FRAME, micFrame.data(), micFrame.size());
    if (moreMicFrames) pollTimeoutMs = 0;

    struct pollfd pfds[2]{};
    pfds[0].fd = s;
    pfds[0].events = POLLIN;
    pfds[1].fd = wakeFd_;
    pfds[1].events = POLLIN;
    int nfds = (wakeFd_ >= 0) ? 2 : 1;

    int pr = ::poll(pfds, nfds, pollTimeoutMs);
    if (pr < 0) {
      if (errno == EINTR) continue;
      disconnectReason = "网络连接异常";
      break;
    }

    if (nfds == 2 && (pfds[1].revents & POLLIN)) {
      uint64_t drain = 0;
      if (::read(wakeFd_, &drain, sizeof(drain)) < 0) {}
    }

    // Periodic stats & handshake timeout check
    const int64_t nowMs = nowMonotonicMs();
    if (!hasVideoInfo_.load() && nowMs > handshakeDeadlineMs) {
      disconnectReason = "等待首帧超时";
      break;
    }
    if (nowMs - statsWindowStartMs >= 1000) {
      double dtSec = static_cast<double>(nowMs - statsWindowStartMs) / 1000.0;
      double fps = dtSec > 0.0 ? (static_cast<double>(statsFrames) / dtSec) : 0.0;
      double rxMbps = dtSec > 0.0 ? (static_cast<double>(statsRxBytes) * 8.0 / (dtSec * 1000000.0)) : 0.0;
      statsFrames = 0;
      statsRxBytes = 0;
      statsWindowStartMs = nowMs;
      if (cb_.onStreamStats) {
        cb_.onStreamStats(fps, rxMbps, activeCodecTag);
      }
    }

    if (!(pfds[0].revents & (POLLIN | POLLHUP | POLLERR))) {
      continue;
    }

    uint8_t msgType = 0;
    if (!stream::recvFramedPacket(s, msgType, body)) {
      disconnectReason = "串流连接已断开";
      break;
    }
    statsRxBytes += 5 + body.size();

    switch (msgType) {
      case stream::MSG_MIC_STATUS:
        if (body.size() == 5 && cb_.onMicrophoneStatus) {
          cb_.onMicrophoneStatus(stream::readU32BE(body.data()), body[4]);
        }
        break;
      case stream::MSG_VIDEO_INFO: {
        stream::VideoInfo info{};
        if (stream::parseVideoInfo(body.data(), body.size(), info)) {
          hasVideoInfo_.store(true);
          activeCodecTag = info.isHevc ? "HEVC" : "H.264";
          awaitingIdr = true;
          hasFedSeq = false;
          consecutiveHevcFail = 0;
          if (!decoder.init(info.isHevc)) {
            if (info.isHevc && !hevcFallbackSent) {
              hevcFallbackSent = true;
              if (cb_.onHevcFallbackToH264) cb_.onHevcFallbackToH264();
            }
          }
          if (cb_.onVideoInfo) cb_.onVideoInfo(info);
        }
        break;
      }

      case stream::MSG_VIDEO_FRAME: {
        stream::VideoFrameView vf{};
        if (!stream::parseVideoFrame(body.data(), body.size(), vf)) break;

        if (awaitingIdr) {
          if (!vf.isIdr) {
            requestIdrThrottled(400);
            break;
          }
          awaitingIdr = false;
        } else if (hasFedSeq && vf.seq != static_cast<uint32_t>(lastFedSeq + 1)) {
          if (!vf.isIdr) {
            awaitingIdr = true;
            requestIdrThrottled(350);
            break;
          }
        }
        hasFedSeq = true;
        lastFedSeq = vf.seq;

        bool hadErr = false;
        bool gotFrame = decoder.decode(vf.bitstream, vf.bitstreamLen, vf.ptsUs, vf.isHevc, scratchFrame, hadErr);
        if (hadErr) {
          decoder.reset();
          awaitingIdr = true;
          requestIdrThrottled(350);
          if (vf.isHevc) {
            if (++consecutiveHevcFail >= 3 && !hevcFallbackSent) {
              hevcFallbackSent = true;
              if (cb_.onHevcFallbackToH264) cb_.onHevcFallbackToH264();
            }
          }
          break;
        }
        consecutiveHevcFail = 0;
        if (gotFrame) {
          ++statsFrames;
          if (!minimized_.load()) {
            {
              std::lock_guard<std::mutex> lk(frameMu_);
              std::swap(latestFrame_.bgr0, scratchFrame.bgr0);
              latestFrame_.width = scratchFrame.width;
              latestFrame_.height = scratchFrame.height;
              latestFrame_.stride = scratchFrame.stride;
              latestFrame_.ptsUs = scratchFrame.ptsUs;
              ++frameSerial_;
            }
            if (cb_.onFrameReady) cb_.onFrameReady();
          }
        }
        break;
      }

      case stream::MSG_CURSOR_STATE: {
        stream::CursorPacket cp{};
        if (stream::parseCursorState(body.data(), body.size(), cp) && cb_.onCursorState) {
          std::vector<uint8_t> rgbaCopy;
          if (cp.hasShape && cp.rgba && cp.rgbaLen > 0) {
            rgbaCopy.assign(cp.rgba, cp.rgba + cp.rgbaLen);
          }
          cp.rgba = nullptr;
          cb_.onCursorState(cp, std::move(rgbaCopy));
        }
        break;
      }

      case stream::MSG_CURSOR_METRICS: {
        stream::CursorMetricsPacket cm{};
        if (stream::parseCursorMetrics(body.data(), body.size(), cm) && cb_.onCursorMetrics) {
          cb_.onCursorMetrics(cm);
        }
        break;
      }

      case stream::MSG_AUDIO_INFO: {
        stream::AudioInfo ai{};
        if (stream::parseAudioInfo(body.data(), body.size(), ai)) {
          audioPlayer_.configure(ai);
        }
        break;
      }

      case stream::MSG_AUDIO_FRAME: {
        stream::AudioFramePacket af{};
        if (stream::parseAudioFrame(body.data(), body.size(), af)) {
          audioPlayer_.enqueue(std::move(af));
        }
        break;
      }

      case stream::MSG_CLIPBOARD_TEXT: {
        if (cb_.onClipboardText) {
          size_t n = std::min(body.size(), stream::kMaxClipboardUtf8Bytes);
          cb_.onClipboardText(std::string(reinterpret_cast<const char*>(body.data()), n));
        }
        break;
      }

      case stream::MSG_CARET_POS: {
        stream::CaretPosPacket caret{};
        if (stream::parseCaretPos(body.data(), body.size(), caret) && cb_.onCaretPos) {
          cb_.onCaretPos(caret);
        }
        break;
      }

      case stream::MSG_DISPLAY_LIST: {
        stream::HostDisplayList dl{};
        if (stream::parseDisplayList(body.data(), body.size(), dl) && cb_.onDisplayList) {
          cb_.onDisplayList(dl);
        }
        break;
      }

      case stream::MSG_ENCODER_LIST: {
        stream::HostEncoderList el{};
        if (stream::parseEncoderList(body.data(), body.size(), el) && cb_.onEncoderList) {
          cb_.onEncoderList(el);
        }
        break;
      }

      case stream::MSG_TUNNEL_METRICS: {
        stream::TunnelMetrics tm{};
        if (stream::parseTunnelMetrics(body.data(), body.size(), tm) && cb_.onTunnelMetrics) {
          cb_.onTunnelMetrics(tm);
        }
        break;
      }

      case stream::MSG_HOST_AWAITING_CONSENT: {
        stream::HostAwaitingConsentInfo ci{};
        if (stream::parseHostAwaitingConsent(body.data(), body.size(), ci)) {
          handshakeDeadlineMs = nowMonotonicMs() + static_cast<int64_t>(ci.timeoutSec) * 1000LL + 5000LL;
          if (cb_.onAwaitingConsent) cb_.onAwaitingConsent(ci);
        }
        break;
      }

      case stream::MSG_HOST_UPDATING: {
        if (cb_.onHostUpdating) cb_.onHostUpdating();
        break;
      }

      case stream::MSG_SESSION_ENDED: {
        stream::SessionEndedInfo sei{};
        if (stream::parseSessionEnded(body.data(), body.size(), sei) && cb_.onSessionEnded) {
          cb_.onSessionEnded(sei);
        }
        break;
      }

      case stream::MSG_IME_TOGGLE: {
        uint8_t req = body.empty() ? 0 : body[0];
        if (cb_.onImeToggle) cb_.onImeToggle(req);
        break;
      }

      case stream::MSG_STREAM_STATS:
      case stream::MSG_EXTEND_CONTROL:
      default:
        break;
    }
  }

  decoder.close();
  connected_.store(false);
  {
    std::lock_guard<std::mutex> lk(sendMu_);
    if (sock_ == s) {
      ::close(sock_);
      sock_ = -1;
    }
  }
  if (!stop_.load() && cb_.onDisconnected) {
    cb_.onDisconnected(disconnectReason);
  }
}

}  // namespace ldq_viewer
