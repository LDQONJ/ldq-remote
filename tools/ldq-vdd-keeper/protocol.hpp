#pragma once

#include <cstdint>
#include <cstdio>
#include <string>

namespace ldq::vdd_keeper {

constexpr int kProtocolVersion = 1;
constexpr uint32_t kDefaultGraceMs = 2500;
constexpr uint32_t kUpdateHoldMs = 20000;
constexpr uint32_t kMaxHoldMs = 30000;
constexpr uint32_t kIdleExitMs = 60000;
constexpr uint32_t kBackupMagic = 0x4451444C;  // 'LDQD'
constexpr uint32_t kBackupVersion = 1;

inline std::wstring make_pipe_name(uint32_t session_id) {
  wchar_t buf[96]{};
  swprintf_s(buf, L"\\\\.\\pipe\\ldq-vdd-keeper-s%u", static_cast<unsigned>(session_id));
  return buf;
}

inline std::wstring make_mutex_name(uint32_t session_id) {
  wchar_t buf[96]{};
  swprintf_s(buf, L"Local\\ldq-vdd-keeper-s%u", static_cast<unsigned>(session_id));
  return buf;
}

}  // namespace ldq::vdd_keeper
