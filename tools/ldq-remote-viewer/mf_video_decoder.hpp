#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <d3d11.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <wrl/client.h>

#include <cstdint>
#include <mutex>
#include <string>
#include <vector>

namespace ldq_viewer::stream {

struct DecodedVideoFrame {
  Microsoft::WRL::ComPtr<ID3D11Texture2D> gpuTex;
  UINT subresourceIndex = 0;
  Microsoft::WRL::ComPtr<IMFSample> cpuSample;
  Microsoft::WRL::ComPtr<IMFMediaBuffer> cpuBuf;
  int32_t cpuDefaultStride = 0;
  std::vector<uint8_t> cpuNv12;
  uint32_t cpuStride = 0;
  uint32_t codedWidth = 0;
  uint32_t codedHeight = 0;
  uint32_t cropX = 0;
  uint32_t cropY = 0;
  uint32_t visibleWidth = 0;
  uint32_t visibleHeight = 0;
  uint64_t ptsUs = 0;
};

class MfVideoDecoder {
 public:
  MfVideoDecoder() = default;
  ~MfVideoDecoder();

  MfVideoDecoder(const MfVideoDecoder&) = delete;
  MfVideoDecoder& operator=(const MfVideoDecoder&) = delete;

  static bool isHevcSupported();
  static bool isHevcHardwareSupported(
      ID3D11Device* d3dDevice,
      IMFDXGIDeviceManager* dxgiManager,
      bool isSoftwareAdapter);

  bool init(
      ID3D11Device* d3dDevice,
      IMFDXGIDeviceManager* dxgiManager,
      uint32_t width,
      uint32_t height,
      bool isHevc);

  void shutdown();

  // Feeds one encoded Annex-B frame and drains any immediately decoded frames.
  bool decodeFrame(
      const uint8_t* bitstream,
      size_t len,
      uint64_t ptsUs,
      bool isIdr,
      std::vector<DecodedVideoFrame>& outFrames,
      size_t* outDecodedCount = nullptr);

  bool isInitialized() const { return initialized_; }
  bool isHevc() const { return isHevc_; }
  bool usesD3D11() const { return usesD3D11_; }
  const std::string& codecName() const { return codecName_; }

 private:
  bool tryActivateCandidate(
      IMFActivate* activate,
      IMFDXGIDeviceManager* dxgiManager,
      bool tryHardware,
      bool tryD3D11);
  bool activateTransform(
      Microsoft::WRL::ComPtr<IMFTransform> xf,
      const std::string& friendlyName,
      IMFDXGIDeviceManager* dxgiManager,
      bool tryHardware,
      bool tryD3D11);
  bool configureMediaTypes();
  bool selectNv12OutputType();
  void refreshOutputGeometry();
  bool drainOneOutput(std::vector<DecodedVideoFrame>& outFrames, size_t* outDecodedCount);
  bool extractSampleToFrame(IMFSample* sample, DecodedVideoFrame& out);
  bool pumpAsyncEvents(
      std::vector<DecodedVideoFrame>& outFrames,
      size_t* outDecodedCount,
      bool waitForNeedInput,
      int waitOutputMs);

  std::mutex mu_;
  bool mfStarted_ = false;
  bool initialized_ = false;
  bool isHevc_ = false;
  bool isAsync_ = false;
  bool usesD3D11_ = false;
  uint32_t width_ = 1920;
  uint32_t height_ = 1080;
  uint32_t codedWidth_ = 1920;
  uint32_t codedHeight_ = 1080;
  uint32_t cropX_ = 0;
  uint32_t cropY_ = 0;
  uint32_t visibleWidth_ = 1920;
  uint32_t visibleHeight_ = 1080;
  int32_t cpuDefaultStride_ = 1920;
  int needInputCredits_ = 0;
  DWORD outStreamFlags_ = 0;
  DWORD outMinSize_ = 0;
  HRESULT lowLatencyAttrHr_ = E_NOTIMPL;
  HRESULT lowLatencyApiHr_ = E_NOTIMPL;
  std::string codecName_;

  static constexpr size_t kReusableOutSlots = 2;
  Microsoft::WRL::ComPtr<IMFSample> reusableOutSamples_[kReusableOutSlots];
  Microsoft::WRL::ComPtr<IMFMediaBuffer> reusableOutBufs_[kReusableOutSlots];
  DWORD reusableOutBufCap_[kReusableOutSlots]{};

  Microsoft::WRL::ComPtr<IMFTransform> transform_;
  Microsoft::WRL::ComPtr<IMFMediaEventGenerator> eventGen_;
};

}  // namespace ldq_viewer::stream
