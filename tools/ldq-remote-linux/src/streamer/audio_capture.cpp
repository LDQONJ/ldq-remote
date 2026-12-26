#include "audio_capture.hpp"

#include "protocol.hpp"

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <pulse/error.h>
#include <pulse/simple.h>
#include <thread>
#include <vector>

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/channel_layout.h>
#include <libavutil/frame.h>
#include <libavutil/opt.h>
}

namespace ldq::linux_streamer {

namespace {

constexpr uint8_t kAudioCodecAAC = 1;
constexpr uint8_t kAudioCodecPcmS16 = 2;
constexpr uint8_t kAudioFlagDiscontinuity = 0x01;

constexpr uint32_t kSampleRate = 48000;
constexpr uint8_t kChannels = 2;
constexpr uint8_t kBitsPerSample = 16;
constexpr int kFrameSamples = 1024; // AAC-LC frame size (~21.33ms @ 48kHz)
constexpr int kSilenceHangFrames = 12;

void emit_audio_info(
    const AudioCapture::PacketCallback& cb,
    uint8_t codec,
    const std::vector<uint8_t>& asc) {
  const size_t cfg_len = std::min<size_t>(255, asc.size());
  std::vector<uint8_t> payload(8 + cfg_len);
  payload[0] = codec;
  write_u32be(payload.data() + 1, kSampleRate);
  payload[5] = kChannels;
  payload[6] = kBitsPerSample;
  payload[7] = static_cast<uint8_t>(cfg_len);
  if (cfg_len > 0) {
    std::memcpy(payload.data() + 8, asc.data(), cfg_len);
  }
  cb(MSG_AUDIO_INFO, payload.data(), payload.size());
}

void emit_audio_frame(
    const AudioCapture::PacketCallback& cb,
    uint64_t pts_us,
    uint32_t seq,
    bool discontinuity,
    const uint8_t* data,
    size_t len) {
  std::vector<uint8_t> payload(13 + len);
  write_u64be(payload.data() + 0, pts_us);
  write_u32be(payload.data() + 8, seq);
  payload[12] = discontinuity ? kAudioFlagDiscontinuity : 0;
  if (len > 0 && data) {
    std::memcpy(payload.data() + 13, data, len);
  }
  cb(MSG_AUDIO_FRAME, payload.data(), payload.size());
}

bool is_frame_silent(const int16_t* pcm, int total_samples) {
  for (int i = 0; i < total_samples; ++i) {
    int v = pcm[i];
    if (v > 2 || v < -2) return false;
  }
  return true;
}

}  // namespace

AudioCapture::~AudioCapture() {
  stop();
}

bool AudioCapture::start(PacketCallback cb) {
  stop();
  cb_ = std::move(cb);
  stop_.store(false);
  running_.store(true);
  thread_ = std::thread([this]() { run_loop(); });
  return true;
}

void AudioCapture::stop() {
  stop_.store(true);
  if (thread_.joinable()) {
    thread_.join();
  }
  running_.store(false);
}

void AudioCapture::run_loop() {
  pa_sample_spec ss{};
  ss.format = PA_SAMPLE_S16LE;
  ss.rate = kSampleRate;
  ss.channels = kChannels;

  const uint32_t frame_bytes = static_cast<uint32_t>(kFrameSamples * kChannels * sizeof(int16_t));
  pa_buffer_attr attr{};
  attr.maxlength = static_cast<uint32_t>(-1);
  attr.fragsize = frame_bytes;

  // Try FFmpeg AAC-LC encoder (raw AU payload matching Windows MF / Android MediaCodec).
  const AVCodec* aac_codec = avcodec_find_encoder(AV_CODEC_ID_AAC);
  AVCodecContext* ctx = nullptr;
  AVFrame* aframe = nullptr;
  AVPacket* apkt = nullptr;
  bool use_aac = false;
  std::vector<uint8_t> asc = {0x11, 0x90}; // 48kHz stereo AAC-LC fallback ASC

  if (aac_codec) {
    ctx = avcodec_alloc_context3(aac_codec);
    if (ctx) {
      ctx->bit_rate = 128000;
      ctx->sample_rate = static_cast<int>(kSampleRate);
      ctx->sample_fmt = AV_SAMPLE_FMT_FLTP;
#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(59, 37, 100)
      av_channel_layout_default(&ctx->ch_layout, kChannels);
#else
      ctx->channels = kChannels;
      ctx->channel_layout = av_get_default_channel_layout(kChannels);
#endif
      ctx->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
      ctx->time_base = AVRational{1, static_cast<int>(kSampleRate)};
      av_opt_set(ctx->priv_data, "aac_coder", "twoloop", 0);
      if (avcodec_open2(ctx, aac_codec, nullptr) == 0 && ctx->frame_size == kFrameSamples) {
        if (ctx->extradata && ctx->extradata_size >= 2) {
          // FFmpeg 7.x appends a 3-byte explicit no-SBR sync extension (56 e5 00) to AAC-LC
          // extradata; keep the canonical 2-byte AAC-LC AudioSpecificConfig (e.g. 11 90) so
          // Windows MF, Android MediaCodec, and Apple AudioConverter decode identically.
          const size_t asc_len = (ctx->extradata_size == 5 &&
                                  ctx->extradata[2] == 0x56 &&
                                  ctx->extradata[3] == 0xe5 &&
                                  ctx->extradata[4] == 0x00)
                                     ? 2U
                                     : static_cast<size_t>(ctx->extradata_size);
          asc.assign(ctx->extradata, ctx->extradata + asc_len);
        }
        aframe = av_frame_alloc();
        apkt = av_packet_alloc();
        if (aframe && apkt) {
          aframe->nb_samples = kFrameSamples;
          aframe->format = ctx->sample_fmt;
#if LIBAVCODEC_VERSION_INT >= AV_VERSION_INT(59, 37, 100)
          av_channel_layout_copy(&aframe->ch_layout, &ctx->ch_layout);
#else
          aframe->channels = ctx->channels;
          aframe->channel_layout = ctx->channel_layout;
#endif
          if (av_frame_get_buffer(aframe, 0) == 0) {
            use_aac = true;
          }
        }
      }
      if (!use_aac) {
        if (apkt) av_packet_free(&apkt);
        if (aframe) av_frame_free(&aframe);
        avcodec_free_context(&ctx);
      }
    }
  }

  std::vector<int16_t> pcm(kFrameSamples * kChannels);
  const auto start_at = std::chrono::steady_clock::now();
  uint32_t seq = 0;
  int64_t next_pts = 0;
  bool info_emitted = false;
  bool logged_open_fail = false;

  while (!stop_.load()) {
    int pa_err = 0;
    pa_simple* pa = pa_simple_new(
        nullptr,
        "ldq-remote-streamer",
        PA_STREAM_RECORD,
        "@DEFAULT_MONITOR@",
        "desktop-audio",
        &ss,
        nullptr,
        &attr,
        &pa_err);
    if (!pa) {
      if (!logged_open_fail) {
        std::fprintf(stderr, "[audio] pa_simple_new(@DEFAULT_MONITOR@) failed: %s (retrying...)\n",
                     pa_strerror(pa_err));
        std::fflush(stderr);
        logged_open_fail = true;
      }
      for (int i = 0; i < 10 && !stop_.load(); ++i) {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
      }
      continue;
    }
    logged_open_fail = false;

    std::printf("[audio] PulseAudio/PipeWire monitor started: codec=%s 48kHz stereo asc=%zuB\n",
                use_aac ? "AAC-LC" : "PCM_S16", use_aac ? asc.size() : 0U);
    std::fflush(stdout);

    if (!info_emitted) {
      emit_audio_info(cb_, use_aac ? kAudioCodecAAC : kAudioCodecPcmS16, use_aac ? asc : std::vector<uint8_t>{});
      info_emitted = true;
    }

    int silent_hang = 0;
    bool was_silent = true;
    bool pending_discontinuity = false;

    while (!stop_.load()) {
      int read_err = 0;
      if (pa_simple_read(pa, pcm.data(), frame_bytes, &read_err) < 0) {
        if (!stop_.load()) {
          std::fprintf(stderr, "[audio] pa_simple_read failed: %s (reconnecting...)\n", pa_strerror(read_err));
          std::fflush(stderr);
        }
        break;
      }

      const bool silent = is_frame_silent(pcm.data(), static_cast<int>(pcm.size()));
      if (silent) {
        if (silent_hang <= 0) {
          was_silent = true;
          continue;
        }
        --silent_hang;
      } else {
        if (was_silent) {
          pending_discontinuity = true;
        }
        silent_hang = kSilenceHangFrames;
        was_silent = false;
      }

      const uint64_t pts_us = static_cast<uint64_t>(
          std::chrono::duration_cast<std::chrono::microseconds>(std::chrono::steady_clock::now() - start_at).count());

      if (use_aac) {
        if (av_frame_make_writable(aframe) < 0) continue;
        float* ch_l = reinterpret_cast<float*>(aframe->data[0]);
        float* ch_r = reinterpret_cast<float*>(aframe->data[1]);
        constexpr float kInv = 1.0f / 32768.0f;
        for (int i = 0; i < kFrameSamples; ++i) {
          ch_l[i] = static_cast<float>(pcm[i * 2 + 0]) * kInv;
          ch_r[i] = static_cast<float>(pcm[i * 2 + 1]) * kInv;
        }
        aframe->pts = next_pts;
        next_pts += kFrameSamples;

        if (avcodec_send_frame(ctx, aframe) == 0) {
          while (avcodec_receive_packet(ctx, apkt) == 0) {
            if (apkt->size > 0) {
              emit_audio_frame(cb_, pts_us, ++seq, pending_discontinuity, apkt->data, static_cast<size_t>(apkt->size));
              pending_discontinuity = false;
            }
            av_packet_unref(apkt);
          }
        }
      } else {
        emit_audio_frame(cb_, pts_us, ++seq, pending_discontinuity,
                         reinterpret_cast<const uint8_t*>(pcm.data()), frame_bytes);
        pending_discontinuity = false;
      }
    }

    pa_simple_free(pa);
    if (!stop_.load()) {
      for (int i = 0; i < 6 && !stop_.load(); ++i) {
        std::this_thread::sleep_for(std::chrono::milliseconds(50));
      }
    }
  }

  if (apkt) av_packet_free(&apkt);
  if (aframe) av_frame_free(&aframe);
  if (ctx) avcodec_free_context(&ctx);
  running_.store(false);
}

}  // namespace ldq::linux_streamer
