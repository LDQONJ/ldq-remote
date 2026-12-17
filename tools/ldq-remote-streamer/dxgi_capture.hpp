#pragma once

#include <d3d11.h>
#include <d3d11_1.h>
#include <dxgi1_5.h>
#include <wrl/client.h>

#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace ldq {

struct CursorUpdate {
  bool position_changed = false;
  bool shape_changed = false;
  bool visible = true;
  uint16_t x = 0;
  uint16_t y = 0;
  uint16_t shape_w = 0;
  uint16_t shape_h = 0;
  uint16_t hot_x = 0;
  uint16_t hot_y = 0;
  uint64_t shape_hash = 0;
  std::vector<uint8_t> rgba;
};

struct DesktopRect {
  int left = 0;
  int top = 0;
  int width = 1920;
  int height = 1080;
};

void fit_preserving_aspect(
    uint32_t cap_w,
    uint32_t cap_h,
    uint32_t req_w,
    uint32_t req_h,
    uint32_t& out_w,
    uint32_t& out_h);

void dxgi_position_to_hotspot_stream(
    int pos_x,
    int pos_y,
    uint16_t hot_x,
    uint16_t hot_y,
    uint32_t capture_w,
    uint32_t capture_h,
    uint32_t stream_w,
    uint32_t stream_h,
    uint16_t& out_x,
    uint16_t& out_y);

bool convert_dxgi_pointer_shape_to_rgba(
    UINT shape_type,
    uint32_t width,
    uint32_t height,
    uint32_t pitch,
    const uint8_t* src_bytes,
    size_t src_len,
    std::vector<uint8_t>& out_rgba);

bool extract_rgba_from_hcursor(
    HCURSOR hcursor,
    uint16_t& out_w,
    uint16_t& out_h,
    uint16_t& out_hot_x,
    uint16_t& out_hot_y,
    std::vector<uint8_t>& out_rgba);

struct CursorRefMetrics {
  uint16_t arrow_vis_height_px = 0;
  uint16_t scale_percent = 0;
  uint32_t dpi = 96;
  uint32_t cursor_base_size = 32;
};

uint16_t measure_rgba_visible_height(
    const uint8_t* rgba,
    uint16_t width,
    uint16_t height,
    uint8_t alpha_threshold = 32);

CursorRefMetrics query_host_cursor_ref_metrics(const DesktopRect& rect);

bool should_run_suppressed_cursor_probe(
    bool has_last_probe,
    bool same_pt,
    bool same_hwnd,
    int64_t elapsed_ms,
    bool defer_for_mouse_btn,
    bool settled_after_move);

bool normalize_extracted_hcursor_rgba(
    uint16_t& io_w,
    uint16_t& io_h,
    uint16_t& io_hot_x,
    uint16_t& io_hot_y,
    std::vector<uint8_t>& io_rgba,
    int host_sm_cursor,
    uint32_t cursor_base_size);

/// Normalizes a DXGI_MODE_ROTATION value (treating UNSPECIFIED as IDENTITY).
DXGI_MODE_ROTATION normalize_dxgi_rotation(DXGI_MODE_ROTATION rot);

/// Returns the inverse clockwise rotation (so inverse(90) == 270, inverse(180) == 180).
DXGI_MODE_ROTATION inverse_dxgi_rotation(DXGI_MODE_ROTATION rot);

/// Rotates a strided BGRA8 image into tightly packed desktop-oriented BGRA8 pixels.
bool rotate_bgra_buffer(
    const uint8_t* src_bgra,
    uint32_t src_pitch,
    uint32_t src_w,
    uint32_t src_h,
    DXGI_MODE_ROTATION rotation,
    std::vector<uint8_t>& out_bgra,
    uint32_t& out_w,
    uint32_t& out_h);

/// Capture pipeline execution mode used by DxgiCapturer.
enum class CapturePipelineMode {
  kDxgi = 0,               // Normal DXGI Desktop Duplication on display output's GPU (or WARP)
  kGdiCpu = 1,             // Pure CPU GDI BitBlt + CPU SSE2 NV12 (0 D3D11 devices)
  kGdiTargetGpu = 2,       // Cross-GPU offload: GDI BitBlt + Target GPU D3D11 VideoProcessor (0 display-GPU devices)
  kDxgiSecureDesktop = 3,  // Temporary DXGI fallback during Winlogon / Lock Screen / UAC
};

const char* capture_pipeline_mode_tag(CapturePipelineMode mode);

/// Pure decision helper: chooses between DXGI capture (ZeroCopy / CrossGPU / DXGI+CPU) and
/// aggressive GDI offload (CPU or target GPU) plus Winlogon secure-desktop DXGI fallback.
CapturePipelineMode resolve_capture_pipeline_mode(
    const std::string& encoder_pref,
    const std::string& capture_mode_pref,
    bool is_default_desktop,
    const std::string& display_adapter_vendor,
    bool has_target_gpu_adapter,
    bool has_any_hardware_gpu = true);

/// Returns true when the active input desktop differs from the desktop bound to DXGI/D3D capture.
bool should_reinit_for_desktop_change(
    const std::wstring& bound_desktop,
    const std::wstring& active_desktop,
    bool using_gdi_fallback,
    bool requested_force_gdi,
    bool offload_gdi_policy = false);

/// Returns percentage of strided BGRA pixels whose RGB channels differ by >8 (ignoring alpha).
double compute_bgra_rgb_divergence_pct(
    const uint8_t* a,
    size_t a_pitch,
    const uint8_t* b,
    size_t b_pitch,
    uint32_t width,
    uint32_t height,
    uint32_t sample_step = 8);

/// Fast SIMD/word-level exact buffer comparison for packed BGRA frames.
bool bgra_buffers_differ_fast(const uint8_t* a, const uint8_t* b, size_t bytes);

class DxgiCapturer {
 public:
  DxgiCapturer();
  ~DxgiCapturer();

  bool init(uint32_t stream_w,
            uint32_t stream_h,
            bool force_gdi = false,
            const wchar_t* preferred_gdi_device = nullptr,
            bool force_cpu_pipeline = false,
            const std::string& target_encoder_pref = {},
            const std::string& target_capture_mode_pref = {});
  bool sync_encoder_preference_without_reinit(
      const std::string& encoder_pref,
      const std::string& capture_mode_pref = {});
  bool update_output_size(uint32_t stream_w, uint32_t stream_h);
  void release_capture_resources();

  // Acquires and GPU-scales next frame into internal NV12 texture.
  // Returns: 1 = frame captured/ready, 0 = timeout (no visual change), -1 = error.
  int acquire_nv12_frame(
      uint32_t timeout_ms,
      bool force_reuse_cached,
      CursorUpdate* cursor_out,
      bool render_nv12 = true);
  bool prime_initial_frame_from_gdi();

  ID3D11Device* device() const { return device_.Get(); }
  ID3D11DeviceContext* context() const { return ctx_.Get(); }
  ID3D11Texture2D* nv12_texture() const { return nv12_tex_.Get(); }
  bool uses_cpu_pipeline() const { return use_cpu_pipeline_; }
  bool is_ready() const { return capture_w_ > 0 && stream_w_ > 0 && (static_cast<bool>(nv12_tex_) || use_cpu_pipeline_); }
  bool has_cached_frame() const { return has_cached_frame_; }
  bool has_pending_dirty_frame() const { return has_pending_dirty_frame_; }
  bool is_gdi_fallback() const { return use_gdi_fallback_; }
  CapturePipelineMode capture_mode() const { return capture_mode_; }
  const char* capture_mode_tag() const { return capture_pipeline_mode_tag(capture_mode_); }
  bool is_secure_desktop_dxgi_fallback() const { return capture_mode_ == CapturePipelineMode::kDxgiSecureDesktop; }
  bool is_gdi_offload() const {
    return capture_mode_ == CapturePipelineMode::kGdiCpu ||
           capture_mode_ == CapturePipelineMode::kGdiTargetGpu;
  }
  const std::string& display_adapter_vendor() const { return display_adapter_vendor_; }
  const std::string& capture_adapter_vendor() const { return capture_adapter_vendor_; }
  const std::string& active_capture_warning() const { return capture_warning_; }
  bool copy_nv12_to_cpu(std::vector<uint8_t>& out_buf);
  bool copy_nv12_to_mapped_surface(uint8_t* dst_y, uint8_t* dst_uv, uint32_t dst_pitch);

  uint32_t capture_width() const { return capture_w_; }
  uint32_t capture_height() const { return capture_h_; }
  uint32_t stream_width() const { return stream_w_; }
  uint32_t stream_height() const { return stream_h_; }
  uint64_t capture_generation() const { return capture_generation_; }
  DesktopRect desktop_rect() const { return desktop_rect_; }
  const std::wstring& bound_desktop_name() const { return bound_desktop_name_; }
  const std::wstring& active_gdi_device() const { return active_gdi_device_; }

  bool is_dxgi_pointer_visible() const { return dxgi_pointer_visible_; }
  static bool should_suppress_hcursor_fallback_visibility(
      bool dxgi_has_pointer_pos,
      bool dxgi_pointer_visible,
      bool suppressed) {
    return dxgi_has_pointer_pos && !dxgi_pointer_visible && !suppressed;
  }

  static int run_cursor_conversion_self_test();
  static int run_cpu_pipeline_self_test();

 private:
  struct CpuWorkerPool;
  struct SuppressedCursorProbe;

  bool init_gdi_fallback(const DesktopRect* preferred_rect,
                         uint32_t stream_w,
                         uint32_t stream_h,
                         const std::string& gdi_target_vendor = {},
                         CapturePipelineMode mode = CapturePipelineMode::kGdiCpu,
                         const std::wstring* resolved_gdi_device = nullptr);
  void release_gdi_fallback();
  void gdi_capture_thread_loop();
  void update_gdi_capture_warning_if_due(bool force = false);
  int acquire_gdi_frame(uint32_t timeout_ms, bool force_reuse_cached, CursorUpdate* cursor_out, bool render_nv12);
  bool create_duplication(bool quick = false, bool* out_mode_changed = nullptr);
  bool create_video_processor(uint32_t stream_w, uint32_t stream_h);
  bool create_cpu_pipeline(uint32_t stream_w, uint32_t stream_h, bool need_d3d_staging);
  bool allocate_last_bgra_texture(uint32_t tex_w, uint32_t tex_h);
  bool render_last_bgra_to_nv12_vp();
  bool has_output_mode_changed() const;
  bool reinit_for_mode_change(const char* reason);
  bool adapt_pre_rotated_texture_shape(uint32_t tex_w, uint32_t tex_h);
  void release_cpu_pipeline();
  bool convert_bgra_to_cpu_nv12(const uint8_t* src_bgra, uint32_t src_pitch, bool detect_dirty_rows);
  bool convert_texture_to_cpu_nv12();
  void release_duplication();
  bool extract_cursor_shape(const DXGI_OUTDUPL_FRAME_INFO& info, CursorUpdate& out);
  void map_screen_cursor_to_stream(POINT pt, uint16_t& out_x, uint16_t& out_y) const;
  void poll_hcursor_fallback(CursorUpdate& out, bool force_immediate = false);
  void resolve_effective_cursor_from_ci(
      const CURSORINFO& ci,
      HCURSOR& out_hc,
      bool& out_visible,
      bool& out_suppressed,
      bool touch_cursor_suppressed = false);
  void poll_hcursor_shape_from_ci(
      const CURSORINFO& ci,
      CursorUpdate& out,
      bool immediate,
      bool allow_pos_seed);
  bool reinit_for_desktop_transition(const wchar_t* reason, const std::wstring& active_desktop);
  bool check_desktop_transition_or_stale(bool force_check = false);
  void arm_desktop_transition_tracking();
  double sample_gdi_divergence_pct() const;

  std::wstring preferred_gdi_device_;
  std::wstring bound_desktop_name_;
  bool requested_force_gdi_ = false;
  bool requested_force_cpu_pipeline_ = false;
  std::string requested_encoder_pref_;
  std::string requested_capture_mode_pref_;
  CapturePipelineMode capture_mode_ = CapturePipelineMode::kDxgi;
  std::string display_adapter_vendor_;
  std::string capture_adapter_vendor_;
  std::string capture_warning_;
  bool gdi_prev_bgra_valid_ = false;
  std::chrono::steady_clock::time_point last_fullscreen_check_at_{};
  std::chrono::steady_clock::time_point last_gdi_mode_check_at_{};
  bool is_software_adapter_ = false;
  bool saw_non_default_desktop_ = false;
  std::chrono::steady_clock::time_point last_desktop_check_at_{};
  int post_unlock_recheck_stage_ = 0;
  bool post_unlock_confirm_pending_ = false;
  std::chrono::steady_clock::time_point post_unlock_recheck_at_{};

  Microsoft::WRL::ComPtr<ID3D11Device> device_;
  Microsoft::WRL::ComPtr<ID3D11DeviceContext> ctx_;
  Microsoft::WRL::ComPtr<IDXGIOutput> output_;
  Microsoft::WRL::ComPtr<IDXGIOutput1> output1_;
  Microsoft::WRL::ComPtr<IDXGIOutputDuplication> dup_;
  uint32_t dup_fail_streak_ = 0;

  bool use_gdi_fallback_ = false;
  static constexpr int kGdiSlots = 3;
  HBITMAP gdi_dibs_[kGdiSlots]{};
  uint8_t* gdi_bits_slots_[kGdiSlots]{};
  std::mutex gdi_mu_;
  std::condition_variable gdi_cv_;
  std::thread gdi_thread_;
  bool gdi_stop_ = false;
  bool gdi_thread_blocked_ = false;
  bool gdi_secure_desktop_detected_ = false;
  int gdi_latest_slot_ = 0;
  int gdi_reading_slot_ = -1;
  uint64_t gdi_latest_seq_ = 0;
  uint64_t gdi_consumed_seq_ = 0;
  int last_cursor_x_ = -1;
  int last_cursor_y_ = -1;
  bool last_cursor_visible_ = false;
  bool dxgi_has_pointer_shape_ = false;
  bool dxgi_has_pointer_pos_ = false;
  bool dxgi_pointer_visible_ = true;
  uint32_t dxgi_poll_ticks_ = 0;
  HCURSOR last_polled_hcursor_ = nullptr;
  HCURSOR last_applied_hcursor_ = nullptr;
  std::chrono::steady_clock::time_point hcursor_change_at_{};
  bool hcursor_change_pending_ = false;
  bool gdi_bitblt_blocked_ = false;
  int gdi_blocked_tick_ = 0;

  Microsoft::WRL::ComPtr<ID3D11Texture2D> last_bgra_tex_;
  Microsoft::WRL::ComPtr<ID3D11Texture2D> bgra_staging_;
  Microsoft::WRL::ComPtr<ID3D11Texture2D> nv12_tex_;
  Microsoft::WRL::ComPtr<ID3D11Texture2D> nv12_staging_;

  bool use_cpu_pipeline_ = false;
  bool cpu_nv12_valid_ = false;
  bool last_gdi_blocked_ = false;
  std::vector<uint8_t> prev_bgra_buf_;
  std::vector<uint8_t> cpu_nv12_buf_;
  std::unique_ptr<CpuWorkerPool> cpu_pool_;
  std::unique_ptr<SuppressedCursorProbe> suppressed_cursor_probe_;
  bool logged_cursor_suppressed_ = false;
  CursorRefMetrics cached_cursor_metrics_{};
  int cached_cursor_sm_ = 32;
  std::chrono::steady_clock::time_point last_cursor_env_refresh_at_{};
  uint32_t last_extracted_cursor_dpi_ = 0;
  uint32_t last_extracted_cursor_base_ = 0;
  void refresh_cursor_metrics_cache(bool force);

  Microsoft::WRL::ComPtr<ID3D11VideoDevice> video_dev_;
  Microsoft::WRL::ComPtr<ID3D11VideoContext> video_ctx_;
  Microsoft::WRL::ComPtr<ID3D11VideoProcessorEnumerator> vp_enum_;
  Microsoft::WRL::ComPtr<ID3D11VideoProcessor> vp_;
  Microsoft::WRL::ComPtr<ID3D11VideoProcessorOutputView> vp_out_view_;

  DesktopRect desktop_rect_{};
  std::wstring active_gdi_device_;
  uint32_t capture_w_ = 0;
  uint32_t capture_h_ = 0;
  uint32_t raw_w_ = 0;
  uint32_t raw_h_ = 0;
  DXGI_MODE_ROTATION output_rotation_ = DXGI_MODE_ROTATION_IDENTITY;
  DXGI_MODE_ROTATION effective_rotation_ = DXGI_MODE_ROTATION_IDENTITY;
  std::vector<uint8_t> rotated_bgra_buf_;
  uint32_t requested_w_ = 0;
  uint32_t requested_h_ = 0;
  uint32_t stream_w_ = 0;
  uint32_t stream_h_ = 0;
  uint64_t capture_generation_ = 0;
  bool has_cached_frame_ = false;
  bool has_pending_dirty_frame_ = false;
  uint64_t last_shape_hash_ = 0;
  uint16_t last_hot_x_ = 0;
  uint16_t last_hot_y_ = 0;
  uint16_t last_shape_w_ = 0;
  uint16_t last_shape_h_ = 0;
  std::vector<uint8_t> cursor_raw_buf_;
};

}  // namespace ldq
