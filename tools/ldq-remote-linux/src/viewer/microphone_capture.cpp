#include "microphone_capture.hpp"

#include <algorithm>
#include <cstring>
#include <string_view>

namespace ldq_viewer {

MicrophoneCapture::~MicrophoneCapture() {
  if (stream_) {
    pa_stream_disconnect(stream_);
    pa_stream_unref(stream_);
  }
  if (context_) {
    pa_context_disconnect(context_);
    pa_context_unref(context_);
  }
  if (loop_) pa_mainloop_free(loop_);
}

bool MicrophoneCapture::start() {
  loop_ = pa_mainloop_new();
  if (!loop_) return false;
  context_ = pa_context_new(pa_mainloop_get_api(loop_), "LDQ Remote Viewer");
  return context_ && pa_context_connect(context_, nullptr, PA_CONTEXT_NOAUTOSPAWN, nullptr) >= 0;
}

bool MicrophoneCapture::poll(const std::function<void(const Frame&)>& emit) {
  if (pa_mainloop_iterate(loop_, 0, nullptr) < 0) return false;
  auto state = pa_context_get_state(context_);
  if (state != PA_CONTEXT_READY) return PA_CONTEXT_IS_GOOD(state);
  if (!stream_) {
    pa_sample_spec spec{PA_SAMPLE_S16LE, 16000, 1};
    stream_ = pa_stream_new(context_, "LDQ Microphone", &spec, nullptr);
    pa_buffer_attr attr{4 * 640, UINT32_MAX, UINT32_MAX, UINT32_MAX, 640};
    return stream_ && pa_stream_connect_record(stream_, nullptr, &attr, PA_STREAM_ADJUST_LATENCY) >= 0;
  }
  auto s = pa_stream_get_state(stream_);
  if (s != PA_STREAM_READY) return PA_STREAM_IS_GOOD(s);
  const char* source = pa_stream_get_device_name(stream_);
  if (!source || std::string_view(source).ends_with(".monitor")) return false;

  while (pa_stream_readable_size(stream_) > 0) {
    const void* data = nullptr;
    size_t len = 0;
    if (pa_stream_peek(stream_, &data, &len) < 0) return false;
    if (len == 0) break;
    const auto* bytes = static_cast<const uint8_t*>(data);
    while (bytes && len > 0) {
      size_t n = std::min(len, frame_.size() - used_);
      std::memcpy(frame_.data() + used_, bytes, n);
      bytes += n;
      used_ += n;
      len -= n;
      if (used_ == frame_.size()) {
        emit(frame_);
        used_ = 0;
      }
    }
    if (pa_stream_drop(stream_) < 0) return false;
  }
  return true;
}

}  // namespace ldq_viewer
