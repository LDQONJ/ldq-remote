#pragma once

#include <cstdint>
#include <memory>
#include <string>
#include <vector>

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/buffer.h>
#include <libavutil/frame.h>
#include <libavutil/hwcontext.h>
#include <libavutil/opt.h>
#include <libswscale/swscale.h>
}

namespace ldq::linux_streamer {

struct EncodedPacket {
  std::vector<uint8_t> data;
  int64_t pts_us = 0;
  bool is_idr = false;
  bool is_hevc = false;
};

struct HardwareEncoderInfo {
  std::string id;            // e.g. "gpu:nvidia" | "gpu:intel" | "gpu:amd" | "gpu:vaapi"
  std::string vendor;        // e.g. "nvidia" | "intel" | "amd" | "vaapi"
  std::string adapter_name;  // e.g. "NVIDIA GeForce GTX 1070"
  std::string encoder_name;  // e.g. "NVIDIA NVENC" | "Intel VA-API"
  std::string device_path;   // e.g. "/dev/dri/renderD128" (internal, not serialized)
  bool supports_hevc = false;
  bool supports_h264 = false;
};

struct EncoderInventory {
  bool cpu_available = false;
  std::vector<HardwareEncoderInfo> hardware_encoders;
};

std::string normalize_encoder_preference(const std::string& raw);
EncoderInventory enumerate_available_encoders();
std::string format_encoder_inventory_json(const EncoderInventory& inv);
int run_video_encoder_self_test();

class VideoEncoder {
 public:
  VideoEncoder();
  ~VideoEncoder();

  VideoEncoder(const VideoEncoder&) = delete;
  VideoEncoder& operator=(const VideoEncoder&) = delete;

  bool init(
      uint32_t src_w,
      uint32_t src_h,
      uint32_t dst_w,
      uint32_t dst_h,
      uint32_t fps,
      uint32_t bitrate_bps,
      bool prefer_hevc,
      const std::string& encoder_pref = "");
  void close();

  bool encode_bgra(
      const uint8_t* bgra,
      int src_stride,
      uint32_t src_w,
      uint32_t src_h,
      int64_t pts_us,
      bool force_idr,
      std::vector<EncodedPacket>& out_packets);

  // Reconfigures encoder bitrate. User slider changes apply immediately;
  // congestion-driven updates require a material delta to avoid encoder churn.
  // Returns true if an immediate IDR frame should be requested.
  bool update_bitrate(uint32_t bitrate_bps, bool is_user_change = false);

  bool is_open() const { return ctx_ != nullptr; }
  uint32_t src_width() const { return sws_src_w_; }
  uint32_t src_height() const { return sws_src_h_; }
  uint32_t width() const { return dst_w_; }
  uint32_t height() const { return dst_h_; }
  uint32_t fps() const { return fps_; }
  uint32_t bitrate_bps() const { return bitrate_bps_; }
  bool is_hevc() const { return is_hevc_; }
  bool prefer_hevc() const { return prefer_hevc_; }
  const std::string& encoder_pref() const { return encoder_pref_; }
  bool is_hardware() const { return is_hw_; }
  const std::string& codec_name() const { return codec_name_; }
  const std::string& active_encoder_id() const { return active_encoder_id_; }
  const std::string& active_encoder_name() const { return active_encoder_name_; }

 private:
  enum class BackendKind {
    Software = 0,
    Nvenc = 1,
    Vaapi = 2,
  };

  void reset_codec_resources();
  bool allocate_sw_frame();
  bool try_open_nvenc_codec(
      const HardwareEncoderInfo& info,
      bool hevc,
      uint32_t dst_w,
      uint32_t dst_h,
      uint32_t fps,
      uint32_t bitrate_bps);
  bool try_open_vaapi_codec(
      const HardwareEncoderInfo& info,
      bool hevc,
      uint32_t dst_w,
      uint32_t dst_h,
      uint32_t fps,
      uint32_t bitrate_bps);
  bool try_open_sw_codec(
      const char* name,
      bool hevc,
      uint32_t dst_w,
      uint32_t dst_h,
      uint32_t fps,
      uint32_t bitrate_bps);
  bool open_sw_fallback(uint32_t bitrate_bps);
  bool reopen_codec_locked(uint32_t bitrate_bps);

  AVCodecContext* ctx_ = nullptr;
  AVBufferRef* hw_device_ctx_ = nullptr;
  AVBufferRef* hw_frames_ctx_ = nullptr;
  AVFrame* sw_frame_ = nullptr;
  AVFrame* hw_frame_ = nullptr;
  AVPacket* pkt_ = nullptr;
  SwsContext* sws_ = nullptr;
  struct FastBgraScaler;
  std::unique_ptr<FastBgraScaler> bgra_scaler_;
  std::vector<uint8_t> scaled_bgra_buf_;

  BackendKind backend_kind_ = BackendKind::Software;
  AVPixelFormat sw_pix_fmt_ = AV_PIX_FMT_YUV420P;
  AVPixelFormat sws_dst_fmt_ = AV_PIX_FMT_NONE;

  uint32_t sws_src_w_ = 0;
  uint32_t sws_src_h_ = 0;
  uint32_t sws_in_w_ = 0;
  uint32_t sws_in_h_ = 0;
  uint32_t dst_w_ = 0;
  uint32_t dst_h_ = 0;
  uint32_t fps_ = 60;
  uint32_t bitrate_bps_ = 12000000;
  bool prefer_hevc_ = false;
  std::string encoder_pref_;
  int64_t next_pts_ = 0;
  bool is_hevc_ = false;
  bool is_hw_ = false;
  bool force_next_idr_ = false;
  std::string codec_name_;
  std::string active_encoder_id_ = "cpu";
  std::string active_encoder_name_ = "CPU";
};

}  // namespace ldq::linux_streamer
