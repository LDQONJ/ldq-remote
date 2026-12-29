#pragma once

#include "privacy_config.hpp"

#include <cstdint>
#include <string>
#include <sys/types.h>
#include <vector>

namespace ldq::linux_streamer {

// Manages the out-of-process ldq-privacy-curtain GTK3 helper.
// Uses a stdin pipe + PR_SET_PDEATHSIG so a streamer crash or SIGKILL can never
// leave the user trapped behind a black privacy window.
class PrivacyCurtainClient {
 public:
  PrivacyCurtainClient() = default;
  ~PrivacyCurtainClient();

  PrivacyCurtainClient(const PrivacyCurtainClient&) = delete;
  PrivacyCurtainClient& operator=(const PrivacyCurtainClient&) = delete;

  // mode: "auto", "black", or "screensaver".
  // If ready_token > 0, requests ldq-privacy-curtain to confirm via ack_fd once every
  // physical monitor has a fullscreen curtain committed for at least 2 Wayland frames.
  bool show(
      const std::string& mode,
      const std::string& virtual_connector,
      const std::vector<ldq::linux_privacy::PhysicalMonitorSpec>& physical_specs,
      const std::string& conf_path = ldq::linux_privacy::default_privacy_conf_path(),
      uint64_t ready_token = 0);

  bool wait_ready(uint64_t ready_token, int timeout_ms);
  void dump_state();
  uint64_t next_ready_token() { return ++ready_seq_; }

  void hide();
  void stop();
  bool is_running();
  bool is_visible() const { return visible_; }
  pid_t pid() const { return pid_; }

 private:
  bool ensure_started();
  bool write_line(const std::string& line);
  void drain_ack_buffer();
  void reap_if_exited();

  pid_t pid_ = -1;
  int stdin_fd_ = -1;
  int ack_fd_ = -1;
  std::string ack_buf_;
  uint64_t ready_seq_ = 0;
  bool visible_ = false;
  bool missing_binary_logged_ = false;
};

}  // namespace ldq::linux_streamer
