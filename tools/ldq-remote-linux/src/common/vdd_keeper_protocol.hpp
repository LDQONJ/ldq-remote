#pragma once

#include <algorithm>
#include <atomic>
#include <cerrno>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <filesystem>
#include <fstream>
#include <sstream>
#include <string>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>
#include <vector>

namespace ldq::vdd_keeper {

constexpr int kProtocolVersion = 1;
constexpr uint32_t kDefaultGraceMs = 2500;
constexpr uint32_t kUpdateHoldMs = 20000;
constexpr uint32_t kMaxHoldMs = 30000;
constexpr uint32_t kIdleExitMs = 60000;
constexpr uint32_t kShmMagic = 0x4651444CU;  // 'LDQF'
constexpr uint32_t kShmVersion = 1;
// Must fit base64-encoded kMaxClipboardUtf8Bytes (512 KiB * 4/3 ≈ 683 KiB) plus command prefix.
constexpr size_t kMaxCommandLineLen = 1024 * 1024;
constexpr size_t kMaxCursorDim = 256;
constexpr size_t kMaxCursorBytes = kMaxCursorDim * kMaxCursorDim * 4;

struct alignas(64) ShmFrameHeader {
  uint32_t magic = 0;
  uint32_t version = 0;
  uint32_t width = 0;
  uint32_t height = 0;
  uint32_t stride = 0;
  uint32_t slot_bytes = 0;
  uint32_t slot0_offset = 0;
  uint32_t slot1_offset = 0;

  // Seqlock-protected video double buffer (odd = write in progress, even = stable).
  std::atomic<uint32_t> active_slot{0};
  std::atomic<uint32_t> frame_seq{0};
  std::atomic<uint32_t> slot_seq[2]{{0}, {0}};

  // Seqlock-protected cursor snapshot (coordinates in active display pixel space).
  std::atomic<uint32_t> cur_seq{0};
  uint32_t cur_visible = 0;
  int32_t cur_x = 0;
  int32_t cur_y = 0;
  uint32_t cur_w = 0;
  uint32_t cur_h = 0;
  uint32_t cur_hot_x = 0;
  uint32_t cur_hot_y = 0;
  uint32_t cur_hash = 0;
  uint32_t cur_data_len = 0;
  uint8_t cur_rgba[kMaxCursorBytes]{};
};

inline constexpr size_t align_up_64(size_t n) {
  return (n + 63U) & ~size_t{63U};
}

inline size_t calc_shm_slot0_offset() {
  return align_up_64(sizeof(ShmFrameHeader));
}

inline size_t calc_shm_total_bytes(size_t slot_bytes) {
  const size_t aligned_slot = align_up_64(slot_bytes);
  return calc_shm_slot0_offset() + aligned_slot * 2;
}

inline std::string runtime_dir() {
  if (const char* xdg = std::getenv("XDG_RUNTIME_DIR"); xdg && xdg[0] != '\0') {
    return std::string(xdg) + "/ldq-remote";
  }
  const uid_t uid = ::getuid();
  if (uid > 0) {
    return "/run/user/" + std::to_string(static_cast<unsigned long>(uid)) + "/ldq-remote";
  }
  if (const char* sudo_uid = std::getenv("SUDO_UID"); sudo_uid && sudo_uid[0] != '\0') {
    unsigned long su = std::strtoul(sudo_uid, nullptr, 10);
    if (su > 0) {
      return "/run/user/" + std::to_string(su) + "/ldq-remote";
    }
  }
  return "/tmp/ldq-remote-" + std::to_string(static_cast<unsigned long>(uid));
}

inline bool is_self_exe_deleted() {
  char buf[4096]{};
  ssize_t n = ::readlink("/proc/self/exe", buf, sizeof(buf) - 1);
  if (n <= 0) return false;
  buf[n] = '\0';
  const std::string p(buf, static_cast<size_t>(n));
  static constexpr const char kSuffix[] = " (deleted)";
  constexpr size_t kSuffixLen = sizeof(kSuffix) - 1;
  return p.size() >= kSuffixLen && p.compare(p.size() - kSuffixLen, kSuffixLen, kSuffix) == 0;
}

inline std::string socket_path() {
  return runtime_dir() + "/ldq-vdd-keeper.sock";
}

inline std::string lock_path() {
  return runtime_dir() + "/ldq-vdd-keeper.lock";
}

inline std::string config_dir() {
  if (const char* xdg = std::getenv("XDG_CONFIG_HOME"); xdg && xdg[0] != '\0') {
    return std::string(xdg) + "/ldq-remote";
  }
  if (const char* home = std::getenv("HOME"); home && home[0] != '\0') {
    return std::string(home) + "/.config/ldq-remote";
  }
  return "/tmp/ldq-remote-cfg-" + std::to_string(static_cast<unsigned long>(::getuid()));
}

inline std::string backup_path() {
  return config_dir() + "/display_backup.conf";
}

inline std::string log_path() {
  return config_dir() + "/vdd-keeper.log";
}

inline bool ensure_private_dir(const std::string& path) {
  std::error_code ec;
  std::filesystem::create_directories(path, ec);
  if (ec) return false;
  (void)::chmod(path.c_str(), 0700);
  return true;
}

inline std::string find_vdd_keeper_binary() {
  char exe_buf[4096]{};
  ssize_t n = ::readlink("/proc/self/exe", exe_buf, sizeof(exe_buf) - 1);
  if (n > 0) {
    exe_buf[n] = '\0';
    std::filesystem::path self_dir = std::filesystem::path(exe_buf).parent_path();
    std::filesystem::path sibling = self_dir / "ldq-vdd-keeper";
    std::error_code ec;
    if (std::filesystem::is_regular_file(sibling, ec)) {
      return sibling.string();
    }
  }
  return {};
}

inline bool parse_kv_uint(const std::string& line, const char* key, uint32_t& out_val) {
  std::string needle = std::string(" ") + key + "=";
  size_t pos = line.find(needle);
  if (pos == std::string::npos) {
    if (line.rfind(std::string(key) + "=", 0) == 0) {
      pos = 0;
    } else {
      return false;
    }
  } else {
    pos += 1;
  }
  pos += std::strlen(key) + 1;
  char* end = nullptr;
  unsigned long v = std::strtoul(line.c_str() + pos, &end, 10);
  if (end == line.c_str() + pos) return false;
  out_val = static_cast<uint32_t>(v);
  return true;
}

inline bool parse_kv_int(const std::string& line, const char* key, int64_t& out_val) {
  std::string needle = std::string(" ") + key + "=";
  size_t pos = line.find(needle);
  if (pos == std::string::npos) {
    if (line.rfind(std::string(key) + "=", 0) == 0) {
      pos = 0;
    } else {
      return false;
    }
  } else {
    pos += 1;
  }
  pos += std::strlen(key) + 1;
  char* end = nullptr;
  long long v = std::strtoll(line.c_str() + pos, &end, 10);
  if (end == line.c_str() + pos) return false;
  out_val = static_cast<int64_t>(v);
  return true;
}

inline bool parse_kv_token(const std::string& line, const char* key, std::string& out_val) {
  std::string needle = std::string(" ") + key + "=";
  size_t pos = line.find(needle);
  if (pos == std::string::npos) {
    if (line.rfind(std::string(key) + "=", 0) == 0) {
      pos = 0;
    } else {
      return false;
    }
  } else {
    pos += 1;
  }
  pos += std::strlen(key) + 1;
  size_t end = line.find(' ', pos);
  if (end == std::string::npos) {
    out_val = line.substr(pos);
  } else {
    out_val = line.substr(pos, end - pos);
  }
  return true;
}

inline std::string base64_encode(const std::string& in) {
  static constexpr char kAlphabet[] =
      "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  std::string out;
  out.reserve(((in.size() + 2) / 3) * 4);
  unsigned int val = 0;
  int valb = -6;
  for (unsigned char c : in) {
    val = (val << 8) + c;
    valb += 8;
    while (valb >= 0) {
      out.push_back(kAlphabet[(val >> valb) & 0x3F]);
      valb -= 6;
    }
  }
  if (valb > -6) {
    out.push_back(kAlphabet[((val << 8) >> (valb + 8)) & 0x3F]);
  }
  while (out.size() % 4) {
    out.push_back('=');
  }
  return out;
}

inline bool base64_decode(const std::string& in, std::string& out) {
  out.clear();
  if (in.empty() || in == "-") return true;
  static const int kDec[256] = {
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,62,-1,-1,-1,63,
      52,53,54,55,56,57,58,59,60,61,-1,-1,-1,-1,-1,-1,
      -1, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9,10,11,12,13,14,
      15,16,17,18,19,20,21,22,23,24,25,-1,-1,-1,-1,-1,
      -1,26,27,28,29,30,31,32,33,34,35,36,37,38,39,40,
      41,42,43,44,45,46,47,48,49,50,51,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
      -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
  };
  out.reserve((in.size() * 3) / 4);
  unsigned int val = 0;
  int valb = -8;
  for (unsigned char c : in) {
    if (c == '=') break;
    int d = kDec[c];
    if (d == -1) return false;
    val = (val << 6) + static_cast<unsigned int>(d);
    valb += 6;
    if (valb >= 0) {
      out.push_back(static_cast<char>((val >> valb) & 0xFF));
      valb -= 8;
    }
  }
  return true;
}

inline bool write_all_fd(int fd, const void* data, size_t len) {
  const auto* p = static_cast<const uint8_t*>(data);
  size_t off = 0;
  while (off < len) {
    ssize_t n = ::send(fd, p + off, len - off, MSG_NOSIGNAL);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) return false;
    off += static_cast<size_t>(n);
  }
  return true;
}

inline bool read_line_fd(int fd, std::string& out_line, size_t max_len = kMaxCommandLineLen) {
  out_line.clear();
  char ch = 0;
  while (out_line.size() < max_len) {
    ssize_t n = ::recv(fd, &ch, 1, 0);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) return false;
    if (ch == '\n') {
      if (!out_line.empty() && out_line.back() == '\r') out_line.pop_back();
      return true;
    }
    out_line.push_back(ch);
  }
  return false;
}

// Sends a single line (appending '\n' if needed) with an optional SCM_RIGHTS fd attached
// to the first byte via sendmsg().
inline bool send_line_with_fd(int sock_fd, const std::string& line, int attach_fd) {
  std::string payload = line;
  if (payload.empty() || payload.back() != '\n') payload.push_back('\n');
  if (attach_fd < 0) {
    return write_all_fd(sock_fd, payload.data(), payload.size());
  }

  struct iovec iov{};
  iov.iov_base = payload.data();
  iov.iov_len = 1;

  alignas(struct cmsghdr) char cmsg_buf[CMSG_SPACE(sizeof(int))]{};
  struct msghdr msg{};
  msg.msg_iov = &iov;
  msg.msg_iovlen = 1;
  msg.msg_control = cmsg_buf;
  msg.msg_controllen = sizeof(cmsg_buf);

  struct cmsghdr* cmsg = CMSG_FIRSTHDR(&msg);
  cmsg->cmsg_level = SOL_SOCKET;
  cmsg->cmsg_type = SCM_RIGHTS;
  cmsg->cmsg_len = CMSG_LEN(sizeof(int));
  std::memcpy(CMSG_DATA(cmsg), &attach_fd, sizeof(int));

  ssize_t first = -1;
  do {
    first = ::sendmsg(sock_fd, &msg, MSG_NOSIGNAL);
  } while (first < 0 && errno == EINTR);
  if (first <= 0) return false;

  if (payload.size() > 1) {
    return write_all_fd(sock_fd, payload.data() + 1, payload.size() - 1);
  }
  return true;
}

// Receives a single line and optionally extracts an SCM_RIGHTS fd (caller owns *out_fd).
inline bool recv_line_with_fd(int sock_fd, std::string& out_line, int* out_fd, size_t max_len = kMaxCommandLineLen) {
  out_line.clear();
  if (out_fd) *out_fd = -1;

  char ch = 0;
  bool got_cmsg = false;
  while (out_line.size() < max_len) {
    if (!got_cmsg && out_fd) {
      struct iovec iov{};
      iov.iov_base = &ch;
      iov.iov_len = 1;
      alignas(struct cmsghdr) char cmsg_buf[CMSG_SPACE(sizeof(int))]{};
      struct msghdr msg{};
      msg.msg_iov = &iov;
      msg.msg_iovlen = 1;
      msg.msg_control = cmsg_buf;
      msg.msg_controllen = sizeof(cmsg_buf);
      ssize_t n = ::recvmsg(sock_fd, &msg, MSG_CMSG_CLOEXEC);
      if (n < 0) {
        if (errno == EINTR) continue;
        return false;
      }
      if (n == 0) return false;
      got_cmsg = true;
      for (struct cmsghdr* cmsg = CMSG_FIRSTHDR(&msg); cmsg != nullptr; cmsg = CMSG_NXTHDR(&msg, cmsg)) {
        if (cmsg->cmsg_level == SOL_SOCKET && cmsg->cmsg_type == SCM_RIGHTS &&
            cmsg->cmsg_len >= CMSG_LEN(sizeof(int))) {
          int fd = -1;
          std::memcpy(&fd, CMSG_DATA(cmsg), sizeof(int));
          if (*out_fd < 0) {
            *out_fd = fd;
          } else if (fd >= 0) {
            ::close(fd);
          }
        }
      }
    } else {
      ssize_t n = ::recv(sock_fd, &ch, 1, 0);
      if (n < 0) {
        if (errno == EINTR) continue;
        return false;
      }
      if (n == 0) return false;
    }
    if (ch == '\n') {
      if (!out_line.empty() && out_line.back() == '\r') out_line.pop_back();
      return true;
    }
    out_line.push_back(ch);
  }
  return false;
}

inline int connect_unix_socket(const std::string& path, int timeout_ms = 2000) {
  if (path.empty() || path.size() >= sizeof(sockaddr_un::sun_path)) return -1;
  int fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
  if (fd < 0) return -1;
  if (timeout_ms > 0) {
    struct timeval tv{};
    tv.tv_sec = timeout_ms / 1000;
    tv.tv_usec = (timeout_ms % 1000) * 1000;
    (void)::setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
    (void)::setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));
  }
  struct sockaddr_un addr{};
  addr.sun_family = AF_UNIX;
  std::strncpy(addr.sun_path, path.c_str(), sizeof(addr.sun_path) - 1);
  if (::connect(fd, reinterpret_cast<struct sockaddr*>(&addr), sizeof(addr)) != 0) {
    ::close(fd);
    return -1;
  }
  return fd;
}

inline bool write_file_atomic(const std::string& path, const std::string& content) {
  std::filesystem::path p(path);
  if (p.has_parent_path()) {
    if (!ensure_private_dir(p.parent_path().string())) return false;
  }
  const std::string tmp = path + ".tmp." + std::to_string(static_cast<unsigned long>(::getpid()));
  int fd = ::open(tmp.c_str(), O_WRONLY | O_CREAT | O_TRUNC | O_CLOEXEC, 0600);
  if (fd < 0) return false;
  size_t off = 0;
  bool ok = true;
  while (off < content.size()) {
    ssize_t n = ::write(fd, content.data() + off, content.size() - off);
    if (n > 0) {
      off += static_cast<size_t>(n);
    } else if (n < 0 && errno == EINTR) {
      continue;
    } else {
      ok = false;
      break;
    }
  }
  if (ok) (void)::fsync(fd);
  ::close(fd);
  if (!ok) {
    (void)::unlink(tmp.c_str());
    return false;
  }
  if (::rename(tmp.c_str(), path.c_str()) != 0) {
    (void)::unlink(tmp.c_str());
    return false;
  }
  return true;
}

}  // namespace ldq::vdd_keeper
