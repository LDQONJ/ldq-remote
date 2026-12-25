#include "unix_socket_client.hpp"

#include "term_ui_proto.hpp"

#include <cerrno>
#include <chrono>
#include <cstring>
#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>

namespace ldq::termui {

UnixSocketClient::~UnixSocketClient() {
  stop();
}

void UnixSocketClient::start(
    std::string sock_path,
    FrameCallback on_frame,
    DisconnectCallback on_disconnect,
    int timeout_ms) {
  stop();
  stop_flag_.store(false);
  on_frame_ = std::move(on_frame);
  on_disconnect_ = std::move(on_disconnect);
  reader_ = std::thread([this, sp = std::move(sock_path), timeout_ms]() {
    run_loop(sp, timeout_ms);
  });
}

void UnixSocketClient::stop() {
  stop_flag_.store(true);
  int fd_to_close = -1;
  {
    std::lock_guard<std::mutex> lk(write_mu_);
    if (fd_ >= 0) {
      fd_to_close = fd_;
      shutdown(fd_to_close, SHUT_RDWR);
    }
  }
  if (reader_.joinable()) {
    reader_.join();
  }
  {
    std::lock_guard<std::mutex> lk(write_mu_);
    if (fd_ >= 0) {
      ::close(fd_);
      fd_ = -1;
    }
  }
  connected_.store(false);
}

bool UnixSocketClient::write_all(int fd, const uint8_t* data, size_t len) {
  size_t off = 0;
  while (off < len) {
    ssize_t n = ::send(fd, data + off, len - off, MSG_NOSIGNAL);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) return false;
    off += static_cast<size_t>(n);
  }
  return true;
}

bool UnixSocketClient::read_all(int fd, uint8_t* data, size_t len) {
  size_t off = 0;
  while (off < len) {
    ssize_t n = ::recv(fd, data + off, len - off, 0);
    if (n < 0) {
      if (errno == EINTR) continue;
      return false;
    }
    if (n == 0) return false;
    off += static_cast<size_t>(n);
  }
  return true;
}

bool UnixSocketClient::send_frame(uint8_t msg_type, const uint8_t* data, size_t len) {
  if (len > kMaxFramePayload) return false;
  std::lock_guard<std::mutex> lk(write_mu_);
  if (fd_ < 0 || stop_flag_.load()) return false;
  uint8_t hdr[5]{};
  hdr[0] = msg_type;
  write_u32le(hdr + 1, static_cast<uint32_t>(len));
  if (!write_all(fd_, hdr, sizeof(hdr))) return false;
  if (len > 0 && data && !write_all(fd_, data, len)) return false;
  return true;
}

bool UnixSocketClient::send_json(uint8_t msg_type, const std::string& json) {
  return send_frame(msg_type, reinterpret_cast<const uint8_t*>(json.data()), json.size());
}

void UnixSocketClient::run_loop(std::string sock_path, int timeout_ms) {
  auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(timeout_ms);
  int conn_fd = -1;
  std::string last_err = "无法连接到终端后端套接字";

  if (sock_path.empty() || sock_path.size() >= sizeof(sockaddr_un::sun_path)) {
    if (!stop_flag_.load() && on_disconnect_) {
      on_disconnect_("终端套接字路径无效");
    }
    return;
  }

  while (!stop_flag_.load()) {
    int s = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0);
    if (s < 0) {
      last_err = std::strerror(errno);
      break;
    }
    sockaddr_un addr{};
    addr.sun_family = AF_UNIX;
    std::memcpy(addr.sun_path, sock_path.data(), sock_path.size() + 1);
    if (::connect(s, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) == 0) {
      conn_fd = s;
      break;
    }
    last_err = std::strerror(errno);
    ::close(s);
    if (std::chrono::steady_clock::now() >= deadline) {
      break;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(40));
  }

  if (conn_fd < 0) {
    if (!stop_flag_.load() && on_disconnect_) {
      on_disconnect_(last_err);
    }
    return;
  }

  {
    std::lock_guard<std::mutex> lk(write_mu_);
    if (stop_flag_.load()) {
      ::close(conn_fd);
      return;
    }
    fd_ = conn_fd;
  }
  connected_.store(true);

  std::string disc_reason = "终端后端连接已断开";
  uint8_t hdr[5]{};
  while (!stop_flag_.load()) {
    if (!read_all(conn_fd, hdr, sizeof(hdr))) {
      break;
    }
    uint8_t msg_type = hdr[0];
    uint32_t plen = read_u32le(hdr + 1);
    if (plen > kMaxFramePayload) {
      disc_reason = "收到异常帧长度";
      break;
    }
    std::vector<uint8_t> payload(plen);
    if (plen > 0 && !read_all(conn_fd, payload.data(), plen)) {
      break;
    }
    if (on_frame_) {
      on_frame_(msg_type, std::move(payload));
    }
  }

  connected_.store(false);
  {
    std::lock_guard<std::mutex> lk(write_mu_);
    if (fd_ == conn_fd) {
      ::close(fd_);
      fd_ = -1;
    }
  }
  if (!stop_flag_.load() && on_disconnect_) {
    on_disconnect_(disc_reason);
  }
}

}  // namespace ldq::termui
