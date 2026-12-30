#include "microphone_capture.hpp"

#include <algorithm>
#include <cstring>
#include <string_view>

namespace ldq_viewer {

MicrophoneCapture::~MicrophoneCapture() {
  stop();
}

void MicrophoneCapture::stop() {
  if (loop_) {
    if (started_) {
      pa_threaded_mainloop_lock(loop_);
      if (stream_) {
        pa_stream_set_state_callback(stream_, nullptr, nullptr);
        pa_stream_set_read_callback(stream_, nullptr, nullptr);
        pa_stream_disconnect(stream_);
      }
      if (context_) {
        pa_context_set_state_callback(context_, nullptr, nullptr);
        pa_context_disconnect(context_);
      }
      pa_threaded_mainloop_unlock(loop_);
      pa_threaded_mainloop_stop(loop_);
      started_ = false;
    }
    if (stream_) {
      pa_stream_unref(stream_);
      stream_ = nullptr;
    }
    if (context_) {
      pa_context_unref(context_);
      context_ = nullptr;
    }
    pa_threaded_mainloop_free(loop_);
    loop_ = nullptr;
  }
  emit_ = nullptr;
  used_ = 0;
}

bool MicrophoneCapture::start(Emit emit) {
  stop();
  failed_.store(false);
  emit_ = std::move(emit);
  loop_ = pa_threaded_mainloop_new();
  if (!loop_) {
    stop();
    return false;
  }
  pa_mainloop_api* api = pa_threaded_mainloop_get_api(loop_);
  context_ = pa_context_new(api, "LDQ Remote Viewer");
  if (!context_) {
    stop();
    return false;
  }
  pa_context_set_state_callback(context_, &MicrophoneCapture::onContextState, this);
  if (pa_context_connect(context_, nullptr, PA_CONTEXT_NOAUTOSPAWN, nullptr) < 0) {
    stop();
    return false;
  }
  if (pa_threaded_mainloop_start(loop_) < 0) {
    stop();
    return false;
  }
  started_ = true;
  return true;
}

void MicrophoneCapture::onContextState(pa_context* ctx, void* userdata) {
  static_cast<MicrophoneCapture*>(userdata)->handleContextState(ctx);
}

void MicrophoneCapture::onStreamState(pa_stream* stream, void* userdata) {
  static_cast<MicrophoneCapture*>(userdata)->handleStreamState(stream);
}

void MicrophoneCapture::onStreamRead(pa_stream* stream, size_t /*nbytes*/, void* userdata) {
  static_cast<MicrophoneCapture*>(userdata)->handleStreamRead(stream);
}

void MicrophoneCapture::handleContextState(pa_context* ctx) {
  const auto state = pa_context_get_state(ctx);
  if (state == PA_CONTEXT_READY) {
    if (stream_) return;
    pa_sample_spec spec{PA_SAMPLE_S16LE, 16000, 1};
    stream_ = pa_stream_new(ctx, "LDQ Microphone", &spec, nullptr);
    if (!stream_) {
      failed_.store(true);
      return;
    }
    pa_stream_set_state_callback(stream_, &MicrophoneCapture::onStreamState, this);
    pa_stream_set_read_callback(stream_, &MicrophoneCapture::onStreamRead, this);
    pa_buffer_attr attr{4 * 640, UINT32_MAX, UINT32_MAX, UINT32_MAX, 640};
    if (pa_stream_connect_record(stream_, nullptr, &attr, PA_STREAM_ADJUST_LATENCY) < 0) {
      failed_.store(true);
    }
  } else if (!PA_CONTEXT_IS_GOOD(state)) {
    failed_.store(true);
  }
}

void MicrophoneCapture::handleStreamState(pa_stream* stream) {
  const auto state = pa_stream_get_state(stream);
  if (state == PA_STREAM_READY) {
    const char* source = pa_stream_get_device_name(stream);
    if (!source || std::string_view(source).ends_with(".monitor")) {
      failed_.store(true);
    }
  } else if (!PA_STREAM_IS_GOOD(state)) {
    failed_.store(true);
  }
}

void MicrophoneCapture::handleStreamRead(pa_stream* stream) {
  if (failed_.load() || !emit_) return;
  while (pa_stream_readable_size(stream) > 0) {
    const void* data = nullptr;
    size_t len = 0;
    if (pa_stream_peek(stream, &data, &len) < 0) {
      failed_.store(true);
      return;
    }
    if (len == 0) break;
    if (!data) {
      // Buffer hole: fill silence rather than dereferencing null.
      size_t rem = len;
      while (rem > 0) {
        const size_t n = std::min(rem, frame_.size() - used_);
        std::memset(frame_.data() + used_, 0, n);
        used_ += n;
        rem -= n;
        if (used_ == frame_.size()) {
          emit_(frame_);
          used_ = 0;
        }
      }
    } else {
      const auto* bytes = static_cast<const uint8_t*>(data);
      while (len > 0) {
        const size_t n = std::min(len, frame_.size() - used_);
        std::memcpy(frame_.data() + used_, bytes, n);
        bytes += n;
        used_ += n;
        len -= n;
        if (used_ == frame_.size()) {
          emit_(frame_);
          used_ = 0;
        }
      }
    }
    if (pa_stream_drop(stream) < 0) {
      failed_.store(true);
      return;
    }
  }
}

}  // namespace ldq_viewer
