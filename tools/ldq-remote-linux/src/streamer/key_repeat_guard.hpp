#pragma once

#include "keymap_win_to_x11.hpp"

#include <algorithm>
#include <atomic>
#include <cstdint>
#include <mutex>
#include <unordered_map>
#include <unordered_set>

namespace ldq::linux_streamer {

// Prevents Linux display servers (Xorg XKB / Wayland compositor) from firing phantom
// server-side key auto-repeat when network jitter delays a remote KEY_UP packet.
//
// All LDQ clients (Android physical keyboard bridge, Windows/macOS/Linux viewers)
// already drive key repeat client-side by emitting repeated KEY_DOWN packets, matching
// Windows SendInput and macOS CGEventPost semantics. On Linux, holding a non-modifier
// key logically down past the compositor's repeat delay (~500ms) triggers unintended
// host-side repeats during jitter.
//
// This guard:
//  1. Leaves modifiers (Shift/Ctrl/Alt/Super) and lock keys untouched so chords work
//     for arbitrary durations.
//  2. Auto-releases any non-modifier key strictly before the host's auto-repeat delay
//     (e.g. 200ms vs 500ms delay) if no new event arrives, and drops the stale late KEY_UP.
//  3. When a client sends a repeat KEY_DOWN while a non-modifier key is still logically
//     held, injects UP + DOWN to deliver the exact client repeat and reset the host timer.
class KeyRepeatGuard {
 public:
  static int64_t compute_guard_ms(uint32_t host_repeat_delay_ms) {
    const uint32_t eff_delay =
        (host_repeat_delay_ms >= 100U && host_repeat_delay_ms <= 5000U) ? host_repeat_delay_ms : 500U;
    return std::clamp<int64_t>(static_cast<int64_t>(eff_delay) - 80, 70, 200);
  }

  template <typename EmitFn>
  void handle_key(
      uint16_t scancode,
      bool is_down,
      bool extended,
      bool has_numlock,
      bool desired_numlock_on,
      int64_t now_ms,
      uint32_t host_repeat_delay_ms,
      EmitFn&& emit) {
    const uint32_t key_id = (extended ? 0x10000U : 0U) | static_cast<uint32_t>(scancode);
    std::lock_guard<std::mutex> lk(mu_);

    if (ldq::keymap::is_modifier_or_lock_scancode(scancode, extended)) {
      if (is_down) {
        if (held_mod_.find(key_id) != held_mod_.end()) {
          return;
        }
        held_mod_.insert(key_id);
        emit(scancode, true, extended, has_numlock, desired_numlock_on);
      } else {
        held_mod_.erase(key_id);
        emit(scancode, false, extended, false, false);
      }
      return;
    }

    const int64_t guard_ms = compute_guard_ms(host_repeat_delay_ms);
    if (is_down) {
      auto it = held_nonmod_.find(key_id);
      if (it != held_nonmod_.end()) {
        // Client-driven repeat while key is still down: emit UP + DOWN so Xorg/Wayland
        // delivers the exact repeat keystroke and resets its internal repeat timer.
        emit(scancode, false, extended, false, false);
        emit(scancode, true, extended, has_numlock, desired_numlock_on);
        it->second.deadline_ms = now_ms + guard_ms;
      } else {
        held_nonmod_[key_id] = HeldEntry{scancode, extended, now_ms + guard_ms};
        has_pending_.store(true, std::memory_order_release);
        emit(scancode, true, extended, has_numlock, desired_numlock_on);
      }
    } else {
      auto it = held_nonmod_.find(key_id);
      if (it != held_nonmod_.end()) {
        held_nonmod_.erase(it);
        has_pending_.store(!held_nonmod_.empty(), std::memory_order_release);
        emit(scancode, false, extended, false, false);
      }
      // If absent, the key was already cleanly released by tick() during jitter; drop stale UP.
    }
  }

  template <typename EmitFn>
  void tick(int64_t now_ms, EmitFn&& emit) {
    if (!has_pending_.load(std::memory_order_acquire)) {
      return;
    }
    std::lock_guard<std::mutex> lk(mu_);
    for (auto it = held_nonmod_.begin(); it != held_nonmod_.end();) {
      if (now_ms >= it->second.deadline_ms) {
        const uint16_t sc = it->second.scancode;
        const bool ext = it->second.extended;
        it = held_nonmod_.erase(it);
        emit(sc, false, ext, false, false);
      } else {
        ++it;
      }
    }
    has_pending_.store(!held_nonmod_.empty(), std::memory_order_release);
  }

  void reset() {
    std::lock_guard<std::mutex> lk(mu_);
    held_nonmod_.clear();
    held_mod_.clear();
    has_pending_.store(false, std::memory_order_release);
  }

  bool has_pending_nonmod() const {
    return has_pending_.load(std::memory_order_acquire);
  }

 private:
  struct HeldEntry {
    uint16_t scancode = 0;
    bool extended = false;
    int64_t deadline_ms = 0;
  };

  std::mutex mu_;
  std::unordered_map<uint32_t, HeldEntry> held_nonmod_;
  std::unordered_set<uint32_t> held_mod_;
  std::atomic<bool> has_pending_{false};
};

}  // namespace ldq::linux_streamer
