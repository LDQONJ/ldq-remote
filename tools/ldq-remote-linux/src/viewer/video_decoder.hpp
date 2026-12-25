#pragma once

#include <cstdint>
#include <vector>

struct AVCodecContext;
struct AVFrame;
struct AVPacket;
struct SwsContext;

namespace ldq_viewer {

struct DecodedVideoFrame {
  int width = 0;
  int height = 0;
  int stride = 0;
  uint64_t ptsUs = 0;
  std::vector<uint8_t> bgr0;  // Matches CAIRO_FORMAT_RGB24 on little-endian
};

class VideoDecoder {
 public:
  VideoDecoder() = default;
  ~VideoDecoder();

  VideoDecoder(const VideoDecoder&) = delete;
  VideoDecoder& operator=(const VideoDecoder&) = delete;

  bool init(bool isHevc);
  void reset();
  void close();

  bool isInitialized() const { return ctx_ != nullptr; }
  bool isHevc() const { return isHevc_; }

  // Returns true if a decoded frame was written into `outFrame`.
  // `hadError` is set to true on fatal decode errors (caller should flush/request IDR).
  bool decode(const uint8_t* data, size_t len, uint64_t ptsUs, bool isHevc, DecodedVideoFrame& outFrame, bool& hadError);

 private:
  AVCodecContext* ctx_ = nullptr;
  AVFrame* frame_ = nullptr;
  AVPacket* pkt_ = nullptr;
  SwsContext* sws_ = nullptr;
  int swsSrcW_ = 0;
  int swsSrcH_ = 0;
  int swsSrcFmt_ = -1;
  bool isHevc_ = false;
};

}  // namespace ldq_viewer
