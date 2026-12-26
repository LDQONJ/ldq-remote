#include "video_encoder.hpp"

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdio>
#include <filesystem>
#include <fstream>
#include <thread>

extern "C" {
#include <libavutil/imgutils.h>
}

namespace ldq::linux_streamer {

namespace {

bool is_software_drm_render_node(const std::string& render_name) {
  auto is_sw_name = [](const std::string& s) {
    return s == "vgem" || s == "vkms" || s == "simpledrm" || s == "evdi";
  };
  std::error_code ec;
  const std::filesystem::path dev_dir = std::filesystem::path("/sys/class/drm") / render_name / "device";
  const std::filesystem::path driver_link = dev_dir / "driver";
  if (std::filesystem::exists(driver_link, ec)) {
    const std::string drv = std::filesystem::canonical(driver_link, ec).filename().string();
    if (!ec && is_sw_name(drv)) return true;
  }
  ec.clear();
  if (std::filesystem::exists(dev_dir, ec)) {
    const std::string dev_name = std::filesystem::canonical(dev_dir, ec).filename().string();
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

bool has_dri_render_node(std::string& out_path) {
  std::error_code ec;
  const std::filesystem::path dri("/dev/dri");
  if (!std::filesystem::exists(dri, ec)) return false;
  for (const auto& ent : std::filesystem::directory_iterator(dri, ec)) {
    const std::string name = ent.path().filename().string();
    if (name.rfind("renderD", 0) == 0) {
      if (is_software_drm_render_node(name)) continue;
      out_path = ent.path().string();
      return true;
    }
  }
  return false;
}

bool has_nvidia_device() {
  std::error_code ec;
  return std::filesystem::exists("/dev/nvidia0", ec) || std::filesystem::exists("/dev/nvidiactl", ec);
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

SwsContext* create_threaded_sws(uint32_t src_w, uint32_t src_h, uint32_t dst_w, uint32_t dst_h) {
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
  av_opt_set_int(ctx, "dst_format", static_cast<int64_t>(AV_PIX_FMT_YUV420P), 0);
  av_opt_set_int(ctx, "sws_flags", static_cast<int64_t>(flags), 0);
  av_opt_set_int(ctx, "threads", static_cast<int64_t>(sws_threads), 0);
  if (sws_init_context(ctx, nullptr, nullptr) < 0) {
    sws_freeContext(ctx);
    return sws_getContext(
        static_cast<int>(src_w), static_cast<int>(src_h), AV_PIX_FMT_BGR0,
        static_cast<int>(dst_w), static_cast<int>(dst_h), AV_PIX_FMT_YUV420P,
        flags, nullptr, nullptr, nullptr);
  }
  return ctx;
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
  EncoderInventory inv;
  inv.cpu_available = (avcodec_find_encoder_by_name("libx264") != nullptr) ||
                      (avcodec_find_encoder_by_name("libopenh264") != nullptr) ||
                      (avcodec_find_encoder_by_name("libx265") != nullptr);

  std::string render_node;
  if (has_dri_render_node(render_node)) {
    bool va_h264 = avcodec_find_encoder_by_name("h264_vaapi") != nullptr;
    bool va_hevc = avcodec_find_encoder_by_name("hevc_vaapi") != nullptr;
    if (va_h264 || va_hevc) {
      HardwareEncoderInfo h;
      h.id = "gpu:vaapi";
      h.vendor = "vaapi";
      h.adapter_name = "VA-API (" + render_node + ")";
      h.encoder_name = "VA-API";
      h.supports_h264 = va_h264;
      h.supports_hevc = va_hevc;
      inv.hardware_encoders.push_back(std::move(h));
    }
  }
  if (has_nvidia_device()) {
    bool nv_h264 = avcodec_find_encoder_by_name("h264_nvenc") != nullptr;
    bool nv_hevc = avcodec_find_encoder_by_name("hevc_nvenc") != nullptr;
    if (nv_h264 || nv_hevc) {
      HardwareEncoderInfo h;
      h.id = "gpu:nvidia";
      h.vendor = "nvidia";
      h.adapter_name = "NVIDIA NVENC";
      h.encoder_name = "NVENC";
      h.supports_h264 = nv_h264;
      h.supports_hevc = nv_hevc;
      inv.hardware_encoders.push_back(std::move(h));
    }
  }
  return inv;
}

VideoEncoder::~VideoEncoder() {
  close();
}

void VideoEncoder::close() {
  if (sws_) {
    sws_freeContext(sws_);
    sws_ = nullptr;
  }
  if (pkt_) {
    av_packet_free(&pkt_);
  }
  if (yuv_frame_) {
    av_frame_free(&yuv_frame_);
  }
  if (ctx_) {
    avcodec_free_context(&ctx_);
  }
  sws_src_w_ = 0;
  sws_src_h_ = 0;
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

  // Leave ~10% headroom for P2P/NACK/audio overhead so the stream respects the user's cap.
  const uint32_t max_kbps = std::max<uint32_t>(400, (bitrate_bps / 1000U) * 9U / 10U);
  const uint32_t buf_kbps = std::clamp<uint32_t>(max_kbps / 3U, 180U, 3000U);
  const int gop_frames = std::clamp<int>(static_cast<int>(fps * 4), 60, 180);
  const int min_keyint = std::clamp<int>(static_cast<int>(fps / 2), 10, 30);
  c->gop_size = gop_frames;
  c->keyint_min = min_keyint;
  c->max_b_frames = 0;
  c->refs = 1;
  c->color_range = AVCOL_RANGE_MPEG;

  unsigned hw_threads = std::thread::hardware_concurrency();
  c->thread_count = std::clamp(static_cast<int>(hw_threads == 0 ? 4 : hw_threads / 2), 2, 8);
  c->thread_type = FF_THREAD_SLICE;

  std::string cname(name);
  if (cname == "libx264") {
    // Capped-CRF + Main (CABAC, zero B-frames) cuts desktop bitrate ~2x vs Baseline ABR
    // and keeps static screens near-idle while strictly capping motion bursts under max_kbps.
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

  if (ctx_) {
    avcodec_free_context(&ctx_);
  }
  ctx_ = c;
  codec_name_ = cname;
  is_hevc_ = hevc;
  is_hw_ = false;
  active_encoder_id_ = "cpu";
  active_encoder_name_ = "CPU (" + cname + ")";
  return true;
}

bool VideoEncoder::reopen_codec_locked(uint32_t bitrate_bps) {
  bool opened = false;
  // On CPU-only software encoding, prefer libx264 (superfast/zerolatency) over libx265
  // because libx265 at high resolutions only reaches ~4-8fps on typical servers and stalls
  // IDR recovery; honor libx265 first only when explicitly requested via encoder_pref_.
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
  }
  return opened;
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

  yuv_frame_ = av_frame_alloc();
  pkt_ = av_packet_alloc();
  if (!yuv_frame_ || !pkt_) {
    close();
    return false;
  }
  yuv_frame_->format = AV_PIX_FMT_YUV420P;
  yuv_frame_->width = static_cast<int>(dst_w_);
  yuv_frame_->height = static_cast<int>(dst_h_);
  if (av_frame_get_buffer(yuv_frame_, 32) < 0) {
    close();
    return false;
  }

  if (src_w > 0 && src_h > 0) {
    sws_ = create_threaded_sws(src_w, src_h, dst_w_, dst_h_);
    sws_src_w_ = src_w;
    sws_src_h_ = src_h;
  }

  std::printf("[enc] opened %s (%s) %ux%u @%ufps cap=%ukbps crf=%d pref=%s threads=%d\n",
              codec_name_.c_str(), is_hevc_ ? "HEVC" : "H.264",
              dst_w_, dst_h_, fps_, bitrate_bps_ / 1000,
              crf_for_bitrate_bps(bitrate_bps_, is_hevc_),
              encoder_pref_.empty() ? "auto" : encoder_pref_.c_str(),
              ctx_->thread_count);
  std::fflush(stdout);
  return true;
}

bool VideoEncoder::update_bitrate(uint32_t bitrate_bps, bool is_user_change) {
  uint32_t clamped = std::clamp<uint32_t>(bitrate_bps, 500000, 100000000);
  if (clamped == bitrate_bps_ || !ctx_) return false;
  uint32_t diff = (clamped > bitrate_bps_) ? (clamped - bitrate_bps_) : (bitrate_bps_ - clamped);
  // Avoid repeatedly destroying/recreating software codecs on congestion oscillation;
  // user slider changes apply immediately, automatic updates require >=800kbps and >=33% delta.
  if (!is_user_change && (diff < 800000 || diff * 3 < bitrate_bps_)) {
    return false;
  }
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
  if (!ctx_ || !yuv_frame_ || !pkt_ || !bgra || src_w == 0 || src_h == 0) {
    return false;
  }
  if (!sws_ || sws_src_w_ != src_w || sws_src_h_ != src_h) {
    if (sws_) sws_freeContext(sws_);
    sws_ = create_threaded_sws(src_w, src_h, dst_w_, dst_h_);
    if (!sws_) return false;
    sws_src_w_ = src_w;
    sws_src_h_ = src_h;
  }

  if (av_frame_make_writable(yuv_frame_) < 0) {
    return false;
  }
  const uint8_t* src_slices[1] = {bgra};
  int src_strides[1] = {src_stride};
  sws_scale(sws_, src_slices, src_strides, 0, static_cast<int>(src_h),
            yuv_frame_->data, yuv_frame_->linesize);

  bool do_idr = force_idr || force_next_idr_;
  force_next_idr_ = false;
  yuv_frame_->pts = next_pts_++;
  yuv_frame_->pict_type = do_idr ? AV_PICTURE_TYPE_I : AV_PICTURE_TYPE_NONE;
#ifdef AV_FRAME_FLAG_KEY
  yuv_frame_->flags = do_idr ? AV_FRAME_FLAG_KEY : 0;
#else
  yuv_frame_->key_frame = do_idr ? 1 : 0;
#endif

  int rc = avcodec_send_frame(ctx_, yuv_frame_);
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
}

}  // namespace ldq::linux_streamer
