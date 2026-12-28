#include "privacy_manager.hpp"

#include <algorithm>
#include <cerrno>
#include <chrono>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <fcntl.h>
#include <poll.h>
#include <sstream>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>

namespace ldq::linux_streamer {

PrivacyCurtainClient::~PrivacyCurtainClient() {
  stop();
}

void PrivacyCurtainClient::reap_if_exited() {
  if (pid_ <= 0) return;
  int status = 0;
  pid_t r = ::waitpid(pid_, &status, WNOHANG);
  if (r == pid_ || (r < 0 && errno == ECHILD)) {
    pid_ = -1;
    if (stdin_fd_ >= 0) {
      ::close(stdin_fd_);
      stdin_fd_ = -1;
    }
    if (ack_fd_ >= 0) {
      ::close(ack_fd_);
      ack_fd_ = -1;
    }
    ack_buf_.clear();
    visible_ = false;
  }
}

bool PrivacyCurtainClient::is_running() {
  reap_if_exited();
  return pid_ > 0 && stdin_fd_ >= 0;
}

bool PrivacyCurtainClient::ensure_started() {
  reap_if_exited();
  if (pid_ > 0 && stdin_fd_ >= 0) return true;

  const std::string bin = ldq::linux_privacy::find_privacy_curtain_binary();
  if (bin.empty()) {
    if (!missing_binary_logged_) {
      missing_binary_logged_ = true;
      std::fprintf(stderr, "[privacy] ldq-privacy-curtain binary not found beside streamer\n");
      std::fflush(stderr);
    }
    return false;
  }

  int pipefd[2]{-1, -1};
  if (::pipe2(pipefd, O_CLOEXEC) != 0) {
    std::fprintf(stderr, "[privacy] pipe2 failed: %d\n", errno);
    std::fflush(stderr);
    return false;
  }
  int ackpipe[2]{-1, -1};
  if (::pipe2(ackpipe, O_CLOEXEC) != 0) {
    ::close(pipefd[0]);
    ::close(pipefd[1]);
    return false;
  }

  pid_t pid = ::fork();
  if (pid < 0) {
    ::close(pipefd[0]);
    ::close(pipefd[1]);
    ::close(ackpipe[0]);
    ::close(ackpipe[1]);
    return false;
  }
  if (pid == 0) {
    ::close(pipefd[1]);
    ::close(ackpipe[0]);
    if (pipefd[0] != STDIN_FILENO) {
      if (::dup2(pipefd[0], STDIN_FILENO) < 0) _exit(127);
      ::close(pipefd[0]);
    } else {
      int fl = ::fcntl(STDIN_FILENO, F_GETFD, 0);
      if (fl >= 0) (void)::fcntl(STDIN_FILENO, F_SETFD, fl & ~FD_CLOEXEC);
    }
    int ack_child_fd = ackpipe[1];
    int afl = ::fcntl(ack_child_fd, F_GETFD, 0);
    if (afl >= 0) (void)::fcntl(ack_child_fd, F_SETFD, afl & ~FD_CLOEXEC);
    std::string ack_arg = std::to_string(ack_child_fd);
    char* args[] = {
        const_cast<char*>(bin.c_str()),
        const_cast<char*>("--watch-stdin"),
        const_cast<char*>("--ack-fd"),
        const_cast<char*>(ack_arg.c_str()),
        nullptr,
    };
    ::execv(bin.c_str(), args);
    _exit(127);
  }

  ::close(pipefd[0]);
  ::close(ackpipe[1]);
  int fl = ::fcntl(ackpipe[0], F_GETFL, 0);
  if (fl >= 0) (void)::fcntl(ackpipe[0], F_SETFL, fl | O_NONBLOCK);
  pid_ = pid;
  stdin_fd_ = pipefd[1];
  ack_fd_ = ackpipe[0];
  ack_buf_.clear();
  visible_ = false;
  return true;
}

void PrivacyCurtainClient::drain_ack_buffer() {
  if (ack_fd_ < 0) return;
  char buf[512];
  while (true) {
    ssize_t n = ::read(ack_fd_, buf, sizeof(buf));
    if (n > 0) {
      ack_buf_.append(buf, static_cast<size_t>(n));
      if (ack_buf_.size() > 8192) {
        ack_buf_.erase(0, ack_buf_.size() - 4096);
      }
      continue;
    }
    if (n < 0 && errno == EINTR) continue;
    break;
  }
}

bool PrivacyCurtainClient::wait_ready(uint64_t ready_token, int timeout_ms) {
  if (ready_token == 0 || ack_fd_ < 0) return false;
  const std::string needle = "READY " + std::to_string(static_cast<unsigned long long>(ready_token)) + " ";
  const auto deadline = std::chrono::steady_clock::now() + std::chrono::milliseconds(std::max(100, timeout_ms));
  while (true) {
    drain_ack_buffer();
    size_t nl = 0;
    while ((nl = ack_buf_.find('\n')) != std::string::npos) {
      std::string line = ack_buf_.substr(0, nl);
      ack_buf_.erase(0, nl + 1);
      if (line.rfind(needle, 0) == 0) {
        return true;
      }
    }
    const auto now = std::chrono::steady_clock::now();
    if (now >= deadline || !is_running()) {
      return false;
    }
    int rem = static_cast<int>(std::chrono::duration_cast<std::chrono::milliseconds>(deadline - now).count());
    struct pollfd pfd{};
    pfd.fd = ack_fd_;
    pfd.events = POLLIN;
    (void)::poll(&pfd, 1, std::clamp(rem, 1, 100));
  }
}

bool PrivacyCurtainClient::write_line(const std::string& line) {
  if (stdin_fd_ < 0) return false;
  std::string payload = line;
  if (payload.empty() || payload.back() != '\n') payload.push_back('\n');

  const char* p = payload.data();
  size_t left = payload.size();
  while (left > 0) {
    ssize_t n = ::write(stdin_fd_, p, left);
    if (n > 0) {
      p += n;
      left -= static_cast<size_t>(n);
    } else if (n < 0 && errno == EINTR) {
      continue;
    } else {
      // Child died / broken pipe; clean up handle.
      ::close(stdin_fd_);
      stdin_fd_ = -1;
      if (ack_fd_ >= 0) {
        ::close(ack_fd_);
        ack_fd_ = -1;
      }
      ack_buf_.clear();
      reap_if_exited();
      visible_ = false;
      return false;
    }
  }
  return true;
}

bool PrivacyCurtainClient::show(
    const std::string& mode,
    const std::string& virtual_connector,
    const std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& physical_specs,
    const std::string& conf_path,
    uint64_t ready_token) {
  if (!ensure_started()) return false;
  drain_ack_buffer();
  ack_buf_.clear();

  std::ostringstream cmds;
  cmds << "CONFIG " << conf_path << '\n';
  cmds << "VIRTUAL " << (virtual_connector.empty() ? "-" : virtual_connector) << '\n';
  cmds << "CLEAR_DISPLAYS\n";
  for (const auto& sp : physical_specs) {
    cmds << "DISPLAY " << sp.serialize() << '\n';
  }
  cmds << "MODE " << mode << '\n';
  if (ready_token > 0) {
    cmds << "WAIT_READY " << ready_token << '\n';
  }
  cmds << "APPLY\n";

  if (!write_line(cmds.str())) {
    // One restart retry in case the previous helper had just exited.
    if (!ensure_started() || !write_line(cmds.str())) {
      return false;
    }
  }
  visible_ = true;
  return true;
}

void PrivacyCurtainClient::dump_state() {
  if (!is_running()) return;
  (void)write_line("DUMP\n");
}

void PrivacyCurtainClient::hide() {
  if (!is_running()) {
    visible_ = false;
    return;
  }
  (void)write_line("HIDE\n");
  visible_ = false;
}

void PrivacyCurtainClient::stop() {
  visible_ = false;
  if (stdin_fd_ >= 0) {
    (void)write_line("QUIT\n");
    ::close(stdin_fd_);
    stdin_fd_ = -1;
  }
  if (ack_fd_ >= 0) {
    ::close(ack_fd_);
    ack_fd_ = -1;
  }
  ack_buf_.clear();
  if (pid_ <= 0) return;

  for (int i = 0; i < 15; ++i) {
    int status = 0;
    pid_t r = ::waitpid(pid_, &status, WNOHANG);
    if (r == pid_ || (r < 0 && errno == ECHILD)) {
      pid_ = -1;
      return;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
  }
  ::kill(pid_, SIGTERM);
  for (int i = 0; i < 10; ++i) {
    int status = 0;
    pid_t r = ::waitpid(pid_, &status, WNOHANG);
    if (r == pid_ || (r < 0 && errno == ECHILD)) {
      pid_ = -1;
      return;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(20));
  }
  ::kill(pid_, SIGKILL);
  int status = 0;
  (void)::waitpid(pid_, &status, 0);
  pid_ = -1;
}

}  // namespace ldq::linux_streamer
