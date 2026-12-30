#include "audio_player.hpp"

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/channel_layout.h>
#include <libavutil/samplefmt.h>
#include <libswresample/swresample.h>
#include <pulse/error.h>
#include <pulse/simple.h>
}

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstring>

namespace ldq_viewer {

RemoteAudioPlayer::~RemoteAudioPlayer() {
  stop();
}

void RemoteAudioPlayer::ensureWorkerStartedLocked() {
  if (!worker_.joinable()) {
    stopWorker_ = false;
    worker_ = std::thread([this]() { workerLoop(); });
  }
}

void RemoteAudioPlayer::setEnabled(bool enabled) {
  std::lock_guard<std::mutex> lk(mu_);
  if (enabled_ == enabled) return;
  enabled_ = enabled;
  if (!enabled_) {
    queue_.clear();
    flushRequested_ = true;
  } else if (hasInfo_) {
    needReconfigure_ = true;
    ensureWorkerStartedLocked();
  }
  cv_.notify_one();
}

void RemoteAudioPlayer::setVolume(int percent) {
  volumePercent_.store(stream::clampAudioVolume(percent), std::memory_order_relaxed);
}

void RemoteAudioPlayer::configure(const stream::AudioInfo& info) {
  std::lock_guard<std::mutex> lk(mu_);
  if (hasInfo_ && pendingInfo_ == info) return;
  pendingInfo_ = info;
  hasInfo_ = true;
  needReconfigure_ = true;
  queue_.clear();
  ensureWorkerStartedLocked();
  cv_.notify_one();
}

void RemoteAudioPlayer::enqueue(stream::AudioFramePacket&& pkt) {
  std::lock_guard<std::mutex> lk(mu_);
  if (!enabled_ || !hasInfo_) return;
  if (pkt.discontinuity) {
    queue_.clear();
    flushRequested_ = true;
  }
  while (queue_.size() >= kMaxQueueFrames) {
    queue_.pop_front();
  }
  queue_.push_back(std::move(pkt));
  ensureWorkerStartedLocked();
  cv_.notify_one();
}

void RemoteAudioPlayer::stop() {
  {
    std::lock_guard<std::mutex> lk(mu_);
    stopWorker_ = true;
    queue_.clear();
    cv_.notify_all();
  }
  if (worker_.joinable()) {
    worker_.join();
  }
  teardownAudio();
}

void RemoteAudioPlayer::teardownAudio() {
  if (pa_) {
    int err = 0;
    pa_simple_flush(pa_, &err);
    pa_simple_free(pa_);
    pa_ = nullptr;
  }
  if (swr_) {
    swr_free(&swr_);
    swr_ = nullptr;
  }
  if (aacFrame_) {
    av_frame_free(&aacFrame_);
    aacFrame_ = nullptr;
  }
  if (aacPkt_) {
    av_packet_free(&aacPkt_);
    aacPkt_ = nullptr;
  }
  if (aacCtx_) {
    avcodec_free_context(&aacCtx_);
    aacCtx_ = nullptr;
  }
  swrSrcRate_ = 0;
  swrSrcFmt_ = -1;
  swrSrcCh_ = 0;
  hasSeq_ = false;
}

bool RemoteAudioPlayer::setupAudio(const stream::AudioInfo& info) {
  teardownAudio();
  activeInfo_ = info;
  const uint32_t rate = std::clamp<uint32_t>(info.sampleRate, 8000, 192000);
  const uint8_t ch = (info.channels == 1) ? 1 : 2;

  if (info.codec == stream::AUDIO_CODEC_AAC) {
    const AVCodec* codec = avcodec_find_decoder(AV_CODEC_ID_AAC);
    if (!codec) {
      std::fprintf(stderr, "[ldq-viewer] AAC audio decoder not found\n");
      return false;
    }
    aacCtx_ = avcodec_alloc_context3(codec);
    if (!aacCtx_) return false;
    aacCtx_->sample_rate = static_cast<int>(rate);
#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(59, 37, 100)
    av_channel_layout_default(&aacCtx_->ch_layout, ch);
#else
    aacCtx_->channels = ch;
    aacCtx_->channel_layout = av_get_default_channel_layout(ch);
#endif

    static const uint8_t kDefaultAsc[2] = {0x11, 0x90};
    const uint8_t* ascPtr = info.codecConfig.empty() ? kDefaultAsc : info.codecConfig.data();
    const size_t ascLen = info.codecConfig.empty() ? sizeof(kDefaultAsc) : info.codecConfig.size();
    aacCtx_->extradata = static_cast<uint8_t*>(av_mallocz(ascLen + AV_INPUT_BUFFER_PADDING_SIZE));
    if (aacCtx_->extradata) {
      std::memcpy(aacCtx_->extradata, ascPtr, ascLen);
      aacCtx_->extradata_size = static_cast<int>(ascLen);
    }

    if (avcodec_open2(aacCtx_, codec, nullptr) < 0) {
      std::fprintf(stderr, "[ldq-viewer] avcodec_open2 failed for AAC\n");
      teardownAudio();
      return false;
    }
    aacFrame_ = av_frame_alloc();
    aacPkt_ = av_packet_alloc();
    if (!aacFrame_ || !aacPkt_) {
      teardownAudio();
      return false;
    }
  } else if (info.codec != stream::AUDIO_CODEC_PCM_S16) {
    return false;
  }

  pa_sample_spec ss{};
  ss.format = PA_SAMPLE_S16LE;
  ss.rate = rate;
  ss.channels = ch;

  pa_buffer_attr attr{};
  const uint32_t tlen = static_cast<uint32_t>(pa_usec_to_bytes(55000, &ss));
  attr.maxlength = tlen * 3;
  attr.tlength = tlen;
  attr.prebuf = static_cast<uint32_t>(-1);
  attr.minreq = static_cast<uint32_t>(-1);
  attr.fragsize = static_cast<uint32_t>(-1);

  int paErr = 0;
  pa_ = pa_simple_new(
      nullptr,
      "LDQ远程串流",
      PA_STREAM_PLAYBACK,
      nullptr,
      "Remote Audio",
      &ss,
      nullptr,
      &attr,
      &paErr);
  if (!pa_) {
    std::fprintf(stderr, "[ldq-viewer] pa_simple_new failed: %s\n", pa_strerror(paErr));
    teardownAudio();
    return false;
  }
  return true;
}

bool RemoteAudioPlayer::decodeAacToS16(const std::vector<uint8_t>& data, std::vector<uint8_t>& outPcm) {
  outPcm.clear();
  if (!aacCtx_ || !aacFrame_ || !aacPkt_ || data.empty()) return false;

  av_packet_unref(aacPkt_);
  if (av_new_packet(aacPkt_, static_cast<int>(data.size())) < 0) return false;
  std::memcpy(aacPkt_->data, data.data(), data.size());

  int rc = avcodec_send_packet(aacCtx_, aacPkt_);
  av_packet_unref(aacPkt_);
  if (rc < 0 && rc != AVERROR(EAGAIN)) return false;

  const int targetRate = static_cast<int>(std::clamp<uint32_t>(activeInfo_.sampleRate, 8000, 192000));
  const int targetCh = (activeInfo_.channels == 1) ? 1 : 2;
#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(59, 37, 100) && LIBSWRESAMPLE_VERSION_INT >= AV_VERSION_INT(4, 7, 100)
  AVChannelLayout outLayout{};
  av_channel_layout_default(&outLayout, targetCh);
#else
  const int64_t outChLayout = av_get_default_channel_layout(targetCh);
#endif

  while (true) {
    int r = avcodec_receive_frame(aacCtx_, aacFrame_);
    if (r == AVERROR(EAGAIN) || r == AVERROR_EOF) break;
    if (r < 0) break;

    const int srcRate = aacFrame_->sample_rate > 0 ? aacFrame_->sample_rate : targetRate;
#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(59, 37, 100) && LIBSWRESAMPLE_VERSION_INT >= AV_VERSION_INT(4, 7, 100)
    const int srcCh = aacFrame_->ch_layout.nb_channels > 0 ? aacFrame_->ch_layout.nb_channels : targetCh;
#else
    const int srcCh = aacFrame_->channels > 0 ? aacFrame_->channels : targetCh;
#endif
    const int srcFmt = aacFrame_->format;

    if (!swr_ || swrSrcRate_ != srcRate || swrSrcFmt_ != srcFmt || swrSrcCh_ != srcCh) {
      if (swr_) swr_free(&swr_);
#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(59, 37, 100) && LIBSWRESAMPLE_VERSION_INT >= AV_VERSION_INT(4, 7, 100)
      AVChannelLayout inLayout{};
      if (aacFrame_->ch_layout.nb_channels > 0) {
        av_channel_layout_copy(&inLayout, &aacFrame_->ch_layout);
      } else {
        av_channel_layout_default(&inLayout, srcCh);
      }
      if (swr_alloc_set_opts2(
              &swr_,
              &outLayout, AV_SAMPLE_FMT_S16, targetRate,
              &inLayout, static_cast<AVSampleFormat>(srcFmt), srcRate,
              0, nullptr) < 0 || !swr_ || swr_init(swr_) < 0) {
        av_channel_layout_uninit(&inLayout);
        if (swr_) swr_free(&swr_);
        av_frame_unref(aacFrame_);
        break;
      }
      av_channel_layout_uninit(&inLayout);
#else
      const int64_t inChLayout = (aacFrame_->channel_layout != 0)
                                     ? static_cast<int64_t>(aacFrame_->channel_layout)
                                     : av_get_default_channel_layout(srcCh);
      swr_ = swr_alloc_set_opts(
          nullptr,
          outChLayout, AV_SAMPLE_FMT_S16, targetRate,
          inChLayout, static_cast<AVSampleFormat>(srcFmt), srcRate,
          0, nullptr);
      if (!swr_ || swr_init(swr_) < 0) {
        if (swr_) swr_free(&swr_);
        av_frame_unref(aacFrame_);
        break;
      }
#endif
      swrSrcRate_ = srcRate;
      swrSrcFmt_ = srcFmt;
      swrSrcCh_ = srcCh;
    }

    const int outSamplesCap = av_rescale_rnd(
        swr_get_delay(swr_, srcRate) + aacFrame_->nb_samples,
        targetRate, srcRate, AV_ROUND_UP);
    if (outSamplesCap > 0) {
      const size_t prevSize = outPcm.size();
      const size_t bytesPerFrame = static_cast<size_t>(targetCh) * 2U;
      outPcm.resize(prevSize + static_cast<size_t>(outSamplesCap) * bytesPerFrame);
      uint8_t* dstPtr = outPcm.data() + prevSize;
      int converted = swr_convert(
          swr_,
          &dstPtr, outSamplesCap,
          const_cast<const uint8_t**>(aacFrame_->extended_data), aacFrame_->nb_samples);
      if (converted > 0) {
        outPcm.resize(prevSize + static_cast<size_t>(converted) * bytesPerFrame);
      } else {
        outPcm.resize(prevSize);
      }
    }
    av_frame_unref(aacFrame_);
  }

#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(59, 37, 100) && LIBSWRESAMPLE_VERSION_INT >= AV_VERSION_INT(4, 7, 100)
  av_channel_layout_uninit(&outLayout);
#endif
  return !outPcm.empty();
}

void RemoteAudioPlayer::workerLoop() {
  std::vector<uint8_t> pcmBuf;
  std::vector<uint8_t> scaledBuf;
  while (true) {
    stream::AudioFramePacket pkt{};
    bool hasPkt = false;
    bool enabledNow = false;
    bool doReconfig = false;
    bool doFlush = false;
    stream::AudioInfo infoSnap{};

    {
      std::unique_lock<std::mutex> lk(mu_);
      cv_.wait(lk, [&]() {
        return stopWorker_ || needReconfigure_ || flushRequested_ || (enabled_ && !queue_.empty());
      });
      if (stopWorker_) break;
      enabledNow = enabled_;
      doReconfig = needReconfigure_;
      doFlush = flushRequested_;
      needReconfigure_ = false;
      flushRequested_ = false;
      infoSnap = pendingInfo_;
      if (enabled_ && !queue_.empty()) {
        pkt = std::move(queue_.front());
        queue_.pop_front();
        hasPkt = true;
      }
    }

    if (!enabledNow) {
      teardownAudio();
      continue;
    }

    if (doReconfig || !pa_) {
      if (!setupAudio(infoSnap)) {
        continue;
      }
    } else if (doFlush && pa_) {
      int err = 0;
      pa_simple_flush(pa_, &err);
      if (aacCtx_) avcodec_flush_buffers(aacCtx_);
      hasSeq_ = false;
    }

    if (!hasPkt || !pa_) continue;

    const bool seqJump = hasSeq_ && (pkt.seq != static_cast<uint32_t>(lastSeq_ + 1));
    if (pkt.discontinuity || seqJump) {
      int err = 0;
      pa_simple_flush(pa_, &err);
      if (aacCtx_) avcodec_flush_buffers(aacCtx_);
    }
    hasSeq_ = true;
    lastSeq_ = pkt.seq;

    const uint8_t* playPtr = nullptr;
    size_t playLen = 0;
    if (activeInfo_.codec == stream::AUDIO_CODEC_PCM_S16) {
      playPtr = pkt.data.data();
      playLen = pkt.data.size();
    } else if (activeInfo_.codec == stream::AUDIO_CODEC_AAC) {
      if (decodeAacToS16(pkt.data, pcmBuf)) {
        playPtr = pcmBuf.data();
        playLen = pcmBuf.size();
      }
    }

    if (playPtr && playLen > 0) {
      const int vol = volumePercent_.load(std::memory_order_relaxed);
      if (vol < 100) {
        scaledBuf.resize(playLen);
        if (vol <= 0) {
          std::memset(scaledBuf.data(), 0, playLen);
        } else {
          const float gain = stream::audioVolumePercentToGain(vol);
          const size_t sampleCount = playLen / 2;
          const auto* src = reinterpret_cast<const int16_t*>(playPtr);
          auto* dst = reinterpret_cast<int16_t*>(scaledBuf.data());
          for (size_t i = 0; i < sampleCount; ++i) {
            int scaled = static_cast<int>(std::lround(static_cast<float>(src[i]) * gain));
            dst[i] = static_cast<int16_t>(std::clamp(scaled, -32768, 32767));
          }
          if ((playLen & 1U) != 0) {
            scaledBuf[playLen - 1] = 0;
          }
        }
        playPtr = scaledBuf.data();
      }
      int paErr = 0;
      if (pa_simple_write(pa_, playPtr, playLen, &paErr) < 0) {
        std::fprintf(stderr, "[ldq-viewer] pa_simple_write failed: %s\n", pa_strerror(paErr));
        teardownAudio();
      }
    }
  }
  teardownAudio();
}

}  // namespace ldq_viewer
