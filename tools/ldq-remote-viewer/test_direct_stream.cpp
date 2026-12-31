#ifdef NDEBUG
#undef NDEBUG
#endif
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <winsock2.h>
#include <windows.h>

#include <cassert>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <thread>
#include <vector>

#include "direct_stream_host.hpp"
#include "hud_format.hpp"
#include "hud_overlay.hpp"
#include "mf_video_decoder.hpp"
#include "nv12_sw_convert.hpp"
#include "remote_cursor.hpp"
#include "shortcut_interceptor.hpp"
#include "stream_protocol.hpp"
#include "stream_renderer.hpp"
#include "viewer_protocol.hpp"
#include "window_prefs.hpp"

using namespace ldq_viewer;
using namespace ldq_viewer::stream;

namespace {

void testMicrophoneSession() {
  MicrophoneCapture capture;
  std::vector<uint8_t> input(3 * ldq::mic::kFrameBytes);
  for (size_t i = 0; i < input.size(); ++i) input[i] = static_cast<uint8_t>(i);
  std::vector<uint8_t> output;
  auto emit = [&](const uint8_t* data) { output.insert(output.end(), data, data + ldq::mic::kFrameBytes); };
  capture.append(input.data(), 17, 0, emit);
  capture.append(input.data() + 34, 943, 0, emit);
  assert(output == input);
  output.clear();
  capture.append(input.data(), 319, 0, emit);
  capture.append(nullptr, 320, AUDCLNT_BUFFERFLAGS_SILENT | AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY, emit);
  assert(output == std::vector<uint8_t>(640, 0));

  MicrophoneSession mic;
  uint8_t pcm[ldq::mic::kFrameBytes]{};
  mic.queueFrame(pcm);
  assert(mic.pendingFrames.empty());
  auto start = mic.control(true);
  assert(mic.state == MicState::Waiting && start.size() == 5 && start[4] == 1 && mic.codec == ldq::mic::CODEC_PCM);
  auto reply = start;
  reply[4] = ldq::mic::READY;
  mic.onStatus({});
  mic.onStatus({0, 0, 0, 1});
  mic.onStatus({0, 0, 0, 1, 1, 1});
  mic.queueFrame(pcm);
  assert(mic.pendingFrames.empty() && mic.state == MicState::Waiting);
  auto stop = mic.control(false);
  assert(stop.size() == 5 && stop[4] == 0 && readU32BE(stop.data()) == readU32BE(start.data()));
  mic.onStatus(reply);
  assert(mic.state == MicState::Off);

  // Opus control packet carries explicit 6th codec byte (1) for backward-compatible negotiation.
  auto opusStart = mic.control(true, MicState::Off, ldq::mic::CODEC_OPUS);
  assert(mic.state == MicState::Waiting && opusStart.size() == 6 && opusStart[4] == 1 && opusStart[5] == ldq::mic::CODEC_OPUS);
  mic.control(false);

  auto next = mic.control(true);
  mic.onStatus(reply);
  assert(mic.state == MicState::Waiting);
  next[4] = ldq::mic::READY;
  mic.onStatus(next);
  assert(mic.state == MicState::Ready);
  mic.state = MicState::Streaming;
  for (int i = 0; i < 10000; ++i) {
    std::memset(pcm, i, sizeof(pcm));
    mic.queueFrame(pcm);
    assert(!mic.pendingFrames.empty() && mic.pendingFrames.size() <= MicrophoneSession::kMaxPendingFrames);
    const auto& latest = mic.pendingFrames.back();
    assert(latest.size() == 644 && readU32BE(latest.data()) == mic.request);
    assert(std::memcmp(latest.data() + 4, pcm, sizeof(pcm)) == 0);
  }
  mic.onStatus(next);
  assert(mic.state == MicState::Streaming);
  mic.expire(mic.deadline);
  mic.onStatus(next);
  assert(mic.state == MicState::Timeout);
  mic.control(false);
  assert(mic.pendingFrames.empty());

  // Verify real libopus 32 kbps encode -> decode roundtrip on a 16 kHz mono 440 Hz tone.
  {
    OpusMicEncoder enc;
    assert(enc.init(ldq::mic::kOpusBitrateBps));
    int decErr = OPUS_OK;
    OpusDecoder* dec = opus_decoder_create(static_cast<opus_int32>(ldq::mic::kSampleRate), 1, &decErr);
    assert(decErr == OPUS_OK && dec != nullptr);
    int16_t src[ldq::mic::kFrameSamples]{};
    int16_t dst[ldq::mic::kFrameSamples]{};
    uint8_t packet[ldq::mic::kMaxOpusFrameBytes]{};
    int lastEncoded = 0;
    int64_t decodedEnergy = 0;
    for (int f = 0; f < 5; ++f) {
      for (UINT32 i = 0; i < ldq::mic::kFrameSamples; ++i) {
        double t = static_cast<double>(f * ldq::mic::kFrameSamples + i) / static_cast<double>(ldq::mic::kSampleRate);
        src[i] = static_cast<int16_t>(std::sin(2.0 * 3.14159265358979323846 * 440.0 * t) * 16000.0);
      }
      lastEncoded = enc.encode(src, packet, sizeof(packet));
      assert(lastEncoded > 2 && lastEncoded < 256);
      int decSamples = opus_decode(dec, packet, lastEncoded, dst, static_cast<int>(ldq::mic::kFrameSamples), 0);
      assert(decSamples == static_cast<int>(ldq::mic::kFrameSamples));
      if (f == 4) {
        for (int16_t s : dst) decodedEnergy += std::abs(static_cast<int>(s));
      }
    }
    assert(decodedEnergy > 500000);
    opus_decoder_destroy(dec);
  }

  assert(audioVolumePercentToGain(0) == 0.0f);
  assert(audioVolumePercentToGain(100) == 1.0f);
  assert(audioVolumePercentToGain(50) > 0.30f && audioVolumePercentToGain(50) < 0.42f);

  // Microphone RMS -> dB level curve (-50 dBFS .. -6 dBFS -> 0 .. 1).
  {
    uint8_t zeroPcm[ldq::mic::kFrameBytes]{};
    assert(computeMicLevelFromPcm16(zeroPcm, sizeof(zeroPcm)) == 0.0f);
    assert(computeMicLevelFromPcm16(nullptr, 0) == 0.0f);

    uint8_t midPcm[ldq::mic::kFrameBytes]{};
    for (size_t i = 0; i < ldq::mic::kFrameSamples; ++i) {
      const int16_t s = static_cast<int16_t>((i & 1) ? 1840 : -1840);  // ~ -25 dBFS
      midPcm[i * 2] = static_cast<uint8_t>(static_cast<uint16_t>(s) & 0xFF);
      midPcm[i * 2 + 1] = static_cast<uint8_t>((static_cast<uint16_t>(s) >> 8) & 0xFF);
    }
    const float midLvl = computeMicLevelFromPcm16(midPcm, sizeof(midPcm));
    assert(midLvl > 0.50f && midLvl < 0.65f);

    uint8_t loudPcm[ldq::mic::kFrameBytes]{};
    for (size_t i = 0; i < ldq::mic::kFrameSamples; ++i) {
      const int16_t s = 24000;  // > -6 dBFS
      loudPcm[i * 2] = static_cast<uint8_t>(static_cast<uint16_t>(s) & 0xFF);
      loudPcm[i * 2 + 1] = static_cast<uint8_t>((static_cast<uint16_t>(s) >> 8) & 0xFF);
    }
    assert(computeMicLevelFromPcm16(loudPcm, sizeof(loudPcm)) == 1.0f);
  }

  for (uint8_t status : {2, 3, 4, 5, 255}) {
    auto packet = mic.control(true);
    packet[4] = status;
    mic.onStatus(packet);
    assert(!micEnabled(mic.state));
  }
  mic.control(true);
  mic.expire(mic.deadline);
  assert(mic.state == MicState::Timeout);
}

void testStreamConfigAndPackets() {
  ViewerConfig rdp{};
  assert(!rdp.redirectMicrophone);
  assert(rdp.audioVolume == 100);
  assert(rdp.microphoneCodec == "pcm");
  assert(!rdp.showMicFloatingButton);
  assert(parseViewerConfigJson(R"({"host":"localhost","port":3389,"ctrlAddr":"localhost:1234","ctrlToken":"tok","redirectAudio":false,"audioVolume":0,"redirectMicrophone":true,"microphoneCodec":"opus","showMicFloatingButton":true})", rdp));
  assert(!rdp.redirectAudio && rdp.audioVolume == 0 && rdp.redirectMicrophone && rdp.microphoneCodec == "opus" && rdp.showMicFloatingButton);

  // 1. Video config encoding & VDD privacy coupling
  auto cfgNoVdd = encodeVideoConfig(2561, 1601, 200, 120, true, false, true, true, true, true, 150);
  assert(cfgNoVdd.size() == 9);
  assert(readU16BE(&cfgNoVdd[0]) == 2560);
  assert(readU16BE(&cfgNoVdd[2]) == 1600);
  assert(cfgNoVdd[4] == 120);
  assert(cfgNoVdd[5] == 120);
  auto cfgBitrateCap = encodeVideoConfig(2560, 1600, 120, 250, true, false, false, true, false, false, 150);
  assert(cfgBitrateCap[5] == 200);
  assert((cfgNoVdd[6] & CFG_FLAG_HEVC) != 0);
  assert((cfgNoVdd[6] & CFG_FLAG_VIRTUAL_DISPLAY) == 0);
  assert((cfgNoVdd[6] & CFG_FLAG_PRIVACY_SCREEN) == 0);
  assert((cfgNoVdd[6] & CFG_FLAG_CURSOR_CACHE) != 0);
  assert((cfgNoVdd[6] & CFG_FLAG_AUDIO_REDIRECT) != 0);
  assert((cfgNoVdd[6] & CFG_FLAG_LOCK_ON_DISCONNECT) != 0);
  assert((cfgNoVdd[6] & CFG_FLAG_BLOCK_HOST_INPUT) == 0);
  assert(readU16BE(&cfgNoVdd[7]) == 150);

  auto cfgBlockHost = encodeVideoConfig(2560, 1600, 60, 20, true, false, false, true, false, false, 0, true);
  assert((cfgBlockHost[6] & CFG_FLAG_BLOCK_HOST_INPUT) != 0);

  // 1b. Android 5-tier wire config (10-byte packet preserving 0x0 and >2400 native long edges) & tier math.
  auto cfgAndroidAuto = encodeVideoConfig(0, 0, 60, 15, true, false, false, true, true, false, 0, false, ANDROID_RES_MODE_AUTO);
  assert(cfgAndroidAuto.size() == 10);
  assert(readU16BE(&cfgAndroidAuto[0]) == 0 && readU16BE(&cfgAndroidAuto[2]) == 0);
  assert(cfgAndroidAuto[9] == ANDROID_RES_MODE_AUTO);

  auto cfgAndroidNative = encodeVideoConfig(1440, 3088, 60, 15, true, false, false, true, true, false, 0, false, ANDROID_RES_MODE_NATIVE);
  assert(cfgAndroidNative.size() == 10);
  assert(readU16BE(&cfgAndroidNative[0]) == 1440 && readU16BE(&cfgAndroidNative[2]) == 3088);
  assert(cfgAndroidNative[9] == ANDROID_RES_MODE_NATIVE);

  assert(normalizeLinuxScaleMode("") == "proportional");
  assert(normalizeLinuxScaleMode("FRACTIONAL") == "fractional");
  assert(wireCodeForLinuxScaleMode("proportional") == LINUX_SCALE_MODE_PROPORTIONAL);
  assert(wireCodeForLinuxScaleMode("fractional") == LINUX_SCALE_MODE_FRACTIONAL);
  auto cfgLinuxFrac = encodeVideoConfig(
      2800, 1752, 30, 5, true, true, false, true, true, false, 150, false,
      ANDROID_RES_MODE_NONE, LINUX_SCALE_MODE_FRACTIONAL);
  assert(cfgLinuxFrac.size() == 10);
  assert(cfgLinuxFrac[9] == LINUX_SCALE_MODE_FRACTIONAL);

  assert(normalizeAndroidResolutionMode("2K") == "2560");
  assert(normalizeAndroidResolutionMode("1080p") == "1920");
  assert(computeAndroidTierDimensions(1440, 3088, "1280") == std::make_pair(596, 1280));
  assert(computeAndroidTierDimensions(1440, 3088, "1920") == std::make_pair(896, 1920));
  assert(computeAndroidTierDimensions(1440, 3088, "2560") == std::make_pair(1194, 2560));
  assert(computeAndroidTierDimensions(1440, 3088, "native") == std::make_pair(1440, 3088));
  assert(computeAndroidTierDimensions(3088, 1440, "1920") == std::make_pair(1920, 896));
  assert(computeAndroidTierDimensions(1080, 2400, "2560") == std::make_pair(1080, 2400));
  assert(resolveEffectiveAndroidOptionMode("2560", 1080, 2400) == "native");
  assert(buildAndroidResolutionOptions(1080, 2400).size() == 4);
  assert(buildAndroidResolutionOptions(1440, 3088).size() == 5);

  // 2. Parse VideoInfo
  uint8_t viBuf[10]{};
  writeU16BE(viBuf + 0, 2880);
  writeU16BE(viBuf + 2, 1800);
  writeU16BE(viBuf + 4, 1920);
  writeU16BE(viBuf + 6, 1200);
  viBuf[8] = 90;
  viBuf[9] = 1;
  VideoInfo vi{};
  assert(parseVideoInfo(viBuf, sizeof(viBuf), vi));
  assert(vi.captureWidth == 2880 && vi.captureHeight == 1800);
  assert(vi.streamWidth == 1920 && vi.streamHeight == 1200);
  assert(vi.fps == 90 && vi.isHevc);

  // 3. Parse CursorState (with shape cache store)
  std::vector<uint8_t> curBuf(18 + 16, 0);
  curBuf[0] = CURSOR_FLAG_VISIBLE | CURSOR_FLAG_HAS_SHAPE | CURSOR_FLAG_CACHE_STORE;
  writeU16BE(&curBuf[1], 400);
  writeU16BE(&curBuf[3], 300);
  writeU16BE(&curBuf[5], 2);
  writeU16BE(&curBuf[7], 2);
  writeU16BE(&curBuf[9], 1);
  writeU16BE(&curBuf[11], 1);
  writeU32BE(&curBuf[13], 0xDEADBEEF);
  curBuf[17] = 42;
  curBuf[18] = 255;
  CursorPacket cp{};
  assert(parseCursorState(curBuf.data(), curBuf.size(), cp));
  assert(cp.visible && cp.hasPosition && cp.hasShape && cp.cacheStore && !cp.shapeRef);
  assert(cp.x == 400 && cp.y == 300 && cp.shapeWidth == 2 && cp.shapeHeight == 2);
  assert(cp.shapeHash == 0xDEADBEEF && cp.shapeSeq == 42 && cp.rgbaLen == 16 && cp.rgba[0] == 255);

  // 4. Parse AudioInfo + AudioFrame
  uint8_t aiBuf[10]{};
  aiBuf[0] = AUDIO_CODEC_AAC;
  writeU32BE(aiBuf + 1, 48000);
  aiBuf[5] = 2;
  aiBuf[6] = 16;
  aiBuf[7] = 2;
  aiBuf[8] = 0x11;
  aiBuf[9] = 0x90;
  AudioInfo ai{};
  assert(parseAudioInfo(aiBuf, sizeof(aiBuf), ai));
  assert(ai.codec == AUDIO_CODEC_AAC && ai.sampleRate == 48000 && ai.channels == 2);
  assert(ai.codecConfig.size() == 2 && ai.codecConfig[0] == 0x11 && ai.codecConfig[1] == 0x90);

  std::vector<uint8_t> afBuf(17, 0);
  afBuf[12] = AUDIO_FLAG_DISCONTINUITY;
  afBuf[13] = 0xAA;
  AudioFramePacket af{};
  assert(parseAudioFrame(afBuf.data(), afBuf.size(), af));
  assert(af.discontinuity && af.data.size() == 4 && af.data[0] == 0xAA);

  // 5. Parse TunnelMetrics (legacy 10-byte and extended 16-byte with hostRetransTotal)
  uint8_t tm10[10]{};
  writeU16BE(tm10 + 0, 125);     // 1.25%
  writeU16BE(tm10 + 2, 160);     // 160 KB
  writeU16BE(tm10 + 4, 24);      // 24 ms
  writeU32BE(tm10 + 6, 15000);   // 15000 kbps
  TunnelMetrics tmParsed10{};
  assert(parseTunnelMetrics(tm10, sizeof(tm10), tmParsed10));
  assert(tmParsed10.hostRetransTotal == -1);
  assert(tmParsed10.hostCapKbps == 15000 && tmParsed10.rttMs == 24);

  // Android host screen dim & keep-unlocked special actions match cross-platform wire IDs and frame layout.
  static_assert(stream::SPECIAL_ANDROID_DIM_SCREEN_ON == 10, "dim on wire id mismatch");
  static_assert(stream::SPECIAL_ANDROID_DIM_SCREEN_OFF == 11, "dim off wire id mismatch");
  static_assert(stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON == 12, "keep unlocked on wire id mismatch");
  static_assert(stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF == 13, "keep unlocked off wire id mismatch");
  uint8_t dimFrame[6]{};
  writeU32BE(dimFrame, 2);
  dimFrame[4] = stream::MSG_SPECIAL_ACTION;
  dimFrame[5] = stream::SPECIAL_ANDROID_DIM_SCREEN_ON;
  assert(readU32BE(dimFrame) == 2);
  assert(dimFrame[4] == 0x17 && dimFrame[5] == 10);
  dimFrame[5] = stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON;
  assert(dimFrame[5] == 12);

  uint8_t tm16[16]{};
  std::memcpy(tm16, tm10, sizeof(tm10));
  writeU16BE(tm16 + 10, 50);         // 0.50% effLossX100
  writeU32BE(tm16 + 12, 0x8000002Au);
  TunnelMetrics tmParsed16{};
  assert(parseTunnelMetrics(tm16, sizeof(tm16), tmParsed16));
  assert(tmParsed16.hostRetransTotal == static_cast<int64_t>(0x8000002Au));
}

void testCoordinateMappingAndClipboard() {
  uint32_t outW = 0, outH = 0;
  resolveStreamDimensions(0, 0, 2561, 1601, outW, outH);
  assert(outW == 2560 && outH == 1600);
  resolveStreamDimensions(0, 0, 5120, 2880, outW, outH);
  assert(outW <= 3840 && outH <= 2400 && (outW % 2 == 0) && (outH % 2 == 0));
  resolveStreamDimensions(1752, 2800, 1920, 1080, outW, outH);
  assert(outW == 1752 && outH == 2800);
  resolveStreamDimensions(2160, 3840, 1920, 1080, outW, outH);
  assert(outW == 2160 && outH == 3840);
  const auto portraitCfg = encodeVideoConfig(1752, 2800, 60, 15, true, true, false, true, false, false, 100);
  assert(readU16BE(portraitCfg.data() + 0) == 1752);
  assert(readU16BE(portraitCfg.data() + 2) == 2800);

  AspectFitRect fit = computeAspectFitRect(1920, 1200, 1920, 1080);
  assert(fit.w == 1920 && fit.h == 1080 && fit.x == 0 && fit.y == 60);

  uint16_t sx = 0, sy = 0;
  mapClientToStreamCoords(960, 600, fit, 1920, 1080, sx, sy);
  assert(sx >= 958 && sx <= 962 && sy >= 538 && sy <= 542);
  mapClientToStreamCoords(0, 60, fit, 1920, 1080, sx, sy);
  assert(sx == 0 && sy == 0);
  mapClientToStreamCoords(1919, 1139, fit, 1920, 1080, sx, sy);
  assert(sx == 1919 && sy == 1079);
  mapClientToStreamCoords(1919, 1199, fit, 1920, 1080, sx, sy);
  assert(sx == 1919 && sy == 1079);

  // Android left-button drag bounds filter: leaving the aspect-fit Android phone screen
  // clips to the exit border, immediately emits LeftButtonUp, and drops clamped wall moves.
  {
    AspectFitRect phoneFit{480, 0, 320, 720};
    assert(isClientPointInsideFitRect(480, 0, phoneFit));
    assert(isClientPointInsideFitRect(799, 719, phoneFit));
    assert(!isClientPointInsideFitRect(479, 360, phoneFit));
    assert(!isClientPointInsideFitRect(800, 360, phoneFit));

    AndroidLeftDragBoundsFilter filter;
    mapClientToStreamCoords(720, 360, phoneFit, 1080, 2400, sx, sy);
    filter.onLeftButtonDown(720, 360, phoneFit, sx, sy);
    assert(filter.isActive() && !filter.hasExited());

    auto resMove = filter.onMouseMove(true, 780, 380, phoneFit, 1080, 2400);
    assert(resMove.action == AndroidLeftDragResult::Action::None);

    auto resRightExit = filter.onMouseMove(true, 820, 400, phoneFit, 1080, 2400);
    assert(resRightExit.action == AndroidLeftDragResult::Action::EmitBoundaryUp);
    assert(resRightExit.streamX == 1079);
    assert(resRightExit.streamY >= 1298 && resRightExit.streamY <= 1302);
    assert(!filter.isActive() && filter.hasExited());

    auto resWall = filter.onMouseMove(true, 920, 440, phoneFit, 1080, 2400);
    assert(resWall.action == AndroidLeftDragResult::Action::DropAfterExit);

    auto resLateUp = filter.onLeftButtonUp();
    assert(resLateUp.action == AndroidLeftDragResult::Action::DropAfterExit);
    assert(!filter.isActive() && !filter.hasExited());

    // Hovering after external release resets exited state cleanly.
    mapClientToStreamCoords(510, 360, phoneFit, 1080, 2400, sx, sy);
    filter.onLeftButtonDown(510, 360, phoneFit, sx, sy);
    auto resLeftExit = filter.onMouseMove(true, 450, 360, phoneFit, 1080, 2400);
    assert(resLeftExit.action == AndroidLeftDragResult::Action::EmitBoundaryUp && resLeftExit.streamX == 0);
    auto resHoverReset = filter.onMouseMove(false, 440, 360, phoneFit, 1080, 2400);
    assert(resHoverReset.action == AndroidLeftDragResult::Action::None);
    assert(!filter.hasExited() && !filter.isActive());

    // Top and bottom exits clip cleanly.
    mapClientToStreamCoords(640, 25, phoneFit, 1080, 2400, sx, sy);
    filter.onLeftButtonDown(640, 25, phoneFit, sx, sy);
    auto resTopExit = filter.onMouseMove(true, 640, -10, phoneFit, 1080, 2400);
    assert(resTopExit.action == AndroidLeftDragResult::Action::EmitBoundaryUp && resTopExit.streamY == 0);
    filter.onLeftButtonUp();

    mapClientToStreamCoords(640, 700, phoneFit, 1080, 2400, sx, sy);
    filter.onLeftButtonDown(640, 700, phoneFit, sx, sy);
    auto resBottomExit = filter.onMouseMove(true, 640, 750, phoneFit, 1080, 2400);
    assert(resBottomExit.action == AndroidLeftDragResult::Action::EmitBoundaryUp && resBottomExit.streamY == 2399);
    filter.onLeftButtonUp();

    // Dragging inside the black letterbox area outside phoneFit does not trigger EmitBoundaryUp.
    mapClientToStreamCoords(100, 360, phoneFit, 1080, 2400, sx, sy);
    filter.onLeftButtonDown(100, 360, phoneFit, sx, sy);
    assert(!filter.isActive());
    auto resLetterbox = filter.onMouseMove(true, 40, 360, phoneFit, 1080, 2400);
    assert(resLetterbox.action == AndroidLeftDragResult::Action::None);
  }

  assert(normalizeClipboardLf("a\r\nb\r\nc") == "a\nb\nc");
  assert(normalizeClipboardCrLf("a\nb\r\nc") == "a\r\nb\r\nc");

  assert(seqDiffU8(1, 255) == 2);
  assert(seqDiffU8(255, 1) == -2);

  CursorPacket idleZero{};
  idleZero.visible = true;
  assert(shouldIgnoreIdleOriginCursor(idleZero, false, false, 0, 0));
  assert(!shouldIgnoreIdleOriginCursor(idleZero, true, false, 0, 0));

  assert(computeMouseMoveMinIntervalMs(5.0) == 4);
  assert(computeMouseMoveMinIntervalMs(65.0) == 8);
  assert(computeMouseMoveMinIntervalMs(150.0) == 14);
  assert(computeMouseMoveMinIntervalMs(300.0) == 25);

  MouseMoveCoalesceState mv{};
  uint16_t mx = 0, my = 0;
  int64_t waitUs = 0;
  mv.setPending(100, 100);
  mv.setPending(120, 130);
  assert(mv.pollReadyToSend(1000, 65.0, mx, my, waitUs) && waitUs == 0);
  assert(mx == 120 && my == 130);
  mv.setPending(200, 220);
  assert(!mv.pollReadyToSend(4000, 65.0, mx, my, waitUs) && waitUs == 5000);
  mv.setPending(260, 280);
  assert(mv.pollReadyToSend(9000, 65.0, mx, my, waitUs) && waitUs == 0);
  assert(mx == 260 && my == 280);
  mv.setPending(300, 310);
  mv.clearPending();
  assert(!mv.pollReadyToSend(20000, 65.0, mx, my, waitUs) && waitUs == 0);

  // DirectStream text translation and UTF-16/UTF-8 text input forwarding
  assert(!shouldTranslateStreamMessage(true, false, WM_KEYDOWN, 'A'));
  assert(!shouldTranslateStreamMessage(true, false, WM_KEYDOWN, VK_BACK));
  assert(shouldTranslateStreamMessage(true, false, WM_KEYDOWN, VK_PACKET));
  assert(shouldTranslateStreamMessage(true, false, WM_KEYUP, VK_PACKET));
  assert(shouldTranslateStreamMessage(true, true, WM_KEYDOWN, 'A'));
  assert(shouldTranslateStreamMessage(false, false, WM_KEYDOWN, 'A'));
  assert(shouldTranslateStreamMessage(true, false, WM_KEYDOWN, 'A', true));
  assert(shouldTranslateStreamMessage(true, false, WM_KEYDOWN, VK_PROCESSKEY, true));
  assert(shouldTranslateStreamMessage(true, false, WM_KEYDOWN, VK_BACK, true));

  // Android host local-IME keydown filter & UTF-16/UTF-8 composition conversion
  assert(!shouldForwardAndroidLocalImeKeyDown('A', false, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown('1', false, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_SPACE, false, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_SPACE, true, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_OEM_COMMA, false, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_NUMPAD5, false, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_PROCESSKEY, false, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_PACKET, false, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_BACK, false, false, true));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_RETURN, false, false, true));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_ESCAPE, false, false, true));
  assert(!shouldForwardAndroidLocalImeKeyDown(VK_LEFT, false, false, true));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_SHIFT, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_LSHIFT, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_CONTROL, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_MENU, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_LWIN, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_RWIN, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_BACK, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_RETURN, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_ESCAPE, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_TAB, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_LEFT, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_RIGHT, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_UP, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_DOWN, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_DELETE, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_HOME, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown(VK_END, false, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown('A', true, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown('C', true, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown('V', true, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown('X', true, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown('Z', true, false, false));
  assert(shouldForwardAndroidLocalImeKeyDown('Y', true, false, false));
  assert(!shouldForwardAndroidLocalImeKeyDown('A', true, true, false));

  assert(!shouldAcceptAndroidLocalImeTextCodePoint('\r'));
  assert(!shouldAcceptAndroidLocalImeTextCodePoint('\n'));
  assert(!shouldAcceptAndroidLocalImeTextCodePoint('\t'));
  assert(!shouldAcceptAndroidLocalImeTextCodePoint('\b'));
  assert(!shouldAcceptAndroidLocalImeTextCodePoint(0x1BU));
  assert(!shouldAcceptAndroidLocalImeTextCodePoint(0x01U));
  assert(!shouldAcceptAndroidLocalImeTextCodePoint(0x7FU));
  assert(!shouldAcceptAndroidLocalImeTextCodePoint(0xD800U));
  assert(shouldAcceptAndroidLocalImeTextCodePoint(' '));
  assert(shouldAcceptAndroidLocalImeTextCodePoint('A'));
  assert(shouldAcceptAndroidLocalImeTextCodePoint(0x4F60U));
  assert(shouldAcceptAndroidLocalImeTextCodePoint(0xFF0CU));
  assert(shouldAcceptAndroidLocalImeTextCodePoint(0x1F680U));

  const wchar_t imeUnits[] = {0x4F60, 0x597D, 0xFF0C, 0x4E16, 0x754C, 0xFF01};
  assert(convertImeResultUtf16ToUtf8(imeUnits, sizeof(imeUnits) / sizeof(imeUnits[0])) ==
         "\xE4\xBD\xA0\xE5\xA5\xBD\xEF\xBC\x8C\xE4\xB8\x96\xE7\x95\x8C\xEF\xBC\x81");
  const wchar_t emojiAndCtrl[] = {L'\r', 0xD83D, 0xDE80, L'\n', L'\t'};
  assert(convertImeResultUtf16ToUtf8(emojiAndCtrl, sizeof(emojiAndCtrl) / sizeof(emojiAndCtrl[0])) ==
         "\xF0\x9F\x9A\x80");

  // Windows viewer IME classification and MSG_IME_STATE encoding for Android host toolbar sync.
  assert(classifyWindowsViewerImeMode(LANG_ENGLISH, false, false, false, false, 0, false) == IME_MODE_ENGLISH);
  assert(classifyWindowsViewerImeMode(LANG_ENGLISH, true, true, true, true, kImeCmodeNative, false) == IME_MODE_ENGLISH);
  assert(classifyWindowsViewerImeMode(LANG_CHINESE, true, true, true, true, kImeCmodeNative, false) == IME_MODE_CHINESE);
  assert(classifyWindowsViewerImeMode(LANG_CHINESE, true, true, true, true, 0, false) == IME_MODE_ENGLISH);
  assert(classifyWindowsViewerImeMode(LANG_CHINESE, true, true, false, true, kImeCmodeNative, false) == IME_MODE_ENGLISH);
  assert(classifyWindowsViewerImeMode(LANG_CHINESE, true, true, true, true, kImeCmodeNative, true) == IME_MODE_ENGLISH);
  assert(classifyWindowsViewerImeMode(LANG_CHINESE, true, false, false, false, 0, false) == IME_MODE_UNKNOWN);
  {
    const auto zhPkt = encodeImeState(IME_MODE_CHINESE, false, true);
    assert(zhPkt.size() == 2);
    assert(zhPkt[0] == IME_MODE_CHINESE);
    assert(zhPkt[1] == IME_FLAG_CONVERSION_OPEN);
    const auto enCapsPkt = encodeImeState(IME_MODE_ENGLISH, true, false);
    assert(enCapsPkt.size() == 2);
    assert(enCapsPkt[0] == IME_MODE_ENGLISH);
    assert(enCapsPkt[1] == IME_FLAG_CAPS_LOCK);
    assert(resolveImeToggleTargetMode(IME_MODE_UNKNOWN, IME_MODE_CHINESE) == IME_MODE_ENGLISH);
    assert(resolveImeToggleTargetMode(IME_MODE_UNKNOWN, IME_MODE_ENGLISH) == IME_MODE_CHINESE);
    assert(resolveImeToggleTargetMode(IME_MODE_CHINESE, IME_MODE_CHINESE) == IME_MODE_CHINESE);
    assert(resolveImeToggleTargetMode(IME_MODE_ENGLISH, IME_MODE_CHINESE) == IME_MODE_ENGLISH);
  }

  // Window keyboard forwarding guard policy
  assert(shouldForwardWindowKeyboardInput(false, true, true, false, true, true, true));
  assert(!shouldForwardWindowKeyboardInput(true, true, true, false, true, true, true));
  assert(!shouldForwardWindowKeyboardInput(false, false, true, false, true, true, true));
  assert(!shouldForwardWindowKeyboardInput(false, true, false, false, true, true, true));
  assert(!shouldForwardWindowKeyboardInput(false, true, true, true, true, true, true));
  assert(!shouldForwardWindowKeyboardInput(false, true, true, false, false, true, true));
  assert(!shouldForwardWindowKeyboardInput(false, true, true, false, true, false, true));
  assert(!shouldForwardWindowKeyboardInput(false, true, true, false, true, true, false));

  Utf16TextAccumulator txt{};
  std::string outUtf8;
  assert(txt.pushUtf16Unit(L'A', outUtf8) && outUtf8 == "A");
  assert(txt.pushUtf16Unit(0x4F60, outUtf8) && outUtf8 == "\xE4\xBD\xA0");
  assert(!txt.pushUtf16Unit(0xD83D, outUtf8) && outUtf8.empty());
  assert(txt.pushUtf16Unit(0xDE80, outUtf8) && outUtf8 == "\xF0\x9F\x9A\x80");
  assert(!txt.pushUtf16Unit(0xDE80, outUtf8));  // orphaned low surrogate
  assert(!txt.pushUtf16Unit(0x0008, outUtf8));  // backspace char ignored (handled as scancode)
  assert(!txt.pushUtf16Unit(0x0001, outUtf8));  // Ctrl+A control char ignored
  assert(txt.pushUtf16Unit(L'\r', outUtf8) && outUtf8 == "\r");
  assert(txt.pushCodePoint(0x1F600, outUtf8) && outUtf8 == "\xF0\x9F\x98\x80");
  assert(encodeTextInput("\xE4\xBD\xA0\xE5\xA5\xBD").size() == 6);
  assert(truncateUtf8Prefix("\xE4\xBD\xA0\xE5\xA5\xBD", 4) == "\xE4\xBD\xA0");

  // Remote caret parsing & coordinate mapping
  {
    const uint8_t caretPkt[7] = {0x01, 0x01, 0x50, 0x05, 0x14, 0x00, 0x3C};
    CaretPosPacket cp{};
    assert(parseCaretPos(caretPkt, sizeof(caretPkt), cp));
    assert(cp.valid && cp.x == 0x0150 && cp.y == 0x0514 && cp.height == 60);
    const AspectFitRect fit{0, 0, 400, 860};
    int cx = 0, topY = 0, botY = 0;
    mapStreamCaretToClient(cp.x, cp.y, cp.height, fit, 672, 1440, cx, topY, botY);
    assert(cx > 180 && cx < 220);
    assert(topY > 750 && topY < 800);
    assert(botY > topY && (botY - topY) >= 30);
  }

  // Android IME popup placement layout: narrow portrait bottom/top input vs wide top input
  const AspectFitRect portraitFit{0, 0, 400, 860};
  const int portraitMargin = (10 * 120 + 48) / 96;
  const int portraitEstCandH = (64 * 120 + 48) / 96;

  const auto portraitBottomIme = computeAndroidImePopupLayout(400, 860, 220, 760, 810, true, portraitFit, 120);
  assert(portraitBottomIme.candX == portraitMargin);
  assert(portraitBottomIme.pillX == portraitBottomIme.candX);
  assert(portraitBottomIme.pillY < portraitBottomIme.candY);
  assert(portraitBottomIme.candY + portraitEstCandH <= 760);

  const auto portraitTopIme = computeAndroidImePopupLayout(400, 860, 220, 140, 190, true, portraitFit, 120);
  assert(portraitTopIme.candX == portraitMargin);
  assert(portraitTopIme.pillY >= 190);
  assert(portraitTopIme.candY == portraitTopIme.pillY + portraitTopIme.pillH + portraitTopIme.gap);

  const AspectFitRect wideFit{0, 0, 1280, 800};
  const auto wideIme = computeAndroidImePopupLayout(1280, 800, 500, 160, 200, true, wideFit, 96);
  assert(wideIme.pillY >= 200);
  assert(wideIme.candY == wideIme.pillY + wideIme.pillH + wideIme.gap);
  assert(wideIme.candX == 500);
}

void testViewerJsonAndLoopbackFraming() {
  ViewerConfig cfg{};
  const std::string initJson =
      R"({"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","profileId":"p1","hostOs":"android","hostScreenWidth":1440,"hostScreenHeight":3088,"androidResolutionMode":"2560","sessionProtocol":"DIRECT_STREAM","host":"127.0.0.1","port":51000,"password":"ms-account-secret","unlockPassword":"pin-123456","streamFps":120,"targetBitrateMbps":30,"preferHevc":false,"useVirtualDisplay":true,"privacyScreen":true,"autoUnlockWindows":false,"lockOnDisconnect":true,"blockHostInput":true,"androidKeepUnlocked":true,"androidDimScreen":true,"androidBottomNav":true})";
  assert(parseViewerConfigJson(initJson, cfg));
  assert(cfg.hostOs == "android" && cfg.hostScreenWidth == 1440 && cfg.hostScreenHeight == 3088 && cfg.androidResolutionMode == "2560");
  assert(cfg.sessionProtocol == "DIRECT_STREAM");
  assert(cfg.password == "ms-account-secret" && cfg.unlockPassword == "pin-123456");
  assert(cfg.port == 51000 && cfg.streamFps == 120 && cfg.targetBitrateMbps == 30);
  assert(!cfg.preferHevc && cfg.useVirtualDisplay && cfg.privacyScreen && !cfg.autoUnlockWindows && cfg.lockOnDisconnect && cfg.blockHostInput);
  assert(cfg.androidKeepUnlocked && cfg.androidDimScreen && cfg.androidBottomNav);

  ControlMessage statsMsg{};
  const std::string statsJson =
      R"({"cmd":"stats","connected":true,"modeLabel":"P2P v4","activeRoute":"direct-v4","activeAddr":"192.168.1.20:42000","rttMs":12.5,"minRttMs":9.2,"jitterMs":0.7,"lossPct":0.0,"retransTotal":17,"rxBytesPerSec":1550000,"txBytesPerSec":16000,"totalRxBytes":10485760,"totalTxBytes":204800,"startedAtMs":1700000000000,"peerFingerprintShort":"A1B2:C3D4:E5F6"})";
  assert(parseControlMessageJson(statsJson, statsMsg));

  ControlMessage reconMsg{};
  assert(parseControlMessageJson(R"({"cmd":"reconnect","host":"127.0.0.1","port":36085})", reconMsg));
  assert(reconMsg.cmd == "reconnect");
  assert(reconMsg.reconnectHost == "127.0.0.1");
  assert(reconMsg.reconnectPort == 36085);
  assert(statsMsg.cmd == "stats" && statsMsg.telemetry.connected);
  assert(statsMsg.telemetry.retransTotal == 17);
  assert(statsMsg.telemetry.minRttMs > 9.0 && statsMsg.telemetry.rxBytesPerSec == 1550000);
  assert(statsMsg.telemetry.txBytesPerSec == 16000 && statsMsg.telemetry.totalRxBytes == 10485760);
  assert(statsMsg.telemetry.startedAtMs == 1700000000000LL);
  assert(statsMsg.telemetry.peerFingerprintShort == "A1B2:C3D4:E5F6");

  ControlMessage cm{};
  const std::string ctrlJson =
      R"({"cmd":"stream_config","width":896,"height":1920,"hostScreenWidth":1440,"hostScreenHeight":3088,"androidResolutionMode":"1920","scalePercent":125,"streamFps":90,"targetBitrateMbps":15,"preferHevc":true,"useVirtualDisplay":true,"privacyScreen":false,"redirectAudio":false,"muteWhenUnfocused":true,"redirectClipboard":true,"lockOnDisconnect":true,"blockHostInput":true,"androidKeepUnlocked":true,"androidDimScreen":false,"androidBottomNav":true})";
  assert(parseControlMessageJson(ctrlJson, cm));
  assert(cm.cmd == "stream_config" && cm.width == 896 && cm.height == 1920 && cm.scalePercent == 125);
  assert(cm.hostScreenWidth == 1440 && cm.hostScreenHeight == 3088 && cm.androidResolutionMode == "1920");
  assert(cm.streamFps == 90 && cm.targetBitrateMbps == 15 && cm.preferHevc && !cm.redirectAudio && cm.hasMuteWhenUnfocused && cm.muteWhenUnfocused && cm.lockOnDisconnect && cm.blockHostInput);
  assert(cm.hasAndroidKeepUnlocked && cm.androidKeepUnlocked && cm.hasAndroidDimScreen && !cm.androidDimScreen && cm.hasAndroidBottomNav && cm.androidBottomNav);

  ViewerConfig themeCfg{};
  const std::string initThemeJson =
      R"({"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","host":"127.0.0.1","port":34890,"muteWhenUnfocused":true,"themeMode":"light","lightTheme":true})";
  assert(parseViewerConfigJson(initThemeJson, themeCfg));
  assert(themeCfg.muteWhenUnfocused && themeCfg.themeMode == "light" && themeCfg.lightTheme);
  assert(resolveViewerEffectiveLightTheme("light", false, false));
  assert(!resolveViewerEffectiveLightTheme("dark", true, true));
  assert(resolveViewerEffectiveLightTheme("system", false, true));
  assert(!resolveViewerEffectiveLightTheme("system", true, false));

  ControlMessage themeMsg{};
  assert(parseControlMessageJson(R"({"cmd":"set_theme","themeMode":"system","lightTheme":true})", themeMsg));
  assert(themeMsg.cmd == "set_theme" && themeMsg.hasTheme && themeMsg.lightTheme && themeMsg.themeMode == "system");
  assert(themeMsg.telemetry.hasTheme && themeMsg.telemetry.lightTheme && themeMsg.telemetry.themeMode == "system");

  WSADATA wsa{};
  assert(::WSAStartup(MAKEWORD(2, 2), &wsa) == 0);
  SOCKET ls = ::socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  assert(ls != INVALID_SOCKET);
  sockaddr_in sin{};
  sin.sin_family = AF_INET;
  sin.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
  sin.sin_port = 0;
  assert(::bind(ls, reinterpret_cast<sockaddr*>(&sin), sizeof(sin)) == 0);
  int slen = sizeof(sin);
  assert(::getsockname(ls, reinterpret_cast<sockaddr*>(&sin), &slen) == 0);
  assert(::listen(ls, 1) == 0);

  SOCKET client = ::socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  assert(client != INVALID_SOCKET);
  std::thread srvThread([&]() {
    SOCKET srv = ::accept(ls, nullptr, nullptr);
    assert(srv != INVALID_SOCKET);
    uint8_t type = 0;
    std::vector<uint8_t> body;
    assert(recvFramedPacket(srv, type, body));
    assert(type == MSG_KEY_EVENT && body.size() == 3);
    assert(readU16BE(body.data()) == 0x5B && body[2] == 0x03);
    ::closesocket(srv);
  });

  assert(::connect(client, reinterpret_cast<sockaddr*>(&sin), sizeof(sin)) == 0);
  auto keyPkt = encodeKeyEvent(0x5B, true, true);
  assert(sendFramedPacket(client, MSG_KEY_EVENT, keyPkt.data(), keyPkt.size()));
  srvThread.join();
  ::closesocket(client);
  ::closesocket(ls);
  ::WSACleanup();

  // Key event NumLock flags & scancode classification
  assert((encodeKeyEvent(0x50, true, false) == std::vector<uint8_t>{0x00, 0x50, 0x01}));
  assert((encodeKeyEvent(0x50, true, false, true, true) == std::vector<uint8_t>{0x00, 0x50, 0x0D}));
  assert((encodeKeyEvent(0x50, true, false, true, false) == std::vector<uint8_t>{0x00, 0x50, 0x05}));
  assert((encodeKeyEvent(0x50, false, false, false, true) == std::vector<uint8_t>{0x00, 0x50, 0x00}));
  for (uint16_t sc : {0x47, 0x48, 0x49, 0x4B, 0x4C, 0x4D, 0x4F, 0x50, 0x51, 0x52, 0x53}) {
    assert(isNumpadDigitOrDecimalScancode(sc, false));
    assert(!isNumpadDigitOrDecimalScancode(sc, true));
  }
  for (uint16_t sc : {0x45, 0x37, 0x4A, 0x4E, 0x59, 0x1C, 0x35}) {
    assert(!isNumpadDigitOrDecimalScancode(sc, false));
    assert(!isNumpadDigitOrDecimalScancode(sc, true));
  }
}

void testHudFormatAndGeometry() {
  assert(hud_fmt::formatElapsedHms(0) == "00:00:00");
  assert(hud_fmt::formatElapsedHms(3665) == "01:01:05");
  assert(hud_fmt::formatBitrateSpaced(1500000) == "12.0 Mbps");
  assert(hud_fmt::formatBitrateSpaced(64000) == "512.0 Kbps");
  assert(hud_fmt::formatBitrateSpaced(512) == "4.1 Kbps");
  assert(hud_fmt::formatBitrateSpaced(64) == "64 B/s");
  assert(hud_fmt::formatBytesTotal(2147483648ULL) == "2.00 GB");
  assert(hud_fmt::formatBytesTotal(1572864ULL) == "1.5 MB");

  ViewerConfig cfg{};
  cfg.sessionProtocol = "DIRECT_STREAM";
  cfg.transportMode = "P2P_FIRST";
  cfg.preferHevc = true;

  ViewerTelemetry tP2p{};
  tP2p.connected = true;
  tP2p.activeRoute = "direct-v4";
  tP2p.modeLabel = "P2P v4";
  tP2p.rttMs = 15.0;
  tP2p.jitterMs = 1.2;
  tP2p.lossPct = 0.0;
  assert(hud_fmt::resolveHudTransportModeLabel(cfg, tP2p) == "P2P");

  ViewerTelemetry tVlan{};
  tVlan.connected = true;
  tVlan.activeRoute = "overlay-v4";
  tVlan.modeLabel = "vLAN v4";
  assert(hud_fmt::resolveHudTransportModeLabel(cfg, tVlan) == "vLAN");

  ViewerTelemetry tVlanLabelOnly{};
  tVlanLabelOnly.connected = true;
  tVlanLabelOnly.modeLabel = "vLAN v6";
  assert(hud_fmt::resolveHudTransportModeLabel(cfg, tVlanLabelOnly) == "vLAN");

  ViewerTelemetry tLan{};
  tLan.connected = true;
  tLan.activeRoute = "lan-v4";
  tLan.modeLabel = "LAN v4";
  assert(hud_fmt::resolveHudTransportModeLabel(cfg, tLan) == "LAN");

  ViewerTelemetry tRelayAuto{};
  tRelayAuto.activeRoute = "relay-v4";
  tRelayAuto.modeLabel = "Relay v4 (自动)";
  assert(hud_fmt::resolveHudTransportModeLabel(cfg, tRelayAuto) == "Relay (Auto)");

  ViewerTelemetry tRelayManual{};
  tRelayManual.activeRoute = "relay-v4";
  tRelayManual.modeLabel = "Relay v4";
  assert(hud_fmt::resolveHudTransportModeLabel(cfg, tRelayManual) == "Relay");

  ViewerConfig directTcpCfg{};
  directTcpCfg.sessionProtocol = "RDP";
  directTcpCfg.transportMode = "DIRECT_TCP";
  assert(hud_fmt::resolveHudTransportModeLabel(directTcpCfg, ViewerTelemetry{}) == "RDP 直连");

  tP2p.routes = {
      {"direct-v4", "LAN v4", "192.168.1.2:42000", true, 14.0, 0.0, true, false},
      {"relay-v4", "Relay v4", "1.2.3.4:42000", true, 32.0, 0.2, false, false},
  };
  QuickTransportSwitch qToRelay = hud_fmt::resolveQuickTransportSwitch(cfg, tP2p);
  assert(qToRelay.available && !qToRelay.relayDisabled && qToRelay.targetKind == "relay-v4" && qToRelay.label == L"切至中继");

  // P2P-only node: relayDisabled=true keeps "切至中继" clickable so HUD surfaces exact prompt instead of disappearing.
  ViewerTelemetry tP2pOnly{};
  tP2pOnly.connected = true;
  tP2pOnly.relayDisabled = true;
  tP2pOnly.activeRoute = "p2p-v4";
  tP2pOnly.routes = {
      {"p2p-v4", "P2P v4", "198.51.100.2:50000", true, 22.0, 0.0, true, false},
      {"relay-v4", "中继 IPv4", "203.0.113.10:34880", false, 0.0, 100.0, false, true},
  };
  QuickTransportSwitch qP2pOnly = hud_fmt::resolveQuickTransportSwitch(cfg, tP2pOnly);
  assert(qP2pOnly.available && qP2pOnly.relayDisabled && qP2pOnly.label == L"切至中继");
  assert(hud_fmt::isTargetRouteRelayDisabled(tP2pOnly, "relay-v4", "203.0.113.10:34880"));
  assert(!hud_fmt::isTargetRouteRelayDisabled(tP2pOnly, "p2p-v4", "198.51.100.2:50000"));

  // Mixed pool: relay-v4 #1 is p2p-only (relayDisabled=true), relay-v4 #2 supports relay -> picks #2 cleanly.
  ViewerTelemetry tMixed{};
  tMixed.connected = true;
  tMixed.relayDisabled = false;
  tMixed.activeRoute = "p2p-v4";
  tMixed.routes = {
      {"p2p-v4", "P2P v4", "198.51.100.2:50000", true, 22.0, 0.0, true, false},
      {"relay-v4", "中继 IPv4", "203.0.113.10:34880", false, 0.0, 100.0, false, true},
      {"relay-v4", "中继 IPv4", "203.0.113.20:34880", true, 40.0, 0.0, false, false},
  };
  QuickTransportSwitch qMixed = hud_fmt::resolveQuickTransportSwitch(cfg, tMixed);
  assert(qMixed.available && !qMixed.relayDisabled && qMixed.targetAddr == "203.0.113.20:34880");
  assert(hud_fmt::isTargetRouteRelayDisabled(tMixed, "relay-v4", "203.0.113.10:34880"));
  assert(!hud_fmt::isTargetRouteRelayDisabled(tMixed, "relay-v4", "203.0.113.20:34880"));

  ControlMessage parsedMsg{};
  const std::string statsJson =
      R"({"cmd":"stats","connected":true,"relayDisabled":true,"routes":[{"kind":"relay-v4","label":"中继 IPv4","nodeName":"腾讯云广州","addr":"203.0.113.10:34880","reachable":false,"relayDisabled":true}]})";
  assert(parseControlMessageJson(statsJson, parsedMsg));
  assert(parsedMsg.telemetry.relayDisabled);
  assert(parsedMsg.telemetry.routes.size() == 1 && parsedMsg.telemetry.routes[0].relayDisabled);
  assert(parsedMsg.telemetry.routes[0].nodeName == "腾讯云广州");
  assert(hud_fmt::formatRouteNodeDisplay(parsedMsg.telemetry.routes[0]) == "腾讯云广州");

  ViewerTelemetry tHighAlert = tP2p;
  tHighAlert.rttMs = 145.0;
  tHighAlert.lossPct = 15.5;
  auto lines = hud_fmt::buildNetworkHudLines(cfg, tHighAlert, 2560, 1440, 125, 60.0, 12.0, "HEVC", "Ethernet");
  assert(lines.size() == 10);
  assert(lines[0].text == L"00:02:05");
  assert(lines[1].text == L"P2P");
  assert(lines[2].text == L"串流 HEVC");
  assert(lines[3].text == L"60 fps");
  assert(lines[5].isAlert && lines[7].isAlert);
  assert(!lines[0].isAlert && lines[9].text == L"Ethernet");

  ViewerTelemetry tRetrans{};
  assert(hud_fmt::formatRetransDetail(-1, tRetrans) == L"\u91CD\u4F20 0");
  tRetrans.retransTotal = 9;
  assert(hud_fmt::formatRetransDetail(-1, tRetrans) == L"\u91CD\u4F20 9");
  assert(hud_fmt::formatRetransDetail(42, tRetrans) == L"\u91CD\u4F20 42");

  HudRect topHud = hud_fmt::computeTopLeftHudRect(100, 50, 1920, 1080, 140, 160, 96);
  assert(topHud.x == 110 && topHud.y == 58);

  HudRect capMid = hud_fmt::computeRightCapsuleRect(0, 0, 1920, 1080, 68, 28, 0.5f, 96);
  assert(capMid.x == 1920 - 68 - 8);
  assert(capMid.y >= 520 && capMid.y <= 532);

  HudRect capTop = hud_fmt::computeRightCapsuleRect(0, 0, 1920, 1080, 68, 28, 0.0f, 96);
  HudRect capBot = hud_fmt::computeRightCapsuleRect(0, 0, 1920, 1080, 68, 28, 1.0f, 96);
  assert(capTop.y == 8 && capBot.y == 1080 - 28 - 8);

  HudRect pan = hud_fmt::computeTopRightPanelRect(0, 0, 1920, 1080, 560, 620, 96);
  assert(pan.x == 1920 - 560 - 10 && pan.y == 10 && pan.h == 620);

  HudRect panMid = hud_fmt::computeAnchoredRightPanelRect(0, 0, 1920, 1080, 380, 440, 31, 0.5f, 96);
  assert(panMid.x == 1920 - 380 - 10);
  assert(std::abs(panMid.y - 320) <= 1 && panMid.h == 440);

  HudRect panBot = hud_fmt::computeAnchoredRightPanelRect(0, 0, 1920, 1080, 380, 440, 31, 1.0f, 96);
  assert(panBot.x == 1920 - 380 - 10);
  assert(panBot.y == 1080 - 440 - 10 && panBot.h == 440);

  // Android / narrow-window right-docked external panel geometry & non-shrinking width checks
  assert(hud_fmt::shouldDockControlPanelOutsideRight(true, false, false, 360, 380, 96));
  assert(hud_fmt::shouldDockControlPanelOutsideRight(true, false, false, 1080, 380, 96));
  assert(!hud_fmt::shouldDockControlPanelOutsideRight(true, true, false, 1920, 380, 96));
  assert(!hud_fmt::shouldDockControlPanelOutsideRight(true, false, true, 360, 380, 96));
  assert(!hud_fmt::shouldDockControlPanelOutsideRight(false, false, false, 1280, 380, 96));
  assert(hud_fmt::shouldDockControlPanelOutsideRight(false, false, false, 360, 380, 96));

  assert(hud_fmt::computeControlPanelWidth(true, 320, 1920, 96) == 380);
  assert(hud_fmt::computeControlPanelWidth(true, 320, 360, 96) == 340);
  assert(hud_fmt::computeControlPanelWidth(false, 1280, 1920, 96) == 380);

  // Quick hero tile width preserves minimum readable width and enables horizontal scroll when 5+ tiles
  assert(hud_fmt::computePanelQuickTileWidth(356, 4, 6, 74) == 84);
  assert(hud_fmt::computePanelQuickTileWidth(356, 5, 6, 74) == 74);
  assert(hud_fmt::computePanelQuickTileWidth(356, 6, 6, 74) == 74);

  HudRect dockRight = hud_fmt::computeRightDockedPanelRect(
      500, 100, 820, 0, 0, 1920, 1040, 380, 560, 40, 0.5f, 96);
  assert(dockRight.x == 508 && dockRight.w == 380 && dockRight.h == 560);
  assert(dockRight.y >= 220 && dockRight.y <= 240);

  // Clamps to right edge of work area without narrowing when owner window sits near monitor edge.
  HudRect dockClamped = hud_fmt::computeRightDockedPanelRect(
      1880, 100, 820, 0, 0, 1920, 1040, 380, 560, 40, 0.0f, 96);
  assert(dockClamped.x == 1920 - 380 - 10 && dockClamped.w == 380);

  // Anchor X sits near left edge of external docked panel and near right edge of internal panel.
  assert(hud_fmt::computePanelAnchorLocalX(508, 380, 452, 40, 96) == 16);
  assert(hud_fmt::computePanelAnchorLocalX(1920 - 380 - 10, 380, 1920 - 40 - 8, 40, 96) == 380 - 18);

  // macOS Dock style open/close spring curve checks
  auto openStart = hud_fmt::evaluatePanelDockAnimation(false, 0.0);
  auto openPeak = hud_fmt::evaluatePanelDockAnimation(false, 0.70);
  auto openEnd = hud_fmt::evaluatePanelDockAnimation(false, 1.0);
  assert(openStart.scaleX < 0.25f && openStart.scaleY < 0.20f && openStart.alpha < 0.25f);
  assert(openPeak.scaleX > 1.0f && openPeak.scaleY > 1.0f && openPeak.alpha == 1.0f);
  assert(openEnd.scaleX == 1.0f && openEnd.scaleY == 1.0f && openEnd.alpha == 1.0f);

  auto closeStart = hud_fmt::evaluatePanelDockAnimation(true, 0.0);
  auto closeMid = hud_fmt::evaluatePanelDockAnimation(true, 0.5);
  auto closeEnd = hud_fmt::evaluatePanelDockAnimation(true, 1.0);
  assert(closeStart.scaleX == 1.0f && closeStart.alpha == 1.0f);
  assert(closeMid.scaleX < 1.0f && closeMid.scaleX > 0.16f);
  assert(closeEnd.scaleX <= 0.20f && closeEnd.alpha == 0.0f);

  assert(hud_fmt::formatRouteAddrForDisplay("203.0.113.10:34880") == "203.0.113.10");
  assert(hud_fmt::formatRouteAddrForDisplay("[2001:db8::2]:50000") == "2001:db8::2");
  assert(hud_fmt::formatRouteAddrForDisplay("[2001:db8::2]") == "2001:db8::2");
  assert(hud_fmt::formatRouteAddrForDisplay("2001:db8::2") == "2001:db8::2");
  RouteItem fallbackRoute{"relay-v4", "Relay v4", "203.0.113.10:34880", true, 12.0, 0.0, true, false};
  assert(hud_fmt::formatRouteNodeDisplay(fallbackRoute) == "203.0.113.10");
  fallbackRoute.nodeName = "  AWS 新加坡  ";
  assert(hud_fmt::formatRouteNodeDisplay(fallbackRoute) == "AWS 新加坡");
  std::vector<RouteItem> unsortedRoutes = {
      {"relay-v6", "Relay v6", "[2001:db8::2]:34880", true, 20.0, 0.0, false},
      {"p2p-v6", "P2P v6", "[2001:db8::9]:50000", true, 18.0, 0.0, false},
      {"relay-v4", "Relay v4", "203.0.113.10:34880", true, 12.0, 0.0, true},
      {"p2p-v4", "P2P v4", "198.51.100.9:50000", true, 25.0, 0.0, false},
      {"lan-v4", "LAN v4", "192.168.1.9:50000", true, 2.0, 0.0, false},
  };
  auto sortedRoutes = hud_fmt::sortRoutesForDisplay(unsortedRoutes);
  assert(sortedRoutes.size() == 5);
  assert(sortedRoutes[0].kind == "lan-v4");
  assert(sortedRoutes[1].kind == "p2p-v4");
  assert(sortedRoutes[2].kind == "p2p-v6");
  assert(sortedRoutes[3].kind == "relay-v6");
  assert(sortedRoutes[4].kind == "relay-v4");

  std::vector<RouteItem> dupP2pRoutes = {
      {"p2p-v4", "P2P v4", "198.51.100.40:41001", false, 0.0, 100.0, false, false, ""},
      {"p2p-v4", "P2P v4", "198.51.100.40:41002", false, 0.0, 100.0, false, false, ""},
      {"p2p-v4", "P2P v4", "203.0.113.143:51001", false, 0.0, 100.0, false, false, ""},
      {"p2p-v4", "P2P v4", "203.0.113.143:51002", true, 35.0, 0.0, false, false, ""},
      {"p2p-v4", "P2P v4", "203.0.113.143:51003", true, 60.0, 0.2, true, false, ""},
      {"relay-v4", "Relay v4", "203.0.113.10:34880", true, 25.0, 0.0, false, false, "节点A"},
      {"relay-v4", "Relay v4", "203.0.113.10:34881", true, 30.0, 0.0, false, false, "节点B"},
  };
  auto dedupSorted = hud_fmt::sortRoutesForDisplay(dupP2pRoutes);
  assert(dedupSorted.size() == 4);
  assert(dedupSorted[0].addr == "198.51.100.40:41001");
  assert(dedupSorted[1].addr == "203.0.113.143:51003");
  assert(dedupSorted[1].current);
  assert(dedupSorted[2].kind == "relay-v4");
  assert(dedupSorted[3].kind == "relay-v4");

  std::vector<RouteItem> withP2pOnly = dupP2pRoutes;
  withP2pOnly.push_back({"relay-v4", "Relay v4", "203.0.113.99:34880", false, -1.0, 0.0, false, true, "LDQ免费P2P节点-1"});
  auto filteredMonitor = hud_fmt::filterMonitorRoutesForDisplay(withP2pOnly);
  assert(filteredMonitor.size() == 4);
  for (const auto& rt : filteredMonitor) {
    assert(!rt.relayDisabled);
  }

  assert(hud_fmt::classifyStatusNoticeTone("", false, false) == hud_fmt::HudNoticeTone::Info);
  assert(hud_fmt::classifyStatusNoticeTone("正在切换传输线路", false, false) == hud_fmt::HudNoticeTone::Info);
  assert(hud_fmt::classifyStatusNoticeTone("当前节点仅提供P2P打洞直连远控，暂不提供中继服务", false, false) ==
         hud_fmt::HudNoticeTone::Warning);
  assert(hud_fmt::classifyStatusNoticeTone("切换线路失败", false, false) == hud_fmt::HudNoticeTone::Danger);
  assert(hud_fmt::classifyStatusNoticeTone("正在切换传输线路", true, false) == hud_fmt::HudNoticeTone::Warning);
  assert(hud_fmt::classifyStatusNoticeTone("正在切换传输线路", false, true) == hud_fmt::HudNoticeTone::Warning);
  assert(!hud_fmt::shouldShowSubpageStatusBanner(0, "已启动视频串流远控", false, false));
  assert(!hud_fmt::shouldShowSubpageStatusBanner(4, "已启动视频串流远控", false, false));
  assert(!hud_fmt::shouldShowSubpageStatusBanner(5, "已启动视频串流远控", false, false));
  assert(hud_fmt::shouldShowSubpageStatusBanner(3, "正在切换传输线路", false, false));
  assert(hud_fmt::shouldShowSubpageStatusBanner(4, "切换线路失败", false, false));
  assert(hud_fmt::shouldShowSubpageStatusBanner(5, "已暂停快捷键拦截", false, true));
}

void testH264DecoderInitialization() {
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  MfVideoDecoder dec;
  bool ok = dec.init(nullptr, nullptr, 1280, 720, false);
  assert(ok && dec.isInitialized() && !dec.isHevc());
  dec.shutdown();
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

// Auto-generated 160x96 Main-profile H.264 Annex-B 10-frame (1 IDR + 9 P) test sequence.
// Without MF_LOW_LATENCY + CODECAPI_AVLowLatencyMode, CMSH264DecoderMft buffers 10+ frames
// and outputs 0 frames for all 10 inputs; with low latency enabled, every frame emits immediately.
static constexpr uint8_t kTestH264Frame0[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x10, 0x00, 0x00, 0x00, 0x01, 0x67, 0x4D, 0x40, 0x0D, 0x95, 0xA0,
  0xA3, 0x6C, 0x04, 0x40, 0x00, 0x00, 0xFA, 0x00, 0x00, 0x75, 0x30, 0x03, 0xC7, 0x08, 0xA8, 0x00,
  0x00, 0x00, 0x01, 0x68, 0xEE, 0x3C, 0x80, 0x00, 0x00, 0x00, 0x01, 0x65, 0xB8, 0x04, 0x0D, 0xFF,
  0xFA, 0x60, 0xF2, 0x58, 0x13, 0x20, 0x10, 0x9C, 0x51, 0x4D, 0xC3, 0x15, 0xA3, 0x20, 0xAF, 0x42,
  0x22, 0x7F, 0xFB, 0xD2, 0x81, 0x9E, 0x32, 0x1C, 0x1D, 0xB2, 0xAB, 0x6F, 0xD5, 0x21, 0xEC, 0xC5,
  0xD4, 0x00, 0xAA, 0xA2, 0xE8, 0xDF, 0x72, 0x2B, 0xEE, 0x8A, 0x0E, 0xA0, 0x9D, 0x10, 0x34, 0x00,
  0x43, 0x80, 0x00, 0xA1, 0x32, 0x01, 0xB7, 0x2B
};
static constexpr uint8_t kTestH264Frame1[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE0, 0x22, 0x0B, 0x7F, 0xA4,
  0x95, 0x7F, 0xF8, 0x2E, 0x32, 0xE0, 0xAC, 0x48, 0x69, 0x33, 0x55, 0x49, 0xF7, 0x12, 0x42, 0x36,
  0xF5, 0xC3, 0x41, 0x75, 0x65, 0x50, 0xD6, 0x75, 0x09, 0x28, 0x3D, 0xD1, 0x5E, 0xA3, 0xAF, 0x1C,
  0x10, 0x0E, 0x38, 0x1C, 0x60, 0x62, 0x58, 0x92, 0x8C, 0x8B, 0x3E, 0xB2, 0x9F, 0x3E, 0xE8, 0x1C,
  0x8B, 0x4A, 0x06, 0x1F, 0xCE, 0x0D, 0xC1, 0x46, 0x25, 0x69, 0xF7, 0x7E, 0x7D, 0xD3, 0x57, 0xE5,
  0x26, 0x65, 0x23, 0x29, 0x4B, 0x9C, 0xA3, 0xDA, 0x2B, 0x95, 0xE0, 0x05, 0xB3, 0x97, 0x7D, 0xBC,
  0x49, 0x7C, 0xA0, 0x4E, 0x5B, 0x6D, 0x23, 0x3D, 0xCA, 0x4F, 0x35, 0x1D, 0x26, 0x82, 0x77, 0xD1,
  0x7F, 0x1D, 0x6B, 0x05, 0xFB, 0x91, 0x3B, 0x68, 0x23, 0x57, 0x21, 0x1C, 0xC0, 0xB1, 0xFB, 0x35,
  0x11, 0xA2, 0x54, 0xD3, 0xAA, 0x55, 0xD4, 0xF8, 0x18, 0x3D, 0xB4, 0xF3, 0x30, 0xC6, 0xFD, 0x38,
  0x16, 0xFA, 0x32, 0xCA, 0x2F, 0x7F, 0x6E, 0xDB, 0x76, 0xB0, 0x4B, 0x80, 0x11, 0xE0, 0x00, 0x90,
  0x84, 0xA5, 0xF4
};
static constexpr uint8_t kTestH264Frame2[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE0, 0x42, 0x0B, 0xFF, 0xA5,
  0x67, 0xFF, 0xF8, 0x2E, 0x68, 0x0F, 0xB9, 0x64, 0x46, 0x13, 0x29, 0xFE, 0x1B, 0x37, 0x6E, 0x42,
  0x86, 0xE8, 0x82, 0xDC, 0x0E, 0xC3, 0x08, 0xF9, 0xF5, 0x26, 0x2D, 0x4D, 0x5E, 0x6D, 0xCB, 0xC9,
  0xA3, 0x91, 0x83, 0xC2, 0x24, 0x75, 0xE6, 0x0E, 0xF8, 0xE0, 0x61, 0xC0, 0x5C, 0xD5, 0xF2, 0xDD,
  0xAA, 0xA7, 0xAB, 0xCB, 0x59, 0x43, 0x24, 0xF9, 0x68, 0xDF, 0xB5, 0x92, 0xBE, 0x8E, 0x2E, 0x6E,
  0xDE, 0x1E, 0x12, 0x27, 0xD3, 0x60, 0x13, 0xEB, 0x34, 0xFA, 0x4D, 0x56, 0xFB, 0x40, 0xA2, 0x4C,
  0xEC, 0x88, 0x98, 0xDC, 0x3F, 0xD7, 0x24, 0x61, 0x99, 0x32, 0x2C, 0xF5, 0x68, 0x22, 0xBA, 0x20,
  0xCB, 0xBC, 0xB9, 0x15, 0x12, 0xEC, 0x1E, 0x9D, 0x63, 0x70, 0xEE, 0x62, 0xBF, 0x35, 0xB6, 0x0C,
  0x5C, 0x56, 0xAC, 0xFA, 0x18, 0xB2, 0x92, 0x43, 0xEA, 0xE3, 0x48, 0x53, 0xA6, 0xED, 0x7E, 0xF2,
  0x57, 0xF4, 0x90, 0x55, 0x8C, 0xB5, 0x53, 0xD6, 0x2F, 0x9A, 0x81, 0xCD, 0xD1, 0x7E, 0x72, 0x4F,
  0x63, 0x58, 0x1D, 0xB5, 0xE6, 0x07, 0x3A, 0xB5, 0x20, 0x60, 0x24, 0x20, 0x00, 0x69, 0x02, 0x0E,
  0x26
};
static constexpr uint8_t kTestH264Frame3[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE0, 0x62, 0x0C, 0x7F, 0xA8,
  0x6A, 0xFF, 0xFC, 0x17, 0x42, 0x8F, 0xF7, 0x2D, 0x45, 0x98, 0x9A, 0x12, 0xCC, 0x3A, 0xF4, 0x37,
  0x59, 0x14, 0xE2, 0xCF, 0xB7, 0xB9, 0x11, 0xA4, 0x48, 0x01, 0xCC, 0xC6, 0x0B, 0xDA, 0xC5, 0xBC,
  0xFA, 0xF9, 0xF3, 0xA3, 0x79, 0xC3, 0xA2, 0x47, 0x8B, 0x44, 0x47, 0x1F, 0x2D, 0x3B, 0x32, 0x7C,
  0xC7, 0xEE, 0x72, 0xED, 0x8F, 0xA1, 0x51, 0x12, 0xDB, 0x38, 0x32, 0x0A, 0xB0, 0x14, 0xD7, 0x9C,
  0xDA, 0xB2, 0xD3, 0xDE, 0x10, 0xCF, 0x65, 0x3B, 0xB3, 0x7D, 0x01, 0x8A, 0xE1, 0x17, 0xBB, 0xF3,
  0x89, 0x13, 0xC4, 0x3D, 0x73, 0x5F, 0xDC, 0x0A, 0x90, 0xFA, 0x95, 0xD9, 0xA4, 0x2D, 0x58, 0xCA,
  0x22, 0xFC, 0x60, 0xA2, 0xBD, 0x42, 0x51, 0xEB, 0x81, 0xEB, 0xC1, 0xAF, 0x4F, 0xF8, 0x01, 0x64,
  0xC2, 0xC9, 0x4E, 0x73, 0xA1, 0xC1, 0xF2, 0xB1, 0x37, 0xEE, 0xAD, 0xE9, 0x49, 0xDD, 0xCC, 0x53,
  0xBC, 0xFD, 0x68, 0xB3, 0xFF, 0xA0, 0x20, 0x05, 0x3C, 0x00, 0x32, 0xC1, 0xDE, 0x76
};
static constexpr uint8_t kTestH264Frame4[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE0, 0x82, 0x0C, 0x7F, 0xA8,
  0x6A, 0xFF, 0xFC, 0x17, 0x42, 0x8F, 0xF7, 0x2D, 0x45, 0x98, 0x9A, 0x12, 0xCC, 0x3A, 0xF4, 0x37,
  0x59, 0x14, 0xE2, 0xCF, 0xB7, 0xB9, 0x11, 0xA4, 0x48, 0x01, 0xCC, 0xC6, 0x0B, 0xDA, 0xC5, 0xBC,
  0xFA, 0xF9, 0xF3, 0xA3, 0x79, 0xC3, 0xA2, 0x47, 0x8B, 0x44, 0x47, 0x1F, 0x2D, 0x3A, 0xA5, 0x6F,
  0xFA, 0x8F, 0x9E, 0x28, 0x4C, 0x39, 0x11, 0xA1, 0x41, 0x3A, 0x3D, 0x84, 0x31, 0xA1, 0xFA, 0x55,
  0x68, 0x8B, 0x60, 0x2E, 0x1C, 0xE2, 0x2C, 0x52, 0x2B, 0x32, 0xDD, 0xA5, 0xF2, 0x9A, 0xDD, 0x1C,
  0x58, 0x09, 0xF2, 0xF9, 0x00, 0xD7, 0x10, 0x44, 0x7C, 0x5D, 0x2D, 0x28, 0xB5, 0x6B, 0xD8, 0x47,
  0x5F, 0x8C, 0x14, 0x57, 0xA8, 0x4A, 0x3D, 0x70, 0x3D, 0x78, 0x36, 0x43, 0xCA, 0x15, 0x3D, 0x7C,
  0xD1, 0x11, 0xCA, 0xBE, 0xA0, 0x91, 0x77, 0xB8, 0x85, 0x14, 0x50, 0xB3, 0x46, 0x56, 0xAB, 0x49,
  0xFF, 0x83, 0x2F, 0xB6, 0xD9, 0xF8, 0xD5, 0x0F, 0xAD, 0x7D, 0xCE, 0xEA, 0x5E, 0xA3, 0xB6, 0x0D,
  0x33, 0x90, 0x32, 0x4A, 0x9F, 0x67, 0x28, 0xBE, 0x91, 0x69, 0x53, 0x50, 0x4D, 0xD6, 0xD4, 0x2E,
  0x00, 0x2B, 0xAD, 0x80, 0x55, 0x40, 0x01, 0x46, 0x06, 0xA6, 0x34
};
static constexpr uint8_t kTestH264Frame5[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE0, 0xA2, 0x0C, 0x7F, 0xA8,
  0x6A, 0xFF, 0xFC, 0x17, 0x42, 0x8F, 0xF7, 0x2D, 0x45, 0x98, 0x9A, 0x12, 0xCC, 0x3A, 0xF4, 0x37,
  0x59, 0x14, 0xE2, 0xCF, 0xB7, 0xB9, 0x11, 0xA4, 0x48, 0x01, 0xCC, 0xC6, 0x0B, 0xDA, 0xC5, 0xBC,
  0xFA, 0xF9, 0xF3, 0xA3, 0x79, 0xC3, 0xA2, 0x47, 0x8B, 0x44, 0x47, 0x21, 0x0D, 0xF0, 0xCD, 0x70,
  0x18, 0xB0, 0xB1, 0x9C, 0x67, 0xD5, 0x27, 0x3F, 0x6E, 0x96, 0x92, 0xC0, 0x83, 0x67, 0x9E, 0xBC,
  0x73, 0xC5, 0xB5, 0x63, 0x90, 0x29, 0xA7, 0x8E, 0x5C, 0x4A, 0x8A, 0x9B, 0x5E, 0x38, 0xD6, 0xD7,
  0x2A, 0x28, 0x6E, 0xED, 0x73, 0x9A, 0xEC, 0xAF, 0x84, 0x06, 0x76, 0xB6, 0x58, 0x74, 0x9D, 0x77,
  0x1A, 0xFF, 0xF8, 0xE9, 0x5E, 0xA1, 0x28, 0xF5, 0xC0, 0xF5, 0xE0, 0xE1, 0x2E, 0xE6, 0xE7, 0x80,
  0x97, 0x19, 0x2E, 0x16, 0xCC, 0x51, 0x82, 0x3D, 0x93, 0x0C, 0xD2, 0x1D, 0x40, 0x32, 0x0F, 0x58,
  0x0B, 0x97, 0x00, 0xF5, 0xAF, 0x64, 0xA0, 0x01, 0x7C, 0x00, 0x0B, 0xF0, 0x6E, 0x75, 0x40
};
static constexpr uint8_t kTestH264Frame6[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE0, 0xC2, 0x0C, 0x7F, 0xE0,
  0x43, 0xFE, 0x12, 0xA7, 0xF6, 0xBF, 0xFC, 0x16, 0x9C, 0x1F, 0xF8, 0xB4, 0x7C, 0xE7, 0xB4, 0xAD,
  0x9E, 0x6A, 0x76, 0xA5, 0x08, 0x19, 0xD8, 0x29, 0xA0, 0xDA, 0x39, 0xA4, 0xCF, 0x16, 0x3C, 0x0B,
  0x7B, 0x94, 0x64, 0x59, 0x8B, 0xD4, 0x9E, 0x6D, 0x3C, 0x3E, 0xBA, 0xCC, 0x57, 0xAF, 0xD8, 0x2D,
  0x75, 0xEC, 0x2A, 0x87, 0xCD, 0xE5, 0x9F, 0xA4, 0x49, 0x01, 0xE4, 0xA5, 0xA6, 0x8D, 0x30, 0xEF,
  0x8F, 0xA7, 0xB7, 0x57, 0x39, 0x51, 0xFE, 0x51, 0x98, 0x74, 0x60, 0xB7, 0x50, 0x96, 0xDF, 0xED,
  0x9F, 0xB2, 0x4F, 0x15, 0xFC, 0xBA, 0xD1, 0x85, 0x7D, 0xD4, 0x69, 0x5A, 0x7E, 0xA0, 0xD2, 0xC6,
  0xB6, 0x2C, 0x39, 0x98, 0xB8, 0xA9, 0x1F, 0x3C, 0xA6, 0x26, 0xAC, 0x22, 0x1E, 0xFC, 0xCE, 0xF9,
  0x37, 0xAD, 0xB2, 0xD3, 0x65, 0xA2, 0xDB, 0x54, 0xF9, 0xA4, 0x03, 0x77, 0x33, 0x83, 0xD7, 0x9C,
  0xC4, 0x44, 0x25, 0xCF, 0xA3, 0x89, 0x17, 0x91, 0x31, 0x82, 0xEA, 0x9C, 0xC0, 0x5E, 0x80, 0x01,
  0x61, 0x08, 0x58, 0xE8
};
static constexpr uint8_t kTestH264Frame7[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE0, 0xE2, 0x0C, 0x7F, 0xE0,
  0x43, 0xFE, 0x12, 0xA7, 0xF6, 0xBF, 0xFC, 0x16, 0x96, 0x37, 0xF8, 0xB4, 0x7C, 0xE9, 0x85, 0xB8,
  0x3C, 0x06, 0x41, 0x86, 0xE5, 0xA8, 0xB7, 0x93, 0x42, 0x46, 0x07, 0x5E, 0x86, 0xEB, 0x22, 0x5C,
  0x59, 0x8A, 0xF7, 0x28, 0xC8, 0xB3, 0x17, 0xA9, 0xBF, 0x69, 0xCB, 0xB0, 0x5E, 0x36, 0x2C, 0x67,
  0xD7, 0xB5, 0x85, 0xFA, 0x35, 0x42, 0x7C, 0xDE, 0x59, 0xFA, 0x44, 0x8F, 0xF6, 0xE8, 0xEB, 0x27,
  0x00, 0x5C, 0x21, 0xD8, 0x78, 0x83, 0x16, 0x8B, 0x72, 0xD7, 0x39, 0x87, 0x18, 0x6F, 0x4E, 0x53,
  0x2B, 0x0F, 0x32, 0x4F, 0x1B, 0xAA, 0xB6, 0xC5, 0x13, 0x8C, 0xDD, 0xD2, 0x8C, 0x76, 0xB2, 0xCA,
  0xCC, 0xDD, 0xC4, 0x98, 0x56, 0xC3, 0x65, 0xB7, 0xA4, 0x2D, 0x1E, 0x22, 0x08, 0xE1, 0x56, 0x80,
  0x17, 0xA0, 0x00, 0xC7, 0x07, 0x19, 0x88
};
static constexpr uint8_t kTestH264Frame8[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE1, 0x02, 0x0C, 0x7F, 0xA8,
  0x6A, 0xFF, 0xFC, 0x17, 0x42, 0x8F, 0xF7, 0x2D, 0x45, 0x98, 0x9A, 0x12, 0xCC, 0x3A, 0xF4, 0x37,
  0x59, 0x14, 0xE2, 0xCF, 0xB7, 0xB9, 0x11, 0xA4, 0x48, 0x01, 0xCC, 0xC6, 0x0B, 0xDA, 0xC5, 0xBC,
  0xFA, 0xF9, 0xF3, 0xA3, 0x79, 0xC3, 0xA2, 0x47, 0x8B, 0x44, 0x47, 0x21, 0x0D, 0xF6, 0xC1, 0x14,
  0x53, 0xAA, 0x55, 0x7D, 0xBB, 0xDD, 0x5A, 0xA8, 0x3C, 0x2A, 0xB6, 0xB8, 0x82, 0xB0, 0x27, 0x89,
  0x81, 0x53, 0x95, 0x82, 0x59, 0x3D, 0x64, 0x12, 0x0D, 0x73, 0x81, 0x10, 0xC1, 0x16, 0x0C, 0x57,
  0x41, 0x8E, 0x29, 0x66, 0x6F, 0xE0, 0x97, 0xEF, 0x9C, 0x34, 0x51, 0x0F, 0x41, 0xDD, 0xC6, 0xA7,
  0xC4, 0xEF, 0x4D, 0x0A, 0x22, 0xDB, 0x65, 0x70, 0x3D, 0x78, 0x38, 0x4D, 0x0A, 0xC8, 0xE7, 0x60,
  0x85, 0xFB, 0x94, 0x07, 0x64, 0x99, 0xEC, 0x67, 0x61, 0x20, 0xB8, 0x60, 0xC3, 0x32, 0x33, 0x44,
  0x84, 0xF4, 0x78, 0xF9, 0x5F, 0x73, 0xCB, 0x4A, 0x04, 0x90, 0xAA, 0x38, 0xF3, 0xDD, 0x56, 0xBB,
  0x62, 0x2E, 0xC3, 0xC1, 0xAB, 0xD5, 0x27, 0xE7, 0x1C, 0xD3, 0xBB, 0xC8, 0xE9, 0xFE, 0x54, 0x2E,
  0x00, 0x2B, 0xAD, 0x80, 0x55, 0x40, 0x01, 0x46, 0x06, 0xA6, 0x34
};
static constexpr uint8_t kTestH264Frame9[] = {
  0x00, 0x00, 0x00, 0x01, 0x09, 0x30, 0x00, 0x00, 0x00, 0x01, 0x61, 0xE1, 0x22, 0x0C, 0x7F, 0xA8,
  0x6A, 0xFF, 0xFC, 0x17, 0x42, 0x8F, 0xF7, 0x2D, 0x45, 0x98, 0x9A, 0x12, 0xCC, 0x3A, 0xF4, 0x37,
  0x59, 0x14, 0xE2, 0xCF, 0xB7, 0xB9, 0x11, 0xA4, 0x48, 0x01, 0xCC, 0xC6, 0x0B, 0xDA, 0xC5, 0xBC,
  0xFA, 0xF9, 0xF3, 0xA3, 0x79, 0xC3, 0xA2, 0x47, 0x8B, 0x44, 0x47, 0x21, 0x0D, 0xF6, 0xC1, 0x3B,
  0x77, 0xD0, 0x82, 0x12, 0x36, 0x43, 0xC4, 0xAB, 0x5D, 0x22, 0x27, 0xBB, 0xEF, 0x0E, 0xC4, 0x22,
  0x9D, 0xDB, 0xAD, 0x94, 0xE8, 0x24, 0x02, 0x79, 0x87, 0xF9, 0x6F, 0x9C, 0xB7, 0x45, 0xB7, 0xBF,
  0x61, 0x50, 0x7D, 0x1F, 0xBD, 0x35, 0x27, 0xF6, 0xD3, 0x61, 0xAA, 0xFA, 0x05, 0x3C, 0xF4, 0x55,
  0x9A, 0xE6, 0xD5, 0x52, 0x1D, 0xA0, 0x28, 0xF5, 0xC0, 0xF5, 0xE0, 0xE1, 0x34, 0x30, 0xC3, 0xFD,
  0xCF, 0x0B, 0x06, 0xA5, 0xCD, 0x9C, 0x5B, 0x42, 0x85, 0xD9, 0xAA, 0x54, 0xB1, 0x2E, 0x9F, 0x48,
  0x0E, 0x9A, 0x00, 0xF5, 0xAF, 0x64, 0xA0, 0x01, 0x7C, 0x00, 0x0B, 0xF0, 0x6E, 0x75, 0x40
};
struct TestH264FrameRef {
  const uint8_t* data;
  size_t len;
  bool isIdr;
};
static constexpr TestH264FrameRef kTestH264Frames160x96[] = {
    {kTestH264Frame0, sizeof(kTestH264Frame0), true},
    {kTestH264Frame1, sizeof(kTestH264Frame1), false},
    {kTestH264Frame2, sizeof(kTestH264Frame2), false},
    {kTestH264Frame3, sizeof(kTestH264Frame3), false},
    {kTestH264Frame4, sizeof(kTestH264Frame4), false},
    {kTestH264Frame5, sizeof(kTestH264Frame5), false},
    {kTestH264Frame6, sizeof(kTestH264Frame6), false},
    {kTestH264Frame7, sizeof(kTestH264Frame7), false},
    {kTestH264Frame8, sizeof(kTestH264Frame8), false},
    {kTestH264Frame9, sizeof(kTestH264Frame9), false},
};

void testH264DecoderZeroBufferingLatency() {
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  MfVideoDecoder dec;
  bool ok = dec.init(nullptr, nullptr, 160, 96, false);
  assert(ok && dec.isInitialized() && !dec.isHevc());

  std::vector<DecodedVideoFrame> outFrames;
  constexpr size_t kNumFrames = sizeof(kTestH264Frames160x96) / sizeof(kTestH264Frames160x96[0]);
  static_assert(kNumFrames == 10, "expected 10 test H.264 frames");
  for (size_t i = 0; i < kNumFrames; ++i) {
    const uint64_t expectedPtsUs = static_cast<uint64_t>(i + 1) * 16666ULL;
    size_t decodedCount = 0;
    bool decOk = dec.decodeFrame(
        kTestH264Frames160x96[i].data,
        kTestH264Frames160x96[i].len,
        expectedPtsUs,
        kTestH264Frames160x96[i].isIdr,
        outFrames,
        &decodedCount);
    assert(decOk);
    assert(outFrames.size() == 1);
    assert(decodedCount == 1);
    assert(outFrames[0].ptsUs == expectedPtsUs);
    assert(outFrames[0].visibleWidth == 160 && outFrames[0].visibleHeight == 96);
    assert(outFrames[0].cpuBuf != nullptr);
  }

  std::printf("[test_h264_low_latency] PASS 10/10 frames decoded with 0-frame buffering (%s)\n",
              dec.codecName().c_str());
  dec.shutdown();
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testShortcutEscapeHotkeys() {
  ShortcutInterceptor si;
  KBDLLHOOKSTRUCT kEnter{};
  kEnter.vkCode = VK_RETURN;
  kEnter.scanCode = 0x1C;
  auto dEnter = si.evaluateKey(WM_KEYDOWN, kEnter, true, true);
  assert(dEnter.swallow && dEnter.triggerToggleFullscreen && !dEnter.forwardScan);
  auto uEnter = si.evaluateKey(WM_KEYUP, kEnter, true, true);
  assert(uEnter.swallow && !uEnter.triggerToggleFullscreen && !uEnter.forwardScan);

  KBDLLHOOKSTRUCT kBreak{};
  kBreak.vkCode = VK_CANCEL;
  kBreak.scanCode = 0x46;
  kBreak.flags = LLKHF_EXTENDED;
  auto dBreak = si.evaluateKey(WM_KEYDOWN, kBreak, true, true);
  assert(dBreak.swallow && dBreak.triggerToggleFullscreen && !dBreak.forwardScan);
  auto uBreak = si.evaluateKey(WM_KEYUP, kBreak, true, true);
  assert(uBreak.swallow && !uBreak.triggerToggleFullscreen);

  KBDLLHOOKSTRUCT kHome{};
  kHome.vkCode = VK_HOME;
  kHome.scanCode = 0x47;
  kHome.flags = LLKHF_EXTENDED;
  auto dHome = si.evaluateKey(WM_KEYDOWN, kHome, true, true);
  assert(dHome.swallow && dHome.triggerOpenHud && !dHome.forwardScan);
  auto uHome = si.evaluateKey(WM_KEYUP, kHome, true, true);
  assert(uHome.swallow && !uHome.triggerOpenHud);

  KBDLLHOOKSTRUCT kWin{};
  kWin.vkCode = VK_LWIN;
  kWin.scanCode = 0x5B;
  kWin.flags = LLKHF_EXTENDED;
  auto dWin = si.evaluateKey(WM_KEYDOWN, kWin, false, false);
  assert(dWin.swallow && dWin.forwardScan && dWin.scanCode == 0x15B && !dWin.isUp);
  auto uWin = si.evaluateKey(WM_KEYUP, kWin, false, false);
  assert(uWin.swallow && uWin.forwardScan && uWin.scanCode == 0x15B && uWin.isUp);
}

void testCtrlAltTemporarySuspendChord() {
  KBDLLHOOKSTRUCT kLCtrl{VK_LCONTROL, 0x1D, 0, 0, 0};
  KBDLLHOOKSTRUCT kLAlt{VK_LMENU, 0x38, 0, 0, 0};
  KBDLLHOOKSTRUCT kShift{VK_LSHIFT, 0x2A, 0, 0, 0};
  KBDLLHOOKSTRUCT kKeyV{'V', 0x2F, 0, 0, 0};
  KBDLLHOOKSTRUCT kEnter{VK_RETURN, 0x1C, 0, 0, 0};
  KBDLLHOOKSTRUCT kWin{VK_LWIN, 0x5B, LLKHF_EXTENDED, 0, 0};
  KBDLLHOOKSTRUCT kTab{VK_TAB, 0x0F, 0, 0, 0};
  KBDLLHOOKSTRUCT kHome{VK_HOME, 0x47, LLKHF_EXTENDED, 0, 0};

  // 1. Clean Ctrl -> Alt -> Alt up -> Ctrl up triggers once on first key release (swallows Ctrl/Alt symmetrically).
  {
    ShortcutInterceptor si;
    auto cDown = si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true);
    assert(cDown.swallow && cDown.forwardScan && !cDown.triggerToggleTempSuspend);
    auto aDown = si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true);
    assert(aDown.swallow && aDown.forwardScan && !aDown.triggerToggleTempSuspend);
    // Repeat while holding Alt stays cleanly armed without premature trigger or duplicate modifier forward.
    auto aRep = si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true);
    assert(aRep.swallow && !aRep.forwardScan && !aRep.triggerToggleTempSuspend);
    auto rAltUp = si.evaluateKey(WM_SYSKEYUP, kLAlt, false, false, false, true, true);
    assert(rAltUp.triggerToggleTempSuspend && rAltUp.swallow && rAltUp.forwardScan && rAltUp.isUp);
    auto rCtrlUp = si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true);
    assert(!rCtrlUp.triggerToggleTempSuspend && rCtrlUp.swallow && rCtrlUp.forwardScan && rCtrlUp.isUp);
  }

  // 2. Reverse order Alt -> Ctrl -> Ctrl up -> Alt up triggers once cleanly.
  {
    ShortcutInterceptor si;
    assert(si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true).swallow);
    assert(si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true).swallow);
    auto rCtrlUp = si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true);
    assert(rCtrlUp.triggerToggleTempSuspend && rCtrlUp.swallow && rCtrlUp.isUp);
    auto rAltUp = si.evaluateKey(WM_SYSKEYUP, kLAlt, false, false, false, true, true);
    assert(!rAltUp.triggerToggleTempSuspend && rAltUp.swallow && rAltUp.isUp);
  }

  // 3. Ctrl+Alt+V (plus Alt auto-repeat after releasing V) must NOT trigger temporary suspend.
  {
    ShortcutInterceptor si;
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true);
    auto vDown = si.evaluateKey(WM_KEYDOWN, kKeyV, false, false, false, true, true);
    assert(vDown.swallow && vDown.forwardScan && vDown.altDown);
    si.evaluateKey(WM_KEYUP, kKeyV, false, false, false, true, true);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true);  // repeat after V
    assert(!si.evaluateKey(WM_SYSKEYUP, kLAlt, false, false, false, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true).triggerToggleTempSuspend);
  }

  // 4. Ctrl+Alt+Enter still toggles fullscreen cleanly even when Ctrl+Alt were swallowed (ctrlDown/altDown from mask).
  {
    ShortcutInterceptor si;
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true);
    auto dEnter = si.evaluateKey(WM_SYSKEYDOWN, kEnter, false, false, false, true, true);
    assert(dEnter.swallow && dEnter.triggerToggleFullscreen && !dEnter.forwardScan);
    auto uEnter = si.evaluateKey(WM_KEYUP, kEnter, false, false, false, true, true);
    assert(uEnter.swallow && !uEnter.triggerToggleFullscreen && !uEnter.forwardScan);
    assert(!si.evaluateKey(WM_SYSKEYUP, kLAlt, false, false, false, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true).triggerToggleTempSuspend);
  }

  // 5. Shift+Ctrl+Alt or Ctrl+Alt+Shift never triggers temporary suspend.
  {
    ShortcutInterceptor si;
    si.evaluateKey(WM_KEYDOWN, kShift, false, false, false, true, true);
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, true, true, true);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, true, true, true);
    assert(!si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, true, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_KEYUP, kLCtrl, false, false, true, true, true).triggerToggleTempSuspend);
    si.evaluateKey(WM_KEYUP, kShift, false, false, false, true, true);
  }

  // 6. Permanent interception disabled (chordToggleEnabled=false) ignores Ctrl+Alt toggle and bypass mode stays unswallowed for plain Ctrl+Alt.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, false, false, false, false).swallow);
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, false, false, false, false).swallow);
    assert(!si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, false, false, false, false).triggerToggleTempSuspend);
  }

  // 7. Temporary suspend in DirectStream (chordToggleEnabled=true, interceptShortcuts=false):
  //    Win, Alt+Tab, and regular keys pass cleanly to OS, while Ctrl+Alt+Home and Ctrl+Alt release still work.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kWin, false, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_KEYUP, kWin, false, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kTab, true, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_KEYUP, kTab, true, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_KEYDOWN, kKeyV, false, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_KEYUP, kKeyV, false, false, false, true, false).swallow);
    auto dHome = si.evaluateKey(WM_SYSKEYDOWN, kHome, true, true, false, true, false);
    assert(dHome.swallow && dHome.triggerOpenHud);
    si.evaluateKey(WM_KEYUP, kHome, true, true, false, true, false);

    // Next fresh Ctrl+Alt release restores interception even while paused (and does not swallow non-swallowed Alt up).
    si.promoteHookToFront();  // no-op safe when unhooked
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, false);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, false);
    auto resumeAltUp = si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, false);
    assert(resumeAltUp.triggerToggleTempSuspend && !resumeAltUp.swallow);
    assert(!si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, false).triggerToggleTempSuspend);

    // Rapid simultaneous Ctrl->Alt where GetAsyncKeyState still reports altDown=false, ctrlDown=false.
    ShortcutInterceptor siRapid;
    assert(!siRapid.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true).triggerToggleTempSuspend);
    assert(!siRapid.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true).triggerToggleTempSuspend);
    assert(siRapid.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true).triggerToggleTempSuspend);
    assert(!siRapid.evaluateKey(WM_SYSKEYUP, kLAlt, false, false, false, true, true).triggerToggleTempSuspend);
  }
}

void testDirectStreamImeAndShiftInterception() {
  KBDLLHOOKSTRUCT kLShift{VK_LSHIFT, 0x2A, 0, 0, 0};
  KBDLLHOOKSTRUCT kRShift{VK_RSHIFT, 0x36, LLKHF_EXTENDED, 0, 0};
  KBDLLHOOKSTRUCT kSpace{VK_SPACE, 0x39, 0, 0, 0};
  KBDLLHOOKSTRUCT kLCtrl{VK_LCONTROL, 0x1D, 0, 0, 0};
  KBDLLHOOKSTRUCT kLAlt{VK_LMENU, 0x38, 0, 0, 0};
  KBDLLHOOKSTRUCT kF1{VK_F1, 0x3B, 0, 0, 0};
  KBDLLHOOKSTRUCT kKeyA{'A', 0x1E, 0, 0, 0};
  KBDLLHOOKSTRUCT kKey1{'1', 0x02, 0, 0, 0};
  KBDLLHOOKSTRUCT kCaps{VK_CAPITAL, 0x3A, 0, 0, 0};

  // 1. Active full-keyboard capture swallows Shift (no repeat flood), letters, Space, F1, and custom combos
  //    such as Ctrl+1 / Ctrl+Shift+A / Alt+A (preventing local RegisterHotKey apps like PixPin from firing).
  {
    ShortcutInterceptor si;
    auto lsDown = si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, true, true, true);
    assert(lsDown.swallow && lsDown.forwardScan && lsDown.scanCode == 0x2A && !lsDown.isUp);
    auto lsRepeat = si.evaluateKey(WM_KEYDOWN, kLShift, false, false, true, true, true, true, true);
    assert(lsRepeat.swallow && !lsRepeat.forwardScan);
    auto lsUp = si.evaluateKey(WM_KEYUP, kLShift, false, false, true, true, true, true, true);
    assert(lsUp.swallow && lsUp.forwardScan && lsUp.scanCode == 0x2A && lsUp.isUp);

    auto rsDown = si.evaluateKey(WM_KEYDOWN, kRShift, false, false, false, true, true, true, true);
    assert(rsDown.swallow && rsDown.forwardScan && rsDown.scanCode == 0x36 && !rsDown.isUp);
    auto rsUp = si.evaluateKey(WM_KEYUP, kRShift, false, false, true, true, true, true, true);
    assert(rsUp.swallow && rsUp.forwardScan && rsUp.scanCode == 0x36 && rsUp.isUp);

    auto spDown = si.evaluateKey(WM_KEYDOWN, kSpace, false, false, false, true, true, true, true);
    assert(spDown.swallow && spDown.forwardScan && spDown.scanCode == 0x39 && !spDown.isUp);
    auto spRep = si.evaluateKey(WM_KEYDOWN, kSpace, false, false, false, true, true, true, true);
    assert(spRep.swallow && spRep.forwardScan && spRep.scanCode == 0x39 && !spRep.isUp);
    auto spUp = si.evaluateKey(WM_KEYUP, kSpace, false, false, false, true, true, true, true);
    assert(spUp.swallow && spUp.forwardScan && spUp.scanCode == 0x39 && spUp.isUp);

    auto f1Down = si.evaluateKey(WM_KEYDOWN, kF1, false, false, false, true, true, true, true);
    assert(f1Down.swallow && f1Down.forwardScan && f1Down.scanCode == 0x3B && !f1Down.isUp);
    auto f1Up = si.evaluateKey(WM_KEYUP, kF1, false, false, false, true, true, true, true);
    assert(f1Up.swallow && f1Up.forwardScan && f1Up.scanCode == 0x3B && f1Up.isUp);

    // Ctrl+1 and Alt+A custom global hotkeys must be swallowed and forwarded cleanly.
    assert(si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true, false, true).swallow);
    auto c1Down = si.evaluateKey(WM_KEYDOWN, kKey1, false, false, false, true, true, false, true);
    assert(c1Down.swallow && c1Down.forwardScan && c1Down.scanCode == 0x02);
    assert(si.evaluateKey(WM_KEYUP, kKey1, false, false, false, true, true, false, true).swallow);
    assert(si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true, false, true).swallow);

    assert(si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true, false, true).swallow);
    auto aADown = si.evaluateKey(WM_SYSKEYDOWN, kKeyA, false, false, false, true, true, false, true);
    assert(aADown.swallow && aADown.forwardScan && aADown.altDown && aADown.scanCode == 0x1E);
    assert(si.evaluateKey(WM_SYSKEYUP, kKeyA, false, false, false, true, true, false, true).swallow);
    assert(si.evaluateKey(WM_SYSKEYUP, kLAlt, false, false, false, true, true, false, true).swallow);

    // CapsLock stays unswallowed in WH_KEYBOARD_LL so local LED + remote toggle stay synchronized.
    assert(!si.evaluateKey(WM_KEYDOWN, kCaps, false, false, false, true, true, true, true).swallow);
    assert(!si.evaluateKey(WM_KEYUP, kCaps, false, false, false, true, true, true, true).swallow);
  }

  // 2. RDP bypass mode (interceptShortcuts=true, interceptAllKeys=false) only swallows system shortcuts,
  //    allowing ordinary letters/Space to pass through without SendInput replay.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kSpace, false, false, false, true, true, false, false).swallow);
    assert(!si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, true, false, false).swallow);
    assert(!si.evaluateKey(WM_KEYDOWN, kKeyA, false, false, false, true, true, false, false).swallow);
    assert(si.evaluateKey(WM_KEYDOWN, kF1, false, false, false, true, true, false, false).swallow == false);
    assert(si.evaluateKey(WM_KEYDOWN, KBDLLHOOKSTRUCT{VK_SNAPSHOT, 0x37, LLKHF_EXTENDED, 0, 0}, false, false, false, true, true, false, false).swallow);
  }

  // 3. Temporarily paused (interceptShortcuts=false) allows all keys (except escape chords).
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, false, true, true).swallow);
    assert(!si.evaluateKey(WM_KEYDOWN, kF1, false, false, false, true, false, true, true).swallow);
    assert(!si.evaluateKey(WM_KEYDOWN, kSpace, false, false, false, true, false, true, true).swallow);
  }

  // 4. Focus loss while holding Ctrl+Shift drains all held keys and leaves Ctrl+Alt escape clean.
  {
    ShortcutInterceptor si;
    assert(si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true, true, true).forwardScan);
    assert(si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, true, true, true).forwardScan);
    auto drained = si.drainHeldKeys();
    assert(drained.size() == 2);
    assert(si.releaseGeneration() == 1);
    {
      // Stale queued DOWN from gen=0 must be dropped even after hook becomes active again;
      // UP stays allowed so Ctrl+Alt temporary suspend never drops its trailing modifier UP.
      UINT uvk = 0;
      LONG usc = 0;
      bool uUp = false;
      bool uAlt = false;
      uint32_t uGen = 99;
      LPARAM lpDown = ShortcutInterceptor::packForwardLParam(false, false, 0);
      ShortcutInterceptor::unpackForwardParams(
          ShortcutInterceptor::packForwardWParam(VK_LCONTROL, 0x1D),
          lpDown, uvk, usc, uUp, uAlt, &uGen);
      assert(uvk == VK_LCONTROL && usc == 0x1D && !uUp && !uAlt && uGen == 0);
      assert(ShortcutInterceptor::shouldDropForwardedKey(false, true, 0, si.releaseGeneration()));
      assert(ShortcutInterceptor::shouldDropForwardedKey(false, false, 1, si.releaseGeneration()));
      assert(!ShortcutInterceptor::shouldDropForwardedKey(false, true, 1, si.releaseGeneration()));
      assert(!ShortcutInterceptor::shouldDropForwardedKey(true, true, 0, si.releaseGeneration()));
      assert(!ShortcutInterceptor::shouldDropForwardedKey(true, false, 0, si.releaseGeneration()));
    }
    {
      // mstscax.dll latches 0x80 in thread GetKeyboardState() on WM_KEYDOWN and never clears it on posted WM_KEYUP.
      // Verify syncModifierKeyStateBytes clears stale 0x80 bits while preserving toggle bit 0x01 and real held keys.
      BYTE kb[256]{};
      kb[VK_LSHIFT] = 0x81;   // latched down + toggle bit
      kb[VK_RSHIFT] = 0x80;   // physically held right shift
      kb[VK_SHIFT] = 0x80;
      kb[VK_LCONTROL] = 0x80; // latched down
      kb[VK_CONTROL] = 0x80;
      kb[VK_CAPITAL] = 0x01;  // CapsLock must stay untouched
      bool asyncDown[8]{false, true, false, false, false, false, false, false};
      bool changed = false;
      uint32_t cleared = ShortcutInterceptor::syncModifierKeyStateBytes(kb, asyncDown, &changed);
      assert(changed);
      assert(cleared == ((1u << 0) | (1u << 2)));  // LShift, LCtrl cleared; RShift kept
      assert(kb[VK_LSHIFT] == 0x01);
      assert(kb[VK_RSHIFT] == 0x80);
      assert(kb[VK_SHIFT] == 0x80);   // RShift still down
      assert(kb[VK_LCONTROL] == 0x00);
      assert(kb[VK_CONTROL] == 0x00);
      assert(kb[VK_CAPITAL] == 0x01);
      // Clearing RShift clears aggregate VK_SHIFT too.
      asyncDown[1] = false;
      cleared = ShortcutInterceptor::syncModifierKeyStateBytes(kb, asyncDown, &changed);
      assert(changed && cleared == (1u << 1));
      assert(kb[VK_RSHIFT] == 0x00 && kb[VK_SHIFT] == 0x00);
      // Idempotent second call.
      cleared = ShortcutInterceptor::syncModifierKeyStateBytes(kb, asyncDown, &changed);
      assert(!changed && cleared == 0);
    }
    assert(!si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, true, true, true).triggerToggleTempSuspend);
    assert(si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, true, true, true).triggerToggleTempSuspend);
  }

  // 5. Android host local-IME mode (interceptShortcuts=true, interceptImeKeys=false, interceptAllKeys=false)
  //    passes typing, Shift, Ctrl+Space, Enter, and Backspace to Windows IME while still intercepting Win and Ctrl+Alt.
  {
    ShortcutInterceptor si;
    KBDLLHOOKSTRUCT kEnter{VK_RETURN, 0x1C, 0, 0, 0};
    KBDLLHOOKSTRUCT kBack{VK_BACK, 0x0E, 0, 0, 0};
    KBDLLHOOKSTRUCT kLWin{VK_LWIN, 0x5B, LLKHF_EXTENDED, 0, 0};
    auto pressTap = [&](const KBDLLHOOKSTRUCT& k, bool ctrlDown) {
      auto d = si.evaluateKey(WM_KEYDOWN, k, false, ctrlDown, false, true, true, false, false);
      auto u = si.evaluateKey(WM_KEYUP, k, false, ctrlDown, false, true, true, false, false);
      assert(!d.swallow && !u.swallow);
    };
    pressTap(kLShift, false);
    pressTap(kSpace, true);
    pressTap(kKeyA, false);
    pressTap(kSpace, false);
    pressTap(kEnter, false);
    pressTap(kBack, false);

    auto winDown = si.evaluateKey(WM_KEYDOWN, kLWin, false, false, false, true, true, false, false);
    assert(winDown.swallow && winDown.forwardScan && winDown.scanCode == 0x15B && !winDown.isUp);
    auto winUp = si.evaluateKey(WM_KEYUP, kLWin, false, false, false, true, true, false, false);
    assert(winUp.swallow && winUp.forwardScan && winUp.scanCode == 0x15B && winUp.isUp);

    assert(!si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true, false, false).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, true, false, false).triggerToggleTempSuspend);
    assert(si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, true, false, false).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true, false, false).triggerToggleTempSuspend);
  }
}

void testFocusEligibilityAndKeyboardGuard() {
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQFocusGuardTestWnd";
  ::RegisterClassExW(&wc);

  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"owner",
      WS_OVERLAPPEDWINDOW, 40, 40, 640, 480,
      nullptr, nullptr, hInst, nullptr);
  HWND child = ::CreateWindowExW(
      0, L"STATIC", L"child",
      WS_CHILD | WS_VISIBLE, 10, 10, 100, 30,
      owner, nullptr, hInst, nullptr);
  HWND other = ::CreateWindowExW(
      0, wc.lpszClassName, L"other",
      WS_OVERLAPPEDWINDOW, 100, 100, 320, 240,
      nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr && child != nullptr && other != nullptr);

  const char* reason = nullptr;
  assert(!ShortcutInterceptor::isGuiThreadFocusEligible(owner, GUI_INMENUMODE, owner, owner, &reason));
  assert(std::strcmp(reason, "menu_or_sizemove") == 0);
  assert(!ShortcutInterceptor::isGuiThreadFocusEligible(owner, GUI_INMOVESIZE, owner, owner, &reason));
  assert(std::strcmp(reason, "menu_or_sizemove") == 0);
  assert(!ShortcutInterceptor::isGuiThreadFocusEligible(owner, 0, other, owner, &reason));
  assert(std::strcmp(reason, "inactive_thread_window") == 0);
  assert(!ShortcutInterceptor::isGuiThreadFocusEligible(owner, 0, owner, nullptr, &reason));
  assert(std::strcmp(reason, "no_focus_hwnd") == 0);
  assert(!ShortcutInterceptor::isGuiThreadFocusEligible(owner, 0, owner, other, &reason));
  assert(std::strcmp(reason, "foreign_focus") == 0);
  assert(ShortcutInterceptor::isGuiThreadFocusEligible(owner, 0, owner, owner, &reason));
  assert(std::strcmp(reason, "ok") == 0);
  assert(ShortcutInterceptor::isGuiThreadFocusEligible(owner, 0, owner, child, &reason));
  assert(std::strcmp(reason, "ok") == 0);

  assert(!ShortcutInterceptor::isWindowFocusEligible(owner, false, false, &reason));
  assert(std::strcmp(reason, "not_connected") == 0);
  assert(!ShortcutInterceptor::isWindowFocusEligible(owner, true, true, &reason));
  assert(std::strcmp(reason, "panel_open") == 0);
  assert(!ShortcutInterceptor::isWindowFocusEligible(nullptr, true, false, &reason));
  assert(std::strcmp(reason, "invalid_hwnd") == 0);
  assert(!ShortcutInterceptor::isWindowFocusEligible(owner, true, false, &reason));
  assert(std::strcmp(reason, "hidden") == 0);

  ::ShowWindow(owner, SW_SHOWNA);
  ::EnableWindow(owner, FALSE);
  assert(!ShortcutInterceptor::isWindowFocusEligible(owner, true, false, &reason));
  assert(std::strcmp(reason, "disabled_modal") == 0);
  ::EnableWindow(owner, TRUE);

  ::ShowWindow(owner, SW_MINIMIZE);
  assert(!ShortcutInterceptor::isWindowFocusEligible(owner, true, false, &reason));
  assert(std::strcmp(reason, "minimized") == 0);
  ::ShowWindow(owner, SW_RESTORE);
  ::ShowWindow(other, SW_SHOWNA);
  if (::GetForegroundWindow() != owner) {
    assert(!ShortcutInterceptor::isWindowFocusEligible(owner, true, false, &reason));
    assert(std::strcmp(reason, "not_foreground") == 0);
  }

  DirectStreamHost host;
  LRESULT lres = 99;
  const UINT blockedMsgs[] = {
      WM_KEYDOWN, WM_SYSKEYDOWN, WM_KEYUP, WM_SYSKEYUP,
      WM_CHAR, WM_IME_CHAR, WM_UNICHAR, WM_SYSCHAR};
  for (UINT msg : blockedMsgs) {
    assert(!host.handleWindowMessage(owner, msg, 'A', 0x001E0001, lres, true));
    if (::GetForegroundWindow() != owner || ::GetFocus() != owner) {
      assert(!host.handleWindowMessage(owner, msg, 'A', 0x001E0001, lres, false));
    }
  }
  assert(!host.handleWindowMessage(owner, WM_CANCELMODE, 0, 0, lres, false));
  host.onFocusChanged(false);

  ::DestroyWindow(other);
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
}

bool isWindowStrictlyAbove(HWND topCandidate, HWND lowerHwnd) {
  for (HWND cur = ::GetWindow(lowerHwnd, GW_HWNDPREV); cur != nullptr; cur = ::GetWindow(cur, GW_HWNDPREV)) {
    if (cur == topCandidate) return true;
  }
  return false;
}

void testFullscreenHudZOrderAboveOwner() {
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.lpfnWndProc = DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerTestOwner";
  ::RegisterClassExW(&wc);

  HWND owner = ::CreateWindowExW(
      0, L"LDQViewerTestOwner", L"test",
      WS_OVERLAPPEDWINDOW, 40, 40, 800, 600,
      nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  HudOverlay hud;
  ViewerConfig cfg{};
  ViewerTelemetry tel{};
  bool created = hud.create(owner, hInst, HudCallbacks{});
  assert(created);
  hud.updateState(cfg, tel, 800, 600, true, false, false, false, {}, true);
  assert(::IsWindowVisible(hud.netHudWindow()));
  assert(::IsWindowVisible(hud.capsuleWindow()));
  hud.updateState(cfg, tel, 800, 600, true, false, false, true, {}, false);
  assert(::IsWindowVisible(hud.netHudWindow()));
  assert(::IsWindowVisible(hud.capsuleWindow()));

  // Enter borderless fullscreen without SWP_NOOWNERZORDER + syncZOrder().
  LONG style = ::GetWindowLongW(owner, GWL_STYLE);
  ::SetWindowLongW(owner, GWL_STYLE, (style & ~WS_OVERLAPPEDWINDOW) | WS_POPUP);
  ::SetWindowPos(owner, HWND_TOP, 0, 0, 1024, 768, SWP_NOACTIVATE | SWP_FRAMECHANGED);
  hud.reposition();
  hud.syncZOrder(true);

  assert(isWindowStrictlyAbove(hud.netHudWindow(), owner));
  assert(isWindowStrictlyAbove(hud.capsuleWindow(), owner));

  // Verify canvas click-to-resume hit detection respects client area and HUD exclusions.
  RECT capRc{};
  assert(::GetWindowRect(hud.capsuleWindow(), &capRc));
  POINT onCapsule{(capRc.left + capRc.right) / 2, (capRc.top + capRc.bottom) / 2};
  assert(!ShortcutInterceptor::isCanvasClickToResume(
      owner, owner, hud.capsuleWindow(), onCapsule, {hud.capsuleWindow(), hud.panelWindow()}));
  POINT ownerPt{500, 380};
  ::ClientToScreen(owner, &ownerPt);
  assert(ShortcutInterceptor::isCanvasClickToResume(
      owner, owner, owner, ownerPt, {hud.capsuleWindow(), hud.panelWindow()}));
  assert(!ShortcutInterceptor::isCanvasClickToResume(
      owner, nullptr, owner, ownerPt, {hud.capsuleWindow(), hud.panelWindow()}));
  POINT outsidePt{ownerPt.x, -50};
  assert(!ShortcutInterceptor::isCanvasClickToResume(
      owner, owner, owner, outsidePt, {hud.capsuleWindow(), hud.panelWindow()}));
  // Clicks over top-left transparent stats overlay pass through and still resume interception.
  POINT underNetHud{24, 24};
  ::ClientToScreen(owner, &underNetHud);
  assert(ShortcutInterceptor::isCanvasClickToResume(
      owner, owner, owner, underNetHud, {hud.capsuleWindow(), hud.panelWindow()}));

  // Android Direct2D IME composition pill visibility & Z-order lifecycle.
  assert(hud.imePillWindow() != nullptr);
  assert(!::IsWindowVisible(hud.imePillWindow()));
  hud.setImeComposition(L"da'da", 5, 20, 420);
  assert(::IsWindowVisible(hud.imePillWindow()));
  assert(isWindowStrictlyAbove(hud.imePillWindow(), owner));
  hud.setImeComposition(L"", 0, 0, 0);
  assert(!::IsWindowVisible(hud.imePillWindow()));

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(L"LDQViewerTestOwner", hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testHudDemotesBelowForeignWindowWhenNotForeground() {
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.lpfnWndProc = DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerDemoteTestOwner";
  ::RegisterClassExW(&wc);

  HWND foreign = ::CreateWindowExW(
      0, L"LDQViewerDemoteTestOwner", L"foreign",
      WS_OVERLAPPEDWINDOW, 20, 20, 800, 600,
      nullptr, nullptr, hInst, nullptr);
  HWND owner = ::CreateWindowExW(
      0, L"LDQViewerDemoteTestOwner", L"owner",
      WS_OVERLAPPEDWINDOW, 40, 40, 800, 600,
      nullptr, nullptr, hInst, nullptr);
  assert(foreign != nullptr && owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);
  ::ShowWindow(foreign, SW_SHOWNA);

  HudOverlay hud;
  ViewerConfig cfg{};
  ViewerTelemetry tel{};
  assert(hud.create(owner, hInst, HudCallbacks{}));
  hud.updateState(cfg, tel, 800, 600, true, false, false, true, {}, false);
  assert(::IsWindowVisible(hud.netHudWindow()));
  assert(::IsWindowVisible(hud.capsuleWindow()));

  // Simulate HUD & capsule previously promoted to HWND_TOPMOST while viewer was foreground,
  // then a foreign non-topmost window raising above owner on focus switch.
  ::SetWindowPos(hud.netHudWindow(), HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
  ::SetWindowPos(hud.capsuleWindow(), HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
  ::SetWindowPos(foreign, HWND_TOP, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
  assert(isWindowStrictlyAbove(foreign, owner));

  // syncZOrder(true) while non-foreground must demote both below foreign yet keep them above owner.
  hud.syncZOrder(true);
  assert((::GetWindowLongW(hud.netHudWindow(), GWL_EXSTYLE) & WS_EX_TOPMOST) == 0);
  assert((::GetWindowLongW(hud.capsuleWindow(), GWL_EXSTYLE) & WS_EX_TOPMOST) == 0);
  assert(isWindowStrictlyAbove(foreign, hud.netHudWindow()));
  assert(isWindowStrictlyAbove(foreign, hud.capsuleWindow()));
  assert(isWindowStrictlyAbove(hud.netHudWindow(), owner));
  assert(isWindowStrictlyAbove(hud.capsuleWindow(), owner));

  // Self-heal check: even with force=false when topmostApplied_ is already false, if overlays end up
  // above foreign, syncZOrder(false) must detect and place them back below foreign and above owner.
  ::SetWindowPos(hud.netHudWindow(), HWND_TOP, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | SWP_NOOWNERZORDER);
  ::SetWindowPos(hud.capsuleWindow(), HWND_TOP, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE | SWP_NOOWNERZORDER);
  assert(isWindowStrictlyAbove(hud.netHudWindow(), foreign));
  hud.syncZOrder(false);
  assert(isWindowStrictlyAbove(foreign, hud.netHudWindow()));
  assert(isWindowStrictlyAbove(foreign, hud.capsuleWindow()));
  assert(isWindowStrictlyAbove(hud.netHudWindow(), owner));
  assert(isWindowStrictlyAbove(hud.capsuleWindow(), owner));

  hud.destroy();
  ::DestroyWindow(owner);
  ::DestroyWindow(foreign);
  ::UnregisterClassW(L"LDQViewerDemoteTestOwner", hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testRemoteCursorNormalizationAndNativeHcursor() {
  // 1. Oversized hk-win 105x103@150% cursor clamps to client DPI cursor metric without losing hotspot.
  auto hk150 = computeNormalizedCursorLayout(105, 103, 5, 3, 150, 144, 48);
  assert(hk150.width == 48 && hk150.height == 47);
  assert(hk150.hotX == 2 && hk150.hotY == 1);

  auto hk100 = computeNormalizedCursorLayout(105, 103, 5, 3, 150, 96, 32);
  assert(hk100.width == 32 && hk100.height == 31);
  assert(hk100.hotX == 2 && hk100.hotY == 1);

  // 2. Same-DPI normal cursor preserves 1:1 size; 100% remote scales to 150% local DPI.
  auto exact48 = computeNormalizedCursorLayout(48, 48, 1, 0, 150, 144, 48);
  assert(exact48.width == 48 && exact48.height == 48 && exact48.hotX == 1 && exact48.hotY == 0);

  auto upscaled = computeNormalizedCursorLayout(32, 32, 4, 2, 100, 144, 48);
  assert(upscaled.width == 48 && upscaled.height == 48 && upscaled.hotX == 6 && upscaled.hotY == 3);

  // 3. Premultiplied scaling must not pull black RGB from alpha=0 background into solid white pixels.
  std::vector<uint8_t> rgba4(4 * 4 * 4, 0);
  for (int y = 0; y < 2; ++y) {
    for (int x = 0; x < 2; ++x) {
      const size_t idx = (static_cast<size_t>(y) * 4 + x) * 4;
      rgba4[idx + 0] = 255;
      rgba4[idx + 1] = 255;
      rgba4[idx + 2] = 255;
      rgba4[idx + 3] = 255;
    }
  }
  std::vector<uint8_t> scaledBgra;
  convertOrScaleRgbaToPremultipliedBgra(rgba4.data(), 4, 4, 2, 2, scaledBgra);
  assert(scaledBgra.size() == 16);
  // Top-left 2x2 downsample covers all solid white (255,255,255,255).
  assert(scaledBgra[0] == 255 && scaledBgra[1] == 255 && scaledBgra[2] == 255 && scaledBgra[3] == 255);
  // Bottom-right remains fully transparent.
  assert(scaledBgra[15] == 0);

  // 4. Native HCURSOR creation, caching, and blank transparent HCURSOR.
  std::vector<uint8_t> bigRgba(105 * 103 * 4, 255);
  UiRemoteCursorCache cache;
  uint64_t k1 = computeCursorRgbaCacheKey(bigRgba, 105, 103, 5, 3);
  HCURSOR hc1 = cache.getOrCreate(k1, bigRgba.data(), 105, 103, 5, 3, 150, 144, 48);
  HCURSOR hc2 = cache.getOrCreate(k1, bigRgba.data(), 105, 103, 5, 3, 150, 144, 48);
  assert(hc1 != nullptr && hc1 == hc2);

  // 4b. Local Windows CursorBaseSize=48 (Ease-of-Access 1.5x at 150% DPI -> 72px) matches local cursor proportions,
  //     and 64x64 transparent-padded DXGI sprites keep their 18x27 visible arrow unshrunk.
  auto eoaLocal = computeNormalizedCursorLayout(48, 48, 1, 0, 150, 144, 48, 18, 27, 48);
  assert(eoaLocal.width == 72 && eoaLocal.height == 72 && eoaLocal.hotX == 2 && eoaLocal.hotY == 0);

  std::vector<uint8_t> padded64(64 * 64 * 4, 0);
  for (int y = 0; y < 27; ++y) {
    for (int x = 0; x < 18; ++x) {
      const size_t idx = (static_cast<size_t>(y) * 64 + x) * 4U;
      padded64[idx + 0] = 255;
      padded64[idx + 1] = 255;
      padded64[idx + 2] = 255;
      padded64[idx + 3] = 255;
    }
  }
  const auto padVis = measureCursorVisibleBounds(padded64.data(), 64, 64);
  assert(padVis.width == 18 && padVis.height == 27);
  auto padLayout = computeNormalizedCursorLayout(64, 64, 1, 0, 150, 144, 48, padVis.width, padVis.height, 32);
  assert(padLayout.width == 64 && padLayout.height == 64);
  HCURSOR hcPad = cache.getOrCreate(
      computeCursorRgbaCacheKey(padded64, 64, 64, 1, 0),
      padded64.data(), 64, 64, 1, 0, 150, 144, 48, 32);
  assert(hcPad != nullptr);
  ICONINFO padIi{};
  BITMAP padBm{};
  assert(::GetIconInfo(hcPad, &padIi) != FALSE);
  if (padIi.hbmColor) {
    ::GetObject(padIi.hbmColor, sizeof(padBm), &padBm);
    ::DeleteObject(padIi.hbmColor);
  }
  if (padIi.hbmMask) ::DeleteObject(padIi.hbmMask);
  assert(padBm.bmWidth == 64 && padBm.bmHeight == 64);

  // 4c. Reference-height normalization guarantees invariant visual cursor size across all DPIs/OSes/pointer settings:
  //     - 100% Win (32px, ref=18) -> 150% Win w/ CursorBaseSize=48 (localRef=42) upscales ~2.33x to 42px visible.
  auto refLowToHigh = computeNormalizedCursorLayout(32, 32, 1, 0, 100, 144, 48, 12, 18, 48, 18, 42);
  assert(refLowToHigh.width == 75 && refLowToHigh.height == 75);
  //     - macOS Retina 2x (56x80, ref=37) -> 150% Win w/ CursorBaseSize=48 (localRef=42) scales to ~64x91.
  auto refMacToWin = computeNormalizedCursorLayout(56, 80, 12, 8, 200, 144, 48, 22, 37, 48, 37, 42);
  assert(refMacToWin.width == 64 && refMacToWin.height == 91);
  //     - Custom oversized 120x120 brush on 150% Win (ref=29) -> 100% Win (localRef=18) stays 74x74 (not squashed to 32).
  auto refBrush = computeNormalizedCursorLayout(120, 120, 60, 60, 150, 96, 32, 110, 110, 32, 29, 18);
  assert(refBrush.width == 74 && refBrush.height == 74 && refBrush.hotX == 37 && refBrush.hotY == 37);

  // Also check 14-byte VideoInfo & 4-byte CursorMetrics wire parsing.
  uint8_t vi14[14] = {0x07, 0x80, 0x04, 0x38, 0x07, 0x80, 0x04, 0x38, 60, 1, 0x00, 0x2A, 0x00, 0x96};
  stream::VideoInfo viParsed{};
  assert(stream::parseVideoInfo(vi14, sizeof(vi14), viParsed));
  assert(viParsed.cursorRefHeightPx == 42 && viParsed.hostScalePercent == 150);
  uint8_t cm4[4] = {0x00, 0x1D, 0x00, 0x64};
  stream::CursorMetricsPacket cmParsed{};
  assert(stream::parseCursorMetrics(cm4, sizeof(cm4), cmParsed));
  assert(cmParsed.cursorRefHeightPx == 29 && cmParsed.hostScalePercent == 100);

  ICONINFO ii{};
  BITMAP bm{};
  assert(::GetIconInfo(hc1, &ii) != FALSE);
  if (ii.hbmColor) {
    ::GetObject(ii.hbmColor, sizeof(bm), &bm);
    ::DeleteObject(ii.hbmColor);
  }
  if (ii.hbmMask) {
    ::DeleteObject(ii.hbmMask);
  }
  assert(bm.bmWidth == 48 && bm.bmHeight == 47);
  assert(ii.xHotspot == 2 && ii.yHotspot == 1);

  // 4d. Captured drags must still handle WM_SETCURSOR across non-client/outside hit tests so fast drags never flash IDC_ARROW.
  assert(DirectStreamHost::shouldHandleSetCursor(HTCLIENT, false, false, true));
  assert(!DirectStreamHost::shouldHandleSetCursor(HTNOWHERE, false, false, true));
  assert(!DirectStreamHost::shouldHandleSetCursor(HTRIGHT, false, false, true));
  assert(DirectStreamHost::shouldHandleSetCursor(HTNOWHERE, true, false, true));
  assert(DirectStreamHost::shouldHandleSetCursor(HTRIGHT, true, false, true));
  assert(!DirectStreamHost::shouldHandleSetCursor(HTCLIENT, true, true, true));

  HCURSOR blank = createTransparentBlankCursor();
  assert(blank != nullptr);
  ::DestroyIcon(blank);
}

void testDynamicWindowResolutionHelpers() {
  int fw = 0, fh = 0;
  stream::resolveWindowFallbackDimensions(false, 2560, 1440, 1712, 1550, fw, fh);
  assert(fw == 1712 && fh == 1550);

  // Narrow or short portrait client windows keep their width down to 360px instead of snapping to 640px or 1920x1080.
  stream::resolveWindowFallbackDimensions(false, 2560, 1440, 500, 900, fw, fh);
  assert(fw == 500 && fh == 900);
  uint32_t rw = 0, rh = 0;
  stream::resolveStreamDimensions(0, 0, fw, fh, rw, rh);
  assert(rw == 500 && rh == 900);
  stream::resolveStreamDimensions(0, 0, 300, 900, rw, rh);
  assert(rw == 360 && rh == 900);

  stream::resolveWindowFallbackDimensions(true, 3840, 2160, 1200, 800, fw, fh);
  assert(fw == 3840 && fh == 2160);
  stream::resolveStreamDimensions(0, 0, fw, fh, rw, rh);
  assert(rw == 3840 && rh == 2160);

  // Zero client rect (e.g. minimized/uninitialized) safely falls back to 1920x1080.
  stream::resolveWindowFallbackDimensions(false, 2560, 1440, 0, 0, fw, fh);
  assert(fw == 1920 && fh == 1080);

  // Dynamic sync triggers when either stream or capture diverges and hasn't already been requested.
  assert(stream::shouldSyncDynamicStreamResize(true, true, 1712, 1550, 1712, 962, 3840, 2160, 0, 0));
  assert(stream::shouldSyncDynamicStreamResize(true, true, 1712, 1550, 1712, 1550, 3840, 2160, 1920, 1080));
  // Duplicate resize finish (e.g. WM_EXITSIZEMOVE after timer) is suppressed.
  assert(!stream::shouldSyncDynamicStreamResize(true, true, 1712, 1550, 1920, 1080, 1920, 1080, 1712, 1550));
  // Fixed resolution or matching capture+stream suppresses sync.
  assert(!stream::shouldSyncDynamicStreamResize(false, true, 1712, 1550, 1920, 1080, 1920, 1080, 0, 0));
  assert(!stream::shouldSyncDynamicStreamResize(true, true, 1712, 1550, 1712, 1550, 1712, 1550, 0, 0));

  // Discrete host aspect-snap checks (e.g. MttVDD on ARM64 falling back to 2560x1440 / 1920x1200).
  assert(!stream::shouldSnapWindowToHostAspect(2228, 1254, 2560, 1440));
  assert(!stream::shouldSnapWindowToHostAspect(1920, 1200, 1920, 1200));
  assert(stream::shouldSnapWindowToHostAspect(2390, 1254, 2560, 1440));
  int snapW = 0, snapH = 0;
  stream::computeSnapClientSizeForHostStream(2390, 1254, 2228, 1254, 2560, 1440, 2800, 1650, snapW, snapH);
  assert(snapW == 2228 && snapH == 1254);
  stream::computeSnapClientSizeForHostStream(2400, 1600, 1920, 1200, 1920, 1200, 2800, 1650, snapW, snapH);
  assert(!stream::shouldSnapWindowToHostAspect(snapW, snapH, 1920, 1200));
  assert(snapW > 2400 && snapH >= 1500 && snapW <= 2800 && snapH <= 1650);

  // MSG_VIDEO_INFO discrete flag round-trip check.
  {
    uint8_t viPayload[14]{};
    stream::writeU16BE(viPayload + 0, 2560);
    stream::writeU16BE(viPayload + 2, 1440);
    stream::writeU16BE(viPayload + 4, 2228);
    stream::writeU16BE(viPayload + 6, 1254);
    viPayload[8] = 60;
    viPayload[9] = stream::VIDEO_INFO_FLAG_HEVC | stream::VIDEO_INFO_FLAG_DISCRETE_RESOLUTION;
    stream::VideoInfo parsedVi{};
    assert(stream::parseVideoInfo(viPayload, sizeof(viPayload), parsedVi));
    assert(parsedVi.isHevc && parsedVi.discreteResolution);
    viPayload[9] = 0;
    assert(stream::parseVideoInfo(viPayload, sizeof(viPayload), parsedVi));
    assert(!parsedVi.isHevc && !parsedVi.discreteResolution);
  }
}

void testHudControlPanelSubLabels() {
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSW wc{};
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerPanelLabelTestOwner";
  ::RegisterClassW(&wc);

  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
      100, 100, 1280, 860, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  ViewerConfig cfg{};
  cfg.host = "127.0.0.1";
  cfg.port = 34890;
  cfg.sessionProtocol = "DIRECT_STREAM";
  cfg.scalePercent = 150;

  bool syncedClip = false;
  int appliedBitrate = -1;
  bool lastBlockHostInput = false;
  bool micEnabledByUser = false;
  int appliedAudioVolume = -1;
  bool appliedAudioVolumePersist = false;
  std::string appliedMicCodec;
  bool appliedShowMicFloating = false;
  float mockMicLevel = 0.0f;
  bool muteUnfocusedCalled = false;
  bool lastMuteWhenUnfocused = false;
  bool redirectClipboardCalled = false;
  bool lastRedirectClipboard = true;
  bool interceptToggleCalled = false;
  bool lastInterceptEnabled = true;
  bool resumeTempCalled = false;
  std::vector<uint8_t> specialActions;
  std::string switchedRouteKind;
  std::string switchedRouteAddr;
  HudOverlay* hudPtr = nullptr;
  std::string appliedAndroidMode;
  HudCallbacks cb{};
  cb.onApplyAndroidResolution = [&](const std::string& mode) { appliedAndroidMode = mode; };
  cb.onSendSpecialAction = [&](uint8_t action) { specialActions.push_back(action); };
  cb.onSyncClipboard = [&]() { syncedClip = true; };
  cb.onToggleIntercept = [&](bool enabled) {
    interceptToggleCalled = true;
    lastInterceptEnabled = enabled;
  };
  cb.onResumeTempIntercept = [&]() { resumeTempCalled = true; };
  cb.onApplyStreamSettings = [&](int, int br, bool, bool, bool, bool, bool, bool blockInput) {
    appliedBitrate = br;
    lastBlockHostInput = blockInput;
  };
  cb.onToggleMicrophone = [&](bool enabled) { micEnabledByUser = enabled; };
  cb.onSetAudioVolume = [&](int percent, bool persist) {
    appliedAudioVolume = percent;
    appliedAudioVolumePersist = persist;
  };
  cb.onSetMicrophoneCodec = [&](const std::string& codec) { appliedMicCodec = codec; };
  cb.onToggleShowMicFloating = [&](bool enabled) { appliedShowMicFloating = enabled; };
  cb.onQueryMicLevel = [&]() { return mockMicLevel; };
  cb.onToggleMuteWhenUnfocused = [&](bool enabled) {
    muteUnfocusedCalled = true;
    lastMuteWhenUnfocused = enabled;
  };
  cb.onToggleRedirectClipboard = [&](bool enabled) {
    redirectClipboardCalled = true;
    lastRedirectClipboard = enabled;
  };
  cb.onSwitchRoute = [&](const std::string& kind, const std::string& addr) {
    switchedRouteKind = kind;
    switchedRouteAddr = addr;
    if (hudPtr) {
      ViewerTelemetry tRelayDisabled{};
      tRelayDisabled.connected = true;
      tRelayDisabled.activeRoute = "p2p-v4";
      tRelayDisabled.activeAddr = "198.51.100.2:50000";
      tRelayDisabled.relayDisabled = true;
      tRelayDisabled.routes = {
          {"p2p-v4", "P2P v4", "198.51.100.2:50000", true, 17.0, 14.5, true, false},
          {"relay-v4", "Relay v4", "203.0.113.10:34880", false, -1.0, 0.0, false, true, "LDQ免费P2P节点-1"},
      };
      hudPtr->updateState(
          cfg, tRelayDisabled, 1920, 1080, true, false, false, false,
          "当前节点仅提供P2P打洞直连远控，暂不提供中继服务", false);
    }
  };

  HudOverlay hud;
  hudPtr = &hud;
  assert(hud.create(owner, hInst, std::move(cb)));
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  hud.openControlPanel();
  assert(hud.isPanelOpen());
  assert(hud.isPanelAnimatingForTest());
  hud.closePanelAnimated();
  assert(!hud.isPanelOpen());
  assert(hud.isPanelAnimatingForTest());
  assert(::IsWindowVisible(hud.capsuleWindow()));
  hud.closePanel();
  assert(!hud.isPanelAnimatingForTest());
  hud.openControlPanel();

  // Panel follows capsule vertical position so dragging capsule to bottom opens panel near bottom.
  hud.setCapsuleFractionForTest(0.0f);
  RECT panTopRc{};
  assert(::GetWindowRect(hud.panelWindow(), &panTopRc));
  hud.setCapsuleFractionForTest(1.0f);
  RECT panBotRc{};
  assert(::GetWindowRect(hud.panelWindow(), &panBotRc));
  assert(panBotRc.top > panTopRc.top);
  hud.setCapsuleFractionForTest(0.5f);


  // Page 0 (Home): hero quick tiles + Win/CAD/Clipboard chips + clean nav rows (keyboard intercept moved into 键鼠与触控).
  assert(std::wstring(L"声音开启") == std::wstring(L"\u58F0\u97F3\u5F00\u542F"));
  assert(std::wstring(L"退出远控") == std::wstring(L"\u9000\u51FA\u8FDC\u63A7"));
  assert(hud.activePage() == 0);
  assert(hud.hasPanelHitLabel(L"退出远控"));
  assert(hud.hasPanelHitLabel(L"全屏模式"));
  assert(hud.hasPanelHitLabel(L"声音开启"));
  assert(!hud.hasPanelHitLabel(L"刷新画面"));
  assert(hud.hasPanelHitLabel(L"悬浮小窗"));
  assert(hud.hasPanelHitLabel(L"旋转屏幕"));
  assert(!hud.hasPanelHitLabel(L"全键盘按键拦截"));
  assert(hud.hasPanelHitLabel(L"Win 键"));
  assert(hud.hasPanelHitLabel(L"Ctrl+Alt+Del"));
  assert(hud.hasPanelHitLabel(L"同步剪贴板"));
  assert(hud.hasPanelHitLabel(L"显示与画质"));
  assert(hud.hasPanelHitLabel(L"键鼠与触控"));
  assert(hud.hasPanelHitLabel(L"安全与隐私"));
  assert(hud.hasPanelHitLabel(L"网络与线路"));
  assert(hud.hasPanelHitLabel(L"声音设置"));
  assert(hud.hasPanelHitLabel(L"更多设置"));
  assert(hud.panelHitIndexForTest(L"声音设置") < hud.panelHitIndexForTest(L"更多设置"));
  assert(!hud.hasPanelHitLabel(L"保持被控端解锁"));
  assert(!hud.hasPanelHitLabel(L"降低被控端亮度"));

  // Drill into Page 5 (Input & Touch): houses Full Keyboard Key Interception & resume action.
  assert(hud.clickPanelItemForTest(L"键鼠与触控"));
  assert(hud.activePage() == 5);
  assert(hud.hasPanelText(L"键鼠与触控"));
  assert(hud.hasPanelHitLabel(L"全键盘按键拦截"));
  assert(hud.clickPanelItemForTest(L"全键盘按键拦截"));
  assert(interceptToggleCalled && !lastInterceptEnabled);
  assert(hud.clickPanelItemForTest(L"全键盘按键拦截"));
  assert(lastInterceptEnabled);
  cfg.interceptSystemKeys = true;
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, true);
  assert(hud.hasPanelHitLabel(L"恢复全键盘拦截"));
  assert(hud.clickPanelItemForTest(L"恢复全键盘拦截"));
  assert(resumeTempCalled);
  hud.openControlPanel();

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  assert(hud.activePage() == 0);

  // Drill into Page 1 (Display & Quality): resolution & scale pickers collapsed by default.
  assert(hud.clickPanelItemForTest(L"显示与画质"));
  assert(hud.activePage() == 1);
  assert(hud.hasPanelText(L"显示与画质"));
  assert(hud.hasPanelHitLabel(L"分辨率"));
  assert(hud.hasPanelHitLabel(L"显示缩放"));
  assert(!hud.hasPanelHitLabel(L"4K 3840×2160"));
  assert(hud.hasPanelText(L"帧率与码率"));
  assert(hud.hasPanelText(L"目标码率"));
  assert(hud.hasPanelHitLabel(L"2M"));
  assert(hud.hasPanelHitLabel(L"5M"));
  assert(hud.hasPanelHitLabel(L"200M"));
  assert(!hud.hasPanelHitLabel(L"8M"));
  assert(!hud.hasPanelHitLabel(L"25M"));
  assert(hud.hasPanelHitLabel(L"目标码率滑块"));
  assert(hud.hasPanelText(L"串流编码设置"));
  assert(hud.hasPanelText(L"编码格式"));
  assert(hud.hasPanelHitLabel(L"虚拟屏模式"));

  // Bitrate chip + slow-then-fast slider clicks update target bitrate cleanly (1..200 Mbps).
  assert(hud.clickPanelItemForTest(L"5M"));
  assert(appliedBitrate == 5);
  assert(hud.clickPanelItemForTest(L"目标码率滑块"));
  assert(appliedBitrate >= 48 && appliedBitrate <= 55);
  assert(hud.clickPanelItemAtFractionForTest(L"目标码率滑块", 0.0f));
  assert(appliedBitrate == 1);
  assert(hud.clickPanelItemAtFractionForTest(L"目标码率滑块", 1.0f));
  assert(appliedBitrate == 200);
  for (int m = 1; m <= 200; ++m) {
    assert(hud_fmt::sliderFracToBitrateMbps(hud_fmt::bitrateMbpsToSliderFrac(m)) == m);
  }

  // Expand resolution picker, select 1080p, verify picker auto-collapses.
  assert(hud.clickPanelItemForTest(L"分辨率"));
  assert(hud.hasPanelHitLabel(L"4K 3840×2160"));
  assert(hud.clickPanelItemForTest(L"1080p"));
  assert(!hud.hasPanelHitLabel(L"4K 3840×2160"));

  // Expand scale picker and inspect 150%.
  assert(hud.clickPanelItemForTest(L"显示缩放"));
  assert(hud.hasPanelHitLabel(L"150%"));

  // Back to Home -> switch to RDP and verify Home tile + hidden stream-only segmented controls.
  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.activePage() == 0);

  cfg.sessionProtocol = "RDP";
  cfg.scalePercent = 0;
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  assert(hud.hasPanelHitLabel(L"重新连接"));
  assert(!hud.hasPanelHitLabel(L"刷新画面"));
  assert(hud.hasPanelHitLabel(L"悬浮小窗"));
  assert(hud.hasPanelHitLabel(L"旋转屏幕"));
  hud.setActiveTab(1);
  assert(hud.hasPanelHitLabel(L"分辨率"));
  assert(hud.hasPanelHitLabel(L"显示缩放"));
  assert(!hud.hasPanelText(L"帧率与码率"));

  // Page 2 (Security & Privacy) in RDP mode shows stream-only notice cleanly.
  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.clickPanelItemForTest(L"安全与隐私"));
  assert(hud.activePage() == 2);
  assert(hud.hasPanelText(L"当前为传统 RDP 模式，隐私屏与自动锁屏仅串流模式可用"));

  // DirectStream Page 2 contains only Privacy Screen + Auto Lock (no HUD/Audio/mTLS).
  cfg.sessionProtocol = "DIRECT_STREAM";
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  assert(hud.hasPanelText(L"隐私与锁屏"));
  assert(hud.hasPanelHitLabel(L"隐私屏模式"));
  assert(hud.hasPanelHitLabel(L"断开连接后自动锁屏"));
  assert(!hud.hasPanelHitLabel(L"常驻左上角状态监控"));
  assert(!hud.hasPanelHitLabel(L"左上角状态监控"));
  assert(!hud.hasPanelHitLabel(L"音频重定向"));

  // macOS host HUD replaces Windows-specific Win/CAD buttons and wording.
  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.activePage() == 0);
  cfg.hostOs = "darwin";
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  assert(hud.hasPanelHitLabel(L"Cmd 键"));
  assert(hud.hasPanelHitLabel(L"Cmd+Tab"));
  assert(hud.hasPanelHitLabel(L"聚焦搜索"));
  assert(hud.hasPanelHitLabel(L"同步剪贴板"));
  assert(!hud.hasPanelHitLabel(L"Win 键"));
  assert(!hud.hasPanelHitLabel(L"Ctrl+Alt+Del"));

  // Android host HUD exposes Android navigation chips and hides PC-only items.
  cfg.hostOs = "android";
  assert(cfg.isAndroidHost() && cfg.isStreamOnlyHost());
  hud.updateState(cfg, ViewerTelemetry{}, 1080, 2400, true, false, false, false, {}, false);
  assert(hud.hasPanelHitLabel(L"返回"));
  assert(hud.hasPanelHitLabel(L"主页"));
  assert(hud.hasPanelHitLabel(L"多任务"));
  assert(hud.hasPanelHitLabel(L"锁屏"));
  assert(hud.hasPanelHitLabel(L"同步剪贴板"));
  assert(!hud.hasPanelHitLabel(L"Win 键"));
  assert(!hud.hasPanelHitLabel(L"Ctrl+Alt+Del"));

  cfg.hostOs = "";
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  assert(hud.clickPanelItemForTest(L"安全与隐私"));
  assert(hud.activePage() == 2);

  // Page 3 (Network & Routes) and Page 4 (More Settings).
  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.clickPanelItemForTest(L"网络与线路"));
  assert(hud.activePage() == 3);
  assert(hud.hasPanelText(L"网络延迟"));
  assert(hud.hasPanelText(L"抖动丢包"));
  assert(!hud.hasPanelText(L"网络稳定性监测"));
  assert(hud.hasPanelText(L"重传 0"));
  hud.updateStreamStats(60.0, 12.5, "HEVC", 42);
  assert(hud.hasPanelText(L"重传 42"));
  hud.updateStreamStats(60.0, 11.0, "HEVC", -1);
  assert(hud.hasPanelText(L"重传 42"));
  hud.updateStreamStats(0.0, 0.0, "HEVC", 0);
  assert(hud.hasPanelText(L"重传 0"));

  // Page 3 quick relay switch on a P2P-only node keeps the panel open on Page 3
  // and renders the warning notice banner directly inside the current page.
  ViewerTelemetry tP2pOnly{};
  tP2pOnly.connected = true;
  tP2pOnly.activeRoute = "p2p-v4";
  tP2pOnly.activeAddr = "198.51.100.2:50000";
  tP2pOnly.relayDisabled = true;
  tP2pOnly.routes = {
      {"p2p-v4", "P2P v4", "198.51.100.2:50000", true, 17.0, 14.5, true, false},
      {"relay-v4", "Relay v4", "203.0.113.10:34880", false, -1.0, 0.0, false, true, "LDQ免费P2P节点-1"},
  };
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, {}, false);
  assert(!hud.hasPanelText(L"无中继服务"));
  assert(!hud.hasPanelHitLabel(L"Relay v4 · LDQ免费P2P节点-1"));
  assert(hud.hasPanelHitLabel(L"切至中继"));
  assert(hud.panelHeaderBottomForTest() == hud.panelTitleDividerYForTest());
  assert(hud.clickPanelItemForTest(L"切至中继"));
  assert(switchedRouteKind == "relay-v4");
  assert(hud.isPanelOpen());
  assert(hud.activePage() == 3);
  assert(hud.hasVisibleSubpageNoticeForTest(L"当前节点仅提供P2P打洞直连远控，暂不提供中继服务"));
  assert(hud.panelHeaderBottomForTest() > hud.panelTitleDividerYForTest());

  // Transient route_switch_failed notice also renders inside Page 3 and clears cleanly.
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, "切换线路失败", false);
  assert(hud.hasVisibleSubpageNoticeForTest(L"切换线路失败"));
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, {}, false);
  assert(!hud.hasVisibleSubpageNoticeForTest(L"切换线路失败"));
  assert(hud.panelHeaderBottomForTest() == hud.panelTitleDividerYForTest());

  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.clickPanelItemForTest(L"P2P 设置"));
  assert(hud.activePage() == 6);
  assert(hud.hasPanelText(L"P2P 设置"));
  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.clickPanelItemForTest(L"声音设置"));
  assert(hud.activePage() == 7);
  assert(!hud.hasPanelText(L"P2P 设置"));
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, "已启动视频串流远控", false);
  assert(!hud.hasVisibleSubpageNoticeForTest(L"已启动视频串流远控"));
  assert(hud.panelHeaderBottomForTest() == hud.panelTitleDividerYForTest());
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, {}, false);
  assert(hud.hasPanelText(L"声音设置"));
  assert(hud.hasPanelHitLabel(L"音频重定向"));
  assert(hud.hasPanelHitLabel(L"播放音量滑块"));
  assert(hud.isPanelItemEnabledForTest(L"播放音量滑块"));
  assert(hud.clickPanelItemAtFractionForTest(L"播放音量滑块", 0.5f));
  assert(appliedAudioVolume >= 45 && appliedAudioVolume <= 55 && appliedAudioVolumePersist);
  assert(hud.hasPanelHitLabel(L"麦克风重定向"));
  assert(hud.hasPanelHitLabel(L"显示麦克风悬浮按钮"));
  assert(!hud.isPanelItemSelectedForTest(L"显示麦克风悬浮按钮"));
  assert(hud.clickPanelItemForTest(L"显示麦克风悬浮按钮"));
  assert(appliedShowMicFloating && hud.isPanelItemSelectedForTest(L"显示麦克风悬浮按钮"));
  cfg.showMicFloatingButton = true;
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, {});
  // While control panel is open, mic floating orb stays hidden; closing reveals it below control orb.
  assert(!hud.isMicFloatingButtonVisible());
  hud.closePanel();
  assert(hud.isMicFloatingButtonVisible());
  assert(::IsWindowVisible(hud.micFloatingWindow()) == TRUE);
  {
    RECT capRc{}, micRc{};
    assert(::GetWindowRect(hud.capsuleWindow(), &capRc));
    assert(::GetWindowRect(hud.micFloatingWindow(), &micRc));
    assert(micRc.top > capRc.bottom);
    assert(micRc.right == capRc.right);
  }
  // Clicking the floating mic orb toggles microphone on, and control orb stays compact while streaming.
  assert(hud.clickMicFloatingForTest() && micEnabledByUser);
  hud.updateMicrophone(MicState::Streaming);
  assert(hud.isCompactControlIconMode());
  assert(hud.capsuleDisplayText() == L"控制");
  mockMicLevel = 0.8f;
  hud.tickMicLevelAnimationForTest();
  assert(hud.micSmoothedLevelForTest() > 0.4f);
  mockMicLevel = 0.0f;
  for (int i = 0; i < 30; ++i) hud.tickMicLevelAnimationForTest();
  assert(hud.micSmoothedLevelForTest() == 0.0f);
  assert(hud.clickMicFloatingForTest() && !micEnabledByUser);
  hud.updateMicrophone(MicState::Off);
  // Hidden in viewOnly mode.
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, {}, false, false, false, 0, false, false, "", false, true);
  assert(!hud.isMicFloatingButtonVisible());
  // Re-open panel -> 声音设置, turn off showMicFloatingButton so existing capsule-expansion assertion runs unchanged.
  cfg.showMicFloatingButton = false;
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, {});
  assert(!hud.isMicFloatingButtonVisible());
  hud.openControlPanel();
  assert(hud.clickPanelItemForTest(L"声音设置"));
  assert(!hud.isPanelItemSelectedForTest(L"显示麦克风悬浮按钮"));
  assert(hud.hasPanelHitLabel(L"PCM"));
  assert(hud.hasPanelHitLabel(L"Opus"));
  assert(hud.isPanelItemSelectedForTest(L"PCM"));
  assert(hud.clickPanelItemForTest(L"Opus"));
  assert(appliedMicCodec == "opus" && hud.isPanelItemSelectedForTest(L"Opus"));
  assert(hud.clickPanelItemForTest(L"PCM"));
  assert(appliedMicCodec == "pcm" && hud.isPanelItemSelectedForTest(L"PCM"));
  assert(!hud.isPanelItemSelectedForTest(L"麦克风重定向"));
  assert(hud.clickPanelItemForTest(L"麦克风重定向") && micEnabledByUser);
  hud.updateMicrophone(MicState::Streaming);
  assert(hud.isPanelItemSelectedForTest(L"麦克风重定向"));
  assert(hud.capsuleDisplayText().find(L"麦克风") != std::wstring::npos);
  assert(hud.clickPanelItemForTest(L"麦克风重定向") && !micEnabledByUser);
  hud.updateMicrophone(MicState::NoCable);
  assert(hud.panelHitSubLabelForTest(L"麦克风重定向").find(L"VB-CABLE") != std::wstring::npos);
  hud.updateMicrophone(MicState::Off);
  // Linux host supports stream microphone redirection with native PipeWire/PulseAudio hints.
  auto linuxCfg = cfg;
  linuxCfg.hostOs = "linux";
  hud.updateState(linuxCfg, tP2pOnly, 1920, 1080, true, false, false, false, {});
  assert(hud.hasPanelHitLabel(L"麦克风重定向"));
  assert(hud.hasPanelHitLabel(L"显示麦克风悬浮按钮"));
  assert(hud.hasPanelHitLabel(L"Opus"));
  hud.updateMicrophone(MicState::Streaming);
  assert(hud.panelHitSubLabelForTest(L"麦克风重定向").find(L"LDQ Remote Microphone") != std::wstring::npos);
  hud.updateMicrophone(MicState::NoCable);
  assert(hud.panelHitSubLabelForTest(L"麦克风重定向").find(L"PipeWire") != std::wstring::npos);
  hud.updateMicrophone(MicState::Off);
  // macOS host also supports stream microphone redirection with built-in HAL driver hints.
  auto macMicCfg = cfg;
  macMicCfg.hostOs = "darwin";
  hud.updateState(macMicCfg, tP2pOnly, 1920, 1080, true, false, false, false, {});
  assert(hud.hasPanelHitLabel(L"麦克风重定向"));
  assert(hud.hasPanelHitLabel(L"显示麦克风悬浮按钮"));
  assert(hud.hasPanelHitLabel(L"Opus"));
  hud.updateMicrophone(MicState::Streaming);
  assert(hud.panelHitSubLabelForTest(L"麦克风重定向").find(L"LDQ Remote Microphone") != std::wstring::npos);
  hud.updateMicrophone(MicState::NoCable);
  assert(hud.panelHitSubLabelForTest(L"麦克风重定向").find(L"虚拟麦克风驱动") != std::wstring::npos);
  hud.updateMicrophone(MicState::Off);
  auto other = cfg;
  for (const char* os : {"android"}) {
    other.hostOs = os;
    hud.updateState(other, tP2pOnly, 1920, 1080, true, false, false, false, {});
    assert(!hud.hasPanelHitLabel(L"麦克风重定向"));
    assert(!hud.hasPanelHitLabel(L"Opus"));
  }
  other.hostOs = "windows";
  other.sessionProtocol = "RDP";
  other.redirectMicrophone = true;
  hud.updateState(other, tP2pOnly, 1920, 1080, true, false, false, false, {});
  assert(hud.isPanelItemSelectedForTest(L"麦克风重定向"));
  assert(!hud.isPanelItemEnabledForTest(L"麦克风重定向"));
  assert(!hud.hasPanelHitLabel(L"Opus"));
  hud.updateState(cfg, tP2pOnly, 1920, 1080, true, false, false, false, {});
  assert(hud.hasPanelHitLabel(L"失焦时静音"));
  assert(hud.clickPanelItemForTest(L"失焦时静音"));
  assert(muteUnfocusedCalled && lastMuteWhenUnfocused);
  assert(hud.clickPanelItemForTest(L"失焦时静音"));
  assert(!lastMuteWhenUnfocused);

  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.clickPanelItemForTest(L"更多设置"));
  assert(hud.activePage() == 4);
  assert(hud.hasPanelText(L"更多设置"));
  assert(hud.hasPanelHitLabel(L"左上角状态监控"));
  assert(hud.hasPanelHitLabel(L"剪贴板同步"));
  assert(hud.hasPanelHitLabel(L"阻止被控端输入"));
  assert(!hud.hasPanelHitLabel(L"音频重定向"));
  assert(!hud.hasPanelHitLabel(L"麦克风重定向"));
  assert(hud.clickPanelItemForTest(L"剪贴板同步"));
  assert(redirectClipboardCalled && !lastRedirectClipboard);
  assert(hud.clickPanelItemForTest(L"剪贴板同步"));
  assert(lastRedirectClipboard);
  assert(hud.clickPanelItemForTest(L"阻止被控端输入"));
  assert(lastBlockHostInput);
  assert(hud.clickPanelItemForTest(L"阻止被控端输入"));
  assert(!lastBlockHostInput);
  assert(::IsWindowVisible(hud.netHudWindow()));
  assert(hud.clickPanelItemForTest(L"左上角状态监控"));
  assert(!::IsWindowVisible(hud.netHudWindow()));
  assert(hud.clickPanelItemForTest(L"左上角状态监控"));
  assert(::IsWindowVisible(hud.netHudWindow()));

  // Home clipboard quick action triggers callback cleanly.
  assert(hud.clickPanelItemForTest(L"‹ 返回"));
  assert(hud.clickPanelItemForTest(L"同步剪贴板"));
  assert(syncedClip);

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false,
                  "正在适配分辨率 1680×1480，画面将短暂刷新...", false, true);
  assert(hud.capsuleDisplayText() == L"正在适配分辨率...");
  assert(hud.isCompactControlIconMode());
  assert(hud.isControlOrbWarningState());
  RECT adaptCapRc{};
  assert(::GetWindowRect(hud.capsuleWindow(), &adaptCapRc));
  assert((adaptCapRc.right - adaptCapRc.left) > 0);
  assert((adaptCapRc.right - adaptCapRc.left) == (adaptCapRc.bottom - adaptCapRc.top));
  for (const auto& ln : hud.netHudLines()) {
    assert(ln.text.find(L"1680×1480") == std::wstring::npos);
    assert(ln.text.find(L"热键拦截已暂停") == std::wstring::npos);
  }
  hud.updateState(cfg, ViewerTelemetry{}, 1680, 1480, true, false, false, false, {}, false, false);
  assert(hud.capsuleDisplayText() == L"控制");
  assert(hud.isCompactControlIconMode());
  assert(!hud.isControlOrbWarningState());
  RECT iconCapRc{};
  assert(::GetWindowRect(hud.capsuleWindow(), &iconCapRc));
  assert((iconCapRc.right - iconCapRc.left) > 0);
  assert((iconCapRc.right - iconCapRc.left) == (iconCapRc.bottom - iconCapRc.top));

  // Microphone errors surface via dedicated bottom pill toast (not HUD line) even when HUD is off.
  hud.closePanel();
  hud.updateMicrophone(MicState::Streaming);
  hud.updateMicrophone(MicState::NoCable);
  assert(hud.isToastVisibleForTest());
  assert(hud.toastTextForTest().find(L"VB-CABLE") != std::wstring::npos);
  for (const auto& ln : hud.netHudLines()) {
    assert(ln.text.find(L"VB-CABLE") == std::wstring::npos);
  }
  hud.clearToast();
  hud.updateMicrophone(MicState::Off);

  // Android-host-only "保持被控端解锁" & "降低被控端亮度" Home toggles: hidden on macOS, toggled & disconnect-reset on Android.
  ViewerConfig macCfg = cfg;
  macCfg.hostOs = "darwin";
  hud.updateState(macCfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  hud.openControlPanel();
  assert(hud.isPanelOpen());
  assert(hud.activePage() == 0);
  assert(!hud.hasPanelHitLabel(L"保持被控端解锁"));
  assert(!hud.hasPanelHitLabel(L"降低被控端亮度"));

  ViewerConfig androidCfg = cfg;
  androidCfg.hostOs = "android";
  ViewerTelemetry tAndroidConn{};
  tAndroidConn.connected = true;
  hud.closePanel();
  hud.updateState(androidCfg, tAndroidConn, 1080, 2400, true, false, false, false, {}, false);
  hud.openControlPanel();
  assert(hud.isPanelOpen());
  assert(hud.activePage() == 0);
  assert(hud.hasPanelHitLabel(L"保持被控端解锁"));
  assert(hud.hasPanelHitLabel(L"降低被控端亮度"));

  specialActions.clear();
  assert(hud.clickPanelItemForTest(L"保持被控端解锁"));
  assert(specialActions.size() == 1 && specialActions.back() == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON);
  assert(hud.isPanelOpen());
  assert(hud.clickPanelItemForTest(L"降低被控端亮度"));
  assert(specialActions.size() == 2 && specialActions.back() == stream::SPECIAL_ANDROID_DIM_SCREEN_ON);
  assert(hud.isPanelOpen());
  assert(hud.clickPanelItemForTest(L"保持被控端解锁"));
  assert(specialActions.size() == 3 && specialActions.back() == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF);
  assert(hud.clickPanelItemForTest(L"降低被控端亮度"));
  assert(specialActions.size() == 4 && specialActions.back() == stream::SPECIAL_ANDROID_DIM_SCREEN_OFF);

  // Re-enable both, persist them in config across disconnect -> reconnect, and verify toggling off works.
  assert(hud.clickPanelItemForTest(L"保持被控端解锁"));
  assert(specialActions.size() == 5 && specialActions.back() == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_ON);
  assert(hud.clickPanelItemForTest(L"降低被控端亮度"));
  assert(specialActions.size() == 6 && specialActions.back() == stream::SPECIAL_ANDROID_DIM_SCREEN_ON);

  androidCfg.androidKeepUnlocked = true;
  androidCfg.androidDimScreen = true;
  tAndroidConn.connected = false;
  hud.updateState(androidCfg, tAndroidConn, 1080, 2400, false, false, false, false, {}, false);
  tAndroidConn.connected = true;
  hud.updateState(androidCfg, tAndroidConn, 1080, 2400, true, false, false, false, {}, false);
  assert(hud.isPanelOpen());
  assert(hud.clickPanelItemForTest(L"保持被控端解锁"));
  assert(specialActions.size() == 7 && specialActions.back() == stream::SPECIAL_ANDROID_KEEP_UNLOCKED_OFF);
  assert(hud.clickPanelItemForTest(L"降低被控端亮度"));
  assert(specialActions.size() == 8 && specialActions.back() == stream::SPECIAL_ANDROID_DIM_SCREEN_OFF);

  // Verify Page 1 on Android displays the proportional 5-tier resolution picker and hot-switches cleanly.
  androidCfg.hostScreenWidth = 1440;
  androidCfg.hostScreenHeight = 3088;
  androidCfg.androidResolutionMode = "auto";
  hud.updateState(androidCfg, tAndroidConn, 896, 1920, true, false, false, false, {}, false);
  assert(hud.clickPanelItemForTest(L"显示与画质"));
  assert(hud.activePage() == 1);
  assert(hud.hasPanelHitLabel(L"分辨率"));
  assert(hud.clickPanelItemForTest(L"分辨率"));
  assert(hud.hasPanelHitLabel(L"自动"));
  assert(hud.hasPanelHitLabel(L"596×1280"));
  assert(hud.hasPanelHitLabel(L"896×1920"));
  assert(hud.hasPanelHitLabel(L"1194×2560"));
  assert(hud.hasPanelHitLabel(L"1440×3088 原生"));
  assert(hud.clickPanelItemForTest(L"1194×2560"));
  assert(appliedAndroidMode == "2560");

  // Narrow portrait Android window: panel opens outside the right edge at standard 380dp width (not shrunk, not widened),
  // and top hero tiles overflow horizontally so they can be scrolled left/right without truncating text.
  hud.closePanel();
  HMONITOR hMonNarrow = ::MonitorFromWindow(owner, MONITOR_DEFAULTTONEAREST);
  MONITORINFO miNarrow{sizeof(miNarrow)};
  RECT workRcNarrow{0, 0, 1920, 1080};
  if (::GetMonitorInfoW(hMonNarrow, &miNarrow)) {
    workRcNarrow = miNarrow.rcWork;
  }
  const int narrowWinX = static_cast<int>(workRcNarrow.left) + 20;
  const int narrowWinY = static_cast<int>(workRcNarrow.top) + 40;
  ::SetWindowPos(owner, nullptr, narrowWinX, narrowWinY, 340, 800, SWP_NOZORDER | SWP_NOACTIVATE);
  hud.updateState(androidCfg, tAndroidConn, 470, 1008, true, false, false, false, {}, false);
  hud.openControlPanel();
  assert(hud.isPanelOpen());
  assert(hud.activePage() == 0);
  RECT narrowOwnerRc{};
  RECT narrowPanelRc{};
  assert(::GetWindowRect(owner, &narrowOwnerRc));
  assert(::GetWindowRect(hud.panelWindow(), &narrowPanelRc));
  const int animPad = hud.panelAnimPadPxForTest();
  const int narrowPanelLeft = narrowPanelRc.left + animPad;
  const int narrowPanelRight = narrowPanelRc.right - animPad;
  const int narrowPanelW = narrowPanelRight - narrowPanelLeft;
  const int narrowOwnerW = narrowOwnerRc.right - narrowOwnerRc.left;
  assert(narrowPanelW > narrowOwnerW);
  const int workW = static_cast<int>(workRcNarrow.right - workRcNarrow.left);
  if (workW >= 400) {
    assert(narrowPanelW >= 380);
  }
  assert(hud.heroMaxScrollXForTest() > 0);
  assert(hud.heroScrollXForTest() == 0);
  assert(hud.clickPanelItemForTest(L"旋转屏幕"));
  assert(hud.heroScrollXForTest() > 0);
  if (workW >= narrowOwnerW + narrowPanelW + 40) {
    POINT ownerClientRightPt{0, 0};
    RECT ownerClientRc{};
    ::GetClientRect(owner, &ownerClientRc);
    ownerClientRightPt.x = ownerClientRc.right;
    ::ClientToScreen(owner, &ownerClientRightPt);
    assert(narrowPanelLeft > ownerClientRightPt.x);
  }
  assert(narrowPanelRight <= workRcNarrow.right);
  const int narrowPanelTop = narrowPanelRc.top + animPad;
  const int narrowPanelBottom = narrowPanelRc.bottom - animPad;
  const int narrowPanelH = narrowPanelBottom - narrowPanelTop;
  assert(narrowPanelTop >= workRcNarrow.top && narrowPanelBottom <= workRcNarrow.bottom);

  // Verify mouse wheel over the hero row scrolls horizontally.
  hud.openControlPanel();
  assert(hud.heroScrollXForTest() == 0);
  POINT heroWheelScreenPt{narrowPanelLeft + 60, narrowPanelTop + 88};
  LPARAM wheelLp = MAKELPARAM(heroWheelScreenPt.x, heroWheelScreenPt.y);
  ::SendMessageW(hud.panelWindow(), WM_MOUSEWHEEL, MAKEWPARAM(0, -WHEEL_DELTA), wheelLp);
  assert(hud.heroScrollXForTest() > 0);

  const int workH = static_cast<int>(workRcNarrow.bottom - workRcNarrow.top);
  if (workH >= narrowPanelH + 180) {
    ::SetWindowPos(owner, nullptr, narrowWinX, static_cast<int>(workRcNarrow.top) + 20, 340, narrowPanelH + 140,
                   SWP_NOZORDER | SWP_NOACTIVATE);
    hud.setCapsuleFractionForTest(0.0f);
    RECT androidPanTopRc{};
    assert(::GetWindowRect(hud.panelWindow(), &androidPanTopRc));
    hud.setCapsuleFractionForTest(1.0f);
    RECT androidPanBotRc{};
    assert(::GetWindowRect(hud.panelWindow(), &androidPanBotRc));
    assert(androidPanBotRc.top > androidPanTopRc.top);
  }

  // Move owner flush against right edge of work area: panel stays inside work area and keeps full 380dp width.
  const int rightEdgeX = static_cast<int>(workRcNarrow.right) - 340;
  ::SetWindowPos(owner, nullptr, rightEdgeX, narrowWinY, 340, 800, SWP_NOZORDER | SWP_NOACTIVATE);
  hud.reposition();
  RECT clampedPanelRc{};
  assert(::GetWindowRect(hud.panelWindow(), &clampedPanelRc));
  const int clampedPad = hud.panelAnimPadPxForTest();
  const int clampedRight = clampedPanelRc.right - clampedPad;
  const int clampedLeft = clampedPanelRc.left + clampedPad;
  assert(clampedRight <= workRcNarrow.right);
  assert((clampedRight - clampedLeft) == narrowPanelW);

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testFixedResolutionAspectWindowLock() {
  // 1. 4K fixed window clamped inside a smaller 1800x1000 work area preserves exact 16:9 client ratio.
  int cw = 0, ch = 0;
  stream::fitClientSizeToAspectInBounds(3840, 2160, 3840, 2160, 1800, 1000, cw, ch);
  assert(cw <= 1800 && ch <= 1000);
  assert(cw * 9 == ch * 16 || std::abs(static_cast<double>(cw) / ch - 16.0 / 9.0) < 0.005);

  // 2. Right edge drag (WMSZ_RIGHT=2) locks height to client 16:9 ratio while keeping left/top anchored.
  const int fw = 16;
  const int fh = 51;
  int cornerAxis = -1;
  long l = 100, t = 80, r = 100 + 1600 + fw, b = 80 + 1200 + fh;
  stream::adjustWindowRectForAspectRatio(2, l, t, r, b, 1920, 1080, fw, fh, 1280, 720, cornerAxis, 2560, 1400);
  assert(l == 100 && t == 80);
  assert((r - l - fw) == 1600 && (b - t - fh) == 900);

  // 3. Left edge drag (WMSZ_LEFT=1) anchors right edge.
  l = 200; t = 80; r = 200 + 1280 + fw; b = 80 + 720 + fh;
  l = 200 - 320;  // widen left by 320 -> clientW=1600
  cornerAxis = -1;
  stream::adjustWindowRectForAspectRatio(1, l, t, r, b, 1920, 1080, fw, fh, 1280, 720, cornerAxis, 2560, 1400);
  assert(r == 200 + 1280 + fw && t == 80);
  assert((r - l - fw) == 1600 && (b - t - fh) == 900);

  // 4. Bottom edge drag (WMSZ_BOTTOM=6) drives width from height.
  l = 100; t = 80; r = 100 + 1280 + fw; b = 80 + 900 + fh;
  cornerAxis = -1;
  stream::adjustWindowRectForAspectRatio(6, l, t, r, b, 1920, 1080, fw, fh, 1280, 720, cornerAxis, 2560, 1400);
  assert(l == 100 && t == 80);
  assert((r - l - fw) == 1600 && (b - t - fh) == 900);

  // 5. Top-left corner drag (WMSZ_TOPLEFT=4) anchors bottom-right and locks corner axis without oscillation.
  const long origR = 2000;
  const long origB = 1200;
  l = origR - (1920 + fw);
  t = origB - (1080 + fh);
  r = origR;
  b = origB;
  cornerAxis = -1;
  stream::adjustWindowRectForAspectRatio(4, l, t, r, b, 1920, 1080, fw, fh, 1280, 720, cornerAxis, 1700 + fw, 900 + fh);
  assert(cornerAxis == 1);
  assert(r == origR && b == origB);
  assert((r - l - fw) == 1600 && (b - t - fh) == 900);

  // Simulated subsequent corner ticks where cursor height lags behind snapped height must NOT flip axis.
  l = origR - (1600 + fw);
  t = origB - (850 + fh);
  r = origR;
  b = origB;
  stream::adjustWindowRectForAspectRatio(4, l, t, r, b, 1920, 1080, fw, fh, 1280, 720, cornerAxis, 1700 + fw, 900 + fh);
  assert(cornerAxis == 1);
  assert((r - l - fw) == 1600 && (b - t - fh) == 900);

  // 6. Aspect fit snaps <=2px rounding differences to full client edge to avoid 1px black borders.
  auto snapFit = stream::computeAspectFitRect(1281, 720, 1920, 1080);
  assert(snapFit.x == 0 && snapFit.y == 0 && snapFit.w == 1281 && snapFit.h == 720);

  // 7. RDP fixed-resolution SmartSizing policy & aspect-preserving viewport fitting.
  assert(stream::shouldUseRdpSmartSizing(1920, 1080, true));
  assert(!stream::shouldUseRdpSmartSizing(0, 0, true));
  assert(stream::shouldUseRdpSmartSizing(0, 0, false));

  auto rdpDyn = stream::computeRdpViewportRect(1600, 900, 1920, 1080, false);
  assert(rdpDyn.x == 0 && rdpDyn.y == 0 && rdpDyn.w == 1600 && rdpDyn.h == 900);

  // Shrinking window with fixed resolution fills window cleanly (scaled via SmartSizing without scrollbars).
  auto rdpShrunk = stream::computeRdpViewportRect(960, 540, 1920, 1080, true);
  assert(rdpShrunk.x == 0 && rdpShrunk.y == 0 && rdpShrunk.w == 960 && rdpShrunk.h == 540);

  // Maximized/fullscreen 16:10 host with fixed 16:9 RDP centers cleanly with dark letterbox margins instead of stretching/gray bars.
  auto rdpLetterbox = stream::computeRdpViewportRect(2560, 1600, 1920, 1080, true);
  assert(rdpLetterbox.x == 0 && rdpLetterbox.y == 80 && rdpLetterbox.w == 2560 && rdpLetterbox.h == 1440);

  // Window enlarged larger than fixed resolution triggers GPU DWM upscaling & locks ActiveX backing size to 1:1 desktop.
  assert(!stream::shouldUpscaleRdpViewport(rdpDyn, 1920, 1080, false));
  assert(!stream::shouldUpscaleRdpViewport(rdpShrunk, 1920, 1080, true));
  auto rdpOnePxSnap = stream::computeRdpViewportRect(1281, 720, 1280, 720, true);
  assert(!stream::shouldUpscaleRdpViewport(rdpOnePxSnap, 1280, 720, true));
  auto rdpSnapBounds = stream::computeRdpActiveXBounds(rdpOnePxSnap, 1280, 720, true);
  assert(rdpSnapBounds.w == 1280 && rdpSnapBounds.h == 720);
  auto rdpUpscaled = stream::computeRdpViewportRect(1920, 1080, 1280, 720, true);
  assert(stream::shouldUpscaleRdpViewport(rdpUpscaled, 1280, 720, true));
  auto rdpUpscaleSrc = stream::computeRdpActiveXBounds(rdpUpscaled, 1280, 720, true);
  assert(rdpUpscaleSrc.x == 0 && rdpUpscaleSrc.y == 0 && rdpUpscaleSrc.w == 1280 && rdpUpscaleSrc.h == 720);
  assert(stream::shouldUpscaleRdpViewport(rdpLetterbox, 1920, 1080, true));

  // Portrait Android 9:20 aspect lock stays within a compact 1366x720 work area.
  {
    uint32_t envW = 0, envH = 0;
    stream::clampSymmetricStreamEnvelope(400, 888, envW, envH);
    assert(envW == 400 && envH == 888);

    long pl = 50, pt = 50, pr = 50 + 450 + fw, pb = 50 + 900 + fh;
    int pCornerAxis = -1;
    stream::adjustWindowRectForAspectRatio(6, pl, pt, pr, pb, 1080, 2400, fw, fh, 360, 800, pCornerAxis, 1366, 720);
    assert((pb - pt) <= 720);
    assert((pr - pl) <= 1366);
  }

  // Initial viewer window starts directly in portrait for Android hosts instead of 1440x900 landscape.
  {
    int iw = 0, ih = 0;
    stream::computeInitialViewerClientSize(0, 0, 1440, 3088, true, 1840, 937, 1040, iw, ih);
    assert(iw > 0 && ih > 0 && iw < ih);
    assert(ih <= 937);
    assert(std::abs(static_cast<double>(iw) / ih - (1440.0 / 3088.0)) < 0.01);

    int fbw = 0, fbh = 0;
    stream::computeInitialViewerClientSize(0, 0, 0, 0, true, 1840, 937, 1040, fbw, fbh);
    assert(fbw > 0 && fbh > 0 && fbw < fbh);
    assert(std::abs(static_cast<double>(fbw) / fbh - (1080.0 / 2400.0)) < 0.01);

    int fxw = 0, fxh = 0;
    stream::computeInitialViewerClientSize(896, 1920, 1440, 3088, true, 1840, 937, 1040, fxw, fxh);
    assert(fxw > 0 && fxh > 0 && fxw < fxh && fxh <= 937);
    assert(std::abs(static_cast<double>(fxw) / fxh - (896.0 / 1920.0)) < 0.01);

    int macw = 0, mach = 0;
    stream::computeInitialViewerClientSize(0, 0, 3024, 1964, false, 2480, 1330, 1400, macw, mach);
    assert(macw == 1440 && std::abs(static_cast<double>(macw) / mach - (3024.0 / 1964.0)) < 0.01);

    int winw = 0, winh = 0;
    stream::computeInitialViewerClientSize(0, 0, 0, 0, false, 2480, 1330, 1400, winw, winh);
    assert(winw == 1440 && winh == 900);
  }

  // 8. No-redirection-bitmap HWND + StreamRenderer swapchain initialize & resize smoke check.
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW rwc{};
  rwc.cbSize = sizeof(rwc);
  rwc.lpfnWndProc = ::DefWindowProcW;
  rwc.hInstance = hInst;
  rwc.lpszClassName = L"LDQNoRedirRendererTest";
  ::RegisterClassExW(&rwc);
  HWND hw = ::CreateWindowExW(
      WS_EX_NOREDIRECTIONBITMAP, rwc.lpszClassName, L"Test", WS_OVERLAPPEDWINDOW,
      100, 100, 800, 480, nullptr, nullptr, hInst, nullptr);
  assert(hw != nullptr);
  stream::StreamRenderer sr;
  assert(sr.initialize(hw, 784, 429));
  sr.resizeSwapChain(1024, 576);
  sr.shutdown();
  ::DestroyWindow(hw);
  ::UnregisterClassW(rwc.lpszClassName, hInst);
}

void testFloatingWindowAndOrientationParity() {
  // 1. Stream orientation flip helper preserves aspect and respects wantPortrait.
  int rw = 0, rh = 0;
  stream::computeRotatedStreamDimensions(1920, 1080, true, rw, rh);
  assert(rw == 1080 && rh == 1920);
  stream::computeRotatedStreamDimensions(1080, 1920, true, rw, rh);
  assert(rw == 1080 && rh == 1920);
  stream::computeRotatedStreamDimensions(1080, 1920, false, rw, rh);
  assert(rw == 1920 && rh == 1080);
  stream::computeRotatedStreamDimensions(2560, 1440, false, rw, rh);
  assert(rw == 2560 && rh == 1440);

  // 2. Floating window geometry adapts to landscape vs portrait and small vs large.
  int smallLW = 0, smallLH = 0, largeLW = 0, largeLH = 0;
  stream::computeFloatingWindowSize(1920, 1040, 96, 1920, 1080, false, smallLW, smallLH);
  stream::computeFloatingWindowSize(1920, 1040, 96, 1920, 1080, true, largeLW, largeLH);
  assert(smallLW > smallLH && largeLW > largeLH);
  assert(largeLW > smallLW && largeLH > smallLH);
  assert(smallLW >= 180 && largeLW <= 1920 && largeLH <= 1040);

  int smallPW = 0, smallPH = 0, largePW = 0, largePH = 0;
  stream::computeFloatingWindowSize(1920, 1040, 96, 1080, 1920, false, smallPW, smallPH);
  stream::computeFloatingWindowSize(1920, 1040, 96, 1080, 1920, true, largePW, largePH);
  assert(smallPH > smallPW && largePH > largePW);
  assert(largePH > smallPH && largePH <= 1040);

  int hidpiW = 0, hidpiH = 0, hidpiLargeW = 0, hidpiLargeH = 0;
  stream::computeFloatingWindowSize(2560, 1520, 144, 1920, 1080, false, hidpiW, hidpiH);
  stream::computeFloatingWindowSize(2560, 1520, 144, 1920, 1080, true, hidpiLargeW, hidpiLargeH);
  assert(hidpiW >= 800 && hidpiW <= 900);
  assert(hidpiLargeW >= 1200 && hidpiLargeW <= 1400);

  // 3. Edge clamping, dock dragging & tucking release decisions.
  int outX = 0, outY = 0;
  stream::clampFloatingPosition(-100, -50, 400, 225, 0, 0, 1920, 1040, 12, 16, outX, outY);
  assert(outX == 12 && outY == 12);
  stream::clampFloatingPosition(24, 24, 400, 225, 0, 0, 1920, 1040, 12, 16, outX, outY);
  assert(outX == 12 && outY == 12);
  stream::clampFloatingPosition(5000, 5000, 400, 225, 0, 0, 1920, 1040, 12, 16, outX, outY);
  assert(outX == 1920 - 400 - 12 && outY == 1040 - 225 - 12);

  const int peek150 = stream::computeFloatingDockPeekWidthPx(144);
  assert(peek150 == 45);
  assert(stream::computeFloatingDockedX(stream::FloatingDockEdge::LEFT, 600, 0, 1920, peek150) == -(600 - 45));
  assert(stream::computeFloatingDockedX(stream::FloatingDockEdge::RIGHT, 600, 0, 1920, peek150) == 1920 - 45);

  int dragX = 0, dragY = 0;
  stream::clampFloatingDragPosition(-800, -100, 600, 350, 0, 0, 1920, 1040, 12, peek150, true, true, dragX, dragY);
  assert(dragX == -(600 - peek150) && dragY == 12);
  stream::clampFloatingDragPosition(2500, 900, 600, 350, 0, 0, 1920, 1040, 12, peek150, true, true, dragX, dragY);
  assert(dragX == 1920 - peek150 && dragY == 1040 - 350 - 12);

  // Dragging >= 20% past right screen edge tucks onto RIGHT edge; pulling inward pops back out.
  auto dockR = stream::decideFloatingReleaseTarget(
      1920 - 600 + 130, 300, 0.0f, stream::FloatingDockEdge::NONE,
      600, 350, 0, 0, 1920, 1040, peek150, 18, 144, true, true);
  assert(dockR.dockEdge == stream::FloatingDockEdge::RIGHT);
  assert(dockR.targetX == 1920 - peek150);

  auto stayDockedR = stream::decideFloatingReleaseTarget(
      1920 - peek150 - 10, 300, 0.0f, stream::FloatingDockEdge::RIGHT,
      600, 350, 0, 0, 1920, 1040, peek150, 18, 144, true, true);
  assert(stayDockedR.dockEdge == stream::FloatingDockEdge::RIGHT);
  assert(stayDockedR.targetX == 1920 - peek150);

  auto popOutR = stream::decideFloatingReleaseTarget(
      1920 - peek150 - 140, 300, -900.0f, stream::FloatingDockEdge::RIGHT,
      600, 350, 0, 0, 1920, 1040, peek150, 18, 144, true, true);
  assert(popOutR.dockEdge == stream::FloatingDockEdge::NONE);
  assert(popOutR.targetX <= 1920 - 600 - 18);

  // Fast flick toward left edge also tucks onto LEFT edge.
  auto dockL = stream::decideFloatingReleaseTarget(
      120, 200, -1200.0f, stream::FloatingDockEdge::NONE,
      600, 350, 0, 0, 1920, 1040, peek150, 18, 144, true, true);
  assert(dockL.dockEdge == stream::FloatingDockEdge::LEFT);
  assert(dockL.targetX == -(600 - peek150));

  // 4. HUD floating overlay window + portrait preset list + callback wiring.
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSW wc{};
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQFloatingParityTestOwner";
  ::RegisterClassW(&wc);

  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
      100, 100, 1280, 800, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  int floatingToggles = 0;
  int floatingSizeToggles = 0;
  int orientationToggles = 0;
  int appliedW = -1, appliedH = -1;

  std::string appliedAndroidMode;
  HudCallbacks cb{};
  cb.onApplyAndroidResolution = [&](const std::string& mode) { appliedAndroidMode = mode; };
  cb.onToggleFloating = [&]() { ++floatingToggles; };
  cb.onToggleFloatingSize = [&]() { ++floatingSizeToggles; };
  cb.onToggleOrientation = [&]() { ++orientationToggles; };
  cb.onApplyDisplay = [&](int w, int h, int) {
    appliedW = w;
    appliedH = h;
  };

  HudOverlay hud;
  assert(hud.create(owner, hInst, cb));

  ViewerConfig cfg{};
  cfg.host = "127.0.0.1";
  cfg.port = 34890;
  cfg.sessionProtocol = "DIRECT_STREAM";
  cfg.profileName = "OfficePC";
  cfg.redirectAudio = true;

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
  assert(!hud.isPortraitMode());
  assert(!hud.isFloatingMode());

  hud.openControlPanel();

  assert(hud.isPanelOpen());
  assert(hud.hasPanelHitLabel(L"悬浮小窗"));
  assert(hud.hasPanelHitLabel(L"旋转屏幕"));
  assert(!hud.hasPanelHitLabel(L"刷新画面"));
  assert(hud.clickPanelItemForTest(L"悬浮小窗"));
  assert(floatingToggles == 1);
  if (!hud.isPanelOpen()) hud.openControlPanel();
  assert(hud.clickPanelItemForTest(L"旋转屏幕"));
  assert(orientationToggles == 1);

  // Switch to portrait and check portrait resolution presets in Page 1.
  hud.updateState(cfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false);
  assert(hud.isPortraitMode());
  if (!hud.isPanelOpen()) hud.openControlPanel();
  assert(hud.clickPanelItemForTest(L"显示与画质"));
  assert(hud.activePage() == 1);
  assert(hud.clickPanelItemForTest(L"分辨率"));
  assert(hud.hasPanelHitLabel(L"4K 2160×3840"));
  assert(hud.hasPanelHitLabel(L"1080×1920"));
  assert(hud.clickPanelItemForTest(L"1080×1920"));
  assert(appliedW == 1080 && appliedH == 1920);
  hud.closePanel();

  // Enter floating mode: floating overlay becomes visible, capsule & net HUD hide, label flips.
  hud.updateState(cfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false, false, false, 0, false, false, {}, true);
  assert(hud.isFloatingMode());
  assert(hud.floatingOverlayWindow() != nullptr);
  assert(::IsWindowVisible(hud.floatingOverlayWindow()));
  assert(!::IsWindowVisible(hud.capsuleWindow()));
  assert(!::IsWindowVisible(hud.netHudWindow()));
  hud.setFloatingControlsVisibleForTest(true);
  hud.setFloatingControlsVisibleForTest(false);
  hud.setFloatingDockEdgeForTest(stream::FloatingDockEdge::LEFT);
  assert(hud.floatingDockEdge() == stream::FloatingDockEdge::LEFT);
  hud.setFloatingDockEdgeForTest(stream::FloatingDockEdge::RIGHT);
  assert(hud.floatingDockEdge() == stream::FloatingDockEdge::RIGHT);
  hud.openControlPanel();

  assert(hud.hasPanelHitLabel(L"退出小窗"));
  hud.setLightTheme(true);
  assert(hud.isLightThemeForTest());
  hud.setLightTheme(false);
  assert(!hud.isLightThemeForTest());
  ViewerConfig lightCfg = cfg;
  lightCfg.lightTheme = true;
  hud.updateState(lightCfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false, false, false, 0, false, false, {}, true);
  assert(hud.isLightThemeForTest());
  hud.closePanel();

  // Exit floating mode: floating overlay hides, dock edge resets, and capsule returns.
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false, false, false, 0, false, false, {}, false);
  assert(!hud.isFloatingMode());
  assert(hud.floatingDockEdge() == stream::FloatingDockEdge::NONE);
  assert(!hud.isPortraitMode());
  assert(!::IsWindowVisible(hud.floatingOverlayWindow()));
  assert(::IsWindowVisible(hud.capsuleWindow()));

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testHostUpdatingModalAndProtocolJson() {
  using namespace ldq_viewer;
  WSADATA wsa{};
  assert(::WSAStartup(MAKEWORD(2, 2), &wsa) == 0);
  // 1. Verify MSG_HOST_UPDATING (0x09) framing roundtrip over loopback.
  SOCKET srv = ::socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  assert(srv != INVALID_SOCKET);
  sockaddr_in addr{};
  addr.sin_family = AF_INET;
  addr.sin_addr.s_addr = ::htonl(INADDR_LOOPBACK);
  addr.sin_port = 0;
  assert(::bind(srv, reinterpret_cast<const sockaddr*>(&addr), sizeof(addr)) == 0);
  assert(::listen(srv, 1) == 0);
  int addrLen = sizeof(addr);
  assert(::getsockname(srv, reinterpret_cast<sockaddr*>(&addr), &addrLen) == 0);

  SOCKET cli = ::socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
  assert(cli != INVALID_SOCKET);
  assert(::connect(cli, reinterpret_cast<const sockaddr*>(&addr), sizeof(addr)) == 0);
  SOCKET acc = ::accept(srv, nullptr, nullptr);
  assert(acc != INVALID_SOCKET);
  assert(stream::sendFramedPacket(acc, stream::MSG_HOST_UPDATING, nullptr, 0));
  uint8_t msgType = 0;
  std::vector<uint8_t> body;
  assert(stream::recvFramedPacket(cli, msgType, body));
  assert(msgType == stream::MSG_HOST_UPDATING);
  ::closesocket(acc);
  ::closesocket(cli);
  ::closesocket(srv);
  ::WSACleanup();

  // 2. Verify host_updating JSON parsing.
  ControlMessage msg{};
  assert(parseControlMessageJson(
      R"({"cmd":"host_updating","waitSec":12,"message":"被控端 LDQ远程 正在更新..."})", msg));
  assert(msg.cmd == "host_updating");
  assert(msg.waitSec == 12);
  assert(msg.message == "被控端 LDQ远程 正在更新...");

  // 3. Verify HudOverlay wait modal visibility, retry callback, and clear on reconnect.
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQWaitModalTestOwner";
  ::RegisterClassExW(&wc);
  HWND owner = ::CreateWindowExW(0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
                                 50, 50, 1280, 720, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  bool retried = false;
  bool exited = false;
  std::string appliedAndroidMode;
  HudCallbacks cb{};
  cb.onApplyAndroidResolution = [&](const std::string& mode) { appliedAndroidMode = mode; };
  cb.onRetryReconnect = [&]() { retried = true; };
  cb.onDisconnect = [&]() { exited = true; };

  HudOverlay hud;
  assert(hud.create(owner, hInst, std::move(cb)));
  ViewerConfig cfg{};
  cfg.sessionProtocol = "DIRECT_STREAM";
  cfg.profileName = "MyWin";

  // 2b. Initial Connecting state also shares the unified wait modal and clears on connect.
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, true, false, false,
                  "正在加载桌面画面", false, false, false, 2, false);
  assert(hud.isConnectingVisible());
  assert(!hud.isHostUpdatingVisible());
  assert(!hud.isReconnectingVisible());
  assert(hud.isWaitModalVisible());
  assert(hud.capsuleDisplayText() == L"正在连接...");
  assert(hud.isCompactControlIconMode());
  assert(hud.isControlOrbWarningState());
  assert(::IsWindowVisible(hud.waitWindow()) == TRUE);
  assert(::IsWindowVisible(hud.netHudWindow()) == FALSE);

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, false, false, false,
                  "更新完成后将自动重连", false, false, true, 7);
  assert(hud.isHostUpdatingVisible());
  assert(hud.capsuleDisplayText() == L"被控端更新中...");
  assert(hud.isCompactControlIconMode());
  assert(hud.isControlOrbWarningState());
  assert(::IsWindowVisible(hud.waitWindow()) == TRUE);
  assert(hud.clickWaitRetryForTest());
  assert(retried);
  assert(hud.clickWaitExitForTest());
  assert(exited);

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, true, "", false, false, false, 0, false);
  assert(!hud.isHostUpdatingVisible());
  assert(!hud.isReconnectingVisible());
  assert(hud.isCompactControlIconMode());
  assert(!hud.isControlOrbWarningState());
  assert(::IsWindowVisible(hud.waitWindow()) == FALSE);

  // 4. Verify transient disconnect displays the non-blocking auto-reconnecting overlay (no modal popup)
  //    and transitions seamlessly to HostUpdating or clears when connected.
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, true, false, false,
                  "网络波动，正在自动重连传输链路...", false, false, false, 5, true);
  assert(!hud.isHostUpdatingVisible());
  assert(hud.isReconnectingVisible());
  assert(hud.isWaitModalVisible());
  assert(hud.capsuleDisplayText() == L"正在自动重连...");
  assert(hud.isCompactControlIconMode());
  assert(hud.isControlOrbWarningState());
  assert(::IsWindowVisible(hud.waitWindow()) == TRUE);

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, true, "", false, false, false, 0, false);
  assert(!hud.isWaitModalVisible());
  assert(hud.isCompactControlIconMode());
  RECT waitCapRc{};
  assert(::GetWindowRect(hud.capsuleWindow(), &waitCapRc));
  assert((waitCapRc.right - waitCapRc.left) > 0);
  assert((waitCapRc.right - waitCapRc.left) == (waitCapRc.bottom - waitCapRc.top));
  assert(::IsWindowVisible(hud.waitWindow()) == FALSE);

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testPortForwardHudAndJson() {
  // 1. JSON config + telemetry roundtrip + validation checks.
  ViewerConfig parsedCfg{};
  const std::string initJson =
      R"({"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","transportMode":"P2P_FIRST","portForwards":[{"id":"f1","name":"Web","direction":"forward","enabled":true,"localPort":18080,"remotePort":8080,"remoteHost":"127.0.0.1"},{"id":"r1","name":"LocalAPI","direction":"reverse","enabled":true,"localPort":9000,"remotePort":19000,"localHost":"127.0.0.1"}]})";
  assert(parseViewerConfigJson(initJson, parsedCfg));
  assert(parsedCfg.portForwards.size() == 2);
  assert(parsedCfg.portForwards[0].direction == "forward" && parsedCfg.portForwards[0].localPort == 18080);
  assert(parsedCfg.portForwards[1].direction == "reverse" && parsedCfg.portForwards[1].remotePort == 19000);

  std::string valErr;
  assert(validatePortForwardRules(parsedCfg.portForwards, valErr));
  std::vector<PortForwardRule> badReserved = {
      {"bad", "RDP", "reverse", true, 13389, 3389, "127.0.0.1", "127.0.0.1"},
  };
  assert(!validatePortForwardRules(badReserved, valErr) && !valErr.empty());
  std::vector<PortForwardRule> badDupFwd = {
      {"f1", "A", "forward", true, 18080, 80, "127.0.0.1", "127.0.0.1"},
      {"f2", "B", "forward", true, 18080, 81, "127.0.0.1", "127.0.0.1"},
  };
  assert(!validatePortForwardRules(badDupFwd, valErr));
  badDupFwd[1].enabled = false;
  assert(validatePortForwardRules(badDupFwd, valErr));

  ControlMessage cm{};
  const std::string statsJson =
      R"({"cmd":"stats","connected":true,"reverseForwardUnsupported":true,"portForwards":[],"portForwardStatuses":[{"ruleId":"f1","direction":"forward","enabled":true,"active":true,"localPort":18080,"remotePort":8080,"activeConns":2,"bytesTx":1024,"bytesRx":4096,"error":""}]})";
  assert(parseControlMessageJson(statsJson, cm));
  assert(cm.cmd == "stats");
  assert(cm.telemetry.hasPortForwards && cm.telemetry.portForwards.empty());
  assert(cm.telemetry.reverseForwardUnsupported);
  assert(cm.telemetry.portForwardStatuses.size() == 1);
  assert(cm.telemetry.portForwardStatuses[0].active && cm.telemetry.portForwardStatuses[0].activeConns == 2);
  assert(cm.telemetry.portForwardStatuses[0].bytesTx == 1024 && cm.telemetry.portForwardStatuses[0].bytesRx == 4096);

  // 2. HUD Page 3 ("网络与线路") collapsible TCP port forwarding section & rule actions.
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSW wc{};
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerPortFwdTestOwner";
  ::RegisterClassW(&wc);
  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
      120, 120, 1280, 860, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  std::vector<PortForwardRule> appliedRules;
  int applyCount = 0;
  std::string appliedAndroidMode;
  HudCallbacks cb{};
  cb.onApplyAndroidResolution = [&](const std::string& mode) { appliedAndroidMode = mode; };
  cb.onApplyPortForwards = [&](const std::vector<PortForwardRule>& rules) {
    appliedRules = rules;
    ++applyCount;
  };
  HudOverlay hud;
  assert(hud.create(owner, hInst, std::move(cb)));

  ViewerTelemetry tel{};
  tel.connected = true;
  tel.reverseForwardUnsupported = true;
  tel.routes = {{"p2p-v4", "P2P v4", "198.51.100.2:50000", true, 12.0, 0.0, true, false}};
  tel.portForwardStatuses = {
      {"f1", "forward", true, true, 18080, 8080, 1, 2048, 8192, ""},
  };

  hud.updateState(parsedCfg, tel, 1920, 1080, true, false, false, false, {}, false);
  hud.openControlPanel();

  hud.setActiveTab(3);

  // Starts collapsed by default at the bottom of "网络与线路".
  assert(!hud.isPortForwardExpandedForTest());
  assert(hud.hasPanelHitLabel(L"TCP 端口映射"));
  assert(!hud.hasPanelHitLabel(L"+ 新增规则"));

  // Expand cleanly.
  assert(hud.clickPanelItemForTest(L"TCP 端口映射"));
  assert(hud.isPortForwardExpandedForTest());
  assert(hud.hasPanelHitLabel(L"+ 新增规则"));
  assert(hud.hasPanelText(L"提示：被控端版本较旧，暂不支持反向端口映射（正向仍可用）。"));
  assert(hud.hasPanelHitLabel(L"[正向] Web"));

  // Toggle first rule switch -> disables rule and triggers callback.
  assert(hud.clickPanelItemForTest(L"[正向] Web"));
  assert(applyCount == 1);
  assert(appliedRules.size() == 2 && !appliedRules[0].enabled);

  // Delete first rule ("删除" hits the first delete chip matching rule f1).
  assert(hud.clickPanelItemForTest(L"删除"));
  assert(applyCount == 2);
  assert(appliedRules.size() == 1 && appliedRules[0].id == "r1");

  // DIRECT_TCP hides tunnel-only add button and shows explanation.
  ViewerConfig directCfg = parsedCfg;
  directCfg.transportMode = "DIRECT_TCP";
  hud.updateState(directCfg, tel, 1920, 1080, true, false, false, false, {}, false);
  assert(hud.isPortForwardExpandedForTest());
  assert(!hud.hasPanelHitLabel(L"+ 新增规则"));
  assert(hud.hasPanelText(L"直连 TCP 模式未使用加密隧道，暂不支持双向端口映射。"));

  // Collapse again cleanly.
  assert(hud.clickPanelItemForTest(L"TCP 端口映射"));
  assert(!hud.isPortForwardExpandedForTest());

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testFileTransferHudAndProtocolJson() {
  ControlMessage noticeMsg{};
  const std::string noticeJson = R"({"cmd":"file_transfer_notice","message":"上传完成：测试文档.pdf"})";
  assert(parseControlMessageJson(noticeJson, noticeMsg));
  assert(noticeMsg.cmd == "file_transfer_notice");
  assert(noticeMsg.message == "上传完成：测试文档.pdf");

  assert(DesktopControlClient::buildOpenFileTransferJson() == R"({"cmd":"open_file_transfer"})");
  std::string dropJson = DesktopControlClient::buildUploadDroppedFilesJson({
      R"(C:\Users\Alice\Desktop\demo.txt)",
      R"(D:\Work\folder with "quotes")",
  });
  assert(dropJson.find(R"("cmd":"upload_dropped_files")") != std::string::npos);
  assert(dropJson.find(R"(C:\\Users\\Alice\\Desktop\\demo.txt)") != std::string::npos);
  assert(dropJson.find(R"(folder with \"quotes\")") != std::string::npos);

  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSW wc{};
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerFileTransferTestOwner";
  ::RegisterClassW(&wc);
  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
      120, 120, 1280, 860, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  int openCount = 0;
  std::string appliedAndroidMode;
  HudCallbacks cb{};
  cb.onApplyAndroidResolution = [&](const std::string& mode) { appliedAndroidMode = mode; };
  cb.onOpenFileTransfer = [&]() { ++openCount; };
  HudOverlay hud;
  assert(hud.create(owner, hInst, std::move(cb)));

  ViewerConfig cfg{};
  cfg.sessionProtocol = "DIRECT_STREAM";
  cfg.transportMode = "P2P_FIRST";
  ViewerTelemetry tel{};
  tel.connected = true;
  hud.updateState(cfg, tel, 1920, 1080, true, false, false, false, {}, false);
  hud.openControlPanel();

  hud.setActiveTab(0);
  assert(hud.hasPanelHitLabel(L"文件传输"));
  assert(hud.panelHitSubLabelForTest(L"文件传输").empty());
  assert(hud.panelHitIndexForTest(L"网络与线路") >= 0);
  assert(hud.panelHitIndexForTest(L"更多设置") > hud.panelHitIndexForTest(L"网络与线路"));
  assert(hud.panelHitIndexForTest(L"文件传输") > hud.panelHitIndexForTest(L"网络与线路"));
  assert(hud.panelHitIndexForTest(L"P2P 设置") > hud.panelHitIndexForTest(L"文件传输"));
  assert(hud.panelHitIndexForTest(L"P2P 设置") < hud.panelHitIndexForTest(L"更多设置"));
  assert(hud.panelHitIndexForTest(L"文件传输") < hud.panelHitIndexForTest(L"更多设置"));
  assert(hud.clickPanelItemForTest(L"文件传输"));
  assert(openCount == 1);

  ViewerConfig directCfg = cfg;
  directCfg.transportMode = "DIRECT_TCP";
  hud.updateState(directCfg, tel, 1920, 1080, true, false, false, false, {}, false);
  hud.openControlPanel();

  hud.setActiveTab(0);
  assert(!hud.hasPanelHitLabel(L"文件传输"));

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testSessionEndedProtocolAndHud() {
  const std::string rawTakeover = R"({"reason":"taken_over","by":"Galaxy Tab S8+"})";
  stream::SessionEndedInfo info{};
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawTakeover.data()), rawTakeover.size(), info));
  assert(info.reason == "taken_over");
  assert(info.by == "Galaxy Tab S8+");
  assert(stream::formatSessionEndedMessage(info.reason, info.by) ==
         "当前远控已被 Galaxy Tab S8+ 接管");

  const std::string rawTakeoverAnon = R"({"reason":"taken_over"})";
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawTakeoverAnon.data()), rawTakeoverAnon.size(), info));
  assert(info.reason == "taken_over");
  assert(info.by.empty());
  assert(stream::formatSessionEndedMessage(info.reason, info.by) ==
         "当前远控已被其他设备接管");

  const std::string rawKicked = R"({"reason":"kicked","by":"OFFICE-PC"})";
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawKicked.data()), rawKicked.size(), info));
  assert(info.reason == "kicked");
  assert(info.by == "OFFICE-PC");
  assert(stream::formatSessionEndedMessage(info.reason, info.by) ==
         "当前远控已被 OFFICE-PC 远程断开");

  const std::string rawFallback = R"({bad json})";
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawFallback.data()), rawFallback.size(), info));
  assert(info.reason == "kicked");
  assert(info.by.empty());

  const std::string rawRejected = R"({"reason":"consent_rejected","by":"PhoneA"})";
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawRejected.data()), rawRejected.size(), info));
  assert(info.reason == "consent_rejected");
  assert(stream::formatSessionEndedMessage(info.reason, info.by) == "PhoneA 拒绝了屏幕共享授权");

  const std::string rawTimeout = R"({"reason":"consent_timeout","by":"PhoneA"})";
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawTimeout.data()), rawTimeout.size(), info));
  assert(info.reason == "consent_timeout");
  assert(stream::formatSessionEndedMessage(info.reason, info.by) == "等待 PhoneA 确认屏幕共享超时");

  const std::string rawLocked = R"({"reason":"host_locked","by":"PhoneA"})";
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawLocked.data()), rawLocked.size(), info));
  assert(info.reason == "host_locked");
  assert(stream::formatSessionEndedMessage(info.reason, info.by) == "PhoneA 已锁屏，无法启用屏幕共享");

  const std::string rawDenied = R"({"reason":"control_denied","by":"Win-Host"})";
  assert(stream::parseSessionEnded(
      reinterpret_cast<const uint8_t*>(rawDenied.data()), rawDenied.size(), info));
  assert(info.reason == "control_denied");
  assert(info.by == "Win-Host");
  assert(stream::formatSessionEndedMessage(info.reason, info.by) == "Win-Host 未允许你控制此设备");
  assert(stream::formatSessionEndedMessage("control_denied", "") == "对方未允许你控制此设备");

  const std::string rawConsentWait = R"({"host":"PhoneA","timeoutSec":45})";
  stream::HostAwaitingConsentInfo consentInfo{};
  assert(stream::parseHostAwaitingConsent(
      reinterpret_cast<const uint8_t*>(rawConsentWait.data()), rawConsentWait.size(), consentInfo));
  assert(consentInfo.hostName == "PhoneA");
  assert(consentInfo.timeoutSec == 45);

  ControlMessage endMsg{};
  assert(parseControlMessageJson(
      R"({"cmd":"session_ended","reason":"taken_over","by":"PhoneA","message":"当前远控已被 PhoneA 接管"})",
      endMsg));
  assert(endMsg.cmd == "session_ended");
  assert(endMsg.sessionEndedReason == "taken_over");
  assert(endMsg.sessionEndedBy == "PhoneA");
  assert(endMsg.message == "当前远控已被 PhoneA 接管");

  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQSessionEndedTestOwner";
  ::RegisterClassExW(&wc);
  HWND owner = ::CreateWindowExW(0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
                                 50, 50, 1280, 720, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  HudOverlay hud;
  assert(hud.create(owner, hInst, HudCallbacks{}));
  ViewerConfig cfg{};
  cfg.sessionProtocol = "DIRECT_STREAM";
  cfg.profileName = "TestHost";

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, false, false, false,
                  "当前远控已被 Galaxy Tab S8+ 接管", false, false, false, 0, false,
                  true, "taken_over");
  assert(hud.isSessionEndedVisible());
  assert(!hud.isHostUpdatingVisible());
  assert(!hud.isReconnectingVisible());
  assert(hud.isWaitModalVisible());
  assert(hud.isCompactControlIconMode());
  assert(hud.isControlOrbAlertState());
  assert(hud.isWaitPrimaryButtonVisible());
  assert(hud.capsuleDisplayText() == L"连接已被接管");

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, false, false, false,
                  "当前远控已被 OFFICE-PC 远程断开", false, false, false, 0, false,
                  true, "kicked");
  assert(hud.isSessionEndedVisible());
  assert(hud.isWaitPrimaryButtonVisible());
  assert(hud.capsuleDisplayText() == L"连接已被断开");

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, false, false, false,
                  "对方未允许你控制此设备", false, false, false, 0, false,
                  true, "control_denied");
  assert(hud.isSessionEndedVisible());
  assert(!hud.isWaitPrimaryButtonVisible());
  assert(hud.capsuleDisplayText() == L"对方未允许控制");

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, false, false, false,
                  "对方已解除配对", false, false, false, 0, false,
                  true, "peer_unpaired");
  assert(hud.isSessionEndedVisible());
  assert(!hud.isWaitPrimaryButtonVisible());
  assert(hud.capsuleDisplayText() == L"对方已解除配对");

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testNetworkChannelConfigHudAndJson() {
  // 1. JSON parsing & outbound payload serialization.
  ViewerConfig cfg{};
  const std::string initJson =
      R"({"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","profileId":"p-net","sessionProtocol":"DIRECT_STREAM","transportMode":"P2P_FIRST","host":"10.0.0.5","port":3389,"username":"Administrator","tunnelRoom":"room-alpha","hasTunnelToken":true,"hasPassword":true,"autoSwitchRelay":true,"aggressivePunch":true,"idlePrewarmMode":"full","punchStrength":"gentle","relayPoolIds":["rp-1"],"relayPool":[{"id":"rp-1","name":"Relay HK","addr":"203.0.113.10:11010","p2pOnly":false},{"id":"rp-2","name":"Relay SG","addr":"203.0.113.11:11010","p2pOnly":false}]})";
  assert(parseViewerConfigJson(initJson, cfg));
  assert(cfg.tunnelRoom == "room-alpha");
  assert(cfg.hasTunnelToken && cfg.hasPassword);
  assert(cfg.autoSwitchRelay && cfg.aggressivePunch);
  assert(cfg.idlePrewarmMode == "full" && cfg.punchStrength == "gentle");
  assert(cfg.relayPoolIds.size() == 1 && cfg.relayPoolIds[0] == "rp-1");
  assert(cfg.relayPool.size() == 2 && cfg.relayPool[1].name == "Relay SG");

  ControlMessage cm{};
  const std::string statsJson =
      R"({"cmd":"stats","connected":true,"sessionProtocol":"DIRECT_STREAM","transportMode":"P2P_FIRST","autoSwitchRelay":false,"aggressivePunch":false,"idlePrewarmMode":"off","punchStrength":"standard","tunnelRoom":"room-beta","hasTunnelToken":false,"hasPassword":false,"relayPoolIds":["rp-2"],"relayPool":[{"id":"rp-2","name":"Relay SG","addr":"203.0.113.11:11010","p2pOnly":true}]})";
  assert(parseControlMessageJson(statsJson, cm));
  assert(cm.cmd == "stats");
  assert(cm.telemetry.hasAutoSwitchRelay && !cm.telemetry.autoSwitchRelay);
  assert(cm.telemetry.hasAggressivePunch && !cm.telemetry.aggressivePunch);
  assert(cm.telemetry.hasIdlePrewarmMode && cm.telemetry.idlePrewarmMode == "off");
  assert(cm.telemetry.hasPunchStrength && cm.telemetry.punchStrength == "standard");
  assert(cm.telemetry.tunnelRoom == "room-beta");
  assert(cm.telemetry.hasRelayPoolIds && cm.telemetry.relayPoolIds.size() == 1 && cm.telemetry.relayPoolIds[0] == "rp-2");
  assert(cm.telemetry.hasRelayPool && cm.telemetry.relayPool.size() == 1 && cm.telemetry.relayPool[0].p2pOnly);

  DesktopControlClient::NetworkConfigUpdate upd{};
  upd.hasSessionProtocol = true;
  upd.sessionProtocol = "RDP";
  upd.hasTransportMode = true;
  upd.transportMode = "RELAY_ONLY";
  upd.hasAutoSwitchRelay = true;
  upd.autoSwitchRelay = false;
  upd.hasAggressivePunch = true;
  upd.aggressivePunch = false;
  upd.hasRelayPoolIds = true;
  upd.relayPoolIds = {"rp-1", "rp-2"};
  upd.hasTunnelRoom = true;
  upd.tunnelRoom = "room-gamma";
  upd.hasHost = true;
  upd.host = "192.168.1.99";
  upd.port = 13389;
  upd.reconnectNow = true;
  const std::string built = DesktopControlClient::buildApplyNetworkConfigJson(upd);
  assert(built.find(R"("cmd":"apply_network_config")") != std::string::npos);
  assert(built.find(R"("reconnectNow":true)") != std::string::npos);
  assert(built.find(R"("sessionProtocol":"RDP")") != std::string::npos);
  assert(built.find(R"("transportMode":"RELAY_ONLY")") != std::string::npos);
  assert(built.find(R"("autoSwitchRelay":false)") != std::string::npos);
  assert(built.find(R"("aggressivePunch":false)") != std::string::npos);
  assert(built.find(R"("relayPoolIds":["rp-1","rp-2"])") != std::string::npos);
  assert(built.find(R"("tunnelRoom":"room-gamma")") != std::string::npos);
  assert(built.find(R"("host":"192.168.1.99")") != std::string::npos);
  assert(built.find(R"("port":13389)") != std::string::npos);

  // 2. Always-available quick transport switch fallback + blocker rules.
  ViewerTelemetry emptyTel{};
  emptyTel.connected = true;
  ViewerConfig p2pCfg = cfg;
  p2pCfg.transportMode = "P2P_FIRST";
  auto qFallback = hud_fmt::resolveQuickTransportSwitch(p2pCfg, emptyTel);
  assert(qFallback.available && qFallback.label == L"切至中继" && qFallback.targetKind == "relay-v4");

  ViewerTelemetry relayTel = emptyTel;
  relayTel.activeRoute = "relay-v4";
  auto qBackP2p = hud_fmt::resolveQuickTransportSwitch(p2pCfg, relayTel);
  assert(qBackP2p.available && qBackP2p.label == L"切回 P2P" && qBackP2p.targetKind == "p2p-v4");

  ViewerConfig relayOnlyCfg = cfg;
  relayOnlyCfg.transportMode = "RELAY_ONLY";
  auto qToP2p = hud_fmt::resolveQuickTransportSwitch(relayOnlyCfg, relayTel);
  assert(qToP2p.available && qToP2p.label == L"切至 P2P" && qToP2p.targetKind == "p2p-v4");

  assert(!hud_fmt::validateNetworkChannelBlocker("DIRECT_STREAM", "DIRECT_TCP", "10.0.0.5", "Administrator", true, 1, false, true).empty());
  assert(!hud_fmt::validateNetworkChannelBlocker("DIRECT_STREAM", "RELAY_ONLY", "10.0.0.5", "Administrator", true, 0, false, true).empty());
  assert(hud_fmt::validateNetworkChannelBlocker("DIRECT_STREAM", "P2P_FIRST", "10.0.0.5", "Administrator", true, 0, false, true).empty());
  assert(!hud_fmt::validateNetworkChannelBlocker("DIRECT_STREAM", "P2P_FIRST", "10.0.0.5", "Administrator", true, 0, false, false).empty());

  // 3. HUD Page 3 ("网络与线路") top bar + collapsible "协议与通道参数" card.
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSW wc{};
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerNetChannelTestOwner";
  ::RegisterClassW(&wc);
  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
      100, 100, 1280, 860, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  int reconnectCount = 0;
  int applyNetCount = 0;
  DesktopControlClient::NetworkConfigUpdate lastApplied{};
  std::string appliedAndroidMode;
  HudCallbacks cb{};
  cb.onApplyAndroidResolution = [&](const std::string& mode) { appliedAndroidMode = mode; };
  cb.onReconnectSession = [&]() { ++reconnectCount; };
  cb.onApplyNetworkConfig = [&](const DesktopControlClient::NetworkConfigUpdate& u) {
    lastApplied = u;
    ++applyNetCount;
  };
  HudOverlay hud;
  assert(hud.create(owner, hInst, std::move(cb)));
  hud.updateState(cfg, emptyTel, 1920, 1080, true, false, false, false, {}, false);
  hud.openControlPanel();
  hud.setActiveTab(3);

  // Top 2 buttons both present even with empty routes & DIRECT_STREAM.
  assert(hud.hasPanelHitLabel(L"切至中继"));
  assert(hud.hasPanelHitLabel(L"重新连接"));
  assert(hud.clickPanelItemForTest(L"重新连接"));
  assert(reconnectCount == 1);

  // "协议与通道参数" starts collapsed and sits above "TCP 端口映射".
  assert(!hud.isProtocolConfigExpandedForTest());
  assert(hud.hasPanelHitLabel(L"协议与通道参数"));
  assert(hud.panelHitIndexForTest(L"协议与通道参数") < hud.panelHitIndexForTest(L"TCP 端口映射"));
  assert(!hud.hasPanelHitLabel(L"应用并重连"));

  // Expand "协议与通道参数".
  assert(hud.clickPanelItemForTest(L"协议与通道参数"));
  assert(hud.isProtocolConfigExpandedForTest());
  assert(hud.hasPanelHitLabel(L"RDP"));
  assert(hud.hasPanelHitLabel(L"串流模式"));
  assert(hud.hasPanelHitLabel(L"UDP P2P"));
  assert(hud.hasPanelHitLabel(L"服务器中继"));
  assert(hud.hasPanelHitLabel(L"卡顿时自动切中继"));
  assert(!hud.hasPanelHitLabel(L"自动切换强力P2P打洞"));
  assert(hud.hasPanelHitLabel(L"Relay HK"));
  assert(!hud.hasPanelHitLabel(L"修改房间"));
  assert(!hud.hasPanelText(L"房间"));

  // Switch transport to RELAY_ONLY -> P2P-only switches hide & pending bar appears.
  assert(hud.clickPanelItemForTest(L"服务器中继"));
  assert(!hud.hasPanelHitLabel(L"卡顿时自动切中继"));
  assert(hud.hasPanelHitLabel(L"还原"));
  assert(hud.hasPanelHitLabel(L"应用并重连"));

  // Revert hides pending bar and brings back P2P switches.
  assert(hud.clickPanelItemForTest(L"还原"));
  assert(!hud.hasPanelHitLabel(L"应用并重连"));
  assert(hud.hasPanelHitLabel(L"卡顿时自动切中继"));

  // Edit protocol -> RDP, toggle immediate P2P options, add rp-2 chip, then apply & reconnect.
  assert(hud.clickPanelItemForTest(L"RDP"));
  assert(hud.hasPanelHitLabel(L"RDP 直连"));
  assert(hud.clickPanelItemForTest(L"卡顿时自动切中继"));
  assert(applyNetCount == 1);
  assert(!lastApplied.reconnectNow);
  assert(lastApplied.hasAutoSwitchRelay && !lastApplied.autoSwitchRelay);

  assert(hud.clickPanelItemForTest(L"Relay SG"));
  assert(hud.clickPanelItemForTest(L"应用并重连"));
  assert(applyNetCount == 2);
  assert(lastApplied.reconnectNow);
  assert(lastApplied.hasSessionProtocol && lastApplied.sessionProtocol == "RDP");
  assert(lastApplied.hasTransportMode && lastApplied.transportMode == "P2P_FIRST");
  assert(lastApplied.hasAutoSwitchRelay && !lastApplied.autoSwitchRelay);
  assert(lastApplied.hasRelayPoolIds && lastApplied.relayPoolIds.size() == 2);

  // Re-open panel (APPLY_NETWORK_DRAFT closes it) and navigate via "P2P 设置" row to page 6.
  hud.openControlPanel();
  hud.setActiveTab(0);
  assert(hud.clickPanelItemForTest(L"P2P 设置"));
  assert(hud.hasPanelHitLabel(L"关闭"));
  assert(hud.hasPanelHitLabel(L"仅局域网"));
  assert(hud.hasPanelHitLabel(L"完整"));
  assert(hud.hasPanelHitLabel(L"自动"));
  assert(hud.hasPanelHitLabel(L"温和"));
  assert(hud.hasPanelHitLabel(L"强力"));
  assert(hud.clickPanelItemForTest(L"关闭"));
  assert(applyNetCount == 3);
  assert(!lastApplied.reconnectNow);
  assert(lastApplied.hasIdlePrewarmMode && lastApplied.idlePrewarmMode == "off");
  assert(hud.clickPanelItemForTest(L"自动"));
  assert(applyNetCount == 4);
  assert(!lastApplied.reconnectNow);
  assert(lastApplied.hasPunchStrength && lastApplied.punchStrength == "auto");
  assert(lastApplied.hasAggressivePunch && lastApplied.aggressivePunch);
  assert(hud.clickPanelItemForTest(L"温和"));
  assert(applyNetCount == 5);
  assert(!lastApplied.reconnectNow);
  assert(lastApplied.hasPunchStrength && lastApplied.punchStrength == "gentle");
  assert(lastApplied.hasAggressivePunch && !lastApplied.aggressivePunch);

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testViewOnlyHudAndInputBlocking() {
  using namespace ldq_viewer;

  // 1. Cursor handling helper yields standard arrow cursor when viewOnly is active.
  assert(DirectStreamHost::shouldHandleSetCursor(HTCLIENT, false, false, true, false));
  assert(!DirectStreamHost::shouldHandleSetCursor(HTCLIENT, false, false, true, true));

  // 2. DirectStreamHost blocks input window messages when setViewOnly(true) is active.
  DirectStreamHost dsHost;
  assert(!dsHost.isViewOnly());
  dsHost.setViewOnly(true);
  assert(dsHost.isViewOnly());
  LRESULT lres = 0;
  assert(!dsHost.handleWindowMessage(nullptr, WM_MOUSEMOVE, 0, MAKELPARAM(40, 40), lres, false));
  assert(!dsHost.handleWindowMessage(nullptr, WM_LBUTTONDOWN, MK_LBUTTON, MAKELPARAM(40, 40), lres, false));
  assert(!dsHost.handleWindowMessage(nullptr, WM_MOUSEWHEEL, MAKEWPARAM(0, WHEEL_DELTA), 0, lres, false));
  assert(!dsHost.handleWindowMessage(nullptr, WM_KEYDOWN, 'A', 0, lres, false));
  dsHost.setViewOnly(false);
  assert(!dsHost.isViewOnly());

  // 3. HudOverlay "仅观看" hero tile toggles viewOnly state & disables remote input chips.
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSW wc{};
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerViewOnlyTestOwner";
  ::RegisterClassW(&wc);

  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
      120, 120, 1280, 820, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  ViewerConfig cfg{};
  cfg.host = "127.0.0.1";
  cfg.port = 34890;
  cfg.sessionProtocol = "DIRECT_STREAM";
  cfg.hostOs = "windows";

  bool viewOnlyState = false;
  int toggleCount = 0;
  int winKeyCount = 0;
  int cadCount = 0;
  int clipCount = 0;
  int specialCount = 0;
  HudOverlay hud;
  HudCallbacks cb{};
  cb.onToggleViewOnly = [&]() {
    viewOnlyState = !viewOnlyState;
    ++toggleCount;
  };
  cb.onSendWinKey = [&]() { ++winKeyCount; };
  cb.onSendCtrlAltDel = [&]() { ++cadCount; };
  cb.onSyncClipboard = [&]() { ++clipCount; };
  cb.onSendSpecialAction = [&](uint8_t) { ++specialCount; };

  assert(hud.create(owner, hInst, std::move(cb)));
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false, false, false, 0, false, false, "", false, false);
  hud.openControlPanel();

  assert(hud.hasPanelHitLabel(L"仅观看"));
  assert(!hud.isViewOnlyForTest());
  assert(!hud.isPanelItemSelectedForTest(L"仅观看"));
  assert(hud.isPanelItemEnabledForTest(L"Win 键"));
  assert(hud.isPanelItemEnabledForTest(L"Ctrl+Alt+Del"));
  assert(hud.isPanelItemEnabledForTest(L"同步剪贴板"));

  assert(hud.clickPanelItemForTest(L"仅观看"));
  assert(toggleCount == 1);
  assert(viewOnlyState);
  assert(hud.isViewOnlyForTest());
  assert(hud.isPanelOpen());
  assert(hud.isPanelItemSelectedForTest(L"仅观看"));
  assert(!hud.isPanelItemEnabledForTest(L"Win 键"));
  assert(!hud.isPanelItemEnabledForTest(L"Ctrl+Alt+Del"));
  assert(hud.isPanelItemEnabledForTest(L"同步剪贴板"));

  // Disabled chips ignore clicks while clipboard sync keeps working.
  assert(!hud.clickPanelItemForTest(L"Win 键"));
  assert(!hud.clickPanelItemForTest(L"Ctrl+Alt+Del"));
  assert(winKeyCount == 0 && cadCount == 0);
  assert(hud.clickPanelItemForTest(L"同步剪贴板"));
  assert(clipCount == 1);

  // Android host chips also disable cleanly when view-only is active.
  hud.openControlPanel();
  cfg.hostOs = "android";
  hud.updateState(cfg, ViewerTelemetry{}, 1080, 2400, true, false, false, false, {}, false, false, false, 0, false, false, "", false, true);
  assert(!hud.isPanelItemEnabledForTest(L"返回"));
  assert(!hud.isPanelItemEnabledForTest(L"主页"));
  assert(!hud.isPanelItemEnabledForTest(L"多任务"));
  assert(!hud.isPanelItemEnabledForTest(L"锁屏"));
  assert(hud.isPanelItemEnabledForTest(L"同步剪贴板"));
  assert(!hud.clickPanelItemForTest(L"返回"));
  assert(specialCount == 0);

  // Toggle back off re-enables chips.
  assert(hud.clickPanelItemForTest(L"仅观看"));
  assert(!hud.isViewOnlyForTest());
  assert(hud.isPanelItemEnabledForTest(L"返回"));
  assert(hud.isPanelItemEnabledForTest(L"锁屏"));

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testSoftwareRenderAndNv12Simd(bool headless) {
  using namespace ldq_viewer::stream;

  // 1. Software back-buffer size calculation preserves aspect & eliminates upscaling waste.
  uint32_t outW = 0, outH = 0;
  computeSoftwareBackBufferSize(2800, 1752, 2560, 1440, 2560, 1440, outW, outH);
  assert(outW == 2560 && outH == 1602);
  AspectFitRect fit2k = computeAspectFitRect(static_cast<int>(outW), static_cast<int>(outH), 2560, 1440);
  assert(fit2k.w == 2560 && fit2k.h == 1440);

  computeSoftwareBackBufferSize(1280, 720, 2560, 1440, 2560, 1440, outW, outH);
  assert(outW == 1280 && outH == 720);

  computeSoftwareBackBufferSize(2800, 1752, 1920, 1080, 1920, 1080, outW, outH);
  assert(outW == 1920 && outH >= 1201 && outH <= 1202);
  AspectFitRect fit1080 = computeAspectFitRect(static_cast<int>(outW), static_cast<int>(outH), 1920, 1080);
  assert(fit1080.w == 1920 && fit1080.h == 1080);

  // 2. HEVC hardware capability check rejects software adapters.
  assert(!MfVideoDecoder::isHevcHardwareSupported(nullptr, nullptr, true));

  // 3. Verify SIMD (NEON/SSE2) convertNv12ToBgra matches scalar bit-for-bit and BT.709 float within <= 2 LSB.
  auto verifyNv12Case = [](uint32_t codedW, uint32_t codedH,
                           uint32_t cropX, uint32_t cropY,
                           uint32_t srcW, uint32_t srcH,
                           uint32_t yStride, uint32_t uvStride,
                           uint32_t dstW, uint32_t dstH,
                           uint32_t dstStride) {
    std::vector<uint8_t> yPlane(static_cast<size_t>(yStride) * codedH, 16);
    std::vector<uint8_t> uvPlane(static_cast<size_t>(uvStride) * (codedH / 2), 128);
    struct Pattern { uint8_t y, u, v; };
    const Pattern pats[] = {
        {16, 128, 128},   // black
        {235, 128, 128},  // white
        {63, 102, 240},   // BT.709 red
        {173, 42, 26},    // BT.709 green
        {32, 240, 118},   // BT.709 blue
        {255, 255, 255},  // high saturation clamp check
        {0, 0, 0},        // low saturation clamp check
    };
    for (uint32_t y = 0; y < codedH; ++y) {
      for (uint32_t x = 0; x < codedW; ++x) {
        size_t idx = ((x / 2) + y * 3) % (sizeof(pats) / sizeof(pats[0]));
        uint8_t val = static_cast<uint8_t>((pats[idx].y + (x * 5 + y * 3)) % 256);
        if (y < 4 && x < 14) {
          val = pats[x / 2].y;
        }
        yPlane[static_cast<size_t>(y) * yStride + x] = val;
        if ((y & 1U) == 0 && (x & 1U) == 0) {
          uint8_t u = pats[idx].u;
          uint8_t v = pats[idx].v;
          if (y < 4 && x < 14) {
            u = pats[x / 2].u;
            v = pats[x / 2].v;
          }
          uvPlane[static_cast<size_t>(y / 2) * uvStride + x] = u;
          uvPlane[static_cast<size_t>(y / 2) * uvStride + x + 1] = v;
        }
      }
    }

    std::vector<uint8_t> dstSimd(static_cast<size_t>(dstStride) * dstH, 0xAA);
    std::vector<uint8_t> dstScalar(static_cast<size_t>(dstStride) * dstH, 0xAA);
    convertNv12ToBgra(
        yPlane.data(), yStride, uvPlane.data(), uvStride,
        cropX, cropY, srcW, srcH,
        dstSimd.data(), dstStride, dstW, dstH);
    convertNv12ToBgraScalar(
        yPlane.data(), yStride, uvPlane.data(), uvStride,
        cropX, cropY, srcW, srcH,
        dstScalar.data(), dstStride, dstW, dstH);

    for (uint32_t y = 0; y < dstH; ++y) {
      const uint8_t* a = dstSimd.data() + static_cast<size_t>(y) * dstStride;
      const uint8_t* b = dstScalar.data() + static_cast<size_t>(y) * dstStride;
      assert(std::memcmp(a, b, static_cast<size_t>(dstW) * 4) == 0);
    }

    if (cropX == 0 && cropY == 0 && dstW == srcW && dstH == srcH && dstW >= 14 && dstH >= 2) {
      for (size_t i = 0; i < 5; ++i) {
        const double yf = (static_cast<double>(pats[i].y) - 16.0) * (255.0 / 219.0);
        const double uf = (static_cast<double>(pats[i].u) - 128.0) * (255.0 / 224.0);
        const double vf = (static_cast<double>(pats[i].v) - 128.0) * (255.0 / 224.0);
        const int refR = static_cast<int>(std::clamp(std::lround(yf + 1.5748 * vf), 0L, 255L));
        const int refG = static_cast<int>(std::clamp(std::lround(yf - 0.187324 * uf - 0.468124 * vf), 0L, 255L));
        const int refB = static_cast<int>(std::clamp(std::lround(yf + 1.8556 * uf), 0L, 255L));
        const uint8_t* px = dstSimd.data() + (i * 2) * 4;
        assert(std::abs(static_cast<int>(px[0]) - refB) <= 2);
        assert(std::abs(static_cast<int>(px[1]) - refG) <= 2);
        assert(std::abs(static_cast<int>(px[2]) - refR) <= 2);
        assert(px[3] == 255);
      }
    }
  };

  // Even 1:1 with non-16-multiple tail & padded stride
  verifyNv12Case(64, 32, 0, 0, 38, 18, 64, 64, 38, 18, 38 * 4 + 16);
  // Odd dimensions + non-zero even crop
  verifyNv12Case(64, 32, 4, 2, 37, 17, 72, 72, 37, 17, 37 * 4);
  // Odd crop fallback
  verifyNv12Case(64, 32, 3, 1, 35, 17, 64, 64, 35, 17, 35 * 4);
  // Downscale & upscale
  verifyNv12Case(128, 72, 0, 0, 128, 72, 128, 128, 64, 36, 64 * 4);
  verifyNv12Case(64, 36, 0, 0, 64, 36, 64, 64, 96, 54, 96 * 4);

  // 4. Adapter/Staging verification (offscreen WARP when headless, full HWND SwapChain when interactive).
  if (headless) {
    using Microsoft::WRL::ComPtr;
    const D3D_FEATURE_LEVEL levels[] = {
        D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_10_1, D3D_FEATURE_LEVEL_10_0};
    D3D_FEATURE_LEVEL lvl = D3D_FEATURE_LEVEL_11_0;
    ComPtr<ID3D11Device> dev;
    ComPtr<ID3D11DeviceContext> ctx;
    HRESULT hr = ::D3D11CreateDevice(
        nullptr, D3D_DRIVER_TYPE_WARP, nullptr, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
        levels, sizeof(levels) / sizeof(levels[0]), D3D11_SDK_VERSION, &dev, &lvl, &ctx);
    assert(SUCCEEDED(hr) && dev && ctx);

    ComPtr<IDXGIDevice> dxgiDev;
    ComPtr<IDXGIAdapter> adapter;
    ComPtr<IDXGIAdapter1> adapter1;
    DXGI_ADAPTER_DESC1 desc{};
    assert(SUCCEEDED(dev.As(&dxgiDev)) && SUCCEEDED(dxgiDev->GetAdapter(&adapter)));
    assert(SUCCEEDED(adapter.As(&adapter1)) && SUCCEEDED(adapter1->GetDesc1(&desc)));
    const bool isSw = ((desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0) ||
                      (desc.VendorId == 0x1414 && desc.DeviceId == 0x008C);
    assert(isSw);

    uint32_t bbW = 0, bbH = 0;
    computeSoftwareBackBufferSize(2800, 1752, 2560, 1440, 2560, 1440, bbW, bbH);
    assert(bbW == 2560 && bbH == 1602);

    D3D11_TEXTURE2D_DESC dd{};
    dd.Width = bbW;
    dd.Height = bbH;
    dd.MipLevels = 1;
    dd.ArraySize = 1;
    dd.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    dd.SampleDesc.Count = 1;
    dd.Usage = D3D11_USAGE_DEFAULT;
    dd.BindFlags = D3D11_BIND_RENDER_TARGET;
    ComPtr<ID3D11Texture2D> defaultTex;
    assert(SUCCEEDED(dev->CreateTexture2D(&dd, nullptr, &defaultTex)) && defaultTex);

    const uint32_t vw = 2560, vh = 1440, stride = 2624;
    std::vector<uint8_t> nv12Buf(static_cast<size_t>(stride) * (vh + vh / 2), 80);
    std::memset(nv12Buf.data() + static_cast<size_t>(stride) * vh, 128, static_cast<size_t>(stride) * (vh / 2));

    const uint32_t bgraStride = bbW * 4U;
    std::vector<uint8_t> swFrameBgra(static_cast<size_t>(bgraStride) * bbH, 0);
    AspectFitRect fit = computeAspectFitRect(static_cast<int>(bbW), static_cast<int>(bbH), vw, vh);
    uint8_t* videoDst = swFrameBgra.data() +
                        static_cast<size_t>(fit.y) * bgraStride +
                        static_cast<size_t>(fit.x) * 4;
    convertNv12ToBgra(nv12Buf.data(), stride, nv12Buf.data() + static_cast<size_t>(stride) * vh, stride,
                      0, 0, vw, vh, videoDst, bgraStride,
                      static_cast<uint32_t>(fit.w), static_cast<uint32_t>(fit.h));
    ctx->UpdateSubresource(defaultTex.Get(), 0, nullptr, swFrameBgra.data(), bgraStride, 0);
    ctx->Flush();
    return;
  }

  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQSwRendererSmokeTest";
  ::RegisterClassExW(&wc);
  HWND hw = ::CreateWindowExW(
      WS_EX_NOREDIRECTIONBITMAP, wc.lpszClassName, L"SwTest", WS_OVERLAPPEDWINDOW,
      40, 40, 2800, 1752, nullptr, nullptr, hInst, nullptr);
  assert(hw != nullptr);

  StreamRenderer sr;
  assert(sr.initialize(hw, 2800, 1752, true));
  assert(sr.isSoftwareAdapter());

  const uint32_t vw = 2560, vh = 1440, stride = 2624;
  DecodedVideoFrame frame{};
  frame.codedWidth = vw;
  frame.codedHeight = vh;
  frame.visibleWidth = vw;
  frame.visibleHeight = vh;
  frame.cpuStride = stride;
  frame.cpuNv12.resize(static_cast<size_t>(stride) * (vh + vh / 2), 80);
  std::memset(frame.cpuNv12.data() + static_cast<size_t>(stride) * vh, 128, static_cast<size_t>(stride) * (vh / 2));

  assert(sr.presentFrame(frame, vw, vh, vw, vh));
  assert(sr.backBufferWidth() == 2560 && sr.backBufferHeight() == 1602);
  AspectFitRect clientFit = sr.currentFitRect();
  assert(clientFit.w == 2800 && clientFit.h == 1575);

  std::vector<uint8_t> curRgba(16 * 16 * 4, 255);
  sr.updateCursorShape(curRgba.data(), 16, 16);
  sr.setCursorState(400, 300, 2, 2, true, vw, vh, vw, vh);
  assert(sr.presentCursorOrRepaint());
  assert(sr.presentFrame(frame, vw, vh, vw, vh));
  sr.updateCursorShape(nullptr, 0, 0);
  sr.resizeSwapChain(1280, 720);
  assert(sr.backBufferWidth() == 1280 && sr.backBufferHeight() == 720);
  assert(sr.presentFrame(frame, vw, vh, vw, vh));
  sr.shutdown();

  ::DestroyWindow(hw);
  ::UnregisterClassW(wc.lpszClassName, hInst);
}

void runSoftwareRenderBenchmark(bool headless) {
  using namespace ldq_viewer::stream;
  using Microsoft::WRL::ComPtr;
  const uint32_t vw = 2560, vh = 1440, stride = 2560;
  DecodedVideoFrame frame{};
  frame.codedWidth = vw;
  frame.codedHeight = vh;
  frame.visibleWidth = vw;
  frame.visibleHeight = vh;
  frame.cpuStride = stride;
  frame.cpuNv12.resize(static_cast<size_t>(stride) * (vh + vh / 2), 96);
  for (uint32_t y = 0; y < vh; ++y) {
    uint8_t* yr = frame.cpuNv12.data() + static_cast<size_t>(y) * stride;
    for (uint32_t x = 0; x < vw; ++x) {
      yr[x] = static_cast<uint8_t>(16 + ((x + y) & 127));
    }
  }
  std::vector<uint8_t> bgraScratch(static_cast<size_t>(vw) * vh * 4, 0);
  const uint8_t* yPtr = frame.cpuNv12.data();
  const uint8_t* uvPtr = yPtr + static_cast<size_t>(stride) * vh;

  // Warmup
  convertNv12ToBgra(yPtr, stride, uvPtr, stride, 0, 0, vw, vh, bgraScratch.data(), vw * 4, vw, vh);

  constexpr int kNewFrames = 60;
  auto t0 = std::chrono::steady_clock::now();
  for (int i = 0; i < kNewFrames; ++i) {
    convertNv12ToBgra(yPtr, stride, uvPtr, stride, 0, 0, vw, vh, bgraScratch.data(), vw * 4, vw, vh);
  }
  double convTotalMs = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t0).count();
  double avgConvertMs = convTotalMs / kNewFrames;

  // Offscreen Apples-to-Apples comparison on D3D11_DRIVER_TYPE_WARP (works in both Session 0 and desktop).
  const D3D_FEATURE_LEVEL levels[] = {
      D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_10_1, D3D_FEATURE_LEVEL_10_0};
  D3D_FEATURE_LEVEL lvl = D3D_FEATURE_LEVEL_11_0;
  ComPtr<ID3D11Device> dev;
  ComPtr<ID3D11DeviceContext> ctx;
  HRESULT hr = ::D3D11CreateDevice(
      nullptr, D3D_DRIVER_TYPE_WARP, nullptr, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
      levels, sizeof(levels) / sizeof(levels[0]), D3D11_SDK_VERSION, &dev, &lvl, &ctx);
  assert(SUCCEEDED(hr) && dev && ctx);

  ComPtr<IDXGIDevice> dxgiDev;
  ComPtr<IDXGIAdapter> adapter;
  ComPtr<IDXGIAdapter1> adapter1;
  DXGI_ADAPTER_DESC1 desc{};
  std::string adapterStr = "Microsoft Basic Render Driver";
  bool isSw = true;
  if (SUCCEEDED(dev.As(&dxgiDev)) && SUCCEEDED(dxgiDev->GetAdapter(&adapter)) &&
      SUCCEEDED(adapter.As(&adapter1)) && SUCCEEDED(adapter1->GetDesc1(&desc))) {
    char buf[256]{};
    ::WideCharToMultiByte(CP_UTF8, 0, desc.Description, -1, buf, sizeof(buf), nullptr, nullptr);
    adapterStr = buf;
    isSw = ((desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0) ||
           (desc.VendorId == 0x1414 && desc.DeviceId == 0x008C);
  }

  D3D11_QUERY_DESC qd{D3D11_QUERY_EVENT, 0};
  ComPtr<ID3D11Query> syncQuery;
  assert(SUCCEEDED(dev->CreateQuery(&qd, &syncQuery)) && syncQuery);
  auto waitGpuDone = [&]() {
    ctx->End(syncQuery.Get());
    ctx->Flush();
    while (ctx->GetData(syncQuery.Get(), nullptr, 0, 0) == S_FALSE) {
      ::SwitchToThread();
    }
  };

  // New Path offscreen: 2560x1602 cached CPU BGRA buffer -> SIMD convert -> UpdateSubresource -> DEFAULT RT
  uint32_t newW = 0, newH = 0;
  computeSoftwareBackBufferSize(2800, 1752, vw, vh, vw, vh, newW, newH);
  D3D11_TEXTURE2D_DESC ddNew{};
  ddNew.Width = newW;
  ddNew.Height = newH;
  ddNew.MipLevels = 1;
  ddNew.ArraySize = 1;
  ddNew.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
  ddNew.SampleDesc.Count = 1;
  ddNew.Usage = D3D11_USAGE_DEFAULT;
  ddNew.BindFlags = D3D11_BIND_RENDER_TARGET;
  ComPtr<ID3D11Texture2D> newDst;
  assert(SUCCEEDED(dev->CreateTexture2D(&ddNew, nullptr, &newDst)) && newDst);

  const uint32_t newStride = newW * 4U;
  std::vector<uint8_t> swFrameBgra(static_cast<size_t>(newStride) * newH, 0);
  AspectFitRect newFit = computeAspectFitRect(static_cast<int>(newW), static_cast<int>(newH), vw, vh);
  Nv12SwScaleScratch scBench{};
  auto runNewOne = [&]() {
    uint8_t* dst = swFrameBgra.data() +
                   static_cast<size_t>(newFit.y) * newStride +
                   static_cast<size_t>(newFit.x) * 4;
    convertNv12ToBgra(yPtr, stride, uvPtr, stride, 0, 0, vw, vh,
                      dst, newStride,
                      static_cast<uint32_t>(newFit.w), static_cast<uint32_t>(newFit.h), &scBench);
    ctx->UpdateSubresource(newDst.Get(), 0, nullptr, swFrameBgra.data(), newStride, 0);
    waitGpuDone();
  };
  runNewOne();  // warmup
  auto tNew0 = std::chrono::steady_clock::now();
  for (int i = 0; i < kNewFrames; ++i) {
    runNewOne();
  }
  double avgOffscreenNewMs =
      std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - tNew0).count() / kNewFrames;

  // Old Path offscreen: 2560x1440 NV12 STAGING -> CopyResource -> 2800x1752 Clear + WARP bilinear kNv12PS Draw(4,0)
  using D3DCompileFn = HRESULT(WINAPI*)(
      LPCVOID, SIZE_T, LPCSTR, const void*, void*, LPCSTR, LPCSTR, UINT, UINT, ID3DBlob**, ID3DBlob**);
  HMODULE d3dComp = ::LoadLibraryW(L"d3dcompiler_47.dll");
  assert(d3dComp != nullptr);
  auto pCompile = reinterpret_cast<D3DCompileFn>(::GetProcAddress(d3dComp, "D3DCompile"));
  assert(pCompile != nullptr);
  const char* kBenchVS =
      "cbuffer CB : register(b0){float4 p;float4 u;};"
      "struct O{float4 pos:SV_POSITION;float2 uv:TEXCOORD0;};"
      "O main(uint v:SV_VertexID){O o;float2 c=float2((v==1||v==3)?1.0:0.0,(v==2||v==3)?1.0:0.0);"
      "o.pos=float4(lerp(p.x,p.z,c.x),lerp(p.y,p.w,c.y),0,1);o.uv=lerp(u.xy,u.zw,c);return o;}";
  const char* kBenchPS =
      "Texture2D<float> texY:register(t0);Texture2D<float2> texUV:register(t1);SamplerState s0:register(s0);"
      "float4 main(float4 p:SV_POSITION,float2 uv:TEXCOORD0):SV_TARGET{"
      "float y=(texY.Sample(s0,uv)-(16.0/255.0))*(255.0/219.0);"
      "float2 c=(texUV.Sample(s0,uv)-(128.0/255.0))*(255.0/224.0);"
      "return float4(saturate(float3(y+1.5748*c.y,y-0.187324*c.x-0.468124*c.y,y+1.8556*c.x)),1.0);}";
  ComPtr<ID3DBlob> vsBlob, psBlob, errBlob;
  assert(SUCCEEDED(pCompile(kBenchVS, std::strlen(kBenchVS), nullptr, nullptr, nullptr, "main", "vs_4_0", 0, 0, &vsBlob, &errBlob)));
  assert(SUCCEEDED(pCompile(kBenchPS, std::strlen(kBenchPS), nullptr, nullptr, nullptr, "main", "ps_4_0", 0, 0, &psBlob, &errBlob)));
  ComPtr<ID3D11VertexShader> vs;
  ComPtr<ID3D11PixelShader> ps;
  assert(SUCCEEDED(dev->CreateVertexShader(vsBlob->GetBufferPointer(), vsBlob->GetBufferSize(), nullptr, &vs)));
  assert(SUCCEEDED(dev->CreatePixelShader(psBlob->GetBufferPointer(), psBlob->GetBufferSize(), nullptr, &ps)));

  D3D11_TEXTURE2D_DESC nvDesc{};
  nvDesc.Width = vw;
  nvDesc.Height = vh;
  nvDesc.MipLevels = 1;
  nvDesc.ArraySize = 1;
  nvDesc.Format = DXGI_FORMAT_NV12;
  nvDesc.SampleDesc.Count = 1;
  nvDesc.Usage = D3D11_USAGE_DEFAULT;
  nvDesc.BindFlags = D3D11_BIND_SHADER_RESOURCE;
  ComPtr<ID3D11Texture2D> nvTex, nvStg;
  assert(SUCCEEDED(dev->CreateTexture2D(&nvDesc, nullptr, &nvTex)));
  nvDesc.Usage = D3D11_USAGE_STAGING;
  nvDesc.BindFlags = 0;
  nvDesc.CPUAccessFlags = D3D11_CPU_ACCESS_WRITE;
  assert(SUCCEEDED(dev->CreateTexture2D(&nvDesc, nullptr, &nvStg)));

  D3D11_SHADER_RESOURCE_VIEW_DESC ySrvDesc{};
  ySrvDesc.Format = DXGI_FORMAT_R8_UNORM;
  ySrvDesc.ViewDimension = D3D11_SRV_DIMENSION_TEXTURE2D;
  ySrvDesc.Texture2D.MipLevels = 1;
  D3D11_SHADER_RESOURCE_VIEW_DESC uvSrvDesc{};
  uvSrvDesc.Format = DXGI_FORMAT_R8G8_UNORM;
  uvSrvDesc.ViewDimension = D3D11_SRV_DIMENSION_TEXTURE2D;
  uvSrvDesc.Texture2D.MipLevels = 1;
  ComPtr<ID3D11ShaderResourceView> srvY, srvUV;
  assert(SUCCEEDED(dev->CreateShaderResourceView(nvTex.Get(), &ySrvDesc, &srvY)));
  assert(SUCCEEDED(dev->CreateShaderResourceView(nvTex.Get(), &uvSrvDesc, &srvUV)));

  D3D11_TEXTURE2D_DESC oldRtDesc{};
  oldRtDesc.Width = 2800;
  oldRtDesc.Height = 1752;
  oldRtDesc.MipLevels = 1;
  oldRtDesc.ArraySize = 1;
  oldRtDesc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
  oldRtDesc.SampleDesc.Count = 1;
  oldRtDesc.Usage = D3D11_USAGE_DEFAULT;
  oldRtDesc.BindFlags = D3D11_BIND_RENDER_TARGET;
  ComPtr<ID3D11Texture2D> oldRtTex;
  ComPtr<ID3D11RenderTargetView> oldRtv;
  assert(SUCCEEDED(dev->CreateTexture2D(&oldRtDesc, nullptr, &oldRtTex)));
  assert(SUCCEEDED(dev->CreateRenderTargetView(oldRtTex.Get(), nullptr, &oldRtv)));

  D3D11_SAMPLER_DESC sampDesc{};
  sampDesc.Filter = D3D11_FILTER_MIN_MAG_MIP_LINEAR;
  sampDesc.AddressU = D3D11_TEXTURE_ADDRESS_CLAMP;
  sampDesc.AddressV = D3D11_TEXTURE_ADDRESS_CLAMP;
  sampDesc.AddressW = D3D11_TEXTURE_ADDRESS_CLAMP;
  sampDesc.MaxLOD = D3D11_FLOAT32_MAX;
  ComPtr<ID3D11SamplerState> samp;
  assert(SUCCEEDED(dev->CreateSamplerState(&sampDesc, &samp)));

  struct BenchCB { float pos[4]; float uv[4]; } cbData{{-1.0f, 0.8f, 1.0f, -0.8f}, {0.0f, 0.0f, 1.0f, 1.0f}};
  D3D11_BUFFER_DESC cbd{sizeof(cbData), D3D11_USAGE_DEFAULT, D3D11_BIND_CONSTANT_BUFFER, 0, 0, 0};
  D3D11_SUBRESOURCE_DATA cbInit{&cbData, 0, 0};
  ComPtr<ID3D11Buffer> cb;
  assert(SUCCEEDED(dev->CreateBuffer(&cbd, &cbInit, &cb)));

  const size_t nvRows = vh + vh / 2;
  auto runOldOne = [&]() {
    D3D11_MAPPED_SUBRESOURCE mapped{};
    assert(SUCCEEDED(ctx->Map(nvStg.Get(), 0, D3D11_MAP_WRITE, 0, &mapped)) && mapped.pData);
    uint8_t* dst = static_cast<uint8_t*>(mapped.pData);
    for (size_t r = 0; r < nvRows; ++r) {
      std::memcpy(dst + r * mapped.RowPitch, yPtr + r * stride, vw);
    }
    ctx->Unmap(nvStg.Get(), 0);
    ctx->CopyResource(nvTex.Get(), nvStg.Get());

    const float clearColor[4] = {0.03f, 0.03f, 0.04f, 1.0f};
    ctx->ClearRenderTargetView(oldRtv.Get(), clearColor);
    D3D11_VIEWPORT vp{0.0f, 0.0f, 2800.0f, 1752.0f, 0.0f, 1.0f};
    ctx->RSSetViewports(1, &vp);
    ID3D11RenderTargetView* rtvs[1] = {oldRtv.Get()};
    ctx->OMSetRenderTargets(1, rtvs, nullptr);
    ctx->IASetInputLayout(nullptr);
    ctx->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLESTRIP);
    ctx->VSSetShader(vs.Get(), nullptr, 0);
    ID3D11Buffer* cbs[1] = {cb.Get()};
    ctx->VSSetConstantBuffers(0, 1, cbs);
    ctx->PSSetShader(ps.Get(), nullptr, 0);
    ID3D11SamplerState* sams[1] = {samp.Get()};
    ctx->PSSetSamplers(0, 1, sams);
    ID3D11ShaderResourceView* srvs[2] = {srvY.Get(), srvUV.Get()};
    ctx->PSSetShaderResources(0, 2, srvs);
    ctx->Draw(4, 0);
    waitGpuDone();
  };
  constexpr int kOldFrames = 30;
  runOldOne();  // warmup
  auto tOld0 = std::chrono::steady_clock::now();
  for (int i = 0; i < kOldFrames; ++i) {
    runOldOne();
  }
  double avgOffscreenOldMs =
      std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - tOld0).count() / kOldFrames;
  vsBlob.Reset();
  psBlob.Reset();
  errBlob.Reset();
  ::FreeLibrary(d3dComp);

  std::printf("[bench-offscreen] adapter=\"%s\" sw=%d backBuf=%ux%u convert_2560x1440_avg=%.2fms (%.1f fps) offscreen_new_avg=%.2fms (%.1f fps) offscreen_old_warp_avg=%.2fms (%.1f fps) speedup=%.2fx\n",
              adapterStr.c_str(),
              isSw ? 1 : 0,
              newW, newH,
              avgConvertMs, 1000.0 / std::max(0.01, avgConvertMs),
              avgOffscreenNewMs, 1000.0 / std::max(0.01, avgOffscreenNewMs),
              avgOffscreenOldMs, 1000.0 / std::max(0.01, avgOffscreenOldMs),
              avgOffscreenOldMs / std::max(0.01, avgOffscreenNewMs));
  std::fflush(stdout);

  if (!headless) {
    HINSTANCE hInst = ::GetModuleHandleW(nullptr);
    WNDCLASSEXW wc{};
    wc.cbSize = sizeof(wc);
    wc.lpfnWndProc = ::DefWindowProcW;
    wc.hInstance = hInst;
    wc.lpszClassName = L"LDQSwRendererBench";
    ::RegisterClassExW(&wc);
    HWND hw = ::CreateWindowExW(
        WS_EX_NOREDIRECTIONBITMAP, wc.lpszClassName, L"Bench", WS_OVERLAPPEDWINDOW,
        0, 0, 2800, 1752, nullptr, nullptr, hInst, nullptr);
    assert(hw != nullptr);

    StreamRenderer sr;
    if (!sr.initialize(hw, 2800, 1752, true)) {
      std::fprintf(stderr, "[bench] StreamRenderer::initialize failed!\n");
      ::DestroyWindow(hw);
      ::UnregisterClassW(wc.lpszClassName, hInst);
      std::abort();
    }
    if (!sr.presentFrame(frame, vw, vh, vw, vh)) {
      std::fprintf(stderr, "[bench] StreamRenderer::presentFrame warmup failed!\n");
      std::abort();
    }
    auto t1 = std::chrono::steady_clock::now();
    for (int i = 0; i < kNewFrames; ++i) {
      if (!sr.presentFrame(frame, vw, vh, vw, vh)) {
        std::fprintf(stderr, "[bench] StreamRenderer::presentFrame failed at i=%d!\n", i);
        std::abort();
      }
    }
    double presTotalMs = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t1).count();
    double avgPresentMs = presTotalMs / kNewFrames;

    std::printf("[bench-window] adapter=\"%s\" sw=%d backBuf=%ux%u present_2800x1752_avg=%.2fms (%.1f fps)\n",
                sr.adapterName().c_str(),
                sr.isSoftwareAdapter() ? 1 : 0,
                sr.backBufferWidth(),
                sr.backBufferHeight(),
                avgPresentMs,
                1000.0 / std::max(0.01, avgPresentMs));
    std::fflush(stdout);

    sr.shutdown();
    ::DestroyWindow(hw);
    ::UnregisterClassW(wc.lpszClassName, hInst);
  }
}

void testMultiDisplayProtocolAndHud() {
  // 1. MSG_DISPLAY_LIST parsing & MSG_SELECT_DISPLAY encoding.
  const std::string listJson =
      R"({"activeDisplayId":"vdd","displays":[{"id":"vdd","name":"虚拟显示器","isVirtual":true,"isPrimary":true,"width":2560,"height":1600,"nativeWidth":2560,"nativeHeight":1600,"scalePercent":150,"nativeScalePercent":150,"refreshRate":60,"modes":[]},{"id":"win:DISPLAY#DELA1D2#5","name":"DELL U2723QE","isVirtual":false,"isPrimary":false,"width":3840,"height":2160,"nativeWidth":3840,"nativeHeight":2160,"scalePercent":150,"nativeScalePercent":150,"refreshRate":60,"modes":[{"w":3840,"h":2160},{"w":2560,"h":1440},{"w":1920,"h":1080}]}]})";
  HostDisplayList parsed{};
  assert(parseDisplayList(reinterpret_cast<const uint8_t*>(listJson.data()), listJson.size(), parsed));
  assert(parsed.activeDisplayId == "vdd");
  assert(parsed.displays.size() == 2);
  assert(parsed.displays[1].id == "win:DISPLAY#DELA1D2#5");
  assert(parsed.displays[1].name == "DELL U2723QE");
  assert(!parsed.displays[1].isVirtual);
  assert(parsed.displays[1].modes.size() == 3);
  assert(parsed.displays[1].modes[1].width == 2560 && parsed.displays[1].modes[1].height == 1440);

  auto selBytes = encodeSelectDisplay("win:DISPLAY#DELA1D2#5", 2561, 1441, 125);
  std::string selStr(selBytes.begin(), selBytes.end());
  assert(selStr.find(R"("displayId":"win:DISPLAY#DELA1D2#5")") != std::string::npos);
  assert(selStr.find(R"("width":2560)") != std::string::npos);
  assert(selStr.find(R"("height":1440)") != std::string::npos);
  assert(selStr.find(R"("scalePercent":125)") != std::string::npos);

  // 2. ViewerConfig JSON roundtrip with selectedDisplayId + displayOverrides.
  ViewerConfig cfg{};
  const std::string initJson =
      R"({"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","sessionProtocol":"DIRECT_STREAM","width":2560,"height":1600,"scalePercent":150,"useVirtualDisplay":true,"privacyScreen":false,"selectedDisplayId":"win:DISPLAY#DELA1D2#5","displayOverrides":{"win:DISPLAY#DELA1D2#5":{"width":2560,"height":1440,"scalePercent":125}}})";
  assert(parseViewerConfigJson(initJson, cfg));
  assert(cfg.selectedDisplayId == "win:DISPLAY#DELA1D2#5");
  auto ov = cfg.overrideForDisplay("win:DISPLAY#DELA1D2#5");
  assert(ov.width == 2560 && ov.height == 1440 && ov.scalePercent == 125);
  cfg.setDisplayOverride("win:DISPLAY#DELA1D2#5", 0, 0, 0);
  assert(cfg.displayOverrides.empty());

  // 3. HUD Page 1 ("显示与画质") display selector + physical display res/scale controls.
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSW wc{};
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LDQViewerMultiDispTestOwner";
  ::RegisterClassW(&wc);
  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"Owner", WS_OVERLAPPEDWINDOW,
      100, 100, 1280, 860, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);
  ::ShowWindow(owner, SW_SHOWNA);

  std::string selectedDispCb;
  std::string physDispCb;
  int physW = -1, physH = -1, physSc = -1;
  HudCallbacks cb{};
  cb.onSelectDisplay = [&](const std::string& id) { selectedDispCb = id; };
  cb.onApplyPhysicalDisplay = [&](const std::string& id, int w, int h, int sc) {
    physDispCb = id;
    physW = w;
    physH = h;
    physSc = sc;
  };
  HudOverlay hud;
  assert(hud.create(owner, hInst, std::move(cb)));
  hud.updateState(cfg, ViewerTelemetry{}, 2560, 1600, true, false, false, false, {}, false);
  hud.updateDisplayList(parsed);
  hud.openControlPanel();
  hud.setActiveTab(1);

  assert(hud.hasPanelHitLabel(L"虚拟显示器 (主) · 2560×1600"));
  assert(hud.hasPanelHitLabel(L"DELL U2723QE · 3840×2160"));
  // Switch to physical display DELL U2723QE.
  assert(hud.clickPanelItemForTest(L"DELL U2723QE · 3840×2160"));
  assert(selectedDispCb == "win:DISPLAY#DELA1D2#5");
  // Physical display defaults to native resolution and scale sublabels.
  assert(hud.panelHitSubLabelForTest(L"分辨率") == L"默认 (3840×2160)");
  assert(hud.panelHitSubLabelForTest(L"显示缩放") == L"默认 (150%)");
  // Expand resolution picker and choose 跟随窗口 (followWindow).
  assert(hud.clickPanelItemForTest(L"分辨率"));
  assert(hud.hasPanelHitLabel(L"跟随窗口"));
  assert(hud.clickPanelItemForTest(L"跟随窗口"));
  assert(physDispCb == "win:DISPLAY#DELA1D2#5" && physW == -1 && physH == -1 && physSc == 0);
  // Expand scale picker and choose 125% — followWindow must be preserved.
  assert(hud.clickPanelItemForTest(L"显示缩放"));
  assert(hud.clickPanelItemForTest(L"125%"));
  assert(physDispCb == "win:DISPLAY#DELA1D2#5" && physW == -1 && physH == -1 && physSc == 125);
  // Switch from 跟随窗口 to fixed 2560×1440.
  assert(hud.clickPanelItemForTest(L"分辨率"));
  assert(hud.clickPanelItemForTest(L"2560×1440"));
  assert(physDispCb == "win:DISPLAY#DELA1D2#5" && physW == 2560 && physH == 1440 && physSc == 125);

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

void testUiFontProtocolAndHud() {
  ViewerConfig cfg;
  assert(parseViewerConfigJson(
      R"({"ctrlAddr":"127.0.0.1:1234","uiFont":"  \"PingFang SC\";{} ","themeMode":"light","lightTheme":true})",
      cfg));
  assert(cfg.uiFont == "PingFang SC");

  ControlMessage setFontMsg;
  assert(parseControlMessageJson(R"({"cmd":"set_font","uiFont":"  MiSans  "})", setFontMsg));
  assert(setFontMsg.cmd == "set_font");
  assert(setFontMsg.hasUiFont);
  assert(setFontMsg.uiFont == "MiSans");

  ControlMessage resetStatsMsg;
  assert(parseControlMessageJson(R"({"cmd":"stats","connected":true,"uiFont":""})", resetStatsMsg));
  assert(resetStatsMsg.telemetry.hasUiFont);
  assert(resetStatsMsg.telemetry.uiFont.empty());

  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
  HINSTANCE hInst = ::GetModuleHandleW(nullptr);
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.lpfnWndProc = ::DefWindowProcW;
  wc.hInstance = hInst;
  wc.lpszClassName = L"LdqUiFontHudTestWnd";
  ::RegisterClassExW(&wc);
  HWND owner = ::CreateWindowExW(
      0, wc.lpszClassName, L"font-test", WS_OVERLAPPEDWINDOW,
      100, 100, 800, 600, nullptr, nullptr, hInst, nullptr);
  assert(owner != nullptr);

  HudOverlay hud;
  assert(hud.create(owner, hInst, HudCallbacks{}));
  hud.setUiFont("Microsoft YaHei UI");
  assert(hud.uiFontForTest() == "Microsoft YaHei UI");
  ViewerTelemetry tm;
  tm.connected = true;
  cfg.uiFont = "PingFang SC";
  hud.updateState(cfg, tm, 800, 600, true, false, false, false, "");
  assert(hud.uiFontForTest() == "PingFang SC");
  hud.setUiFont("PingFang SC");
  assert(hud.uiFontForTest() == "PingFang SC");
  cfg.relayPool = {
      {"r1", "阿里云香港", "relay-hk3.ldqio.com:34880", true},
      {"r2", "AWS 新加坡", "relay-sg2.ldqio.com:34880", true},
      {"r3", "LDQ免费P2P节点-1", "p2p-1.ldqio.com:34880", true},
  };
  cfg.relayPoolIds = {};
  hud.updateState(cfg, tm, 800, 600, true, false, false, false, "");
  hud.openControlPanel();
  hud.setActiveTab(3);
  assert(hud.clickPanelItemForTest(L"协议与通道参数"));
  const int awsUnselectedW = hud.panelHitWidthForTest(L"AWS 新加坡");
  assert(awsUnselectedW > 0);
  assert(!hud.isPanelItemSelectedForTest(L"AWS 新加坡"));
  assert(hud.clickPanelItemForTest(L"AWS 新加坡"));
  assert(hud.isPanelItemSelectedForTest(L"AWS 新加坡"));
  assert(hud.panelHitWidthForTest(L"AWS 新加坡") == awsUnselectedW);

  hud.setUiFont("");
  assert(hud.uiFontForTest().empty());
  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

}  // namespace

int main(int argc, char** argv) {
  bool headless = false;
  bool runBench = false;
  for (int i = 1; i < argc; ++i) {
    if (std::string(argv[i]) == "--headless") {
      headless = true;
    } else if (std::string(argv[i]) == "--bench") {
      runBench = true;
    }
  }

  testMicrophoneSession();
  testStreamConfigAndPackets();
  testCoordinateMappingAndClipboard();
  testH264DecoderInitialization();
  testH264DecoderZeroBufferingLatency();
  testSoftwareRenderAndNv12Simd(headless);
  if (!headless) {
    testViewerJsonAndLoopbackFraming();
    testHudFormatAndGeometry();
    testShortcutEscapeHotkeys();
    testCtrlAltTemporarySuspendChord();
    testDirectStreamImeAndShiftInterception();
    testFocusEligibilityAndKeyboardGuard();
    testFullscreenHudZOrderAboveOwner();
    testHudDemotesBelowForeignWindowWhenNotForeground();
    testRemoteCursorNormalizationAndNativeHcursor();
    testDynamicWindowResolutionHelpers();
    testHudControlPanelSubLabels();
    testFixedResolutionAspectWindowLock();
    testFloatingWindowAndOrientationParity();
    testHostUpdatingModalAndProtocolJson();
    testPortForwardHudAndJson();
    testFileTransferHudAndProtocolJson();
    testSessionEndedProtocolAndHud();
    testNetworkChannelConfigHudAndJson();
    testViewOnlyHudAndInputBlocking();
    testMultiDisplayProtocolAndHud();
    testUiFontProtocolAndHud();
    {
      // Video encoder selection protocol & HUD Page 1 checks.
      const std::string encListJson =
          R"({"preferredEncoder":"gpu:intel","activeEncoder":"gpu:intel","activeEncoderName":"Intel Quick Sync","activeCodec":"HEVC","activeIsHardware":true,"cpuAvailable":true,"hardwareEncoders":[{"id":"gpu:nvidia","vendor":"nvidia","adapterName":"NVIDIA GeForce GTX 1070","supportsHevc":true,"supportsH264":true},{"id":"gpu:intel","vendor":"intel","adapterName":"Intel(R) HD Graphics 630","supportsHevc":true,"supportsH264":true}]})";
      HostEncoderList parsedEnc{};
      assert(parseEncoderList(reinterpret_cast<const uint8_t*>(encListJson.data()), encListJson.size(), parsedEnc));
      assert(parsedEnc.detected && parsedEnc.cpuAvailable);
      assert(parsedEnc.preferredEncoder == "gpu:intel" && parsedEnc.activeCodec == "HEVC");
      assert(parsedEnc.hardwareEncoders.size() == 2);
      assert(parsedEnc.hardwareEncoders[0].id == "gpu:nvidia");

      auto encMsg = encodeSetVideoEncoder("SW");
      std::string encStr(encMsg.begin(), encMsg.end());
      assert(encStr == R"({"encoder":"cpu"})");
      auto autoMsg = encodeSetVideoEncoder("auto");
      std::string autoStr(autoMsg.begin(), autoMsg.end());
      assert(autoStr == R"({"encoder":""})");
      auto vaapiMsg = encodeSetVideoEncoder("vaapi");
      std::string vaapiStr(vaapiMsg.begin(), vaapiMsg.end());
      assert(vaapiStr == R"({"encoder":"gpu:vaapi"})");
      assert(normalizeViewerVideoEncoder("VAAPI") == "gpu:vaapi");

      ViewerConfig vcfg{};
      const std::string initEncJson =
          R"({"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","hostOs":"windows","sessionProtocol":"DIRECT_STREAM","videoEncoder":"gpu:nvidia","hostVideoEncoders":{"supported":true,"detected":true,"cpuAvailable":true,"hardwareEncoders":[{"id":"gpu:nvidia","vendor":"nvidia","adapterName":"NVIDIA GeForce GTX 1070"}]}})";
      assert(parseViewerConfigJson(initEncJson, vcfg));
      assert(vcfg.videoEncoder == "gpu:nvidia");
      assert(vcfg.hostVideoEncoders.detected && vcfg.hostVideoEncoders.hardwareEncoders.size() == 1);
      HostVideoEncoderCapabilities roundTripCaps{};
      const std::string serCaps = serializeVideoEncoderCapabilitiesJson(vcfg.hostVideoEncoders);
      parseVideoEncoderCapabilitiesJson(serCaps, roundTripCaps);
      assert(videoEncoderCapabilitiesEqual(vcfg.hostVideoEncoders, roundTripCaps));

      HRESULT hrCo2 = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
      HINSTANCE hInst2 = ::GetModuleHandleW(nullptr);
      WNDCLASSW wc2{};
      wc2.lpfnWndProc = ::DefWindowProcW;
      wc2.hInstance = hInst2;
      wc2.lpszClassName = L"LDQViewerEncTestOwner";
      ::RegisterClassW(&wc2);
      HWND owner2 = ::CreateWindowExW(
          0, wc2.lpszClassName, L"EncOwner", WS_OVERLAPPEDWINDOW,
          100, 100, 1280, 860, nullptr, nullptr, hInst2, nullptr);
      assert(owner2 != nullptr);
      ::ShowWindow(owner2, SW_SHOWNA);

      std::string pickedEnc;
      HudCallbacks ecb{};
      ecb.onApplyVideoEncoder = [&](const std::string& e) {
        pickedEnc = e;
      };
      HudOverlay ehud;
      assert(ehud.create(owner2, hInst2, std::move(ecb)));
      ehud.updateState(vcfg, ViewerTelemetry{}, 1920, 1080, true, false, false, false, {}, false);
      ehud.updateEncoderList(parsedEnc);
      ehud.openControlPanel();
      ehud.setActiveTab(1);
      assert(ehud.hasPanelText(L"编码设备"));
      assert(!ehud.hasPanelText(L"采集模式"));
      assert(ehud.hasPanelHitLabel(L"显卡编码优先 (自动)"));
      assert(ehud.hasPanelHitLabel(L"NVIDIA GeForce GTX 1070"));
      assert(ehud.hasPanelHitLabel(L"CPU 软件编码"));
      assert(!ehud.hasPanelHitLabel(L"DXGI 流畅优先"));
      assert(!ehud.hasPanelHitLabel(L"GDI 免占独显"));
      assert(ehud.clickPanelItemForTest(L"CPU 软件编码"));
      assert(pickedEnc == "cpu");
      assert(ehud.clickPanelItemForTest(L"NVIDIA GeForce GTX 1070"));
      assert(pickedEnc == "gpu:nvidia");
      ehud.destroy();
      ::DestroyWindow(owner2);
      ::UnregisterClassW(wc2.lpszClassName, hInst2);
      if (SUCCEEDED(hrCo2)) ::CoUninitialize();

      // Android floating keyboard button (IME switch) protocol, geometry, and HUD checks.
      const uint8_t imeOnlyFrame[7] = {CARET_FLAG_IME_SHOWN, 0, 0, 0, 0, 0, 0};
      CaretPosPacket imeOnly{};
      assert(parseCaretPos(imeOnlyFrame, sizeof(imeOnlyFrame), imeOnly));
      assert(!imeOnly.valid && imeOnly.imeShown);

      const uint8_t imeAndCaretFrame[7] = {CARET_FLAG_VALID | CARET_FLAG_IME_SHOWN, 0x00, 0x64, 0x00, 0xC8, 0x00, 0x1E};
      CaretPosPacket imeBoth{};
      assert(parseCaretPos(imeAndCaretFrame, sizeof(imeAndCaretFrame), imeBoth));
      assert(imeBoth.valid && imeBoth.imeShown && imeBoth.x == 100 && imeBoth.y == 200 && imeBoth.height == 30);

      HudRect capMidBtn = hud_fmt::computeRightCapsuleRect(0, 0, 1080, 1920, 40, 40, 0.5f, 96);
      HudRect kbBelow = hud_fmt::computeRightImeSwitchButtonRect(0, 0, 1080, 1920, capMidBtn, 40, 96);
      assert(kbBelow.x == capMidBtn.x);
      assert(kbBelow.y == capMidBtn.y + capMidBtn.h + 8);
      assert(kbBelow.w == 40 && kbBelow.h == 40);

      HudRect capAtBottom = hud_fmt::computeRightCapsuleRect(0, 0, 1080, 1920, 40, 40, 1.0f, 96);
      HudRect kbFlippedAbove = hud_fmt::computeRightImeSwitchButtonRect(0, 0, 1080, 1920, capAtBottom, 40, 96);
      assert(kbFlippedAbove.y == capAtBottom.y - 8 - 40);

      HRESULT hrCo3 = ::CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED);
      HINSTANCE hInst3 = ::GetModuleHandleW(nullptr);
      WNDCLASSW wc3{};
      wc3.lpfnWndProc = ::DefWindowProcW;
      wc3.hInstance = hInst3;
      wc3.lpszClassName = L"LDQViewerImeSwitchTestOwner";
      ::RegisterClassW(&wc3);
      HWND owner3 = ::CreateWindowExW(
          0, wc3.lpszClassName, L"ImeSwitchOwner", WS_OVERLAPPEDWINDOW,
          100, 100, 900, 1200, nullptr, nullptr, hInst3, nullptr);
      assert(owner3 != nullptr);
      ::ShowWindow(owner3, SW_SHOWNA);

      ViewerConfig acfg{};
      acfg.hostOs = "android";
      acfg.sessionProtocol = "DIRECT_STREAM";
      uint8_t sentSpecial = 0;
      int specialCount = 0;
      HudCallbacks acb{};
      acb.onSendSpecialAction = [&](uint8_t act) {
        sentSpecial = act;
        specialCount++;
      };
      HudOverlay ahud;
      assert(ahud.create(owner3, hInst3, std::move(acb)));
      ahud.updateState(acfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false);
      assert(!ahud.isImeSwitchButtonVisible());
      assert(::IsWindowVisible(ahud.imeSwitchWindow()) == FALSE);

      ahud.setRemoteImeShown(true);
      assert(ahud.isImeSwitchButtonVisible());
      assert(::IsWindowVisible(ahud.imeSwitchWindow()) == TRUE);
      RECT capRect{}, kbRect{};
      assert(::GetWindowRect(ahud.capsuleWindow(), &capRect));
      assert(::GetWindowRect(ahud.imeSwitchWindow(), &kbRect));
      assert(kbRect.top > capRect.bottom);
      assert(kbRect.right == capRect.right);

      assert(ahud.clickImeSwitchForTest());
      assert(specialCount == 1 && sentSpecial == stream::SPECIAL_ANDROID_SWITCH_IME);

      // Hidden in view-only mode, open panel, or when IME closes.
      ahud.updateState(acfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false, false, false, 0, false, false, "", false, true);
      assert(!ahud.isImeSwitchButtonVisible());
      assert(::IsWindowVisible(ahud.imeSwitchWindow()) == FALSE);

      ahud.updateState(acfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false);
      assert(ahud.isImeSwitchButtonVisible());
      ahud.openControlPanel();
      assert(!ahud.isImeSwitchButtonVisible());
      ahud.closePanel();
      assert(ahud.isImeSwitchButtonVisible());

      ahud.setRemoteImeShown(false);
      assert(!ahud.isImeSwitchButtonVisible());
      assert(::IsWindowVisible(ahud.imeSwitchWindow()) == FALSE);

      // Android bottom navigation bar geometry, swipe handoff math, visibility, and actions.
      assert(hud_fmt::computeAndroidBottomNavBarHeightPx(96) == 40);
      assert(hud_fmt::resolveAndroidBottomNavTabIndex(10.0, 360.0) == 0);
      assert(hud_fmt::resolveAndroidBottomNavTabIndex(180.0, 360.0) == 1);
      assert(hud_fmt::resolveAndroidBottomNavTabIndex(350.0, 360.0) == 2);
      assert(hud_fmt::androidBottomNavActionForTab(0) == stream::SPECIAL_ANDROID_RECENTS);
      assert(hud_fmt::androidBottomNavActionForTab(1) == stream::SPECIAL_ANDROID_HOME);
      assert(hud_fmt::androidBottomNavActionForTab(2) == stream::SPECIAL_ANDROID_BACK);

      double swX = 0.0, swY = 0.0;
      hud_fmt::computeAndroidBottomNavCanvasSwipePoint(true, 180.0, 20.0, 180.0, 20.0, 360, 720, swX, swY);
      assert(swX == 180.0 && swY == 719.0);
      hud_fmt::computeAndroidBottomNavCanvasSwipePoint(false, 180.0, 20.0, 182.0, -40.0, 360, 720, swX, swY);
      assert(swX == 182.0 && swY == 659.0);

      AspectFitRect navFit = computeAspectFitRect(500, 960, 1080, 2160);
      HudRect navRc = hud_fmt::computeAndroidBottomNavRect(10, 20, navFit, 40);
      assert(navRc.x == 10 + navFit.x && navRc.y == 20 + navFit.y + navFit.h);
      assert(navRc.w == navFit.w && navRc.h == 40);

      int navSurfaceCalls = 0;
      int navSurfaceW = 0;
      int navSurfaceH = 0;
      std::vector<uint8_t> navSurfaceBytes;
      HudCallbacks navCb{};
      navCb.onSendSpecialAction = [&](uint8_t act) {
        sentSpecial = act;
        specialCount++;
      };
      navCb.onUpdateBottomNavSurface = [&](const uint8_t* bgra, int w, int h, bool) {
        navSurfaceCalls++;
        navSurfaceW = w;
        navSurfaceH = h;
        if (bgra && w > 0 && h > 0) {
          navSurfaceBytes.assign(bgra, bgra + static_cast<size_t>(w) * h * 4);
        } else {
          navSurfaceBytes.clear();
        }
      };

      ahud.destroy();
      assert(ahud.create(owner3, hInst3, std::move(navCb)));
      assert(!ahud.isBottomNavVisible());
      assert(navSurfaceBytes.empty());
      acfg.androidBottomNav = true;
      ahud.updateState(acfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false);
      assert(ahud.isBottomNavVisible());
      assert(navSurfaceCalls > 0 && navSurfaceW > 0 && navSurfaceH == 40 && navSurfaceBytes.size() == static_cast<size_t>(navSurfaceW) * navSurfaceH * 4);
      assert(ahud.clickBottomNavForTest(0) && sentSpecial == stream::SPECIAL_ANDROID_RECENTS);
      assert(ahud.clickBottomNavForTest(1) && sentSpecial == stream::SPECIAL_ANDROID_HOME);
      assert(ahud.clickBottomNavForTest(2) && sentSpecial == stream::SPECIAL_ANDROID_BACK);

      // Visible but non-clickable in view-only mode.
      ahud.updateState(acfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false, false, false, 0, false, false, "", false, true);
      assert(ahud.isBottomNavVisible());
      assert(!ahud.clickBottomNavForTest(1));

      // Cleared in floating mode.
      ahud.updateState(acfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false, false, false, 0, false, false, "", true, false);
      assert(!ahud.isBottomNavVisible());
      assert(navSurfaceBytes.empty());

      // StreamRenderer reserves bottom space and accepts bottom nav BGRA texture.
      {
        StreamRenderer navSr;
        assert(navSr.initialize(owner3, 500, 1000, true));
        navSr.setBottomReservePx(40, false);
        assert(navSr.bottomReservePx() == 40);
        AspectFitRect fullFit = computeAspectFitRect(500, 960, 1920, 1080);
        navSr.setCursorState(0, 0, 0, 0, false, 1920, 1080, 1920, 1080);
        AspectFitRect reservedFit = navSr.currentFitRect();
        assert(reservedFit.x == fullFit.x && reservedFit.y == fullFit.y &&
               reservedFit.w == fullFit.w && reservedFit.h == fullFit.h);
        assert(reservedFit.y + reservedFit.h + 40 <= 1000);
        std::vector<uint8_t> dummyBgra(static_cast<size_t>(fullFit.w) * 40 * 4, 0xFF);
        navSr.setBottomNavBgra(dummyBgra.data(), static_cast<uint32_t>(fullFit.w), 40, true);
        navSr.shutdown();
      }

      // Panel switch toggles androidBottomNav and invokes callback.
      acfg.androidBottomNav = false;
      ahud.destroy();
      bool toggledBottomNavVal = false;
      int toggledBottomNavCount = 0;
      HudCallbacks bcb{};
      bcb.onToggleAndroidBottomNav = [&](bool en) {
        toggledBottomNavVal = en;
        toggledBottomNavCount++;
      };
      bcb.onUpdateBottomNavSurface = [&](const uint8_t* bgra, int w, int h, bool) {
        navSurfaceW = w;
        navSurfaceH = h;
        if (bgra && w > 0 && h > 0) {
          navSurfaceBytes.assign(bgra, bgra + static_cast<size_t>(w) * h * 4);
        } else {
          navSurfaceBytes.clear();
        }
      };
      assert(ahud.create(owner3, hInst3, std::move(bcb)));
      ahud.updateState(acfg, ViewerTelemetry{}, 1080, 1920, true, false, false, false, {}, false);
      ahud.openControlPanel();
      assert(ahud.clickPanelItemForTest(L"底部导航按钮"));
      assert(toggledBottomNavCount == 1 && toggledBottomNavVal);
      assert(ahud.isBottomNavVisible());
      ahud.setLightTheme(true);
      ahud.reposition();
      assert(!navSurfaceBytes.empty());

      ahud.destroy();
      ::DestroyWindow(owner3);
      ::UnregisterClassW(wc3.lpszClassName, hInst3);
      if (SUCCEEDED(hrCo3)) ::CoUninitialize();
    }
    {
      // Hero quick-tile ordering helpers (preserving hidden RDP/stream tiles).
      const auto defaults = hud_fmt::defaultHeroTileOrder();
      const auto parsed = hud_fmt::parseHeroTileOrder(" rotate , unknown_old , audio , rotate , , disconnect ");
      assert(parsed.size() == 4);
      const auto merged = hud_fmt::mergeHeroTileOrder(parsed, defaults);
      assert(merged.size() == defaults.size());
      assert(merged[0] == "rotate" && merged[1] == "audio" && merged[2] == "disconnect");
      assert(hud_fmt::formatHeroTileOrder({"rotate", "rotate", "audio"}) == "rotate,audio");

      const auto swapped = hud_fmt::reorderHeroFullOrderByVisibleSwap(
          defaults, "floating", "fullscreen");
      // Hidden "audio"/"reconnect"/"cad" stay between "fullscreen" and "view_only" after moving "floating".
      assert(swapped[0] == "disconnect" && swapped[1] == "floating" && swapped[2] == "fullscreen");
      assert(hud_fmt::computeHeroTileSwapTargetIndex(1, 72, 6, 30, 6) == 1);
      assert(hud_fmt::computeHeroTileSwapTargetIndex(1, 72, 6, 45, 6) == 2);
      assert(hud_fmt::computeHeroTileSwapTargetIndex(2, 72, 6, -45, 6) == 1);
      assert(hud_fmt::computeHeroTileAutoScrollDeltaPx(150, 0, 300, 36, 10) == 0);
      assert(hud_fmt::computeHeroTileAutoScrollDeltaPx(10, 0, 300, 36, 10) < 0);
      assert(hud_fmt::computeHeroTileAutoScrollDeltaPx(295, 0, 300, 36, 10) > 0);
    }
    {
      // Global window position persistence round-trip & work-area clamping.
      wchar_t tempDir[MAX_PATH]{};
      const DWORD n = GetTempPathW(MAX_PATH, tempDir);
      assert(n > 0 && n < MAX_PATH);
      const std::wstring prefsPath = std::wstring(tempDir) + L"ldq_test_viewer_prefs_pos.json";
      DeleteFileW(prefsPath.c_str());

      ViewerPrefsData d{};
      d.windows["prof-a"] = SavedWindowGeom{1280, 720, false};
      d.windows["prof-b"] = SavedWindowGeom{420, 860, true};
      d.lastPos = SavedWindowPos{-1620, 120, true};
      saveViewerPrefsData(prefsPath, d);

      const ViewerPrefsData loaded = loadViewerPrefsData(prefsPath);
      assert(loaded.windows.size() == 2);
      assert(loaded.windows.at("prof-a").widthDip == 1280 && !loaded.windows.at("prof-a").maximized);
      assert(loaded.windows.at("prof-b").heightDip == 860 && loaded.windows.at("prof-b").maximized);
      assert(loaded.lastPos.valid && loaded.lastPos.x == -1620 && loaded.lastPos.y == 120);
      DeleteFileW(prefsPath.c_str());

      int cx = 0, cy = 0;
      clampWindowPosToWorkArea(-1620, 120, 1000, 700, -1920, 0, 0, 1040, cx, cy);
      assert(cx == -1620 && cy == 120);
      clampWindowPosToWorkArea(2500, 1200, 1000, 700, 0, 0, 1920, 1040, cx, cy);
      assert(cx == 920 && cy == 340);
      clampWindowPosToWorkArea(-500, -50, 1000, 700, 0, 40, 1920, 1080, cx, cy);
      assert(cx == 0 && cy == 40);
    }
    std::printf("[test_direct_stream] PASS all DirectStream protocol, geometry, HUD, Z-order, shortcut, cursor, MF H.264 decoder, and software SIMD render checks\n");
  } else {
    std::printf("[test_direct_stream] PASS headless/offscreen WARP, NEON/SIMD, and MF H.264 decoder checks (--headless)\n");
  }
  if (runBench) {
    runSoftwareRenderBenchmark(headless);
  }
  return 0;
}
