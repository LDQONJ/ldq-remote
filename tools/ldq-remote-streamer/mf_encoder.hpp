#pragma once

#include <d3d11.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <icodecapi.h>
#include <codecapi.h>
#include <wrl/client.h>

#include <chrono>
#include <cstdint>
#include <deque>
#include <string>
#include <vector>

namespace ldq {

class DxgiCapturer;

// Returns true when an MFT returned by hardware enumeration is actually a
// Microsoft software/Store CPU encoder (or unaccelerated non-D3D11 wrapper)
// that must be skipped during the hardware pass.
bool should_skip_hardware_pass_mft(const std::string& friendly_name,
                                   bool d3d11_aware,
                                   bool has_d3d11_device);

struct HardwareEncoderInfo {
  std::string id;           // e.g. "gpu:nvidia", "gpu:intel", "gpu:amd", "gpu:qualcomm"
  std::string vendor;       // e.g. "nvidia", "intel", "amd", "qualcomm"
  std::string adapter_name; // e.g. "NVIDIA GeForce GTX 1070"
  std::string encoder_name; // matched MFT friendly name
  bool supports_hevc = false;
  bool supports_h264 = false;
};

struct EncoderInventory {
  bool cpu_available = false;
  std::vector<HardwareEncoderInfo> hardware_encoders;
};

std::string normalize_encoder_preference(const std::string& raw);
std::string normalize_capture_mode_preference(const std::string& raw);
std::string classify_dxgi_adapter_vendor(uint32_t vendor_id, const std::string& desc_utf8);
std::string classify_encoder_vendor(const std::string& friendly_name,
                                    const std::string& hw_vendor_attr = {});
bool mft_matches_encoder_preference(const std::string& preference,
                                    const std::string& friendly_name,
                                    const std::string& hw_vendor_attr = {});
EncoderInventory enumerate_available_encoders();
std::string format_encoder_inventory_json(const EncoderInventory& inv);

struct EncodedPacket {
  std::vector<uint8_t> data;
  bool is_idr = false;
  int64_t pts_100ns = 0;
};

class MfEncoder {
 public:
  MfEncoder() = default;
  ~MfEncoder();

  bool init(ID3D11Device* d3d11_device,
            uint32_t width,
            uint32_t height,
            uint32_t fps,
            uint32_t bitrate_bps,
            bool prefer_hevc,
            const std::string& encoder_pref = {},
            bool nonblocking_async = false);

  bool reconfigure(ID3D11Device* d3d11_device,
                   uint32_t width,
                   uint32_t height,
                   uint32_t fps,
                   uint32_t bitrate_bps,
                   bool prefer_hevc,
                   const std::string& encoder_pref = {},
                   bool nonblocking_async = false);

  void shutdown();
  void set_bitrate(uint32_t bitrate_bps);
  void request_idr();

  bool encode_frame(ID3D11Texture2D* d3d11_nv12_tex,
                    DxgiCapturer* cpu_fallback_capturer,
                    int64_t pts_100ns,
                    EncodedPacket& out_pkt);
  bool poll_encoded_packet(EncodedPacket& out_pkt);
  int in_flight_outputs() const { return in_flight_outputs_; }
  int need_input_credits() const { return need_input_credits_; }
  bool is_congested() const {
    return is_async_ &&
           (in_flight_outputs_ >= 2 ||
            (in_flight_outputs_ >= 1 && need_input_credits_ <= 0));
  }

  bool is_hevc() const { return is_hevc_; }
  bool is_hardware() const { return is_hardware_; }
  bool uses_d3d11() const { return uses_d3d11_; }
  uint32_t width() const { return width_; }
  uint32_t height() const { return height_; }
  uint32_t fps() const { return fps_; }
  uint32_t bitrate_bps() const { return bitrate_bps_; }
  const std::string& codec_name() const { return codec_name_; }
  const std::string& encoder_friendly_name() const { return friendly_name_; }
  const std::string& active_vendor() const { return active_vendor_; }
  std::string active_encoder_id() const {
    if (!initialized_) return "";
    if (!is_hardware_) return "cpu";
    if (!active_vendor_.empty()) return "gpu:" + active_vendor_;
    return "";
  }

 private:
  enum class D3D11InputMode { kNone, kZeroCopy, kUpload };

  bool try_open_encoder(ID3D11Device* enc_d3d11_device,
                        IMFDXGIDeviceManager* enc_dxgi_mgr,
                        bool try_hevc,
                        bool try_hardware,
                        D3D11InputMode d3d11_mode,
                        const std::string& filter_vendor,
                        bool strict_vendor_match);
  bool activate_and_configure(IMFActivate* activate,
                              ID3D11Device* enc_d3d11_device,
                              IMFDXGIDeviceManager* enc_dxgi_mgr,
                              bool try_hevc,
                              bool try_hardware,
                              D3D11InputMode d3d11_mode,
                              const std::string& filter_vendor,
                              bool strict_vendor_match);
  bool configure_codec_api();
  void apply_rate_control_limits(uint32_t target_bps);
  bool configure_media_types(bool is_hevc);
  bool allocate_gpu_ring(ID3D11Device* d3d11_device, bool need_upload_staging);
  bool create_input_sample(ID3D11Texture2D* d3d11_nv12_tex,
                           DxgiCapturer* cpu_fallback_capturer,
                           int64_t pts_100ns,
                           Microsoft::WRL::ComPtr<IMFSample>& out_sample);
  bool process_output_sync(EncodedPacket& out_pkt);
  bool drain_output_sample(EncodedPacket& out_pkt);
  void pump_async_events_nowait();
  bool pop_ready_packet(EncodedPacket& out_pkt);
  bool check_annexb_idr(const uint8_t* data, size_t len) const;

  bool mf_started_ = false;
  bool initialized_ = false;
  bool is_hevc_ = false;
  bool is_hardware_ = false;
  bool uses_d3d11_ = false;
  D3D11InputMode d3d11_input_mode_ = D3D11InputMode::kNone;
  bool is_async_ = false;
  bool nonblocking_async_ = false;
  int need_input_credits_ = 0;
  int in_flight_outputs_ = 0;
  int consecutive_needin_timeouts_ = 0;
  std::chrono::steady_clock::time_point first_in_flight_at_{};
  std::deque<EncodedPacket> ready_packets_;

  uint32_t width_ = 1920;
  uint32_t height_ = 1080;
  uint32_t fps_ = 60;
  uint32_t bitrate_bps_ = 12000000;
  uint32_t configured_peak_bitrate_bps_ = 0;
  bool pending_idr_ = false;
  bool logged_mismatch_ = false;
  UINT out_stream_flags_ = 0;
  DWORD out_min_size_ = 1024 * 1024;

  std::string encoder_pref_;
  std::string active_vendor_;
  std::string codec_name_;
  std::string friendly_name_;

  Microsoft::WRL::ComPtr<ID3D11Device> d3d11_dev_;
  Microsoft::WRL::ComPtr<ID3D11DeviceContext> d3d11_ctx_;
  Microsoft::WRL::ComPtr<IMFDXGIDeviceManager> dxgi_mgr_;
  UINT dxgi_reset_token_ = 0;

  Microsoft::WRL::ComPtr<IMFTransform> transform_;
  Microsoft::WRL::ComPtr<IMFMediaEventGenerator> event_gen_;
  Microsoft::WRL::ComPtr<ICodecAPI> codec_api_;

  std::vector<Microsoft::WRL::ComPtr<ID3D11Texture2D>> gpu_ring_;
  Microsoft::WRL::ComPtr<ID3D11Texture2D> gpu_upload_staging_;
  size_t gpu_ring_idx_ = 0;
  std::vector<uint8_t> cpu_nv12_buf_;
};

}  // namespace ldq
