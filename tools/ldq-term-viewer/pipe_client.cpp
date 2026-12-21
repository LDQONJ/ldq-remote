#include "pipe_client.hpp"

#include <cstring>

namespace ldq::termui {

PipeClient::~PipeClient() {
  close();
}

bool PipeClient::connect(const std::wstring& pipeName, HWND notifyHwnd, uint32_t timeoutMs) {
  close();
  notifyHwnd_ = notifyHwnd;

  DWORD deadline = GetTickCount() + timeoutMs;
  HANDLE h = INVALID_HANDLE_VALUE;
  for (;;) {
    h = CreateFileW(
        pipeName.c_str(),
        GENERIC_READ | GENERIC_WRITE,
        0,
        nullptr,
        OPEN_EXISTING,
        FILE_FLAG_OVERLAPPED,
        nullptr);
    if (h != INVALID_HANDLE_VALUE) break;
    DWORD err = GetLastError();
    if (GetTickCount() >= deadline) return false;
    if (err == ERROR_PIPE_BUSY) {
      WaitNamedPipeW(pipeName.c_str(), 100);
    } else {
      Sleep(25);
    }
  }

  rEvent_ = CreateEventW(nullptr, TRUE, FALSE, nullptr);
  wEvent_ = CreateEventW(nullptr, TRUE, FALSE, nullptr);
  if (!rEvent_ || !wEvent_) {
    CloseHandle(h);
    if (rEvent_) { CloseHandle(rEvent_); rEvent_ = nullptr; }
    if (wEvent_) { CloseHandle(wEvent_); wEvent_ = nullptr; }
    return false;
  }

  pipe_ = h;
  {
    std::lock_guard<std::mutex> ql(qMu_);
    queue_.clear();
    wakeupPosted_ = false;
  }
  lastErr_.store(0);
  failReason_.clear();
  closed_.store(false);
  reader_ = std::thread(&PipeClient::readLoop, this);
  return true;
}

void PipeClient::close() {
  bool wasClosed = closed_.exchange(true);
  if (!wasClosed && pipe_ != INVALID_HANDLE_VALUE) {
    CancelIoEx(pipe_, nullptr);
  }
  if (reader_.joinable()) {
    reader_.join();
  }
  if (pipe_ != INVALID_HANDLE_VALUE) {
    CloseHandle(pipe_);
    pipe_ = INVALID_HANDLE_VALUE;
  }
  if (rEvent_) { CloseHandle(rEvent_); rEvent_ = nullptr; }
  if (wEvent_) { CloseHandle(wEvent_); wEvent_ = nullptr; }
  {
    std::lock_guard<std::mutex> ql(qMu_);
    queue_.clear();
    wakeupPosted_ = false;
  }
}

std::vector<PipeFrame> PipeClient::takePendingFrames() {
  std::vector<PipeFrame> out;
  std::lock_guard<std::mutex> ql(qMu_);
  out.reserve(queue_.size());
  while (!queue_.empty()) {
    out.push_back(std::move(queue_.front()));
    queue_.pop_front();
  }
  wakeupPosted_ = false;
  return out;
}

bool PipeClient::readExact(uint8_t* dst, uint32_t len) {
  uint32_t got = 0;
  while (got < len) {
    if (closed_.load()) return false;
    ResetEvent(rEvent_);
    OVERLAPPED ov{};
    ov.hEvent = rEvent_;
    DWORD n = 0;
    BOOL ok = ReadFile(pipe_, dst + got, len - got, &n, &ov);
    if (!ok) {
      DWORD e = GetLastError();
      if (e == ERROR_IO_PENDING) {
        ok = GetOverlappedResult(pipe_, &ov, &n, TRUE);
        if (!ok) e = GetLastError();
      }
      if (!ok) {
        lastErr_.store(e);
        return false;
      }
    }
    if (n == 0) {
      lastErr_.store(ERROR_BROKEN_PIPE);
      return false;
    }
    got += n;
  }
  return true;
}

bool PipeClient::writeAll(const uint8_t* src, uint32_t len) {
  uint32_t sent = 0;
  while (sent < len) {
    if (closed_.load()) return false;
    ResetEvent(wEvent_);
    OVERLAPPED ov{};
    ov.hEvent = wEvent_;
    DWORD n = 0;
    BOOL ok = WriteFile(pipe_, src + sent, len - sent, &n, &ov);
    if (!ok) {
      DWORD e = GetLastError();
      if (e == ERROR_IO_PENDING) {
        ok = GetOverlappedResult(pipe_, &ov, &n, TRUE);
        if (!ok) e = GetLastError();
      }
      if (!ok) {
        lastErr_.store(e);
        return false;
      }
    }
    if (n == 0) {
      lastErr_.store(ERROR_BROKEN_PIPE);
      return false;
    }
    sent += n;
  }
  return true;
}

bool PipeClient::sendFrame(uint8_t type, const void* data, uint32_t len) {
  if (closed_.load() || pipe_ == INVALID_HANDLE_VALUE || len > kMaxFramePayload) return false;
  std::lock_guard<std::mutex> lock(wMu_);
  uint8_t hdr[5];
  hdr[0] = type;
  hdr[1] = static_cast<uint8_t>(len & 0xFFu);
  hdr[2] = static_cast<uint8_t>((len >> 8) & 0xFFu);
  hdr[3] = static_cast<uint8_t>((len >> 16) & 0xFFu);
  hdr[4] = static_cast<uint8_t>((len >> 24) & 0xFFu);
  if (!writeAll(hdr, 5)) return false;
  if (len > 0 && data) {
    return writeAll(static_cast<const uint8_t*>(data), len);
  }
  return true;
}

bool PipeClient::sendJson(uint8_t type, const std::string& jsonText) {
  return sendFrame(type, jsonText.data(), static_cast<uint32_t>(jsonText.size()));
}

bool PipeClient::sendTabInput(uint32_t localId, const void* bytes, size_t len) {
  if (!bytes || len == 0) return true;
  std::vector<uint8_t> pkt(4 + len);
  std::memcpy(pkt.data(), &localId, 4);
  std::memcpy(pkt.data() + 4, bytes, len);
  return sendFrame(kMsgTabInput, pkt.data(), static_cast<uint32_t>(pkt.size()));
}

bool PipeClient::sendTabResize(uint32_t localId, uint16_t cols, uint16_t rows) {
  uint8_t pkt[8];
  std::memcpy(pkt, &localId, 4);
  std::memcpy(pkt + 4, &cols, 2);
  std::memcpy(pkt + 6, &rows, 2);
  return sendFrame(kMsgTabResize, pkt, sizeof(pkt));
}

bool PipeClient::sendTabDetach(uint32_t localId) {
  uint8_t pkt[4];
  std::memcpy(pkt, &localId, 4);
  return sendFrame(kMsgTabDetach, pkt, sizeof(pkt));
}

void PipeClient::readLoop() {
  for (;;) {
    uint8_t hdr[5];
    if (!readExact(hdr, 5)) {
      failReason_ = "read_hdr";
      break;
    }
    uint8_t type = hdr[0];
    uint32_t len = static_cast<uint32_t>(hdr[1]) |
                   (static_cast<uint32_t>(hdr[2]) << 8) |
                   (static_cast<uint32_t>(hdr[3]) << 16) |
                   (static_cast<uint32_t>(hdr[4]) << 24);
    if (len > kMaxFramePayload) {
      failReason_ = "frame_too_large";
      lastErr_.store(len);
      break;
    }
    PipeFrame frame;
    frame.type = type;
    if (len > 0) {
      frame.payload.resize(len);
      if (!readExact(frame.payload.data(), len)) {
        failReason_ = "read_payload";
        break;
      }
    }
    if (!notifyHwnd_ || !IsWindow(notifyHwnd_)) {
      failReason_ = "window_gone";
      break;
    }
    // Coalesce wakeups via a queue so bursty output never hits Win32's 10,000 PostMessage limit.
    bool needPost = false;
    {
      std::lock_guard<std::mutex> ql(qMu_);
      queue_.push_back(std::move(frame));
      if (!wakeupPosted_) {
        wakeupPosted_ = true;
        needPost = true;
      }
    }
    if (needPost && !PostMessageW(notifyHwnd_, WM_TERM_PIPE_MSG, 0, 0)) {
      DWORD e = GetLastError();
      lastErr_.store(e);
      failReason_ = "post_msg_failed";
      std::lock_guard<std::mutex> ql(qMu_);
      wakeupPosted_ = false;
      break;
    }
  }
  if (!closed_.load() && notifyHwnd_ && IsWindow(notifyHwnd_)) {
    PostMessageW(notifyHwnd_, WM_TERM_PIPE_EOF, static_cast<WPARAM>(lastErr_.load()), 0);
  }
}

} // namespace ldq::termui
