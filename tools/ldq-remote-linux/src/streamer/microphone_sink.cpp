#include "microphone_sink.hpp"

#include <opus.h>
#include <pulse/pulseaudio.h>

#ifdef LDQ_HAVE_PIPEWIRE
#include <pipewire/pipewire.h>
#include <pipewire/version.h>
#include <spa/param/audio/format-utils.h>
#endif

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cmath>
#include <condition_variable>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fcntl.h>
#include <mutex>
#include <string>
#include <sys/file.h>
#include <unistd.h>
#include <vector>

namespace ldq::linux_streamer {

namespace {

constexpr const char* kVirtualMicNodeName = "ldq-remote-microphone";
constexpr const char* kVirtualMicDescription = "LDQ Remote Microphone";
constexpr const char* kPulseInternalSinkName = "ldq_remote_mic_sink";

int64_t monotonic_now_ms() {
  return std::chrono::duration_cast<std::chrono::milliseconds>(
             std::chrono::steady_clock::now().time_since_epoch())
      .count();
}

std::string mic_lock_file_path() {
  const char* xdg = std::getenv("XDG_RUNTIME_DIR");
  if (xdg && xdg[0] != '\0') {
    return std::string(xdg) + "/ldq-remote-mic.lock";
  }
  return "/tmp/ldq-remote-mic-" + std::to_string(static_cast<unsigned long>(::getuid())) + ".lock";
}

// Bounded PCM16 mono jitter buffer with 2-frame prefill and 4 ms underrun
// fade-out/fade-in so PipeWire/PulseAudio callbacks never click or buzz.
class MicPcmRingBuffer {
 public:
  static constexpr size_t kCapacitySamples = mic::kFrameSamples * 5;     // 100 ms
  static constexpr size_t kMaxBurstSamples = mic::kFrameSamples * 4;     // 80 ms cap
  static constexpr size_t kTrimTargetSamples = mic::kFrameSamples * 3;   // 60 ms after trim
  static constexpr size_t kPrefillSamples = mic::kFrameSamples * 2;      // 40 ms prefill
  static constexpr size_t kFadeSamples = 64;                             // 4 ms @ 16 kHz

  void reset() {
    std::lock_guard<std::mutex> lk(mu_);
    read_pos_ = 0;
    write_pos_ = 0;
    size_ = 0;
    primed_ = false;
    in_underrun_ = true;
    last_sample_ = 0;
  }

  void push(const int16_t* samples, size_t count) {
    if (!samples || count == 0) return;
    std::lock_guard<std::mutex> lk(mu_);
    if (count > kTrimTargetSamples) {
      samples += (count - kTrimTargetSamples);
      count = kTrimTargetSamples;
    }
    if (size_ + count > kMaxBurstSamples) {
      const size_t target_keep = (kTrimTargetSamples > count) ? (kTrimTargetSamples - count) : 0;
      if (size_ > target_keep) {
        const size_t drop = size_ - target_keep;
        read_pos_ = (read_pos_ + drop) % kCapacitySamples;
        size_ -= drop;
      }
    }
    const size_t first = std::min(count, kCapacitySamples - write_pos_);
    std::memcpy(buf_ + write_pos_, samples, first * sizeof(int16_t));
    if (count > first) {
      std::memcpy(buf_, samples + first, (count - first) * sizeof(int16_t));
    }
    write_pos_ = (write_pos_ + count) % kCapacitySamples;
    size_ += count;
    if (!primed_ && size_ >= kPrefillSamples) {
      primed_ = true;
    }
  }

  void pop(int16_t* dst, size_t count) {
    if (!dst || count == 0) return;
    std::lock_guard<std::mutex> lk(mu_);
    if (!primed_) {
      std::memset(dst, 0, count * sizeof(int16_t));
      return;
    }
    const size_t avail = std::min(size_, count);
    if (avail > 0) {
      const size_t first = std::min(avail, kCapacitySamples - read_pos_);
      std::memcpy(dst, buf_ + read_pos_, first * sizeof(int16_t));
      if (avail > first) {
        std::memcpy(dst + first, buf_, (avail - first) * sizeof(int16_t));
      }
      read_pos_ = (read_pos_ + avail) % kCapacitySamples;
      size_ -= avail;

      if (in_underrun_) {
        const size_t fade = std::min(avail, kFadeSamples);
        for (size_t i = 0; i < fade; ++i) {
          const float gain = static_cast<float>(i + 1) / static_cast<float>(fade);
          dst[i] = static_cast<int16_t>(static_cast<float>(dst[i]) * gain);
        }
        in_underrun_ = false;
      }
      last_sample_ = dst[avail - 1];
    }

    if (avail < count) {
      const size_t rem = count - avail;
      int16_t* tail = dst + avail;
      std::memset(tail, 0, rem * sizeof(int16_t));
      if (!in_underrun_ && last_sample_ != 0) {
        const size_t fade = std::min(rem, kFadeSamples);
        for (size_t i = 0; i < fade; ++i) {
          const float gain = 1.0f - static_cast<float>(i + 1) / static_cast<float>(fade);
          tail[i] = static_cast<int16_t>(static_cast<float>(last_sample_) * gain);
        }
      }
      last_sample_ = 0;
      in_underrun_ = true;
      primed_ = false;
    }
  }

  size_t queued_samples() const {
    std::lock_guard<std::mutex> lk(mu_);
    return size_;
  }

 private:
  mutable std::mutex mu_;
  int16_t buf_[kCapacitySamples]{};
  size_t read_pos_ = 0;
  size_t write_pos_ = 0;
  size_t size_ = 0;
  bool primed_ = false;
  bool in_underrun_ = true;
  int16_t last_sample_ = 0;
};

enum class BackendOpenStatus {
  Ok,
  Unavailable,  // Audio daemon not running / unreachable
  Error,        // Audio daemon reachable, but device/stream creation failed
};

class IAudioMicBackend {
 public:
  virtual ~IAudioMicBackend() = default;
  virtual const char* name() const = 0;
  virtual BackendOpenStatus open(MicPcmRingBuffer* ring) = 0;
  virtual void close() = 0;
  virtual bool is_healthy() const = 0;
};

#ifdef LDQ_HAVE_PIPEWIRE

std::once_flag g_mic_pw_init_once;

class PipeWireMicBackend final : public IAudioMicBackend {
 public:
  ~PipeWireMicBackend() override { close(); }

  const char* name() const override { return "pipewire"; }

  BackendOpenStatus open(MicPcmRingBuffer* ring) override {
    close();
    ring_ = ring;
    std::call_once(g_mic_pw_init_once, []() { pw_init(nullptr, nullptr); });

    loop_ = pw_thread_loop_new("ldq-mic-pw", nullptr);
    if (!loop_) return BackendOpenStatus::Error;

    pw_thread_loop_lock(loop_);
    context_ = pw_context_new(pw_thread_loop_get_loop(loop_), nullptr, 0);
    if (!context_) {
      pw_thread_loop_unlock(loop_);
      close();
      return BackendOpenStatus::Error;
    }
    core_ = pw_context_connect(context_, nullptr, 0);
    if (!core_) {
      pw_thread_loop_unlock(loop_);
      close();
      return BackendOpenStatus::Unavailable;
    }

    pw_core_add_listener(core_, &core_hook_, &kCoreEvents, this);
    core_hook_added_ = true;

    registry_ = pw_core_get_registry(core_, PW_VERSION_REGISTRY, 0);
    if (!registry_) {
      pw_thread_loop_unlock(loop_);
      close();
      return BackendOpenStatus::Error;
    }
    pw_registry_add_listener(registry_, &reg_hook_, &kRegistryEvents, this);
    reg_hook_added_ = true;

    // 1. Virtual microphone adapter node (Audio/Source/Virtual).
    // Does not create an Audio/Sink, so @DEFAULT_SINK@ / @DEFAULT_MONITOR@ are untouched.
    // object.linger=false guarantees PipeWire deletes it immediately even on SIGKILL.
    pw_properties* node_props = pw_properties_new(
        PW_KEY_FACTORY_NAME, "support.null-audio-sink",
        PW_KEY_NODE_NAME, kVirtualMicNodeName,
        PW_KEY_NODE_DESCRIPTION, kVirtualMicDescription,
        PW_KEY_NODE_NICK, kVirtualMicDescription,
        PW_KEY_MEDIA_CLASS, "Audio/Source/Virtual",
        PW_KEY_AUDIO_CHANNELS, "1",
        "audio.position", "[ MONO ]",
        "monitor.channel-volumes", "true",
        "object.linger", "false",
        nullptr);
    vnode_ = static_cast<pw_proxy*>(pw_core_create_object(
        core_, "adapter", PW_TYPE_INTERFACE_Node, PW_VERSION_NODE, &node_props->dict, 0));
    pw_properties_free(node_props);
    if (!vnode_) {
      pw_thread_loop_unlock(loop_);
      close();
      return BackendOpenStatus::Error;
    }
    pw_proxy_add_listener(vnode_, &vnode_hook_, &kVnodeProxyEvents, this);
    vnode_hook_added_ = true;

    // 2. Output stream feeding 16 kHz mono S16LE PCM into the virtual microphone.
    // Linked explicitly via link-factory so WirePlumber never redirects it to speakers.
    pw_properties* stream_props = pw_properties_new(
        PW_KEY_APP_NAME, "LDQ Remote",
        PW_KEY_MEDIA_TYPE, "Audio",
        PW_KEY_MEDIA_CATEGORY, "Playback",
        PW_KEY_MEDIA_ROLE, "Communication",
        PW_KEY_NODE_NAME, "ldq-remote-mic-feed",
        PW_KEY_NODE_DESCRIPTION, "LDQ Remote Microphone Feed",
        PW_KEY_NODE_LATENCY, "320/16000",
        PW_KEY_NODE_DONT_RECONNECT, "true",
        "node.dont-fallback", "true",
        "node.virtual", "true",
        nullptr);
    stream_ = pw_stream_new(core_, "LDQ Remote Microphone Feed", stream_props);
    if (!stream_) {
      pw_thread_loop_unlock(loop_);
      close();
      return BackendOpenStatus::Error;
    }
    pw_stream_add_listener(stream_, &stream_hook_, &kStreamEvents, this);
    stream_hook_added_ = true;

    uint8_t pod_buf[512];
    spa_pod_builder b = SPA_POD_BUILDER_INIT(pod_buf, sizeof(pod_buf));
    spa_audio_info_raw info{};
    info.format = SPA_AUDIO_FORMAT_S16_LE;
    info.channels = 1;
    info.rate = mic::kSampleRate;
    info.position[0] = SPA_AUDIO_CHANNEL_MONO;
    const spa_pod* params[1];
    params[0] = spa_format_audio_raw_build(&b, SPA_PARAM_EnumFormat, &info);

    const int rc = pw_stream_connect(
        stream_,
        PW_DIRECTION_OUTPUT,
        PW_ID_ANY,
        static_cast<pw_stream_flags>(PW_STREAM_FLAG_MAP_BUFFERS | PW_STREAM_FLAG_RT_PROCESS),
        params,
        1);
    if (rc < 0) {
      pw_thread_loop_unlock(loop_);
      close();
      return BackendOpenStatus::Error;
    }

    if (pw_thread_loop_start(loop_) < 0) {
      pw_thread_loop_unlock(loop_);
      close();
      return BackendOpenStatus::Error;
    }
    loop_started_ = true;
    pw_thread_loop_unlock(loop_);

    // Wait until the virtual mic adapter + feed stream + link are streaming.
    std::unique_lock<std::mutex> lk(state_mu_);
    state_cv_.wait_for(lk, std::chrono::milliseconds(2000), [this]() {
      return ready_ || failed_;
    });
    if (!ready_ || failed_) {
      lk.unlock();
      std::fprintf(stderr, "[mic-pw] failed to bring up virtual microphone (ready=%d failed=%d)\n",
                   ready_ ? 1 : 0, failed_ ? 1 : 0);
      std::fflush(stderr);
      close();
      return BackendOpenStatus::Error;
    }
    healthy_.store(true);
    std::printf("[mic-pw] virtual microphone ready: %s (vnode=%u feed=%u)\n",
                kVirtualMicDescription, vnode_id_, stream_id_);
    std::fflush(stdout);
    return BackendOpenStatus::Ok;
  }

  void close() override {
    healthy_.store(false);
    if (loop_) {
      if (loop_started_) {
        pw_thread_loop_lock(loop_);
      }
      if (link_) {
        pw_proxy_destroy(link_);
        link_ = nullptr;
      }
      if (stream_) {
        if (stream_hook_added_) {
          spa_hook_remove(&stream_hook_);
          stream_hook_added_ = false;
        }
        pw_stream_destroy(stream_);
        stream_ = nullptr;
      }
      if (vnode_) {
        if (vnode_hook_added_) {
          spa_hook_remove(&vnode_hook_);
          vnode_hook_added_ = false;
        }
        pw_proxy_destroy(vnode_);
        vnode_ = nullptr;
      }
      if (registry_) {
        if (reg_hook_added_) {
          spa_hook_remove(&reg_hook_);
          reg_hook_added_ = false;
        }
        pw_proxy_destroy(reinterpret_cast<pw_proxy*>(registry_));
        registry_ = nullptr;
      }
      if (core_) {
        if (core_hook_added_) {
          spa_hook_remove(&core_hook_);
          core_hook_added_ = false;
        }
        pw_core_disconnect(core_);
        core_ = nullptr;
      }
      if (context_) {
        pw_context_destroy(context_);
        context_ = nullptr;
      }
      if (loop_started_) {
        pw_thread_loop_unlock(loop_);
        pw_thread_loop_stop(loop_);
        loop_started_ = false;
      }
      pw_thread_loop_destroy(loop_);
      loop_ = nullptr;
    }
    ports_.clear();
    vnode_id_ = PW_ID_ANY;
    stream_id_ = PW_ID_ANY;
    ready_ = false;
    failed_ = false;
    ring_ = nullptr;
  }

  bool is_healthy() const override { return healthy_.load(); }

 private:
  struct PortInfo {
    uint32_t port_id = PW_ID_ANY;
    uint32_t node_id = PW_ID_ANY;
    bool is_input = false;
  };

  void try_create_link_locked() {
    if (link_ || !core_ || vnode_id_ == PW_ID_ANY || stream_id_ == PW_ID_ANY) return;
    uint32_t vnode_in_port = PW_ID_ANY;
    uint32_t stream_out_port = PW_ID_ANY;
    for (const auto& p : ports_) {
      if (p.node_id == vnode_id_ && p.is_input) vnode_in_port = p.port_id;
      if (p.node_id == stream_id_ && !p.is_input) stream_out_port = p.port_id;
    }
    if (vnode_in_port == PW_ID_ANY || stream_out_port == PW_ID_ANY) return;

    const std::string out_node = std::to_string(stream_id_);
    const std::string out_port = std::to_string(stream_out_port);
    const std::string in_node = std::to_string(vnode_id_);
    const std::string in_port = std::to_string(vnode_in_port);
    pw_properties* lp = pw_properties_new(
        PW_KEY_LINK_OUTPUT_NODE, out_node.c_str(),
        PW_KEY_LINK_OUTPUT_PORT, out_port.c_str(),
        PW_KEY_LINK_INPUT_NODE, in_node.c_str(),
        PW_KEY_LINK_INPUT_PORT, in_port.c_str(),
        "object.linger", "false",
        nullptr);
    link_ = static_cast<pw_proxy*>(pw_core_create_object(
        core_, "link-factory", PW_TYPE_INTERFACE_Link, PW_VERSION_LINK, &lp->dict, 0));
    pw_properties_free(lp);
    if (!link_) {
      mark_failed();
    }
  }

  void mark_failed() {
    healthy_.store(false);
    {
      std::lock_guard<std::mutex> lk(state_mu_);
      failed_ = true;
    }
    state_cv_.notify_all();
  }

  static void on_core_error(void* ud, uint32_t id, int seq, int res, const char* msg) {
    (void)seq;
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    if (id == PW_ID_CORE) {
      std::fprintf(stderr, "[mic-pw] core error res=%d: %s\n", res, msg ? msg : "");
      std::fflush(stderr);
      self->mark_failed();
    }
  }

  static void on_vnode_bound(void* ud, uint32_t global_id) {
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    self->vnode_id_ = global_id;
    self->try_create_link_locked();
  }

  static void on_vnode_error(void* ud, int seq, int res, const char* msg) {
    (void)seq;
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    std::fprintf(stderr, "[mic-pw] vnode error res=%d: %s\n", res, msg ? msg : "");
    std::fflush(stderr);
    self->mark_failed();
  }

  static void on_vnode_removed(void* ud) {
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    self->mark_failed();
  }

  static void on_reg_global(void* ud,
                            uint32_t id,
                            uint32_t perms,
                            const char* type,
                            uint32_t version,
                            const spa_dict* props) {
    (void)perms;
    (void)version;
    if (!props || !type || std::strcmp(type, PW_TYPE_INTERFACE_Port) != 0) return;
    const char* nid_s = spa_dict_lookup(props, PW_KEY_NODE_ID);
    const char* dir = spa_dict_lookup(props, PW_KEY_PORT_DIRECTION);
    if (!nid_s || !dir) return;
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    const uint32_t nid = static_cast<uint32_t>(std::strtoul(nid_s, nullptr, 10));
    const bool is_input = (std::strcmp(dir, "in") == 0);
    self->ports_.push_back(PortInfo{id, nid, is_input});
    self->try_create_link_locked();
  }

  static void on_reg_global_remove(void* ud, uint32_t id) {
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    self->ports_.erase(
        std::remove_if(self->ports_.begin(), self->ports_.end(),
                       [id](const PortInfo& p) { return p.port_id == id; }),
        self->ports_.end());
  }

  static void on_stream_state_changed(void* ud,
                                      pw_stream_state old_state,
                                      pw_stream_state state,
                                      const char* error) {
    (void)old_state;
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    if (self->stream_) {
      const uint32_t sid = pw_stream_get_node_id(self->stream_);
      if (sid != PW_ID_ANY) {
        self->stream_id_ = sid;
        self->try_create_link_locked();
      }
    }
    if (state == PW_STREAM_STATE_STREAMING) {
      {
        std::lock_guard<std::mutex> lk(self->state_mu_);
        self->ready_ = true;
      }
      self->state_cv_.notify_all();
    } else if (state == PW_STREAM_STATE_ERROR) {
      std::fprintf(stderr, "[mic-pw] stream error: %s\n", error ? error : "unknown");
      std::fflush(stderr);
      self->mark_failed();
    }
  }

  static void on_stream_process(void* ud) {
    auto* self = static_cast<PipeWireMicBackend*>(ud);
    if (!self->stream_) return;
    pw_buffer* b = pw_stream_dequeue_buffer(self->stream_);
    if (!b) return;
    spa_buffer* buf = b->buffer;
    auto* dst = static_cast<int16_t*>(buf->datas[0].data);
    if (!dst) {
      pw_stream_queue_buffer(self->stream_, b);
      return;
    }
    const uint32_t max_frames = buf->datas[0].maxsize / static_cast<uint32_t>(sizeof(int16_t));
#if defined(PW_CHECK_VERSION) && PW_CHECK_VERSION(0, 3, 49)
    uint32_t n_frames = b->requested ? static_cast<uint32_t>(b->requested) : mic::kFrameSamples;
#else
    uint32_t n_frames = mic::kFrameSamples;
#endif
    if (n_frames == 0) n_frames = mic::kFrameSamples;
    if (n_frames > max_frames) n_frames = max_frames;

    if (self->ring_) {
      self->ring_->pop(dst, n_frames);
    } else {
      std::memset(dst, 0, n_frames * sizeof(int16_t));
    }
    buf->datas[0].chunk->offset = 0;
    buf->datas[0].chunk->stride = static_cast<int32_t>(sizeof(int16_t));
    buf->datas[0].chunk->size = n_frames * static_cast<uint32_t>(sizeof(int16_t));
    pw_stream_queue_buffer(self->stream_, b);
  }

  static constexpr pw_core_events kCoreEvents = {
      PW_VERSION_CORE_EVENTS,
      nullptr,  // info
      nullptr,  // done
      nullptr,  // ping
      on_core_error,
      nullptr,  // remove_id
      nullptr,  // bound_id
      nullptr,  // add_mem
      nullptr,  // remove_mem
      // Trailing optional fields (e.g. bound_props added in PipeWire 0.3.65) are zero-initialized.
  };

  static constexpr pw_proxy_events kVnodeProxyEvents = {
      PW_VERSION_PROXY_EVENTS,
      nullptr,  // destroy
      on_vnode_bound,
      on_vnode_removed,
      nullptr,  // done
      on_vnode_error,
      // Trailing optional fields (e.g. bound_props added in PipeWire 0.3.65) are zero-initialized.
  };

  static constexpr pw_registry_events kRegistryEvents = {
      PW_VERSION_REGISTRY_EVENTS,
      on_reg_global,
      on_reg_global_remove,
  };

  static constexpr pw_stream_events kStreamEvents = {
      PW_VERSION_STREAM_EVENTS,
      nullptr,  // destroy
      on_stream_state_changed,
      nullptr,  // control_info
      nullptr,  // io_changed
      nullptr,  // param_changed
      nullptr,  // add_buffer
      nullptr,  // remove_buffer
      on_stream_process,
      nullptr,  // drained
      nullptr,  // command
      nullptr,  // trigger_done
  };

  MicPcmRingBuffer* ring_ = nullptr;
  pw_thread_loop* loop_ = nullptr;
  bool loop_started_ = false;
  pw_context* context_ = nullptr;
  pw_core* core_ = nullptr;
  pw_registry* registry_ = nullptr;
  pw_proxy* vnode_ = nullptr;
  pw_stream* stream_ = nullptr;
  pw_proxy* link_ = nullptr;
  spa_hook core_hook_{};
  spa_hook reg_hook_{};
  spa_hook vnode_hook_{};
  spa_hook stream_hook_{};
  bool core_hook_added_ = false;
  bool reg_hook_added_ = false;
  bool vnode_hook_added_ = false;
  bool stream_hook_added_ = false;

  std::vector<PortInfo> ports_;
  uint32_t vnode_id_ = PW_ID_ANY;
  uint32_t stream_id_ = PW_ID_ANY;

  std::mutex state_mu_;
  std::condition_variable state_cv_;
  bool ready_ = false;
  bool failed_ = false;
  std::atomic<bool> healthy_{false};
};

#endif  // LDQ_HAVE_PIPEWIRE

// Legacy PulseAudio fallback (used when PipeWire daemon is not running).
class PulseAudioMicBackend final : public IAudioMicBackend {
 public:
  ~PulseAudioMicBackend() override { close(); }

  const char* name() const override { return "pulseaudio"; }

  BackendOpenStatus open(MicPcmRingBuffer* ring) override {
    close();
    ring_ = ring;

    ml_ = pa_threaded_mainloop_new();
    if (!ml_) return BackendOpenStatus::Error;

    pa_threaded_mainloop_lock(ml_);
    ctx_ = pa_context_new(pa_threaded_mainloop_get_api(ml_), "ldq-remote-streamer-mic");
    if (!ctx_) {
      pa_threaded_mainloop_unlock(ml_);
      close();
      return BackendOpenStatus::Error;
    }
    pa_context_set_state_callback(ctx_, on_context_state, this);
    if (pa_context_connect(ctx_, nullptr, PA_CONTEXT_NOFLAGS, nullptr) < 0) {
      pa_threaded_mainloop_unlock(ml_);
      close();
      return BackendOpenStatus::Unavailable;
    }
    if (pa_threaded_mainloop_start(ml_) < 0) {
      pa_threaded_mainloop_unlock(ml_);
      close();
      return BackendOpenStatus::Error;
    }
    ml_started_ = true;

    // Wait for PA_CONTEXT_READY.
    while (true) {
      const pa_context_state_t st = pa_context_get_state(ctx_);
      if (st == PA_CONTEXT_READY) break;
      if (!PA_CONTEXT_IS_GOOD(st)) {
        pa_threaded_mainloop_unlock(ml_);
        close();
        return BackendOpenStatus::Unavailable;
      }
      pa_threaded_mainloop_wait(ml_);
    }

    // Record current default sink so creating the internal null sink cannot steal @DEFAULT_SINK@.
    {
      ServerInfoCtx info{this, {}};
      pa_operation* op = pa_context_get_server_info(ctx_, on_server_info, &info);
      wait_op_locked(op);
      prev_default_sink_ = info.default_sink;
    }

    // Clean up any stale modules left behind by an abrupt crash.
    {
      StaleModulesCtx stale{this, {}};
      pa_operation* op = pa_context_get_module_info_list(ctx_, on_module_info, &stale);
      wait_op_locked(op);
      for (uint32_t idx : stale.indices) {
        pa_operation* uop = pa_context_unload_module(ctx_, idx, on_success_cb, this);
        wait_op_locked(uop);
      }
    }

    // 1. Load internal null sink.
    {
      LoadModCtx lm{this, PA_INVALID_INDEX};
      const std::string args =
          std::string("sink_name=") + kPulseInternalSinkName +
          " sink_properties=device.description=\"LDQ_Remote_Mic_Internal\""
          " rate=16000 channels=1 channel_map=mono";
      pa_operation* op = pa_context_load_module(ctx_, "module-null-sink", args.c_str(), on_module_loaded, &lm);
      wait_op_locked(op);
      null_sink_module_ = lm.index;
    }
    if (null_sink_module_ == PA_INVALID_INDEX) {
      pa_threaded_mainloop_unlock(ml_);
      close();
      return BackendOpenStatus::Error;
    }

    // 2. Expose the null sink's monitor as a genuine microphone source.
    {
      LoadModCtx lm{this, PA_INVALID_INDEX};
      const std::string args =
          std::string("master=") + kPulseInternalSinkName + ".monitor"
          " source_name=" + kVirtualMicNodeName +
          " source_properties=device.description=\"" + kVirtualMicDescription + "\""
          " rate=16000 channels=1 channel_map=mono remix=no";
      pa_operation* op = pa_context_load_module(ctx_, "module-remap-source", args.c_str(), on_module_loaded, &lm);
      wait_op_locked(op);
      remap_source_module_ = lm.index;
    }
    if (remap_source_module_ == PA_INVALID_INDEX) {
      pa_threaded_mainloop_unlock(ml_);
      close();
      return BackendOpenStatus::Error;
    }

    // Restore original default sink if PulseAudio auto-switched to our null sink.
    if (!prev_default_sink_.empty() && prev_default_sink_ != kPulseInternalSinkName) {
      pa_operation* op = pa_context_set_default_sink(ctx_, prev_default_sink_.c_str(), on_success_cb, this);
      wait_op_locked(op);
    }

    // 3. Connect playback stream strictly to our internal null sink (PA_STREAM_DONT_MOVE).
    pa_sample_spec ss{};
    ss.format = PA_SAMPLE_S16LE;
    ss.rate = mic::kSampleRate;
    ss.channels = 1;
    pa_channel_map cm{};
    pa_channel_map_init_mono(&cm);

    stream_ = pa_stream_new(ctx_, "LDQ Remote Microphone Feed", &ss, &cm);
    if (!stream_) {
      pa_threaded_mainloop_unlock(ml_);
      close();
      return BackendOpenStatus::Error;
    }
    pa_stream_set_state_callback(stream_, on_stream_state, this);
    pa_stream_set_write_callback(stream_, on_stream_write, this);

    pa_buffer_attr attr{};
    attr.maxlength = static_cast<uint32_t>(mic::kFrameBytes * 6);
    attr.tlength = static_cast<uint32_t>(mic::kFrameBytes * 3);
    attr.prebuf = 0;
    attr.minreq = static_cast<uint32_t>(mic::kFrameBytes);
    attr.fragsize = static_cast<uint32_t>(-1);

    const pa_stream_flags_t flags = static_cast<pa_stream_flags_t>(
        PA_STREAM_ADJUST_LATENCY | PA_STREAM_DONT_MOVE);
    if (pa_stream_connect_playback(stream_, kPulseInternalSinkName, &attr, flags, nullptr, nullptr) < 0) {
      pa_threaded_mainloop_unlock(ml_);
      close();
      return BackendOpenStatus::Error;
    }

    while (true) {
      const pa_stream_state_t sst = pa_stream_get_state(stream_);
      if (sst == PA_STREAM_READY) break;
      if (!PA_STREAM_IS_GOOD(sst)) {
        pa_threaded_mainloop_unlock(ml_);
        close();
        return BackendOpenStatus::Error;
      }
      pa_threaded_mainloop_wait(ml_);
    }

    healthy_.store(true);
    pa_threaded_mainloop_unlock(ml_);
    std::printf("[mic-pa] virtual microphone ready: %s (null_mod=%u remap_mod=%u)\n",
                kVirtualMicDescription, null_sink_module_, remap_source_module_);
    std::fflush(stdout);
    return BackendOpenStatus::Ok;
  }

  void close() override {
    healthy_.store(false);
    if (ml_) {
      if (ml_started_) {
        pa_threaded_mainloop_lock(ml_);
      }
      if (stream_) {
        pa_stream_set_state_callback(stream_, nullptr, nullptr);
        pa_stream_set_write_callback(stream_, nullptr, nullptr);
        pa_stream_disconnect(stream_);
        pa_stream_unref(stream_);
        stream_ = nullptr;
      }
      if (ctx_ && pa_context_get_state(ctx_) == PA_CONTEXT_READY) {
        if (remap_source_module_ != PA_INVALID_INDEX) {
          pa_operation* op = pa_context_unload_module(ctx_, remap_source_module_, on_success_cb, this);
          wait_op_locked(op);
          remap_source_module_ = PA_INVALID_INDEX;
        }
        if (null_sink_module_ != PA_INVALID_INDEX) {
          pa_operation* op = pa_context_unload_module(ctx_, null_sink_module_, on_success_cb, this);
          wait_op_locked(op);
          null_sink_module_ = PA_INVALID_INDEX;
        }
      } else {
        remap_source_module_ = PA_INVALID_INDEX;
        null_sink_module_ = PA_INVALID_INDEX;
      }
      if (ctx_) {
        pa_context_set_state_callback(ctx_, nullptr, nullptr);
        pa_context_disconnect(ctx_);
        pa_context_unref(ctx_);
        ctx_ = nullptr;
      }
      if (ml_started_) {
        pa_threaded_mainloop_unlock(ml_);
        pa_threaded_mainloop_stop(ml_);
        ml_started_ = false;
      }
      pa_threaded_mainloop_free(ml_);
      ml_ = nullptr;
    }
    prev_default_sink_.clear();
    ring_ = nullptr;
  }

  bool is_healthy() const override { return healthy_.load(); }

 private:
  struct ServerInfoCtx {
    PulseAudioMicBackend* self;
    std::string default_sink;
  };
  struct StaleModulesCtx {
    PulseAudioMicBackend* self;
    std::vector<uint32_t> indices;
  };
  struct LoadModCtx {
    PulseAudioMicBackend* self;
    uint32_t index;
  };

  void wait_op_locked(pa_operation* op) {
    if (!op) return;
    while (pa_operation_get_state(op) == PA_OPERATION_RUNNING &&
           ctx_ && PA_CONTEXT_IS_GOOD(pa_context_get_state(ctx_))) {
      pa_threaded_mainloop_wait(ml_);
    }
    pa_operation_unref(op);
  }

  static void on_context_state(pa_context* c, void* ud) {
    auto* self = static_cast<PulseAudioMicBackend*>(ud);
    const pa_context_state_t st = pa_context_get_state(c);
    if (st == PA_CONTEXT_FAILED || st == PA_CONTEXT_TERMINATED) {
      self->healthy_.store(false);
    }
    pa_threaded_mainloop_signal(self->ml_, 0);
  }

  static void on_stream_state(pa_stream* s, void* ud) {
    auto* self = static_cast<PulseAudioMicBackend*>(ud);
    const pa_stream_state_t st = pa_stream_get_state(s);
    if (st == PA_STREAM_FAILED || st == PA_STREAM_TERMINATED) {
      self->healthy_.store(false);
    }
    pa_threaded_mainloop_signal(self->ml_, 0);
  }

  static void on_stream_write(pa_stream* s, size_t nbytes, void* ud) {
    auto* self = static_cast<PulseAudioMicBackend*>(ud);
    size_t remaining = nbytes;
    while (remaining >= sizeof(int16_t)) {
      void* buf = nullptr;
      size_t chunk_bytes = remaining;
      if (pa_stream_begin_write(s, &buf, &chunk_bytes) < 0 || !buf || chunk_bytes < sizeof(int16_t)) {
        break;
      }
      const size_t samples = chunk_bytes / sizeof(int16_t);
      const size_t write_bytes = samples * sizeof(int16_t);
      if (self->ring_) {
        self->ring_->pop(static_cast<int16_t*>(buf), samples);
      } else {
        std::memset(buf, 0, write_bytes);
      }
      if (pa_stream_write(s, buf, write_bytes, nullptr, 0, PA_SEEK_RELATIVE) < 0) {
        self->healthy_.store(false);
        break;
      }
      remaining = (remaining > write_bytes) ? (remaining - write_bytes) : 0;
    }
  }

  static void on_server_info(pa_context*, const pa_server_info* info, void* ud) {
    auto* ctx = static_cast<ServerInfoCtx*>(ud);
    if (info && info->default_sink_name) {
      ctx->default_sink = info->default_sink_name;
    }
    pa_threaded_mainloop_signal(ctx->self->ml_, 0);
  }

  static void on_module_info(pa_context*, const pa_module_info* info, int eol, void* ud) {
    auto* ctx = static_cast<StaleModulesCtx*>(ud);
    if (eol > 0) {
      pa_threaded_mainloop_signal(ctx->self->ml_, 0);
      return;
    }
    if (info && info->argument) {
      const std::string arg(info->argument);
      if (arg.find(kPulseInternalSinkName) != std::string::npos ||
          arg.find(std::string("source_name=") + kVirtualMicNodeName) != std::string::npos) {
        ctx->indices.push_back(info->index);
      }
    }
  }

  static void on_module_loaded(pa_context*, uint32_t idx, void* ud) {
    auto* ctx = static_cast<LoadModCtx*>(ud);
    ctx->index = idx;
    pa_threaded_mainloop_signal(ctx->self->ml_, 0);
  }

  static void on_success_cb(pa_context*, int, void* ud) {
    auto* self = static_cast<PulseAudioMicBackend*>(ud);
    pa_threaded_mainloop_signal(self->ml_, 0);
  }

  MicPcmRingBuffer* ring_ = nullptr;
  pa_threaded_mainloop* ml_ = nullptr;
  bool ml_started_ = false;
  pa_context* ctx_ = nullptr;
  pa_stream* stream_ = nullptr;
  uint32_t null_sink_module_ = PA_INVALID_INDEX;
  uint32_t remap_source_module_ = PA_INVALID_INDEX;
  std::string prev_default_sink_;
  std::atomic<bool> healthy_{false};
};

}  // namespace

struct MicrophoneSink::Impl {
  MicPcmRingBuffer ring;
  std::unique_ptr<IAudioMicBackend> backend;
  OpusDecoder* opus_dec = nullptr;
  int16_t opus_pcm[mic::kFrameSamples]{};
  int lease_fd = -1;
  uint32_t request = 0;
  uint8_t codec = mic::CODEC_PCM;
  int64_t deadline_ms = 0;
  int64_t last_reply_ms = 0;

  bool acquire_lease() {
    if (lease_fd >= 0) return true;
    const std::string path = mic_lock_file_path();
    int fd = ::open(path.c_str(), O_CREAT | O_RDWR | O_CLOEXEC, 0600);
    if (fd < 0) return false;
    if (::flock(fd, LOCK_EX | LOCK_NB) != 0) {
      ::close(fd);
      return false;
    }
    lease_fd = fd;
    return true;
  }

  void release_lease() {
    if (lease_fd >= 0) {
      ::flock(lease_fd, LOCK_UN);
      ::close(lease_fd);
      lease_fd = -1;
    }
  }

  void close() {
    if (backend) {
      backend->close();
      backend.reset();
    }
    if (opus_dec) {
      opus_decoder_destroy(opus_dec);
      opus_dec = nullptr;
    }
    ring.reset();
    release_lease();
    codec = mic::CODEC_PCM;
  }

  mic::MicrophoneStatus open() {
    if (!acquire_lease()) return mic::BUSY;
    if (codec == mic::CODEC_OPUS) {
      int err = OPUS_OK;
      opus_dec = opus_decoder_create(static_cast<opus_int32>(mic::kSampleRate), 1, &err);
      if (err != OPUS_OK || !opus_dec) {
        opus_dec = nullptr;
        return mic::DEVICE_ERROR;
      }
    }

    ring.reset();
    bool saw_audio_daemon = false;

#ifdef LDQ_HAVE_PIPEWIRE
    {
      auto pw = std::make_unique<PipeWireMicBackend>();
      const BackendOpenStatus st = pw->open(&ring);
      if (st == BackendOpenStatus::Ok) {
        backend = std::move(pw);
        return mic::READY;
      }
      if (st == BackendOpenStatus::Error) {
        saw_audio_daemon = true;
      }
    }
#endif

    {
      auto pa = std::make_unique<PulseAudioMicBackend>();
      const BackendOpenStatus st = pa->open(&ring);
      if (st == BackendOpenStatus::Ok) {
        backend = std::move(pa);
        return mic::READY;
      }
      if (st == BackendOpenStatus::Error) {
        saw_audio_daemon = true;
      }
    }

    return saw_audio_daemon ? mic::DEVICE_ERROR : mic::NO_CABLE;
  }
};

MicrophoneSink::MicrophoneSink() : impl_(std::make_unique<Impl>()) {}

MicrophoneSink::~MicrophoneSink() {
  close();
}

bool MicrophoneSink::active() const {
  return impl_ && impl_->backend != nullptr;
}

const char* MicrophoneSink::active_backend_name() const {
  return (impl_ && impl_->backend) ? impl_->backend->name() : "none";
}

void MicrophoneSink::close() {
  if (impl_) impl_->close();
}

void MicrophoneSink::expire(int64_t now_ms) {
  if (active() && now_ms >= impl_->deadline_ms) {
    close();
  }
}

void MicrophoneSink::receive(uint8_t type, const std::vector<uint8_t>& body, const StatusReply& reply) {
  receive_at(type, body, monotonic_now_ms(), reply);
}

void MicrophoneSink::receive_at(uint8_t type,
                                const std::vector<uint8_t>& body,
                                int64_t now_ms,
                                const StatusReply& reply) {
  if (body.size() < 4) return;
  const uint32_t request = read_u32be(body.data());
  expire(now_ms);

  if (type == MSG_MIC_CONTROL) {
    if ((body.size() != 5 && body.size() != 6) || body[4] > 1) return;
    if (!body[4]) {
      if (request == impl_->request) close();
      return;
    }
    const uint8_t requested_codec =
        (body.size() == 6) ? body[5] : static_cast<uint8_t>(mic::CODEC_PCM);
    if (requested_codec != mic::CODEC_PCM && requested_codec != mic::CODEC_OPUS) {
      if (reply) reply(request, mic::DEVICE_ERROR);
      return;
    }
    if (active() && request == impl_->request) return;
    close();
    impl_->request = request;
    impl_->codec = requested_codec;
    const mic::MicrophoneStatus result = impl_->open();
    if (result != mic::READY) close();
    const int64_t reply_now = monotonic_now_ms();
    impl_->last_reply_ms = reply_now;
    impl_->deadline_ms = reply_now + mic::kTimeoutMs;
    if (reply) reply(request, result);
    return;
  }

  if (type != MSG_MIC_FRAME || !active() || request != impl_->request) return;

  if (!impl_->backend->is_healthy()) {
    close();
    if (reply) reply(request, mic::DEVICE_ERROR);
    return;
  }

  const int16_t* pcm_samples = nullptr;
  int16_t pcm_aligned[mic::kFrameSamples]{};
  if (impl_->codec == mic::CODEC_OPUS) {
    const size_t payload_len = body.size() - 4;
    if (!impl_->opus_dec || payload_len == 0 || payload_len > mic::kMaxOpusFrameBytes) return;
    const int decoded = opus_decode(
        impl_->opus_dec,
        body.data() + 4,
        static_cast<opus_int32>(payload_len),
        impl_->opus_pcm,
        static_cast<int>(mic::kFrameSamples),
        0);
    if (decoded != static_cast<int>(mic::kFrameSamples)) return;
    pcm_samples = impl_->opus_pcm;
  } else {
    if (body.size() != 4 + mic::kFrameBytes) return;
    std::memcpy(pcm_aligned, body.data() + 4, mic::kFrameBytes);
    pcm_samples = pcm_aligned;
  }

  impl_->ring.push(pcm_samples, mic::kFrameSamples);
  impl_->deadline_ms = now_ms + mic::kTimeoutMs;
  if (now_ms - impl_->last_reply_ms >= mic::kHeartbeatIntervalMs) {
    impl_->last_reply_ms = now_ms;
    if (reply) reply(request, mic::READY);
  }
}

int run_microphone_sink_self_test() {
  std::printf("[mic-self-test] running ring buffer + protocol + live backend tests...\n");

  // 1. Ring buffer prefill, fade-in, fade-out, and overrun cap checks.
  {
    MicPcmRingBuffer ring;
    std::vector<int16_t> frame(mic::kFrameSamples, 10000);
    std::vector<int16_t> out(mic::kFrameSamples, 123);

    // Before prefill (only 1 frame pushed), pop emits silence.
    ring.push(frame.data(), mic::kFrameSamples);
    ring.pop(out.data(), mic::kFrameSamples);
    for (int16_t s : out) {
      if (s != 0) {
        std::fprintf(stderr, "[mic-self-test] FAIL: expected silence before prefill\n");
        return 1;
      }
    }

    // Second frame triggers prefill; pop starts with smooth fade-in up to 10000.
    ring.push(frame.data(), mic::kFrameSamples);
    ring.pop(out.data(), mic::kFrameSamples);
    if (!(out[0] > 0 && out[0] < 1000 && out[MicPcmRingBuffer::kFadeSamples] == 10000)) {
      std::fprintf(stderr, "[mic-self-test] FAIL: unexpected fade-in curve (%d .. %d)\n",
                   out[0], out[MicPcmRingBuffer::kFadeSamples]);
      return 1;
    }

    // Drain remaining frame cleanly, then next pop underruns with smooth fade-out.
    ring.pop(out.data(), mic::kFrameSamples);
    if (out[mic::kFrameSamples - 1] != 10000) {
      std::fprintf(stderr, "[mic-self-test] FAIL: expected full amplitude on 2nd frame\n");
      return 1;
    }
    ring.pop(out.data(), mic::kFrameSamples);
    if (!(out[0] > 9000 && out[MicPcmRingBuffer::kFadeSamples - 1] == 0 &&
          out[mic::kFrameSamples - 1] == 0)) {
      std::fprintf(stderr, "[mic-self-test] FAIL: unexpected fade-out curve (%d .. %d)\n",
                   out[0], out[MicPcmRingBuffer::kFadeSamples - 1]);
      return 1;
    }

    // Overrun trimming keeps queue bounded <= kTrimTargetSamples.
    ring.reset();
    for (int i = 0; i < 10; ++i) {
      ring.push(frame.data(), mic::kFrameSamples);
    }
    if (ring.queued_samples() > MicPcmRingBuffer::kMaxBurstSamples) {
      std::fprintf(stderr, "[mic-self-test] FAIL: overrun cap violated (%zu)\n", ring.queued_samples());
      return 1;
    }
  }

  // 2. Live backend test (PCM + Opus decode + BUSY lease + heartbeat + timeout expiry).
  {
    MicrophoneSink sink1;
    std::vector<std::pair<uint32_t, uint8_t>> replies;
    auto collect = [&](uint32_t req, uint8_t st) { replies.emplace_back(req, st); };

    // Unsupported codec rejected with DEVICE_ERROR.
    std::vector<uint8_t> bad_codec = {0, 0, 0, 1, 1, 9};
    sink1.receive(MSG_MIC_CONTROL, bad_codec, collect);
    if (replies.size() != 1 || replies[0].second != mic::DEVICE_ERROR || sink1.active()) {
      std::fprintf(stderr, "[mic-self-test] FAIL: unsupported codec should return DEVICE_ERROR\n");
      return 1;
    }
    replies.clear();

    // Open PCM stream.
    std::vector<uint8_t> start_pcm = {0, 0, 0, 2, 1};
    sink1.receive(MSG_MIC_CONTROL, start_pcm, collect);
    if (replies.size() != 1) {
      std::fprintf(stderr, "[mic-self-test] FAIL: missing READY reply\n");
      return 1;
    }
    if (replies[0].second != mic::READY) {
      std::fprintf(stderr, "[mic-self-test] FAIL: open PCM returned status=%u (need audio daemon)\n",
                   replies[0].second);
      return 1;
    }
    std::printf("[mic-self-test] opened PCM backend=%s\n", sink1.active_backend_name());

    // Second concurrent sink must receive BUSY.
    MicrophoneSink sink2;
    std::vector<std::pair<uint32_t, uint8_t>> replies2;
    sink2.receive(MSG_MIC_CONTROL, start_pcm, [&](uint32_t req, uint8_t st) {
      replies2.emplace_back(req, st);
    });
    if (replies2.size() != 1 || replies2[0].second != mic::BUSY || sink2.active()) {
      std::fprintf(stderr, "[mic-self-test] FAIL: concurrent sink expected BUSY\n");
      return 1;
    }

    // Feed 30 PCM frames (600 ms) of 440 Hz tone and verify 500 ms READY heartbeat.
    replies.clear();
    int64_t sim_now = monotonic_now_ms();
    std::vector<uint8_t> pcm_pkt(4 + mic::kFrameBytes);
    write_u32be(pcm_pkt.data(), 2);
    double phase = 0.0;
    for (int f = 0; f < 30; ++f) {
      auto* dst = reinterpret_cast<int16_t*>(pcm_pkt.data() + 4);
      for (uint32_t i = 0; i < mic::kFrameSamples; ++i) {
        dst[i] = static_cast<int16_t>(std::sin(phase) * 16000.0);
        phase += 2.0 * M_PI * 440.0 / static_cast<double>(mic::kSampleRate);
      }
      sim_now += 20;
      sink1.receive_at(MSG_MIC_FRAME, pcm_pkt, sim_now, collect);
    }
    if (replies.empty() || replies.back().second != mic::READY) {
      std::fprintf(stderr, "[mic-self-test] FAIL: expected READY heartbeat after >=500ms\n");
      return 1;
    }

    // Timeout expiry closes the sink cleanly.
    sink1.expire(sim_now + mic::kTimeoutMs + 1);
    if (sink1.active()) {
      std::fprintf(stderr, "[mic-self-test] FAIL: sink did not expire after timeout\n");
      return 1;
    }

    // Open Opus stream and decode real Opus packets.
    replies.clear();
    std::vector<uint8_t> start_opus = {0, 0, 0, 3, 1, mic::CODEC_OPUS};
    sink1.receive(MSG_MIC_CONTROL, start_opus, collect);
    if (replies.size() != 1 || replies[0].second != mic::READY || !sink1.active()) {
      std::fprintf(stderr, "[mic-self-test] FAIL: open Opus returned status=%u\n",
                   replies.empty() ? 0U : replies[0].second);
      return 1;
    }
    int oerr = OPUS_OK;
    OpusEncoder* enc = opus_encoder_create(static_cast<opus_int32>(mic::kSampleRate), 1,
                                           OPUS_APPLICATION_VOIP, &oerr);
    if (!enc || oerr != OPUS_OK) {
      std::fprintf(stderr, "[mic-self-test] FAIL: opus_encoder_create failed\n");
      return 1;
    }
    opus_encoder_ctl(enc, OPUS_SET_BITRATE(mic::kOpusBitrateBps));
    int16_t raw[mic::kFrameSamples]{};
    uint8_t encoded[mic::kMaxOpusFrameBytes]{};
    for (int f = 0; f < 5; ++f) {
      for (uint32_t i = 0; i < mic::kFrameSamples; ++i) {
        raw[i] = static_cast<int16_t>(std::sin(phase) * 16000.0);
        phase += 2.0 * M_PI * 440.0 / static_cast<double>(mic::kSampleRate);
      }
      int n = opus_encode(enc, raw, static_cast<int>(mic::kFrameSamples), encoded, sizeof(encoded));
      if (n <= 0) {
        opus_encoder_destroy(enc);
        std::fprintf(stderr, "[mic-self-test] FAIL: opus_encode failed\n");
        return 1;
      }
      std::vector<uint8_t> opus_pkt(4 + static_cast<size_t>(n));
      write_u32be(opus_pkt.data(), 3);
      std::memcpy(opus_pkt.data() + 4, encoded, static_cast<size_t>(n));
      sink1.receive(MSG_MIC_FRAME, opus_pkt, collect);
    }
    opus_encoder_destroy(enc);

    // Explicit stop closes cleanly.
    std::vector<uint8_t> stop_opus = {0, 0, 0, 3, 0};
    sink1.receive(MSG_MIC_CONTROL, stop_opus, collect);
    if (sink1.active()) {
      std::fprintf(stderr, "[mic-self-test] FAIL: stop did not close sink\n");
      return 1;
    }
  }

  std::printf("[mic-self-test] PASS\n");
  return 0;
}

}  // namespace ldq::linux_streamer
