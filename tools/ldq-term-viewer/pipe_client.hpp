#pragma once

#include "term_ui_proto.hpp"

#include <windows.h>

#include <atomic>
#include <cstdint>
#include <deque>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq::termui {

constexpr UINT WM_TERM_PIPE_MSG = WM_APP + 101;
constexpr UINT WM_TERM_PIPE_EOF = WM_APP + 102;

struct PipeFrame {
  uint8_t type = 0;
  std::vector<uint8_t> payload;
};

class PipeClient {
public:
  PipeClient() = default;
  ~PipeClient();

  PipeClient(const PipeClient&) = delete;
  PipeClient& operator=(const PipeClient&) = delete;

  bool connect(const std::wstring& pipeName, HWND notifyHwnd, uint32_t timeoutMs = 10000);
  void close();

  bool sendFrame(uint8_t type, const void* data, uint32_t len);
  bool sendJson(uint8_t type, const std::string& jsonText);
  bool sendTabInput(uint32_t localId, const void* bytes, size_t len);
  bool sendTabResize(uint32_t localId, uint16_t cols, uint16_t rows);
  bool sendTabDetach(uint32_t localId);

  bool isConnected() const { return !closed_.load() && pipe_ != INVALID_HANDLE_VALUE; }
  std::vector<PipeFrame> takePendingFrames();
  uint32_t lastError() const { return lastErr_.load(); }
  const std::string& lastFailReason() const { return failReason_; }

private:
  bool readExact(uint8_t* dst, uint32_t len);
  bool writeAll(const uint8_t* src, uint32_t len);
  void readLoop();

  HANDLE pipe_ = INVALID_HANDLE_VALUE;
  HANDLE rEvent_ = nullptr;
  HANDLE wEvent_ = nullptr;
  HWND notifyHwnd_ = nullptr;
  std::mutex wMu_;
  std::mutex qMu_;
  std::deque<PipeFrame> queue_;
  bool wakeupPosted_ = false;
  std::atomic<uint32_t> lastErr_{0};
  std::string failReason_;
  std::atomic<bool> closed_{true};
  std::thread reader_;
};

} // namespace ldq::termui
