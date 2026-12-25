#pragma once

#include <cstdint>
#include <string>
#include <vector>

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/frame.h>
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
  std::string id;            // e.g. "gpu:vaapi"
  std::string vendor;        // e.g. "vaapi" | "nvidia"
  std::string adapter_name;  // e.g. "VA-API (/dev/dri/renderD128)"
  std::string encoder_name;  // e.g. "VA-API H.264/HEVC"
  bool supports_hevc = false;
  bool supports_h264 = false;
};

struct EncoderInventory {
  bool cpu_available = false;
  std::vector<HardwareEncoderInfo> hardware_encoders;
};

std::string normalize_encoder_preference(const std::string& raw);
EncoderInventory enumerate_available_encoders();

class VideoEncoder {
 public:
  VideoEncoder() = default;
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
  // congestion-driven updates require a material delta to avoid software encoder churn.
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
  bool try_open_sw_codec(
      const char* name,
      bool hevc,
      uint32_t dst_w,
      uint32_t dst_h,
      uint32_t fps,
      uint32_t bitrate_bps);
  bool reopen_codec_locked(uint32_t bitrate_bps);

  AVCodecContext* ctx_ = nullptr;
  AVFrame* yuv_frame_ = nullptr;
  AVPacket* pkt_ = nullptr;
  SwsContext* sws_ = nullptr;

  uint32_t sws_src_w_ = 0;
  uint32_t sws_src_h_ = 0;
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
