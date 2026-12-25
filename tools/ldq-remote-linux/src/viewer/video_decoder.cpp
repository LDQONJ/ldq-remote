#include "video_decoder.hpp"

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/imgutils.h>
#include <libavutil/pixfmt.h>
#include <libswscale/swscale.h>
}

#include <algorithm>
#include <cstdio>
#include <cstring>
#include <thread>

namespace ldq_viewer {

VideoDecoder::~VideoDecoder() {
  close();
}

void VideoDecoder::close() {
  if (sws_) {
    sws_freeContext(sws_);
    sws_ = nullptr;
  }
  if (frame_) {
    av_frame_free(&frame_);
    frame_ = nullptr;
  }
  if (pkt_) {
    av_packet_free(&pkt_);
    pkt_ = nullptr;
  }
  if (ctx_) {
    avcodec_free_context(&ctx_);
    ctx_ = nullptr;
  }
  swsSrcW_ = 0;
  swsSrcH_ = 0;
  swsSrcFmt_ = -1;
}

void VideoDecoder::reset() {
  if (ctx_) {
    avcodec_flush_buffers(ctx_);
  }
}

bool VideoDecoder::init(bool isHevc) {
  close();
  isHevc_ = isHevc;
  const AVCodecID codecId = isHevc ? AV_CODEC_ID_HEVC : AV_CODEC_ID_H264;
  const AVCodec* codec = avcodec_find_decoder(codecId);
  if (!codec) {
    std::fprintf(stderr, "[ldq-viewer] decoder not found for %s\n", isHevc ? "HEVC" : "H264");
    return false;
  }

  ctx_ = avcodec_alloc_context3(codec);
  if (!ctx_) return false;

  ctx_->flags |= AV_CODEC_FLAG_LOW_DELAY;
  ctx_->flags2 |= AV_CODEC_FLAG2_FAST;
  // Use slice threading only so frame-level multithreading never adds 2..4 frames of latency.
  ctx_->thread_type = FF_THREAD_SLICE;
  unsigned hc = std::thread::hardware_concurrency();
  ctx_->thread_count = static_cast<int>(std::clamp<unsigned>(hc == 0 ? 4 : hc, 2, 8));

  if (avcodec_open2(ctx_, codec, nullptr) < 0) {
    std::fprintf(stderr, "[ldq-viewer] avcodec_open2 failed for %s\n", isHevc ? "HEVC" : "H264");
    close();
    return false;
  }

  frame_ = av_frame_alloc();
  pkt_ = av_packet_alloc();
  if (!frame_ || !pkt_) {
    close();
    return false;
  }
  return true;
}

bool VideoDecoder::decode(
    const uint8_t* data,
    size_t len,
    uint64_t ptsUs,
    bool isHevc,
    DecodedVideoFrame& outFrame,
    bool& hadError) {
  hadError = false;
  if (!data || len == 0) return false;
  if (!ctx_ || isHevc_ != isHevc) {
    if (!init(isHevc)) {
      hadError = true;
      return false;
    }
  }

  av_packet_unref(pkt_);
  if (av_new_packet(pkt_, static_cast<int>(len)) < 0) {
    hadError = true;
    return false;
  }
  std::memcpy(pkt_->data, data, len);
  pkt_->pts = static_cast<int64_t>(ptsUs);
  pkt_->dts = pkt_->pts;

  int rc = avcodec_send_packet(ctx_, pkt_);
  av_packet_unref(pkt_);
  if (rc < 0 && rc != AVERROR(EAGAIN)) {
    hadError = true;
    return false;
  }

  bool gotFrame = false;
  while (true) {
    int r = avcodec_receive_frame(ctx_, frame_);
    if (r == AVERROR(EAGAIN) || r == AVERROR_EOF) break;
    if (r < 0) {
      hadError = true;
      return false;
    }
    if (frame_->width <= 0 || frame_->height <= 0) {
      av_frame_unref(frame_);
      continue;
    }

    const int w = frame_->width;
    const int h = frame_->height;
    const int srcFmt = frame_->format;
    if (!sws_ || swsSrcW_ != w || swsSrcH_ != h || swsSrcFmt_ != srcFmt) {
      if (sws_) sws_freeContext(sws_);
      sws_ = sws_getContext(
          w, h, static_cast<AVPixelFormat>(srcFmt),
          w, h, AV_PIX_FMT_BGR0,
          SWS_FAST_BILINEAR, nullptr, nullptr, nullptr);
      swsSrcW_ = w;
      swsSrcH_ = h;
      swsSrcFmt_ = srcFmt;
    }
    if (!sws_) {
      av_frame_unref(frame_);
      hadError = true;
      return false;
    }

    const int dstStride = ((w * 4) + 31) & ~31;
    outFrame.width = w;
    outFrame.height = h;
    outFrame.stride = dstStride;
    outFrame.ptsUs = ptsUs;
    outFrame.bgr0.resize(static_cast<size_t>(dstStride) * static_cast<size_t>(h));

    uint8_t* dstData[4] = {outFrame.bgr0.data(), nullptr, nullptr, nullptr};
    int dstLinesize[4] = {dstStride, 0, 0, 0};
    sws_scale(sws_, frame_->data, frame_->linesize, 0, h, dstData, dstLinesize);
    gotFrame = true;
    av_frame_unref(frame_);
  }

  return gotFrame;
}

}  // namespace ldq_viewer
