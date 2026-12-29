#include "video_encoder.hpp"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <cmath>
#include <condition_variable>
#include <cstdio>
#include <cstring>
#include <dlfcn.h>
#if defined(__SSE2__)
#include <emmintrin.h>
#endif
#include <filesystem>
#include <fstream>
#include <mutex>
#include <sstream>
#include <thread>
#include <unistd.h>

extern "C" {
#include <libavutil/imgutils.h>
}

namespace ldq::linux_streamer {

namespace {

std::string trim_copy(const std::string& s) {
  size_t b = 0;
  size_t e = s.size();
  while (b < e && std::isspace(static_cast<unsigned char>(s[b]))) ++b;
  while (e > b && std::isspace(static_cast<unsigned char>(s[e - 1]))) --e;
  return s.substr(b, e - b);
}

std::string lower_copy(const std::string& s) {
  std::string out = s;
  for (char& ch : out) {
    ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
  }
  return out;
}

std::string json_escape_enc(const std::string& s) {
  std::string out;
  out.reserve(s.size() + 8);
  for (char c : s) {
    switch (c) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default:
        if (static_cast<unsigned char>(c) >= 0x20) out.push_back(c);
        break;
    }
  }
  return out;
}

std::string read_first_line(const std::filesystem::path& p) {
  std::ifstream ifs(p);
  if (!ifs.is_open()) return {};
  std::string line;
  std::getline(ifs, line);
  return trim_copy(line);
}

std::string drm_render_driver_name(const std::string& render_name) {
  std::error_code ec;
  const std::filesystem::path dev_dir = std::filesystem::path("/sys/class/drm") / render_name / "device";
  const std::filesystem::path driver_link = dev_dir / "driver";
  if (std::filesystem::exists(driver_link, ec)) {
    const std::string drv = std::filesystem::canonical(driver_link, ec).filename().string();
    if (!ec && !drv.empty()) return lower_copy(drv);
  }
  std::ifstream uev(dev_dir / "uevent");
  std::string line;
  while (std::getline(uev, line)) {
    if (line.rfind("DRIVER=", 0) == 0) {
      return lower_copy(trim_copy(line.substr(7)));
    }
  }
  return {};
}

bool is_software_drm_render_node(const std::string& render_name) {
  auto is_sw_name = [](const std::string& s) {
    return s == "vgem" || s == "vkms" || s == "simpledrm" || s == "evdi" || s == "virtio-pci";
  };
  const std::string drv = drm_render_driver_name(render_name);
  if (!drv.empty() && is_sw_name(drv)) return true;

  std::error_code ec;
  const std::filesystem::path dev_dir = std::filesystem::path("/sys/class/drm") / render_name / "device";
  if (std::filesystem::exists(dev_dir, ec)) {
    const std::string dev_name = lower_copy(std::filesystem::canonical(dev_dir, ec).filename().string());
    if (!ec && is_sw_name(dev_name)) return true;
  }
  std::ifstream uev(dev_dir / "uevent");
  std::string line;
  while (std::getline(uev, line)) {
    if (line.find("platform:vgem") != std::string::npos ||
        line.find("platform:vkms") != std::string::npos ||
        line.find("platform:simple-framebuffer") != std::string::npos ||
        line.find("DRIVER=vgem") != std::string::npos ||
        line.find("DRIVER=vkms") != std::string::npos) {
      return true;
    }
  }
  return false;
}

bool has_nvidia_device() {
  std::error_code ec;
  return std::filesystem::exists("/dev/nvidia0", ec) || std::filesystem::exists("/dev/nvidiactl", ec);
}

bool has_nvenc_runtime_libs() {
  void* h_enc = dlopen("libnvidia-encode.so.1", RTLD_LAZY | RTLD_LOCAL);
  if (!h_enc) return false;
  void* h_cuda = dlopen("libcuda.so.1", RTLD_LAZY | RTLD_LOCAL);
  dlclose(h_enc);
  if (!h_cuda) return false;
  dlclose(h_cuda);
  return true;
}

std::string read_nvidia_gpu_model_name() {
  std::error_code ec;
  const std::filesystem::path dir("/proc/driver/nvidia/gpus");
  if (!std::filesystem::exists(dir, ec)) return "NVIDIA NVENC";
  for (const auto& ent : std::filesystem::directory_iterator(dir, ec)) {
    std::ifstream ifs(ent.path() / "information");
    if (!ifs.is_open()) continue;
    std::string line;
    while (std::getline(ifs, line)) {
      if (line.rfind("Model:", 0) == 0) {
        std::string model = trim_copy(line.substr(6));
        if (!model.empty()) return model;
      }
    }
  }
  return "NVIDIA NVENC";
}

bool probe_nvenc_codec_usable(const char* codec_name) {
  const AVCodec* codec = avcodec_find_encoder_by_name(codec_name);
  if (!codec) return false;
  AVCodecContext* c = avcodec_alloc_context3(codec);
  if (!c) return false;
  c->width = 320;
  c->height = 240;
  c->pix_fmt = AV_PIX_FMT_NV12;
  c->time_base = AVRational{1, 30};
  c->framerate = AVRational{30, 1};
  c->gop_size = 60;
  c->max_b_frames = 0;
  c->bit_rate = 2000000;
  av_opt_set(c->priv_data, "preset", "p1", 0);
  av_opt_set(c->priv_data, "tune", "ull", 0);
  av_opt_set_int(c->priv_data, "zerolatency", 1, 0);
  const int prev_lvl = av_log_get_level();
  av_log_set_level(AV_LOG_QUIET);
  const bool ok = (avcodec_open2(c, codec, nullptr) == 0);
  av_log_set_level(prev_lvl);
  avcodec_free_context(&c);
  return ok;
}

bool probe_vaapi_codec_usable(AVBufferRef* hw_dev_ctx, const char* codec_name) {
  if (!hw_dev_ctx) return false;
  const AVCodec* codec = avcodec_find_encoder_by_name(codec_name);
  if (!codec) return false;

  AVBufferRef* frames_ref = av_hwframe_ctx_alloc(hw_dev_ctx);
  if (!frames_ref) return false;
  auto* fc = reinterpret_cast<AVHWFramesContext*>(frames_ref->data);
  fc->format = AV_PIX_FMT_VAAPI;
  fc->sw_format = AV_PIX_FMT_NV12;
  fc->width = 320;
  fc->height = 240;
  fc->initial_pool_size = 4;

  const int prev_lvl = av_log_get_level();
  av_log_set_level(AV_LOG_QUIET);
  bool ok = false;
  if (av_hwframe_ctx_init(frames_ref) == 0) {
    AVCodecContext* c = avcodec_alloc_context3(codec);
    if (c) {
      c->width = 320;
      c->height = 240;
      c->pix_fmt = AV_PIX_FMT_VAAPI;
      c->time_base = AVRational{1, 30};
      c->framerate = AVRational{30, 1};
      c->gop_size = 60;
      c->max_b_frames = 0;
      c->bit_rate = 2000000;
      c->hw_frames_ctx = av_buffer_ref(frames_ref);
      if (c->hw_frames_ctx && avcodec_open2(c, codec, nullptr) == 0) {
        ok = true;
      }
      avcodec_free_context(&c);
    }
  }
  av_log_set_level(prev_lvl);
  av_buffer_unref(&frames_ref);
  return ok;
}

std::vector<std::string> list_hardware_dri_render_nodes() {
  std::vector<std::string> nodes;
  std::error_code ec;
  const std::filesystem::path dri("/dev/dri");
  if (!std::filesystem::exists(dri, ec)) return nodes;
  for (const auto& ent : std::filesystem::directory_iterator(dri, ec)) {
    const std::string name = ent.path().filename().string();
    if (name.rfind("renderD", 0) != 0) continue;
    if (is_software_drm_render_node(name)) continue;
    // NVIDIA proprietary DRM render nodes do not expose native VA-API encode; NVENC handles them.
    if (drm_render_driver_name(name) == "nvidia") continue;
    const std::string path = ent.path().string();
    if (::access(path.c_str(), R_OK | W_OK) != 0) continue;
    nodes.push_back(path);
  }
  std::sort(nodes.begin(), nodes.end());
  return nodes;
}

int crf_for_bitrate_bps(uint32_t bps, bool hevc) {
  const uint32_t kbps = bps / 1000U;
  if (hevc) {
    if (kbps <= 2500) return 29;
    if (kbps <= 5500) return 26;
    if (kbps <= 10000) return 23;
    if (kbps <= 20000) return 21;
    return 19;
  }
  if (kbps <= 2500) return 28;
  if (kbps <= 5500) return 25;
  if (kbps <= 10000) return 22;
  if (kbps <= 20000) return 20;
  return 18;
}

int nvenc_cq_for_bitrate_bps(uint32_t bps, bool hevc) {
  const uint32_t kbps = bps / 1000U;
  if (hevc) {
    if (kbps <= 2500) return 23;
    if (kbps <= 6000) return 20;
    if (kbps <= 12000) return 19;
    if (kbps <= 24000) return 18;
    return 17;
  }
  if (kbps <= 2500) return 23;
  if (kbps <= 6000) return 20;
  if (kbps <= 12000) return 19;
  if (kbps <= 24000) return 18;
  return 17;
}

SwsContext* create_threaded_sws(
    uint32_t src_w, uint32_t src_h, uint32_t dst_w, uint32_t dst_h, AVPixelFormat dst_fmt) {
  SwsContext* ctx = sws_alloc_context();
  if (!ctx) return nullptr;
  const int flags = (src_w == dst_w && src_h == dst_h) ? SWS_POINT : SWS_FAST_BILINEAR;
  unsigned hw_threads = std::thread::hardware_concurrency();
  const int sws_threads = std::clamp(static_cast<int>(hw_threads == 0 ? 2 : hw_threads / 4), 2, 4);
  av_opt_set_int(ctx, "srcw", static_cast<int64_t>(src_w), 0);
  av_opt_set_int(ctx, "srch", static_cast<int64_t>(src_h), 0);
  av_opt_set_int(ctx, "src_format", static_cast<int64_t>(AV_PIX_FMT_BGR0), 0);
  av_opt_set_int(ctx, "dstw", static_cast<int64_t>(dst_w), 0);
  av_opt_set_int(ctx, "dsth", static_cast<int64_t>(dst_h), 0);
  av_opt_set_int(ctx, "dst_format", static_cast<int64_t>(dst_fmt), 0);
  av_opt_set_int(ctx, "sws_flags", static_cast<int64_t>(flags), 0);
  av_opt_set_int(ctx, "threads", static_cast<int64_t>(sws_threads), 0);
  if (sws_init_context(ctx, nullptr, nullptr) < 0) {
    sws_freeContext(ctx);
    ctx = sws_getContext(
        static_cast<int>(src_w), static_cast<int>(src_h), AV_PIX_FMT_BGR0,
        static_cast<int>(dst_w), static_cast<int>(dst_h), dst_fmt,
        flags, nullptr, nullptr, nullptr);
  }
  if (ctx && (dst_fmt == AV_PIX_FMT_NV12 || dst_fmt == AV_PIX_FMT_YUV420P)) {
    // Full-range RGB -> limited-range BT.709 YUV to match AVCodecContext VUI metadata.
    const int* coeff = sws_getCoefficients(SWS_CS_ITU709);
    sws_setColorspaceDetails(ctx, coeff, 1, coeff, 0, 0, 1 << 16, 1 << 16);
  }
  return ctx;
}

void noop_av_buffer_free(void*, uint8_t*) {}

void set_bt709_vui(AVCodecContext* c) {
  c->color_range = AVCOL_RANGE_MPEG;
  c->colorspace = AVCOL_SPC_BT709;
  c->color_primaries = AVCOL_PRI_BT709;
  c->color_trc = AVCOL_TRC_BT709;
}

bool encoder_matches_pref(const HardwareEncoderInfo& hw, const std::string& pref) {
  if (pref.empty()) return true;
  if (hw.id == pref) return true;
  if (pref == "gpu:vaapi" && (hw.vendor == "intel" || hw.vendor == "amd" || hw.vendor == "vaapi")) {
    return true;
  }
  return false;
}

// Inspects Annex-B bitstream for required parameter sets and IDR slice.
bool verify_annexb_idr_packet(const std::vector<uint8_t>& buf, bool is_hevc) {
  bool has_sps = false;
  bool has_pps = false;
  bool has_vps = !is_hevc;
  bool has_idr = false;

  const size_t n = buf.size();
  for (size_t i = 0; i + 4 < n; ++i) {
    size_t hdr = 0;
    if (buf[i] == 0 && buf[i + 1] == 0 && buf[i + 2] == 1) {
      hdr = i + 3;
    } else if (i + 5 < n && buf[i] == 0 && buf[i + 1] == 0 && buf[i + 2] == 0 && buf[i + 3] == 1) {
      hdr = i + 4;
    } else {
      continue;
    }
    if (hdr >= n) break;
    if (is_hevc) {
      uint8_t nal = static_cast<uint8_t>((buf[hdr] >> 1) & 0x3F);
      if (nal == 32) has_vps = true;
      else if (nal == 33) has_sps = true;
      else if (nal == 34) has_pps = true;
      else if (nal == 19 || nal == 20) has_idr = true;
    } else {
      uint8_t nal = static_cast<uint8_t>(buf[hdr] & 0x1F);
      if (nal == 7) has_sps = true;
      else if (nal == 8) has_pps = true;
      else if (nal == 5) has_idr = true;
    }
    i = hdr;
  }
  return has_vps && has_sps && has_pps && has_idr;
}

}  // namespace

std::string normalize_encoder_preference(const std::string& raw) {
  std::string s;
  s.reserve(raw.size());
  for (unsigned char ch : raw) {
    if (!std::isspace(ch)) s.push_back(static_cast<char>(std::tolower(ch)));
  }
  if (s.empty() || s == "auto" || s == "hw" || s == "hardware" || s == "gpu") return "";
  if (s == "cpu" || s == "sw" || s == "software") return "cpu";
  if (s == "nvidia" || s == "nvenc" || s == "gpu:nvidia") return "gpu:nvidia";
  if (s == "intel" || s == "qsv" || s == "quicksync" || s == "gpu:intel") return "gpu:intel";
  if (s == "amd" || s == "amf" || s == "radeon" || s == "gpu:amd") return "gpu:amd";
  if (s == "vaapi" || s == "gpu:vaapi") return "gpu:vaapi";
  return s;
}

EncoderInventory enumerate_available_encoders() {
  static std::mutex cache_mu;
  static bool cached = false;
  static EncoderInventory cached_inv;
  {
    std::lock_guard<std::mutex> lk(cache_mu);
    if (cached) return cached_inv;
  }

  EncoderInventory inv;
  inv.cpu_available = (avcodec_find_encoder_by_name("libx264") != nullptr) ||
                      (avcodec_find_encoder_by_name("libopenh264") != nullptr) ||
                      (avcodec_find_encoder_by_name("libx265") != nullptr);

  // 1. NVIDIA NVENC (probed against live CUDA/NVENC runtime so broken setups are never advertised).
  if (has_nvidia_device() && has_nvenc_runtime_libs()) {
    const bool nv_h264 = probe_nvenc_codec_usable("h264_nvenc");
    const bool nv_hevc = probe_nvenc_codec_usable("hevc_nvenc");
    if (nv_h264 || nv_hevc) {
      HardwareEncoderInfo h;
      h.id = "gpu:nvidia";
      h.vendor = "nvidia";
      h.adapter_name = read_nvidia_gpu_model_name();
      h.encoder_name = "NVIDIA NVENC";
      h.supports_h264 = nv_h264;
      h.supports_hevc = nv_hevc;
      inv.hardware_encoders.push_back(std::move(h));
    }
  }

  // 2. VA-API on hardware DRM render nodes (Intel iHD/i965, AMD Mesa/AMDGPU, etc.).
  const bool have_va_h264_codec = avcodec_find_encoder_by_name("h264_vaapi") != nullptr;
  const bool have_va_hevc_codec = avcodec_find_encoder_by_name("hevc_vaapi") != nullptr;
  if (have_va_h264_codec || have_va_hevc_codec) {
    for (const std::string& render_node : list_hardware_dri_render_nodes()) {
      AVBufferRef* hw_dev = nullptr;
      const int prev_lvl = av_log_get_level();
      av_log_set_level(AV_LOG_QUIET);
      const int rc = av_hwdevice_ctx_create(&hw_dev, AV_HWDEVICE_TYPE_VAAPI, render_node.c_str(), nullptr, 0);
      av_log_set_level(prev_lvl);
      if (rc != 0 || !hw_dev) continue;

      const bool va_h264 = have_va_h264_codec && probe_vaapi_codec_usable(hw_dev, "h264_vaapi");
      const bool va_hevc = have_va_hevc_codec && probe_vaapi_codec_usable(hw_dev, "hevc_vaapi");
      av_buffer_unref(&hw_dev);
      if (!va_h264 && !va_hevc) continue;

      const std::string rname = std::filesystem::path(render_node).filename().string();
      const std::string pci_vendor = lower_copy(
          read_first_line(std::filesystem::path("/sys/class/drm") / rname / "device" / "vendor"));
      const std::string drv = drm_render_driver_name(rname);

      HardwareEncoderInfo h;
      h.device_path = render_node;
      if (pci_vendor == "0x8086" || drv == "i915" || drv == "xe") {
        h.id = "gpu:intel";
        h.vendor = "intel";
        h.adapter_name = "Intel Graphics (VA-API " + rname + ")";
        h.encoder_name = "Intel VA-API";
      } else if (pci_vendor == "0x1002" || drv == "amdgpu" || drv == "radeon") {
        h.id = "gpu:amd";
        h.vendor = "amd";
        h.adapter_name = "AMD Radeon (VA-API " + rname + ")";
        h.encoder_name = "AMD VA-API";
      } else {
        h.id = "gpu:vaapi";
        h.vendor = "vaapi";
        h.adapter_name = "VA-API (" + render_node + ")";
        h.encoder_name = "VA-API";
      }

      // Deduplicate by normalized vendor ID so multi-node systems don't confuse client selectors.
      bool dup = false;
      for (const auto& existing : inv.hardware_encoders) {
        if (existing.id == h.id) {
          dup = true;
          break;
        }
      }
      if (!dup) {
        h.supports_h264 = va_h264;
        h.supports_hevc = va_hevc;
        inv.hardware_encoders.push_back(std::move(h));
      }
    }
  }

  {
    std::lock_guard<std::mutex> lk(cache_mu);
    cached_inv = inv;
    cached = true;
  }
  return inv;
}

std::string format_encoder_inventory_json(const EncoderInventory& inv) {
  std::ostringstream oss;
  oss << "{\"cpuAvailable\":" << (inv.cpu_available ? "true" : "false")
      << ",\"hardwareEncoders\":[";
  for (size_t i = 0; i < inv.hardware_encoders.size(); ++i) {
    const auto& h = inv.hardware_encoders[i];
    if (i > 0) oss << ',';
    oss << "{\"id\":\"" << json_escape_enc(h.id)
        << "\",\"vendor\":\"" << json_escape_enc(h.vendor)
        << "\",\"adapterName\":\"" << json_escape_enc(h.adapter_name)
        << "\",\"encoderName\":\"" << json_escape_enc(h.encoder_name)
        << "\",\"supportsHevc\":" << (h.supports_hevc ? "true" : "false")
        << ",\"supportsH264\":" << (h.supports_h264 ? "true" : "false") << "}";
  }
  oss << "]}";
  return oss.str();
}

struct VideoEncoder::FastBgraScaler {
  FastBgraScaler() {
    const unsigned hw = std::thread::hardware_concurrency();
    const int total_threads = std::clamp(static_cast<int>(hw == 0 ? 4 : hw / 2), 2, 6);
    const int helpers = std::max(0, total_threads - 1);
    workers_.reserve(static_cast<size_t>(helpers));
    for (int i = 0; i < helpers; ++i) {
      workers_.emplace_back([this, i]() { worker_loop(i + 1); });
    }
    total_threads_ = helpers + 1;
  }

  ~FastBgraScaler() {
    {
      std::lock_guard<std::mutex> lk(mu_);
      stop_ = true;
      ++gen_;
    }
    cv_start_.notify_all();
    for (auto& th : workers_) {
      if (th.joinable()) th.join();
    }
  }

  void scale(
      const uint8_t* src,
      int src_stride,
      uint32_t sw,
      uint32_t sh,
      uint8_t* dst,
      int dst_stride,
      uint32_t dw,
      uint32_t dh) {
    if (!src || !dst || sw == 0 || sh == 0 || dw == 0 || dh == 0) return;
    ensure_tables(sw, sh, dw, dh);

    if (total_threads_ <= 1 || dh < 128) {
      scale_rows(src, src_stride, dst, dst_stride, 0, dh);
      return;
    }

    {
      std::lock_guard<std::mutex> lk(mu_);
      job_src_ = src;
      job_src_stride_ = src_stride;
      job_dst_ = dst;
      job_dst_stride_ = dst_stride;
      job_dh_ = dh;
      active_helpers_ = static_cast<int>(workers_.size());
      ++gen_;
    }
    cv_start_.notify_all();

    const uint32_t step = (dh + static_cast<uint32_t>(total_threads_) - 1U) / static_cast<uint32_t>(total_threads_);
    scale_rows(src, src_stride, dst, dst_stride, 0, std::min(dh, step));

    std::unique_lock<std::mutex> lk(mu_);
    cv_done_.wait(lk, [this]() { return active_helpers_ == 0; });
  }

 private:
  void ensure_tables(uint32_t sw, uint32_t sh, uint32_t dw, uint32_t dh) {
    if (sw == sw_ && sh == sh_ && dw == dw_ && dh == dh_) return;
    sw_ = sw;
    sh_ = sh;
    dw_ = dw;
    dh_ = dh;
    x0_.resize(dw);
    x1_.resize(dw);
    wx_.resize(dw);
    const int64_t max_x = static_cast<int64_t>(sw - 1) * 256;
    for (uint32_t x = 0; x < dw; ++x) {
      int64_t pos = ((static_cast<int64_t>(x) * 2 + 1) * static_cast<int64_t>(sw) * 128) / static_cast<int64_t>(dw) - 128;
      if (pos < 0) pos = 0;
      if (pos > max_x) pos = max_x;
      const uint32_t ix = static_cast<uint32_t>(pos >> 8);
      x0_[x] = ix * 4U;
      x1_[x] = (ix + 1U < sw ? ix + 1U : ix) * 4U;
      wx_[x] = static_cast<uint16_t>(pos & 255);
    }
    y0_.resize(dh);
    y1_.resize(dh);
    wy_.resize(dh);
    const int64_t max_y = static_cast<int64_t>(sh - 1) * 256;
    for (uint32_t y = 0; y < dh; ++y) {
      int64_t pos = ((static_cast<int64_t>(y) * 2 + 1) * static_cast<int64_t>(sh) * 128) / static_cast<int64_t>(dh) - 128;
      if (pos < 0) pos = 0;
      if (pos > max_y) pos = max_y;
      const uint32_t iy = static_cast<uint32_t>(pos >> 8);
      y0_[y] = iy;
      y1_[y] = (iy + 1U < sh) ? (iy + 1U) : iy;
      wy_[y] = static_cast<uint16_t>(pos & 255);
    }
  }

  void scale_rows(
      const uint8_t* src,
      int src_stride,
      uint8_t* dst,
      int dst_stride,
      uint32_t yb,
      uint32_t ye) const {
    const uint32_t dw = dw_;
    const uint32_t* x0 = x0_.data();
    const uint32_t* x1 = x1_.data();
    const uint16_t* wx = wx_.data();
#if defined(__SSE2__)
    const __m128i zero = _mm_setzero_si128();
    const __m128i v_256 = _mm_set1_epi16(256);
    const __m128i v_round = _mm_set1_epi16(128);
#endif
    for (uint32_t y = yb; y < ye; ++y) {
      const uint8_t* r0 = src + static_cast<size_t>(y0_[y]) * static_cast<size_t>(src_stride);
      const uint8_t* r1 = src + static_cast<size_t>(y1_[y]) * static_cast<size_t>(src_stride);
      uint8_t* drow = dst + static_cast<size_t>(y) * static_cast<size_t>(dst_stride);
      const uint16_t wy = wy_[y];
#if defined(__SSE2__)
      const __m128i v_wy = _mm_set1_epi16(static_cast<short>(wy));
      const __m128i v_iwy = _mm_set1_epi16(static_cast<short>(256 - wy));
      for (uint32_t x = 0; x < dw; ++x) {
        const uint32_t o0 = x0[x];
        const uint32_t o1 = x1[x];
        uint32_t p00, p01, p10, p11;
        std::memcpy(&p00, r0 + o0, 4);
        std::memcpy(&p01, r0 + o1, 4);
        std::memcpy(&p10, r1 + o0, 4);
        std::memcpy(&p11, r1 + o1, 4);
        const __m128i a0 = _mm_unpacklo_epi8(_mm_cvtsi32_si128(static_cast<int>(p00)), zero);
        const __m128i a1 = _mm_unpacklo_epi8(_mm_cvtsi32_si128(static_cast<int>(p01)), zero);
        const __m128i b0 = _mm_unpacklo_epi8(_mm_cvtsi32_si128(static_cast<int>(p10)), zero);
        const __m128i b1 = _mm_unpacklo_epi8(_mm_cvtsi32_si128(static_cast<int>(p11)), zero);
        const __m128i f = _mm_set1_epi16(static_cast<short>(wx[x]));
        const __m128i invf = _mm_sub_epi16(v_256, f);
        const __m128i top = _mm_srli_epi16(
            _mm_add_epi16(_mm_add_epi16(_mm_mullo_epi16(a0, invf), _mm_mullo_epi16(a1, f)), v_round), 8);
        const __m128i bot = _mm_srli_epi16(
            _mm_add_epi16(_mm_add_epi16(_mm_mullo_epi16(b0, invf), _mm_mullo_epi16(b1, f)), v_round), 8);
        const __m128i res = _mm_srli_epi16(
            _mm_add_epi16(_mm_add_epi16(_mm_mullo_epi16(top, v_iwy), _mm_mullo_epi16(bot, v_wy)), v_round), 8);
        const uint32_t out_px = static_cast<uint32_t>(_mm_cvtsi128_si32(_mm_packus_epi16(res, zero))) | 0xFF000000u;
        std::memcpy(drow + static_cast<size_t>(x) * 4U, &out_px, 4);
      }
#else
      const uint32_t iwy = 256U - wy;
      for (uint32_t x = 0; x < dw; ++x) {
        const uint32_t o0 = x0[x];
        const uint32_t o1 = x1[x];
        const uint32_t f = wx[x];
        const uint32_t invf = 256U - f;
        const uint32_t w00 = invf * iwy;
        const uint32_t w01 = f * iwy;
        const uint32_t w10 = invf * wy;
        const uint32_t w11 = f * wy;
        uint8_t* dp = drow + static_cast<size_t>(x) * 4U;
        dp[0] = static_cast<uint8_t>((r0[o0 + 0] * w00 + r0[o1 + 0] * w01 + r1[o0 + 0] * w10 + r1[o1 + 0] * w11 + 32768U) >> 16);
        dp[1] = static_cast<uint8_t>((r0[o0 + 1] * w00 + r0[o1 + 1] * w01 + r1[o0 + 1] * w10 + r1[o1 + 1] * w11 + 32768U) >> 16);
        dp[2] = static_cast<uint8_t>((r0[o0 + 2] * w00 + r0[o1 + 2] * w01 + r1[o0 + 2] * w10 + r1[o1 + 2] * w11 + 32768U) >> 16);
        dp[3] = 255;
      }
#endif
    }
  }

  void worker_loop(int slot) {
    uint64_t seen_gen = 0;
    while (true) {
      const uint8_t* src = nullptr;
      int src_stride = 0;
      uint8_t* dst = nullptr;
      int dst_stride = 0;
      uint32_t dh = 0;
      {
        std::unique_lock<std::mutex> lk(mu_);
        cv_start_.wait(lk, [this, seen_gen]() { return stop_ || gen_ != seen_gen; });
        if (stop_) return;
        seen_gen = gen_;
        src = job_src_;
        src_stride = job_src_stride_;
        dst = job_dst_;
        dst_stride = job_dst_stride_;
        dh = job_dh_;
      }
      const uint32_t step = (dh + static_cast<uint32_t>(total_threads_) - 1U) / static_cast<uint32_t>(total_threads_);
      const uint32_t yb = std::min(dh, static_cast<uint32_t>(slot) * step);
      const uint32_t ye = std::min(dh, yb + step);
      if (yb < ye) {
        scale_rows(src, src_stride, dst, dst_stride, yb, ye);
      }
      {
        std::lock_guard<std::mutex> lk(mu_);
        if (--active_helpers_ == 0) {
          cv_done_.notify_one();
        }
      }
    }
  }

  uint32_t sw_ = 0;
  uint32_t sh_ = 0;
  uint32_t dw_ = 0;
  uint32_t dh_ = 0;
  std::vector<uint32_t> x0_;
  std::vector<uint32_t> x1_;
  std::vector<uint16_t> wx_;
  std::vector<uint32_t> y0_;
  std::vector<uint32_t> y1_;
  std::vector<uint16_t> wy_;

  int total_threads_ = 1;
  std::vector<std::thread> workers_;
  std::mutex mu_;
  std::condition_variable cv_start_;
  std::condition_variable cv_done_;
  bool stop_ = false;
  uint64_t gen_ = 0;
  int active_helpers_ = 0;
  const uint8_t* job_src_ = nullptr;
  int job_src_stride_ = 0;
  uint8_t* job_dst_ = nullptr;
  int job_dst_stride_ = 0;
  uint32_t job_dh_ = 0;
};

VideoEncoder::VideoEncoder() = default;

VideoEncoder::~VideoEncoder() {
  close();
}

void VideoEncoder::reset_codec_resources() {
  if (ctx_) {
    avcodec_free_context(&ctx_);
  }
  if (hw_frame_) {
    av_frame_free(&hw_frame_);
  }
  if (hw_frames_ctx_) {
    av_buffer_unref(&hw_frames_ctx_);
  }
  if (hw_device_ctx_) {
    av_buffer_unref(&hw_device_ctx_);
  }
}

void VideoEncoder::close() {
  if (sws_) {
    sws_freeContext(sws_);
    sws_ = nullptr;
  }
  bgra_scaler_.reset();
  scaled_bgra_buf_.clear();
  if (pkt_) {
    av_packet_free(&pkt_);
  }
  if (sw_frame_) {
    av_frame_free(&sw_frame_);
  }
  reset_codec_resources();
  backend_kind_ = BackendKind::Software;
  sw_pix_fmt_ = AV_PIX_FMT_YUV420P;
  sws_dst_fmt_ = AV_PIX_FMT_NONE;
  sws_src_w_ = 0;
  sws_src_h_ = 0;
  sws_in_w_ = 0;
  sws_in_h_ = 0;
}

bool VideoEncoder::allocate_sw_frame() {
  if (sw_frame_) {
    av_frame_free(&sw_frame_);
  }
  sw_frame_ = av_frame_alloc();
  if (!sw_frame_) return false;
  sw_frame_->format = sw_pix_fmt_;
  sw_frame_->width = static_cast<int>(dst_w_);
  sw_frame_->height = static_cast<int>(dst_h_);
  if (av_frame_get_buffer(sw_frame_, 32) < 0) {
    av_frame_free(&sw_frame_);
    return false;
  }
  return true;
}

bool VideoEncoder::try_open_nvenc_codec(
    const HardwareEncoderInfo& info,
    bool hevc,
    uint32_t dst_w,
    uint32_t dst_h,
    uint32_t fps,
    uint32_t bitrate_bps) {
  const char* cname = hevc ? "hevc_nvenc" : "h264_nvenc";
  const AVCodec* codec = avcodec_find_encoder_by_name(cname);
  if (!codec) return false;

  // Prefer BGR0 direct GPU RGB->YUV conversion when supported (eliminates CPU sws_scale on 1:1 streams),
  // falling back cleanly to NV12 if a driver/GPU rejects BGR0 for the selected codec.
  const AVPixelFormat fmts[2] = {AV_PIX_FMT_BGR0, AV_PIX_FMT_NV12};
  const bool high_load_60 = (fps > 45U && static_cast<uint64_t>(dst_w) * dst_h > 4500000ULL);
  const char* const multipass_modes[2] = {high_load_60 ? "disabled" : "qres", "disabled"};
  const int multipass_count = high_load_60 ? 1 : 2;
  for (AVPixelFormat pix_fmt : fmts) {
    for (int mp_idx = 0; mp_idx < multipass_count; ++mp_idx) {
      const char* want_mp = multipass_modes[mp_idx];
      AVCodecContext* c = avcodec_alloc_context3(codec);
      if (!c) return false;

      // Use the full user bitrate budget (100% avg / peak, aligned with Windows MfEncoder NVENC)
      // and effectively infinite GOP (aligned with Windows CODECAPI_AVEncMPVGOPSize = fps*600):
      // IDRs are requested explicitly via forced-idr on connect/reconfig/loss rather than firing
      // huge periodic 4s IDR bursts that starve VBV and trigger relay congestion blur.
      const uint32_t max_kbps = std::max<uint32_t>(400, bitrate_bps / 1000U);
      const uint32_t target_kbps = max_kbps;
      const uint32_t buf_kbps = std::clamp<uint32_t>(max_kbps / 2U, 300U, 5000U);
      const int gop_frames = std::max<int>(static_cast<int>(fps * 600U), 18000);

      c->width = static_cast<int>(dst_w);
      c->height = static_cast<int>(dst_h);
      c->pix_fmt = pix_fmt;
      c->time_base = AVRational{1, static_cast<int>(fps)};
      c->framerate = AVRational{static_cast<int>(fps), 1};
      c->gop_size = gop_frames;
      c->max_b_frames = 0;
      // Leave c->refs = 0 (NVENC default single-reference); setting c->refs > 0 triggers
      // NV_ENC_CAPS_SUPPORT_MULTIPLE_REF_FRAMES rejection on Pascal (GTX 10-series) GPUs.
      c->bit_rate = static_cast<int64_t>(target_kbps) * 1000LL;
      c->rc_max_rate = static_cast<int64_t>(max_kbps) * 1000LL;
      c->rc_buffer_size = static_cast<int64_t>(buf_kbps) * 1000LL;
      c->flags |= AV_CODEC_FLAG_LOW_DELAY;
      set_bt709_vui(c);

      // Preset p5 + multipass=qres (or p4 single-pass at >45fps >4.5MP) + tune ll + VBR/CQ
      // tracks scrolling desktop text cleanly (+4~7 dB over p4 on GTX 1070) while keeping
      // strict 0-frame-delay (1-in-1-out) output. Keep spatial-aq disabled (aligned with
      // Windows MfEncoder): on NVIDIA Linux drivers, spatial-aq runs heavy per-frame CUDA
      // SM analysis shaders even on nearly static desktops with no benefit at 1:1 text scale.
      const char* want_preset = high_load_60 ? "p4" : "p5";
      if (av_opt_set(c->priv_data, "preset", want_preset, 0) < 0) {
        if (av_opt_set(c->priv_data, "preset", "p4", 0) < 0) {
          if (av_opt_set(c->priv_data, "preset", "p2", 0) < 0) {
            av_opt_set(c->priv_data, "preset", "llhp", 0);
          }
        }
      }
      if (av_opt_set(c->priv_data, "tune", "ll", 0) < 0) {
        av_opt_set(c->priv_data, "tune", "ull", 0);
      }
      bool mp_opt_ok = (av_opt_set(c->priv_data, "multipass", want_mp, 0) >= 0);
      av_opt_set(c->priv_data, "rc", "vbr", 0);
      av_opt_set_int(c->priv_data, "cq", nvenc_cq_for_bitrate_bps(bitrate_bps, hevc), 0);
      av_opt_set_int(c->priv_data, "spatial-aq", 0, 0);
      av_opt_set_int(c->priv_data, "zerolatency", 1, 0);
      av_opt_set_int(c->priv_data, "delay", 0, 0);
      av_opt_set_int(c->priv_data, "rc-lookahead", 0, 0);
      av_opt_set_int(c->priv_data, "forced-idr", 1, 0);
      av_opt_set_int(c->priv_data, "no-scenecut", 1, 0);
      av_opt_set_int(c->priv_data, "aud", 0, 0);
      av_opt_set(c->priv_data, "profile", "main", 0);

      if (avcodec_open2(c, codec, nullptr) == 0) {
        reset_codec_resources();
        ctx_ = c;
        backend_kind_ = BackendKind::Nvenc;
        sw_pix_fmt_ = pix_fmt;
        codec_name_ = cname;
        is_hevc_ = hevc;
        is_hw_ = true;
        active_encoder_id_ = info.id;
        active_encoder_name_ = info.adapter_name.empty() ? info.encoder_name : info.adapter_name;
        return true;
      }
      avcodec_free_context(&c);
      if (!mp_opt_ok) {
        break;
      }
    }
  }
  return false;
}

bool VideoEncoder::try_open_vaapi_codec(
    const HardwareEncoderInfo& info,
    bool hevc,
    uint32_t dst_w,
    uint32_t dst_h,
    uint32_t fps,
    uint32_t bitrate_bps) {
  if (info.device_path.empty()) return false;
  const char* cname = hevc ? "hevc_vaapi" : "h264_vaapi";
  const AVCodec* codec = avcodec_find_encoder_by_name(cname);
  if (!codec) return false;

  AVBufferRef* dev_ctx = nullptr;
  if (av_hwdevice_ctx_create(&dev_ctx, AV_HWDEVICE_TYPE_VAAPI, info.device_path.c_str(), nullptr, 0) < 0 || !dev_ctx) {
    return false;
  }

  AVBufferRef* frames_ctx = av_hwframe_ctx_alloc(dev_ctx);
  if (!frames_ctx) {
    av_buffer_unref(&dev_ctx);
    return false;
  }
  auto* fc = reinterpret_cast<AVHWFramesContext*>(frames_ctx->data);
  fc->format = AV_PIX_FMT_VAAPI;
  fc->sw_format = AV_PIX_FMT_NV12;
  fc->width = static_cast<int>(dst_w);
  fc->height = static_cast<int>(dst_h);
  fc->initial_pool_size = 8;

  if (av_hwframe_ctx_init(frames_ctx) < 0) {
    av_buffer_unref(&frames_ctx);
    av_buffer_unref(&dev_ctx);
    return false;
  }

  AVCodecContext* c = avcodec_alloc_context3(codec);
  if (!c) {
    av_buffer_unref(&frames_ctx);
    av_buffer_unref(&dev_ctx);
    return false;
  }

  const uint32_t max_kbps = std::max<uint32_t>(400, (bitrate_bps / 1000U) * 96U / 100U);
  const uint32_t target_kbps = std::max<uint32_t>(350, (bitrate_bps / 1000U) * 90U / 100U);
  const uint32_t buf_kbps = std::clamp<uint32_t>(max_kbps / 2U, 300U, 5000U);
  const int gop_frames = std::max<int>(static_cast<int>(fps * 600U), 18000);

  c->width = static_cast<int>(dst_w);
  c->height = static_cast<int>(dst_h);
  c->pix_fmt = AV_PIX_FMT_VAAPI;
  c->time_base = AVRational{1, static_cast<int>(fps)};
  c->framerate = AVRational{static_cast<int>(fps), 1};
  c->gop_size = gop_frames;
  c->max_b_frames = 0;
  c->refs = 1;
  c->bit_rate = static_cast<int64_t>(target_kbps) * 1000LL;
  c->rc_max_rate = static_cast<int64_t>(max_kbps) * 1000LL;
  c->rc_buffer_size = static_cast<int64_t>(buf_kbps) * 1000LL;
  c->flags |= AV_CODEC_FLAG_LOW_DELAY;
  c->hw_frames_ctx = av_buffer_ref(frames_ctx);
  set_bt709_vui(c);

  av_opt_set(c->priv_data, "rc_mode", "VBR", 0);
  av_opt_set_int(c->priv_data, "async_depth", 1, 0);
  av_opt_set_int(c->priv_data, "aud", 0, 0);

  AVFrame* hw_f = av_frame_alloc();
  if (!c->hw_frames_ctx || !hw_f || avcodec_open2(c, codec, nullptr) < 0) {
    if (hw_f) av_frame_free(&hw_f);
    avcodec_free_context(&c);
    av_buffer_unref(&frames_ctx);
    av_buffer_unref(&dev_ctx);
    return false;
  }

  reset_codec_resources();
  ctx_ = c;
  hw_device_ctx_ = dev_ctx;
  hw_frames_ctx_ = frames_ctx;
  hw_frame_ = hw_f;
  backend_kind_ = BackendKind::Vaapi;
  sw_pix_fmt_ = AV_PIX_FMT_NV12;
  codec_name_ = cname;
  is_hevc_ = hevc;
  is_hw_ = true;
  active_encoder_id_ = info.id;
  active_encoder_name_ = info.adapter_name.empty() ? info.encoder_name : info.adapter_name;
  return true;
}

bool VideoEncoder::try_open_sw_codec(
    const char* name,
    bool hevc,
    uint32_t dst_w,
    uint32_t dst_h,
    uint32_t fps,
    uint32_t bitrate_bps) {
  const AVCodec* codec = avcodec_find_encoder_by_name(name);
  if (!codec) {
    return false;
  }
  AVCodecContext* c = avcodec_alloc_context3(codec);
  if (!c) {
    return false;
  }

  c->width = static_cast<int>(dst_w);
  c->height = static_cast<int>(dst_h);
  c->pix_fmt = AV_PIX_FMT_YUV420P;
  c->time_base = AVRational{1, static_cast<int>(fps)};
  c->framerate = AVRational{static_cast<int>(fps), 1};

  // Leave ~6% headroom for P2P/NACK/audio overhead; infinite GOP avoids periodic 4s IDR blur spikes.
  const uint32_t max_kbps = std::max<uint32_t>(400, (bitrate_bps / 1000U) * 94U / 100U);
  const uint32_t buf_kbps = std::clamp<uint32_t>(max_kbps / 2U, 240U, 4000U);
  const int gop_frames = std::max<int>(static_cast<int>(fps * 600U), 18000);
  const int min_keyint = std::clamp<int>(static_cast<int>(fps / 2), 10, 30);
  c->gop_size = gop_frames;
  c->keyint_min = min_keyint;
  c->max_b_frames = 0;
  c->refs = 1;
  set_bt709_vui(c);

  unsigned hw_threads = std::thread::hardware_concurrency();
  c->thread_count = std::clamp(static_cast<int>(hw_threads == 0 ? 4 : hw_threads / 2), 2, 8);
  c->thread_type = FF_THREAD_SLICE;

  std::string cname(name);
  if (cname == "libx264") {
    const int crf = crf_for_bitrate_bps(bitrate_bps, false);
    c->bit_rate = 0;
    c->rc_max_rate = static_cast<int64_t>(max_kbps) * 1000LL;
    c->rc_buffer_size = static_cast<int64_t>(buf_kbps) * 1000LL;
    av_opt_set(c->priv_data, "preset", "superfast", 0);
    av_opt_set(c->priv_data, "tune", "zerolatency", 0);
    av_opt_set(c->priv_data, "profile", "main", 0);
    av_opt_set(c->priv_data, "crf", std::to_string(crf).c_str(), 0);
    std::string x264p =
        "repeat-headers=1:bframes=0:scenecut=0:rc-lookahead=0:sync-lookahead=0:sliced-threads=1:"
        "keyint=" + std::to_string(gop_frames) + ":min-keyint=" + std::to_string(min_keyint) +
        ":vbv-maxrate=" + std::to_string(max_kbps) + ":vbv-bufsize=" + std::to_string(buf_kbps);
    av_opt_set(c->priv_data, "x264-params", x264p.c_str(), 0);
  } else if (cname == "libx265") {
    const int crf = crf_for_bitrate_bps(bitrate_bps, true);
    c->bit_rate = 0;
    c->rc_max_rate = static_cast<int64_t>(max_kbps) * 1000LL;
    c->rc_buffer_size = static_cast<int64_t>(buf_kbps) * 1000LL;
    av_opt_set(c->priv_data, "preset", "ultrafast", 0);
    av_opt_set(c->priv_data, "tune", "zerolatency", 0);
    av_opt_set(c->priv_data, "log-level", "error", 0);
    av_opt_set(c->priv_data, "crf", std::to_string(crf).c_str(), 0);
    int pools = std::clamp(static_cast<int>(hw_threads == 0 ? 4 : hw_threads / 4), 2, 8);
    std::string x265p = "repeat-headers=1:bframes=0:scenecut=0:rc-lookahead=0:keyint=" +
                        std::to_string(gop_frames) + ":min-keyint=" + std::to_string(min_keyint) +
                        ":open-gop=0:frame-threads=1:pools=" + std::to_string(pools) +
                        ":vbv-maxrate=" + std::to_string(max_kbps) +
                        ":vbv-bufsize=" + std::to_string(buf_kbps);
    av_opt_set(c->priv_data, "x265-params", x265p.c_str(), 0);
  } else if (cname == "libopenh264") {
    c->bit_rate = static_cast<int64_t>(max_kbps) * 1000LL;
    c->rc_max_rate = static_cast<int64_t>(max_kbps) * 1000LL;
    c->rc_buffer_size = static_cast<int64_t>(buf_kbps) * 1000LL;
    av_opt_set(c->priv_data, "profile", "constrained_baseline", 0);
    av_opt_set(c->priv_data, "allow_skip_frames", "0", 0);
    av_opt_set(c->priv_data, "slice_mode", "dyn", 0);
  }

  if (avcodec_open2(c, codec, nullptr) < 0) {
    avcodec_free_context(&c);
    return false;
  }

  reset_codec_resources();
  ctx_ = c;
  backend_kind_ = BackendKind::Software;
  sw_pix_fmt_ = AV_PIX_FMT_YUV420P;
  codec_name_ = cname;
  is_hevc_ = hevc;
  is_hw_ = false;
  active_encoder_id_ = "cpu";
  active_encoder_name_ = "CPU (" + cname + ")";
  return true;
}

bool VideoEncoder::open_sw_fallback(uint32_t bitrate_bps) {
  bool opened = false;
  const bool explicit_hevc = (encoder_pref_ == "hevc" || encoder_pref_ == "x265");
  if (explicit_hevc && prefer_hevc_) {
    opened = try_open_sw_codec("libx265", true, dst_w_, dst_h_, fps_, bitrate_bps);
  }
  if (!opened) {
    opened = try_open_sw_codec("libx264", false, dst_w_, dst_h_, fps_, bitrate_bps);
  }
  if (!opened && prefer_hevc_) {
    opened = try_open_sw_codec("libx265", true, dst_w_, dst_h_, fps_, bitrate_bps);
  }
  if (!opened) {
    opened = try_open_sw_codec("libopenh264", false, dst_w_, dst_h_, fps_, bitrate_bps);
  }
  if (opened) {
    bitrate_bps_ = bitrate_bps;
    force_next_idr_ = true;
    (void)allocate_sw_frame();
  }
  return opened;
}

bool VideoEncoder::reopen_codec_locked(uint32_t bitrate_bps) {
  const bool force_cpu = (encoder_pref_ == "cpu" || encoder_pref_ == "hevc" || encoder_pref_ == "x265");
  if (!force_cpu) {
    const EncoderInventory inv = enumerate_available_encoders();
    auto try_hw = [&](const HardwareEncoderInfo& hw) -> bool {
      auto open_one = [&](bool hevc) -> bool {
        if (hevc && !hw.supports_hevc) return false;
        if (!hevc && !hw.supports_h264) return false;
        if (hw.vendor == "nvidia") {
          return try_open_nvenc_codec(hw, hevc, dst_w_, dst_h_, fps_, bitrate_bps);
        }
        return try_open_vaapi_codec(hw, hevc, dst_w_, dst_h_, fps_, bitrate_bps);
      };
      if (prefer_hevc_) {
        if (open_one(true)) return true;
        if (open_one(false)) return true;
      } else {
        if (open_one(false)) return true;
        if (open_one(true)) return true;
      }
      return false;
    };

    // Pass 1: honor explicit GPU vendor preference first (or all GPUs in priority order for auto).
    for (const auto& hw : inv.hardware_encoders) {
      if (!encoder_matches_pref(hw, encoder_pref_)) continue;
      if (try_hw(hw)) {
        bitrate_bps_ = bitrate_bps;
        force_next_idr_ = true;
        if (!allocate_sw_frame()) {
          reset_codec_resources();
          continue;
        }
        return true;
      }
    }

    // Pass 2: if an explicit GPU preference failed at runtime, try remaining hardware encoders before CPU.
    if (!encoder_pref_.empty()) {
      for (const auto& hw : inv.hardware_encoders) {
        if (encoder_matches_pref(hw, encoder_pref_)) continue;
        if (try_hw(hw)) {
          bitrate_bps_ = bitrate_bps;
          force_next_idr_ = true;
          if (!allocate_sw_frame()) {
            reset_codec_resources();
            continue;
          }
          return true;
        }
      }
    }
  }

  return open_sw_fallback(bitrate_bps);
}

bool VideoEncoder::init(
    uint32_t src_w,
    uint32_t src_h,
    uint32_t dst_w,
    uint32_t dst_h,
    uint32_t fps,
    uint32_t bitrate_bps,
    bool prefer_hevc,
    const std::string& encoder_pref) {
  close();
  dst_w_ = std::max<uint32_t>(320, dst_w & ~1U);
  dst_h_ = std::max<uint32_t>(240, dst_h & ~1U);
  fps_ = std::clamp<uint32_t>(fps, 15, 120);
  bitrate_bps_ = std::clamp<uint32_t>(bitrate_bps, 500000, 100000000);
  prefer_hevc_ = prefer_hevc;
  encoder_pref_ = normalize_encoder_preference(encoder_pref);
  next_pts_ = 0;

  if (!reopen_codec_locked(bitrate_bps_)) {
    std::fprintf(stderr, "[enc] no usable H.264/HEVC encoder found\n");
    return false;
  }

  pkt_ = av_packet_alloc();
  if (!sw_frame_ || !pkt_) {
    close();
    return false;
  }

  sws_src_w_ = src_w;
  sws_src_h_ = src_h;
  sws_dst_fmt_ = sw_pix_fmt_;
  sws_in_w_ = 0;
  sws_in_h_ = 0;
  if (src_w > 0 && src_h > 0 && sw_pix_fmt_ != AV_PIX_FMT_BGR0) {
    // Resize is handled by FastBgraScaler so libswscale only performs 1:1 color conversion.
    sws_ = create_threaded_sws(dst_w_, dst_h_, dst_w_, dst_h_, sw_pix_fmt_);
    sws_in_w_ = dst_w_;
    sws_in_h_ = dst_h_;
  }

  const char* pix_name = (sw_pix_fmt_ == AV_PIX_FMT_BGR0)
                             ? "BGR0(direct)"
                             : (sw_pix_fmt_ == AV_PIX_FMT_NV12 ? "NV12" : "YUV420P");
  std::printf("[enc] opened %s (%s, hw=%d, id=%s, pix=%s) src=%ux%u -> %ux%u @%ufps cap=%ukbps pref=%s\n",
              codec_name_.c_str(), is_hevc_ ? "HEVC" : "H.264",
              is_hw_ ? 1 : 0, active_encoder_id_.c_str(), pix_name,
              src_w, src_h, dst_w_, dst_h_, fps_, bitrate_bps_ / 1000,
              encoder_pref_.empty() ? "auto" : encoder_pref_.c_str());
  std::fflush(stdout);
  return true;
}

bool VideoEncoder::update_bitrate(uint32_t bitrate_bps, bool is_user_change) {
  uint32_t clamped = std::clamp<uint32_t>(bitrate_bps, 500000, 100000000);
  if (clamped == bitrate_bps_ || !ctx_) return false;
  uint32_t diff = (clamped > bitrate_bps_) ? (clamped - bitrate_bps_) : (bitrate_bps_ - clamped);
  // User slider changes apply immediately; automatic congestion updates require >=800kbps and >=33% delta.
  if (!is_user_change && (diff < 800000 || diff * 3 < bitrate_bps_)) {
    return false;
  }

  // Always reopen NVENC on material bitrate changes instead of mutating ctx_->bit_rate live:
  // FFmpeg's nvenc_recalc_rc_params() leaves stale cq and RC state, which severely degrades
  // scrolling text quality (-3.1 to -5.6 dB) or destabilizes bitrate even when cq is unchanged.
  if (!reopen_codec_locked(clamped)) {
    return false;
  }
  std::printf("[enc] reconfigured bitrate -> %ukbps (%s)\n", bitrate_bps_ / 1000, codec_name_.c_str());
  std::fflush(stdout);
  return true;
}

bool VideoEncoder::encode_bgra(
    const uint8_t* bgra,
    int src_stride,
    uint32_t src_w,
    uint32_t src_h,
    int64_t pts_us,
    bool force_idr,
    std::vector<EncodedPacket>& out_packets) {
  if (!ctx_ || !sw_frame_ || !pkt_ || !bgra || src_w == 0 || src_h == 0) {
    return false;
  }

  auto prepare_sw_frame = [&]() -> bool {
    if (av_frame_make_writable(sw_frame_) < 0) {
      return false;
    }
    if (sw_pix_fmt_ == AV_PIX_FMT_BGR0 && src_w == dst_w_ && src_h == dst_h_) {
      // Zero-color-convert fast path for 1:1 NVENC BGR0 input.
      const size_t row_bytes = static_cast<size_t>(dst_w_) * 4U;
      const int dst_stride = sw_frame_->linesize[0];
      if (src_stride == dst_stride && static_cast<size_t>(dst_stride) >= row_bytes) {
        std::memcpy(sw_frame_->data[0], bgra, static_cast<size_t>(dst_stride) * dst_h_);
      } else {
        for (uint32_t y = 0; y < dst_h_; ++y) {
          std::memcpy(sw_frame_->data[0] + static_cast<size_t>(y) * static_cast<size_t>(dst_stride),
                      bgra + static_cast<size_t>(y) * static_cast<size_t>(src_stride),
                      row_bytes);
        }
      }
      sws_src_w_ = src_w;
      sws_src_h_ = src_h;
      return true;
    }

    if (sw_pix_fmt_ == AV_PIX_FMT_BGR0) {
      // Fast multi-threaded SSE2 center-aligned bilinear downscale directly into NVENC BGR0 frame.
      if (!bgra_scaler_) {
        bgra_scaler_ = std::make_unique<FastBgraScaler>();
      }
      bgra_scaler_->scale(bgra, src_stride, src_w, src_h,
                          sw_frame_->data[0], sw_frame_->linesize[0], dst_w_, dst_h_);
      sws_src_w_ = src_w;
      sws_src_h_ = src_h;
      return true;
    }

    const uint8_t* color_src = bgra;
    int color_stride = src_stride;
    if (src_w != dst_w_ || src_h != dst_h_) {
      if (!bgra_scaler_) {
        bgra_scaler_ = std::make_unique<FastBgraScaler>();
      }
      const size_t need_bytes = static_cast<size_t>(dst_w_) * static_cast<size_t>(dst_h_) * 4U;
      if (scaled_bgra_buf_.size() != need_bytes) {
        scaled_bgra_buf_.resize(need_bytes);
      }
      const int scratch_stride = static_cast<int>(dst_w_ * 4U);
      bgra_scaler_->scale(bgra, src_stride, src_w, src_h,
                          scaled_bgra_buf_.data(), scratch_stride, dst_w_, dst_h_);
      color_src = scaled_bgra_buf_.data();
      color_stride = scratch_stride;
    }

    if (!sws_ || sws_in_w_ != dst_w_ || sws_in_h_ != dst_h_ || sws_dst_fmt_ != sw_pix_fmt_) {
      if (sws_) sws_freeContext(sws_);
      sws_ = create_threaded_sws(dst_w_, dst_h_, dst_w_, dst_h_, sw_pix_fmt_);
      if (!sws_) return false;
      sws_in_w_ = dst_w_;
      sws_in_h_ = dst_h_;
      sws_dst_fmt_ = sw_pix_fmt_;
    }
    sws_src_w_ = src_w;
    sws_src_h_ = src_h;
    const uint8_t* src_slices[1] = {color_src};
    int src_strides[1] = {color_stride};
    sws_scale(sws_, src_slices, src_strides, 0, static_cast<int>(dst_h_),
              sw_frame_->data, sw_frame_->linesize);
    return true;
  };

  auto submit_and_drain = [&](AVFrame* src_frame, bool do_idr) -> bool {
    AVFrame* encode_frame = src_frame;
    if (backend_kind_ == BackendKind::Vaapi) {
      if (!hw_frames_ctx_ || !hw_frame_) return false;
      av_frame_unref(hw_frame_);
      if (av_hwframe_get_buffer(hw_frames_ctx_, hw_frame_, 0) < 0) {
        return false;
      }
      if (av_hwframe_transfer_data(hw_frame_, src_frame, 0) < 0) {
        av_frame_unref(hw_frame_);
        return false;
      }
      encode_frame = hw_frame_;
    }

    encode_frame->pts = next_pts_++;
    encode_frame->pict_type = do_idr ? AV_PICTURE_TYPE_I : AV_PICTURE_TYPE_NONE;
#ifdef AV_FRAME_FLAG_KEY
    encode_frame->flags = do_idr ? AV_FRAME_FLAG_KEY : 0;
#else
    encode_frame->key_frame = do_idr ? 1 : 0;
#endif

    int rc = avcodec_send_frame(ctx_, encode_frame);
    if (backend_kind_ == BackendKind::Vaapi) {
      av_frame_unref(hw_frame_);
    }
    if (rc < 0) {
      return false;
    }

    while (true) {
      rc = avcodec_receive_packet(ctx_, pkt_);
      if (rc == AVERROR(EAGAIN) || rc == AVERROR_EOF) {
        break;
      }
      if (rc < 0) {
        return false;
      }
      if (pkt_->size > 0) {
        EncodedPacket ep;
        ep.data.assign(pkt_->data, pkt_->data + pkt_->size);
        ep.pts_us = pts_us;
        ep.is_idr = (pkt_->flags & AV_PKT_FLAG_KEY) != 0;
        ep.is_hevc = is_hevc_;
        out_packets.push_back(std::move(ep));
      }
      av_packet_unref(pkt_);
    }
    return true;
  };

  bool do_idr = force_idr || force_next_idr_;
  force_next_idr_ = false;

  // Zero-copy fast path for 1:1 NVENC BGR0 input: avcodec_send_frame synchronously uploads
  // host BGR0 rows to CUDA, eliminating the redundant per-frame CPU memcpy into sw_frame_.
  const size_t row_bytes = static_cast<size_t>(dst_w_) * 4U;
  if (backend_kind_ == BackendKind::Nvenc &&
      sw_pix_fmt_ == AV_PIX_FMT_BGR0 &&
      src_w == dst_w_ && src_h == dst_h_ &&
      src_stride > 0 && static_cast<size_t>(src_stride) >= row_bytes) {
    AVFrame* wrap_frame = av_frame_alloc();
    if (wrap_frame) {
      const size_t buf_bytes =
          static_cast<size_t>(src_stride) * (static_cast<size_t>(dst_h_) - 1U) + row_bytes;
      wrap_frame->format = AV_PIX_FMT_BGR0;
      wrap_frame->width = static_cast<int>(dst_w_);
      wrap_frame->height = static_cast<int>(dst_h_);
      wrap_frame->data[0] = const_cast<uint8_t*>(bgra);
      wrap_frame->linesize[0] = src_stride;
      wrap_frame->buf[0] = av_buffer_create(
          const_cast<uint8_t*>(bgra), buf_bytes, noop_av_buffer_free, nullptr, 0);
      if (wrap_frame->buf[0]) {
        sws_src_w_ = src_w;
        sws_src_h_ = src_h;
        const bool ok = submit_and_drain(wrap_frame, do_idr);
        av_frame_free(&wrap_frame);
        if (ok) {
          return true;
        }
        out_packets.clear();
      } else {
        wrap_frame->data[0] = nullptr;
        av_frame_free(&wrap_frame);
      }
    }
  }

  if (!prepare_sw_frame()) {
    return false;
  }

  if (submit_and_drain(sw_frame_, do_idr)) {
    return true;
  }

  // Runtime safety net: if a hardware encoder fails mid-session (e.g. GPU reset or driver update),
  // seamlessly fall back to CPU software encoding on the same frame instead of dropping the session.
  if (is_hw_) {
    std::fprintf(stderr, "[enc] hardware encoder %s failed at runtime; falling back to CPU software encoder\n",
                 codec_name_.c_str());
    std::fflush(stderr);
    if (open_sw_fallback(bitrate_bps_) && prepare_sw_frame()) {
      return submit_and_drain(sw_frame_, true);
    }
  }
  return false;
}

int run_video_encoder_self_test() {
  const EncoderInventory inv = enumerate_available_encoders();
  std::printf("[enc-test] inventory: %s\n", format_encoder_inventory_json(inv).c_str());

  constexpr uint32_t kW = 1920;
  constexpr uint32_t kH = 1080;
  std::vector<uint8_t> bgra(static_cast<size_t>(kW) * kH * 4U);
  auto fill_frame = [&](int idx) {
    for (uint32_t y = 0; y < kH; ++y) {
      uint8_t* row = bgra.data() + static_cast<size_t>(y) * kW * 4U;
      for (uint32_t x = 0; x < kW; ++x) {
        row[x * 4 + 0] = static_cast<uint8_t>((x + idx * 17) & 0xFF);
        row[x * 4 + 1] = static_cast<uint8_t>((y + idx * 9) & 0xFF);
        row[x * 4 + 2] = static_cast<uint8_t>(((x ^ y) + idx * 23) & 0xFF);
        row[x * 4 + 3] = 255;
      }
    }
  };

  auto test_one = [&](const std::string& label, const std::string& pref, bool hevc, bool expect_hw) -> bool {
    VideoEncoder enc;
    if (!enc.init(kW, kH, kW, kH, 60, 12000000, hevc, pref)) {
      std::fprintf(stderr, "[enc-test] FAIL %s: init failed\n", label.c_str());
      return false;
    }
    if (expect_hw && (!enc.is_hardware() || enc.active_encoder_id() != pref || enc.is_hevc() != hevc)) {
      std::fprintf(stderr, "[enc-test] FAIL %s: expected hw id=%s hevc=%d, got hw=%d id=%s codec=%s hevc=%d\n",
                   label.c_str(), pref.c_str(), hevc ? 1 : 0,
                   enc.is_hardware() ? 1 : 0, enc.active_encoder_id().c_str(),
                   enc.codec_name().c_str(), enc.is_hevc() ? 1 : 0);
      return false;
    }
    if (!expect_hw && enc.is_hardware()) {
      std::fprintf(stderr, "[enc-test] FAIL %s: expected CPU encoder, got %s\n",
                   label.c_str(), enc.codec_name().c_str());
      return false;
    }

    int64_t total_us = 0;
    size_t total_bytes = 0;
    bool idr0_ok = false;
    bool idr5_ok = false;
    int p_frames = 0;

    for (int f = 0; f < 8; ++f) {
      fill_frame(f);
      std::vector<EncodedPacket> pkts;
      const bool req_idr = (f == 0 || f == 5);
      const auto t0 = std::chrono::steady_clock::now();
      if (!enc.encode_bgra(bgra.data(), static_cast<int>(kW * 4U), kW, kH, f * 16666LL, req_idr, pkts)) {
        std::fprintf(stderr, "[enc-test] FAIL %s: encode_bgra failed on frame %d\n", label.c_str(), f);
        return false;
      }
      const auto t1 = std::chrono::steady_clock::now();
      total_us += std::chrono::duration_cast<std::chrono::microseconds>(t1 - t0).count();
      if (pkts.empty()) {
        std::fprintf(stderr, "[enc-test] FAIL %s: zero-latency violation (no output packet on frame %d)\n",
                     label.c_str(), f);
        return false;
      }
      for (const auto& p : pkts) {
        total_bytes += p.data.size();
        if (f == 0 && p.is_idr && verify_annexb_idr_packet(p.data, p.is_hevc)) idr0_ok = true;
        if (f == 5 && p.is_idr && verify_annexb_idr_packet(p.data, p.is_hevc)) idr5_ok = true;
        if (f != 0 && f != 5 && !p.is_idr) ++p_frames;
      }
      if (f == 3) {
        (void)enc.update_bitrate(6000000, true);
      }
    }

    if (!idr0_ok || !idr5_ok || p_frames < 4) {
      std::fprintf(stderr, "[enc-test] FAIL %s: idr0=%d idr5=%d p_frames=%d\n",
                   label.c_str(), idr0_ok ? 1 : 0, idr5_ok ? 1 : 0, p_frames);
      return false;
    }
    std::printf("[enc-test] PASS %-18s codec=%-11s id=%-10s avg=%.2fms bytes=%zu\n",
                label.c_str(), enc.codec_name().c_str(), enc.active_encoder_id().c_str(),
                static_cast<double>(total_us) / 8000.0, total_bytes);
    return true;
  };

  bool all_ok = true;
  for (const auto& hw : inv.hardware_encoders) {
    if (hw.supports_h264) {
      all_ok = test_one(hw.id + ":h264", hw.id, false, true) && all_ok;
    }
    if (hw.supports_hevc) {
      all_ok = test_one(hw.id + ":hevc", hw.id, true, true) && all_ok;
    }
  }
  if (inv.cpu_available) {
    all_ok = test_one("cpu:h264", "cpu", false, false) && all_ok;
  }

  // Also verify Retina-supersampled downscale path (3732x2336 -> 2800x1752) on default auto encoder.
  {
    constexpr uint32_t kSupW = 3732;
    constexpr uint32_t kSupH = 2336;
    constexpr uint32_t kDstW = 2800;
    constexpr uint32_t kDstH = 1752;
    std::vector<uint8_t> sup_bgra(static_cast<size_t>(kSupW) * kSupH * 4U, 0x80);
    VideoEncoder enc;
    if (!enc.init(kSupW, kSupH, kDstW, kDstH, 60, 16000000, true, "")) {
      std::fprintf(stderr, "[enc-test] FAIL supersample: init failed\n");
      all_ok = false;
    } else {
      int64_t total_us = 0;
      size_t total_bytes = 0;
      bool ok_sup = true;
      for (int f = 0; f < 6; ++f) {
        std::vector<EncodedPacket> pkts;
        const auto t0 = std::chrono::steady_clock::now();
        if (!enc.encode_bgra(sup_bgra.data(), static_cast<int>(kSupW * 4U), kSupW, kSupH,
                             f * 16666LL, f == 0, pkts) || pkts.empty()) {
          ok_sup = false;
          break;
        }
        const auto t1 = std::chrono::steady_clock::now();
        total_us += std::chrono::duration_cast<std::chrono::microseconds>(t1 - t0).count();
        for (const auto& p : pkts) total_bytes += p.data.size();
      }
      if (!ok_sup) {
        std::fprintf(stderr, "[enc-test] FAIL supersample encode\n");
        all_ok = false;
      } else {
        std::printf("[enc-test] PASS %-18s codec=%-11s id=%-10s avg=%.2fms bytes=%zu\n",
                    "supersample:150%", enc.codec_name().c_str(), enc.active_encoder_id().c_str(),
                    static_cast<double>(total_us) / 6000.0, total_bytes);
      }
    }
  }
  if (!all_ok) return 1;
  std::printf("[enc-test] ALL PASSED\n");
  return 0;
}

}  // namespace ldq::linux_streamer
