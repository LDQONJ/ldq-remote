#pragma once

#include <atomic>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq {

/**
 * Mutes active Windows default playback endpoint(s) while remote audio redirection is active,
 * persisting muted device IDs to disk so crashes or forced termination still allow clean restore.
 */
class HostAudioMuteGuard {
 public:
  HostAudioMuteGuard() = default;
  ~HostAudioMuteGuard();

  HostAudioMuteGuard(const HostAudioMuteGuard&) = delete;
  HostAudioMuteGuard& operator=(const HostAudioMuteGuard&) = delete;

  static void restore_backup_if_present();

  void set_muted_for_remote(bool enabled);
  void sync_active_endpoints();
  void restore_all();

 private:
  static std::wstring backup_file_path();
  void persist_backup();
  static void delete_backup_file();

  bool enabled_ = false;
  std::vector<std::wstring> muted_ids_;
};

/**
 * Captures Windows desktop audio upstream of endpoint mute (via WASAPI Process Loopback on
 * Windows 10 20348+ / Windows 11, with automatic standard loopback fallback), encodes low-latency
 * AAC-LC (or PCM fallback), and emits MSG_AUDIO_INFO / MSG_AUDIO_FRAME packets.
 */
class AudioStreamSession {
 public:
  using SendPacketFn = std::function<bool(uint8_t msg_type, const uint8_t* payload, size_t len)>;

  AudioStreamSession() = default;
  ~AudioStreamSession();

  AudioStreamSession(const AudioStreamSession&) = delete;
  AudioStreamSession& operator=(const AudioStreamSession&) = delete;

  void start(SendPacketFn send_fn);
  void stop();
  bool is_running() const { return running_.load(); }

  static int run_self_test();

 private:
  void worker_loop(SendPacketFn send_fn);

  std::mutex lifecycle_mu_;
  std::atomic<bool> stop_requested_{false};
  std::atomic<bool> running_{false};
  std::thread worker_;
};

}  // namespace ldq
