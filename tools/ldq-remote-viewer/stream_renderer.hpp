#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <d3d11.h>
#include <dxgi1_2.h>
#include <mfapi.h>
#include <wrl/client.h>

#include <cstdint>
#include <mutex>
#include <string>
#include <vector>

#include "mf_video_decoder.hpp"
#include "nv12_sw_convert.hpp"
#include "stream_protocol.hpp"

namespace ldq_viewer::stream {

class StreamRenderer {
 public:
  StreamRenderer() = default;
  ~StreamRenderer();

  StreamRenderer(const StreamRenderer&) = delete;
  StreamRenderer& operator=(const StreamRenderer&) = delete;

  bool initialize(HWND hwnd, uint32_t clientW, uint32_t clientH, bool forceSoftwareAdapter = false);
  void shutdown();
  void resizeSwapChain(uint32_t clientW, uint32_t clientH);
  void setBottomReservePx(uint32_t px, bool repaint = true);
  uint32_t bottomReservePx() const;

  void updateCursorShape(const uint8_t* rgba, uint32_t w, uint32_t h);
  void setCursorState(int x, int y, int hotX, int hotY, bool visible, uint32_t streamW, uint32_t streamH, uint32_t captureW, uint32_t captureH);
  void setBottomNavBgra(const uint8_t* bgra, uint32_t w, uint32_t h, bool repaint = true);
  bool presentFrame(const DecodedVideoFrame& frame, uint32_t streamW, uint32_t streamH, uint32_t captureW, uint32_t captureH);
  bool presentCursorOrRepaint();

  ID3D11Device* device() const { return device_.Get(); }
  IMFDXGIDeviceManager* dxgiManager() const { return dxgiMgr_.Get(); }
  bool isSoftwareAdapter() const { return isSoftwareAdapter_; }
  const std::string& adapterName() const { return adapterName_; }
  uint32_t backBufferWidth() const { return backBufW_; }
  uint32_t backBufferHeight() const { return backBufH_; }

  AspectFitRect currentFitRect() const;

 private:
  bool createDeviceAndSwapChain(HWND hwnd, uint32_t w, uint32_t h, bool forceSoftwareAdapter);
  bool compileShaders();
  bool createRenderTarget();
  bool resizeSoftwareBackBufferLocked(uint32_t targetW, uint32_t targetH);
  void restoreSwCursorPatchLocked(uint8_t* base, UINT rowPitch);
  void applySwCursorPatchLocked(uint8_t* base, UINT rowPitch);
  void applySwBottomNavLocked(uint8_t* base, UINT rowPitch, const AspectFitRect& fit, uint32_t swReserve);
  bool presentSwFrameLocked();
  bool ensureNv12Textures(uint32_t codedW, uint32_t codedH, bool needCpuStaging);
  bool uploadFrameToNv12(const DecodedVideoFrame& frame);
  bool drawSceneLocked();

  mutable std::mutex mu_;
  HWND hwnd_ = nullptr;
  HMODULE d3dCompilerDll_ = nullptr;
  bool allowTearing_ = false;
  bool isSoftwareAdapter_ = false;
  std::string adapterName_;
  uint32_t clientW_ = 1280;
  uint32_t clientH_ = 720;
  uint32_t bottomReservePx_ = 0;
  uint32_t backBufW_ = 1280;
  uint32_t backBufH_ = 720;
  AspectFitRect lastSwFit_{};
  bool hasLastSwFit_ = false;

  uint32_t nv12CodedW_ = 0;
  uint32_t nv12CodedH_ = 0;
  uint32_t cropX_ = 0;
  uint32_t cropY_ = 0;
  uint32_t visibleW_ = 1920;
  uint32_t visibleH_ = 1080;
  uint32_t streamW_ = 1920;
  uint32_t streamH_ = 1080;
  uint32_t captureW_ = 1920;
  uint32_t captureH_ = 1080;
  bool hasFrame_ = false;

  bool cursorVisible_ = false;
  bool hasCursorShape_ = false;
  int cursorX_ = 0;
  int cursorY_ = 0;
  int cursorHotX_ = 0;
  int cursorHotY_ = 0;
  uint32_t cursorW_ = 0;
  uint32_t cursorH_ = 0;

  Microsoft::WRL::ComPtr<ID3D11Device> device_;
  Microsoft::WRL::ComPtr<ID3D11DeviceContext> ctx_;
  Microsoft::WRL::ComPtr<IMFDXGIDeviceManager> dxgiMgr_;
  UINT resetToken_ = 0;

  Microsoft::WRL::ComPtr<IDXGISwapChain1> swapChain_;
  Microsoft::WRL::ComPtr<ID3D11RenderTargetView> rtv_;

  Microsoft::WRL::ComPtr<ID3D11VertexShader> quadVS_;
  Microsoft::WRL::ComPtr<ID3D11PixelShader> nv12PS_;
  Microsoft::WRL::ComPtr<ID3D11PixelShader> rgbaPS_;
  Microsoft::WRL::ComPtr<ID3D11Buffer> quadCB_;
  Microsoft::WRL::ComPtr<ID3D11SamplerState> samplerLinear_;
  Microsoft::WRL::ComPtr<ID3D11BlendState> alphaBlend_;

  Microsoft::WRL::ComPtr<ID3D11Texture2D> nv12SrvTex_;
  Microsoft::WRL::ComPtr<ID3D11Texture2D> nv12CpuStaging_;
  Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> srvY_;
  Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> srvUV_;

  Microsoft::WRL::ComPtr<ID3D11Texture2D> cursorTex_;
  Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> cursorSrv_;

  bool hasBottomNav_ = false;
  uint32_t bottomNavW_ = 0;
  uint32_t bottomNavH_ = 0;
  std::vector<uint8_t> bottomNavBgra_;
  Microsoft::WRL::ComPtr<ID3D11Texture2D> bottomNavTex_;
  Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> bottomNavSrv_;

  std::vector<uint8_t> swFrameBgra_;
  uint32_t swFrameStride_ = 0;
  Nv12SwScaleScratch swScaleScratch_;
  std::vector<uint8_t> nv12PadScratch_;
  std::vector<uint8_t> cursorRgba_;
  bool hasSwCursorPatch_ = false;
  int swPatchX_ = 0;
  int swPatchY_ = 0;
  int swPatchW_ = 0;
  int swPatchH_ = 0;
  std::vector<uint8_t> swCursorBackup_;
};

}  // namespace ldq_viewer::stream
