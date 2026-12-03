#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <winsock2.h>
#include <windows.h>

#include <cassert>
#include <cstdio>
#include <cstring>
#include <thread>
#include <vector>

#include "hud_format.hpp"
#include "hud_overlay.hpp"
#include "mf_video_decoder.hpp"
#include "remote_cursor.hpp"
#include "shortcut_interceptor.hpp"
#include "stream_protocol.hpp"
#include "stream_renderer.hpp"
#include "viewer_protocol.hpp"

using namespace ldq_viewer;
using namespace ldq_viewer::stream;

namespace {

void testStreamConfigAndPackets() {
  // 1. Video config encoding & VDD privacy coupling
  auto cfgNoVdd = encodeVideoConfig(2561, 1601, 200, 120, true, false, true, true, true, true, 150);
  assert(cfgNoVdd.size() == 9);
  assert(readU16BE(&cfgNoVdd[0]) == 2560);
  assert(readU16BE(&cfgNoVdd[2]) == 1600);
  assert(cfgNoVdd[4] == 120);
  assert(cfgNoVdd[5] == 80);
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

  assert(normalizeClipboardLf("a\r\nb\r\nc") == "a\nb\nc");
  assert(normalizeClipboardCrLf("a\nb\r\nc") == "a\r\nb\r\nc");

  assert(seqDiffU8(1, 255) == 2);
  assert(seqDiffU8(255, 1) == -2);

  CursorPacket idleZero{};
  idleZero.visible = true;
  assert(shouldIgnoreIdleOriginCursor(idleZero, false, false, 0, 0));
  assert(!shouldIgnoreIdleOriginCursor(idleZero, true, false, 0, 0));
}

void testViewerJsonAndLoopbackFraming() {
  ViewerConfig cfg{};
  const std::string initJson =
      R"({"ctrlAddr":"127.0.0.1:5000","ctrlToken":"tok","profileId":"p1","sessionProtocol":"DIRECT_STREAM","host":"127.0.0.1","port":51000,"password":"ms-account-secret","unlockPassword":"pin-123456","streamFps":120,"targetBitrateMbps":30,"preferHevc":false,"useVirtualDisplay":true,"privacyScreen":true,"autoUnlockWindows":false,"lockOnDisconnect":true,"blockHostInput":true})";
  assert(parseViewerConfigJson(initJson, cfg));
  assert(cfg.sessionProtocol == "DIRECT_STREAM");
  assert(cfg.password == "ms-account-secret" && cfg.unlockPassword == "pin-123456");
  assert(cfg.port == 51000 && cfg.streamFps == 120 && cfg.targetBitrateMbps == 30);
  assert(!cfg.preferHevc && cfg.useVirtualDisplay && cfg.privacyScreen && !cfg.autoUnlockWindows && cfg.lockOnDisconnect && cfg.blockHostInput);

  ControlMessage statsMsg{};
  const std::string statsJson =
      R"({"cmd":"stats","connected":true,"modeLabel":"P2P v4","activeRoute":"direct-v4","activeAddr":"192.168.1.20:42000","rttMs":12.5,"minRttMs":9.2,"jitterMs":0.7,"lossPct":0.0,"retransTotal":17,"rxBytesPerSec":1550000,"txBytesPerSec":16000,"totalRxBytes":10485760,"totalTxBytes":204800,"startedAtMs":1700000000000,"peerFingerprintShort":"A1B2:C3D4:E5F6"})";
  assert(parseControlMessageJson(statsJson, statsMsg));
  assert(statsMsg.cmd == "stats" && statsMsg.telemetry.connected);
  assert(statsMsg.telemetry.retransTotal == 17);
  assert(statsMsg.telemetry.minRttMs > 9.0 && statsMsg.telemetry.rxBytesPerSec == 1550000);
  assert(statsMsg.telemetry.txBytesPerSec == 16000 && statsMsg.telemetry.totalRxBytes == 10485760);
  assert(statsMsg.telemetry.startedAtMs == 1700000000000LL);
  assert(statsMsg.telemetry.peerFingerprintShort == "A1B2:C3D4:E5F6");

  ControlMessage cm{};
  const std::string ctrlJson =
      R"({"cmd":"stream_config","width":2560,"height":1440,"scalePercent":125,"streamFps":90,"targetBitrateMbps":15,"preferHevc":true,"useVirtualDisplay":true,"privacyScreen":false,"redirectAudio":false,"redirectClipboard":true,"lockOnDisconnect":true,"blockHostInput":true})";
  assert(parseControlMessageJson(ctrlJson, cm));
  assert(cm.cmd == "stream_config" && cm.width == 2560 && cm.height == 1440 && cm.scalePercent == 125);
  assert(cm.streamFps == 90 && cm.targetBitrateMbps == 15 && cm.preferHevc && !cm.redirectAudio && cm.lockOnDisconnect && cm.blockHostInput);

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

  assert(hud_fmt::classifyStatusNoticeTone("", false, false) == hud_fmt::HudNoticeTone::Info);
  assert(hud_fmt::classifyStatusNoticeTone("正在切换传输线路", false, false) == hud_fmt::HudNoticeTone::Info);
  assert(hud_fmt::classifyStatusNoticeTone("当前节点仅提供P2P打洞直连远控，暂不提供中继服务", false, false) ==
         hud_fmt::HudNoticeTone::Warning);
  assert(hud_fmt::classifyStatusNoticeTone("切换线路失败", false, false) == hud_fmt::HudNoticeTone::Danger);
  assert(hud_fmt::classifyStatusNoticeTone("正在切换传输线路", true, false) == hud_fmt::HudNoticeTone::Warning);
  assert(hud_fmt::classifyStatusNoticeTone("正在切换传输线路", false, true) == hud_fmt::HudNoticeTone::Warning);
}

void testH264DecoderInitialization() {
  HRESULT hrCo = ::CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  MfVideoDecoder dec;
  bool ok = dec.init(nullptr, nullptr, 1280, 720, false);
  assert(ok && dec.isInitialized() && !dec.isHevc());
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

  // 1. Clean Ctrl -> Alt -> Alt up -> Ctrl up triggers once on first key release.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, true).triggerToggleTempSuspend);
    // Repeat while holding Alt stays cleanly armed without premature trigger.
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kLAlt, true, true, false, true, true).triggerToggleTempSuspend);
    auto rAltUp = si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, true);
    assert(rAltUp.triggerToggleTempSuspend && !rAltUp.swallow);
    auto rCtrlUp = si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true);
    assert(!rCtrlUp.triggerToggleTempSuspend && !rCtrlUp.swallow);
  }

  // 2. Reverse order Alt -> Ctrl -> Ctrl up -> Alt up triggers once cleanly.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, false, false, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_KEYDOWN, kLCtrl, true, false, false, true, true).triggerToggleTempSuspend);
    auto rCtrlUp = si.evaluateKey(WM_KEYUP, kLCtrl, true, false, false, true, true);
    assert(rCtrlUp.triggerToggleTempSuspend && !rCtrlUp.swallow);
    auto rAltUp = si.evaluateKey(WM_SYSKEYUP, kLAlt, false, false, false, true, true);
    assert(!rAltUp.triggerToggleTempSuspend);
  }

  // 3. Ctrl+Alt+V (plus Alt auto-repeat after releasing V) must NOT trigger temporary suspend.
  {
    ShortcutInterceptor si;
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, true);
    si.evaluateKey(WM_KEYDOWN, kKeyV, true, true, false, true, true);
    si.evaluateKey(WM_KEYUP, kKeyV, true, true, false, true, true);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, true, true, false, true, true);  // repeat after V
    assert(!si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_KEYUP, kLCtrl, false, false, false, true, true).triggerToggleTempSuspend);
  }

  // 4. Ctrl+Alt+Enter still toggles fullscreen cleanly and does NOT trigger suspend on release.
  {
    ShortcutInterceptor si;
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, true);
    auto dEnter = si.evaluateKey(WM_SYSKEYDOWN, kEnter, true, true, false, true, true);
    assert(dEnter.swallow && dEnter.triggerToggleFullscreen);
    si.evaluateKey(WM_KEYUP, kEnter, true, true, false, true, true);
    assert(!si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, true).triggerToggleTempSuspend);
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

  // 6. Permanent interception disabled (chordToggleEnabled=false) ignores Ctrl+Alt toggle.
  {
    ShortcutInterceptor si;
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, false, false);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, false, false);
    assert(!si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, false, false).triggerToggleTempSuspend);
  }

  // 7. Temporary suspend in DirectStream (chordToggleEnabled=true, interceptShortcuts=false):
  //    Win and Alt+Tab pass cleanly to OS, while Ctrl+Alt+Home and Ctrl+Alt release still work.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kWin, false, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_KEYUP, kWin, false, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kTab, true, false, false, true, false).swallow);
    assert(!si.evaluateKey(WM_KEYUP, kTab, true, false, false, true, false).swallow);
    auto dHome = si.evaluateKey(WM_SYSKEYDOWN, kHome, true, true, false, true, false);
    assert(dHome.swallow && dHome.triggerOpenHud);
    si.evaluateKey(WM_KEYUP, kHome, true, true, false, true, false);

    // Next fresh Ctrl+Alt release restores interception even while paused.
    si.promoteHookToFront();  // no-op safe when unhooked
    si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, false);
    si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, false);
    assert(si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, false).triggerToggleTempSuspend);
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

  // 1. DirectStream (interceptImeKeys=true) swallows LShift/RShift and forwards normalized scancodes.
  {
    ShortcutInterceptor si;
    auto lsDown = si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, true, true);
    assert(lsDown.swallow && lsDown.forwardScan && lsDown.scanCode == 0x2A && !lsDown.isUp);
    // Repeat while holding Shift stays swallowed without re-sending duplicate keydown.
    auto lsRepeat = si.evaluateKey(WM_KEYDOWN, kLShift, false, false, true, true, true, true);
    assert(lsRepeat.swallow && !lsRepeat.forwardScan);
    auto lsUp = si.evaluateKey(WM_KEYUP, kLShift, false, false, true, true, true, true);
    assert(lsUp.swallow && lsUp.forwardScan && lsUp.scanCode == 0x2A && lsUp.isUp);

    auto rsDown = si.evaluateKey(WM_KEYDOWN, kRShift, false, false, false, true, true, true);
    assert(rsDown.swallow && rsDown.forwardScan && rsDown.scanCode == 0x36 && !rsDown.isUp);
    auto rsUp = si.evaluateKey(WM_KEYUP, kRShift, false, false, true, true, true, true);
    assert(rsUp.swallow && rsUp.forwardScan && rsUp.scanCode == 0x36 && rsUp.isUp);
  }

  // 2. Ctrl+Space is swallowed in DirectStream mode while bare Space passes normally.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kSpace, false, false, false, true, true, true).swallow);
    assert(!si.evaluateKey(WM_KEYUP, kSpace, false, false, false, true, true, true).swallow);
    auto csDown = si.evaluateKey(WM_KEYDOWN, kSpace, false, true, false, true, true, true);
    assert(csDown.swallow && csDown.forwardScan && csDown.scanCode == 0x39 && !csDown.isUp);
    auto csUp = si.evaluateKey(WM_KEYUP, kSpace, false, true, false, true, true, true);
    assert(csUp.swallow && csUp.forwardScan && csUp.scanCode == 0x39 && csUp.isUp);
  }

  // 3. Temporarily paused (interceptShortcuts=false) or RDP mode (interceptImeKeys=false) does not swallow Shift.
  {
    ShortcutInterceptor si;
    assert(!si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, false, true).swallow);
    assert(!si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, true, false).swallow);
    assert(!si.evaluateKey(WM_KEYDOWN, kSpace, false, true, false, true, true, false).swallow);
  }

  // 4. Focus loss while holding Shift drains key-up and clears chord pollution cleanly.
  {
    ShortcutInterceptor si;
    auto lsDown = si.evaluateKey(WM_KEYDOWN, kLShift, false, false, false, true, true, true);
    assert(lsDown.swallow && lsDown.forwardScan);
    auto drained = si.drainHeldKeys();
    assert(drained.size() == 1 && drained[0].vkCode == VK_LSHIFT && drained[0].scanCode == 0x2A);
    assert(!si.evaluateKey(WM_KEYDOWN, kLCtrl, false, false, false, true, true, true).triggerToggleTempSuspend);
    assert(!si.evaluateKey(WM_SYSKEYDOWN, kLAlt, false, true, false, true, true, true).triggerToggleTempSuspend);
    assert(si.evaluateKey(WM_SYSKEYUP, kLAlt, false, true, false, true, true, true).triggerToggleTempSuspend);
  }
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

  HCURSOR blank = createTransparentBlankCursor();
  assert(blank != nullptr);
  ::DestroyIcon(blank);
}

void testDynamicWindowResolutionHelpers() {
  int fw = 0, fh = 0;
  stream::resolveWindowFallbackDimensions(false, 2560, 1440, 1712, 1550, fw, fh);
  assert(fw == 1712 && fh == 1550);

  // Narrow or short client windows should retain their long side rather than snapping to 1920x1080.
  stream::resolveWindowFallbackDimensions(false, 2560, 1440, 500, 900, fw, fh);
  assert(fw == 500 && fh == 900);
  uint32_t rw = 0, rh = 0;
  stream::resolveStreamDimensions(0, 0, fw, fh, rw, rh);
  assert(rw == 640 && rh == 900);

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
  std::string switchedRouteKind;
  std::string switchedRouteAddr;
  HudOverlay* hudPtr = nullptr;
  HudCallbacks cb{};
  cb.onSyncClipboard = [&]() { syncedClip = true; };
  cb.onApplyStreamSettings = [&](int, int br, bool, bool, bool, bool, bool, bool blockInput) {
    appliedBitrate = br;
    lastBlockHostInput = blockInput;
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

  // Page 0 (Home): 4 hero quick tiles + keyboard interception + Win/CAD/Clipboard chips + 4 clean nav rows.
  assert(std::wstring(L"声音开启") == std::wstring(L"\u58F0\u97F3\u5F00\u542F"));
  assert(std::wstring(L"退出远控") == std::wstring(L"\u9000\u51FA\u8FDC\u63A7"));
  assert(hud.activePage() == 0);
  assert(hud.hasPanelHitLabel(L"退出远控"));
  assert(hud.hasPanelHitLabel(L"全屏模式"));
  assert(hud.hasPanelHitLabel(L"声音开启"));
  assert(hud.hasPanelHitLabel(L"刷新画面"));
  assert(hud.hasPanelHitLabel(L"全键盘按键拦截"));
  assert(hud.hasPanelHitLabel(L"Win 键"));
  assert(hud.hasPanelHitLabel(L"Ctrl+Alt+Del"));
  assert(hud.hasPanelHitLabel(L"同步剪贴板"));
  assert(hud.hasPanelHitLabel(L"显示与画质"));
  assert(hud.hasPanelHitLabel(L"安全与隐私"));
  assert(hud.hasPanelHitLabel(L"网络与线路"));
  assert(hud.hasPanelHitLabel(L"更多设置"));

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
  assert(!hud.hasPanelHitLabel(L"8M"));
  assert(!hud.hasPanelHitLabel(L"25M"));
  assert(hud.hasPanelHitLabel(L"目标码率滑块"));
  assert(hud.hasPanelText(L"视频编码"));
  assert(hud.hasPanelHitLabel(L"虚拟屏模式"));

  // Bitrate chip + slider center/left-edge clicks update target bitrate cleanly (min 1 Mbps).
  assert(hud.clickPanelItemForTest(L"5M"));
  assert(appliedBitrate == 5);
  assert(hud.clickPanelItemForTest(L"目标码率滑块"));
  assert(appliedBitrate >= 48 && appliedBitrate <= 53);
  assert(hud.clickPanelItemAtFractionForTest(L"目标码率滑块", 0.0f));
  assert(appliedBitrate == 1);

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
  assert(hud.clickPanelItemForTest(L"更多设置"));
  assert(hud.activePage() == 4);
  assert(hud.hasPanelText(L"更多设置"));
  assert(hud.hasPanelHitLabel(L"左上角状态监控"));
  assert(hud.hasPanelHitLabel(L"音频重定向"));
  assert(hud.hasPanelHitLabel(L"阻止被控端输入"));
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
  assert(!hud.isCompactControlIconMode());
  RECT adaptCapRc{};
  assert(::GetWindowRect(hud.capsuleWindow(), &adaptCapRc));
  assert((adaptCapRc.right - adaptCapRc.left) > (adaptCapRc.bottom - adaptCapRc.top));
  bool foundResizeWarn = false;
  for (const auto& ln : hud.netHudLines()) {
    if (ln.isWarning && ln.text.find(L"1680×1480") != std::wstring::npos) {
      foundResizeWarn = true;
    }
  }
  assert(foundResizeWarn);
  hud.updateState(cfg, ViewerTelemetry{}, 1680, 1480, true, false, false, false, {}, false, false);
  assert(hud.capsuleDisplayText() == L"控制");
  assert(hud.isCompactControlIconMode());
  RECT iconCapRc{};
  assert(::GetWindowRect(hud.capsuleWindow(), &iconCapRc));
  assert((iconCapRc.right - iconCapRc.left) > 0);
  assert((iconCapRc.right - iconCapRc.left) == (iconCapRc.bottom - iconCapRc.top));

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
  HudCallbacks cb{};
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
  assert(!hud.isCompactControlIconMode());
  assert(::IsWindowVisible(hud.waitWindow()) == TRUE);

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, false, false, false,
                  "更新完成后将自动重连", false, false, true, 7);
  assert(hud.isHostUpdatingVisible());
  assert(hud.capsuleDisplayText() == L"被控端更新中...");
  assert(!hud.isCompactControlIconMode());
  assert(::IsWindowVisible(hud.waitWindow()) == TRUE);
  assert(hud.clickWaitRetryForTest());
  assert(retried);
  assert(hud.clickWaitExitForTest());
  assert(exited);

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, true, false, false, true, "", false, false, false, 0, false);
  assert(!hud.isHostUpdatingVisible());
  assert(!hud.isReconnectingVisible());
  assert(hud.isCompactControlIconMode());
  assert(::IsWindowVisible(hud.waitWindow()) == FALSE);

  // 4. Verify transient disconnect displays the non-blocking auto-reconnecting overlay (no modal popup)
  //    and transitions seamlessly to HostUpdating or clears when connected.
  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, true, false, false,
                  "网络波动，正在自动重连传输链路...", false, false, false, 5, true);
  assert(!hud.isHostUpdatingVisible());
  assert(hud.isReconnectingVisible());
  assert(hud.isWaitModalVisible());
  assert(hud.capsuleDisplayText() == L"正在自动重连...");
  assert(!hud.isCompactControlIconMode());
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
  HudCallbacks cb{};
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
  HudCallbacks cb{};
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
  assert(!hud.isCompactControlIconMode());
  assert(hud.capsuleDisplayText() == L"连接已被接管");

  hud.updateState(cfg, ViewerTelemetry{}, 1920, 1080, false, false, false, false,
                  "当前远控已被 OFFICE-PC 远程断开", false, false, false, 0, false,
                  true, "kicked");
  assert(hud.isSessionEndedVisible());
  assert(hud.capsuleDisplayText() == L"连接已被断开");

  hud.destroy();
  ::DestroyWindow(owner);
  ::UnregisterClassW(wc.lpszClassName, hInst);
  if (SUCCEEDED(hrCo)) ::CoUninitialize();
}

}  // namespace

int main() {
  testStreamConfigAndPackets();
  testCoordinateMappingAndClipboard();
  testViewerJsonAndLoopbackFraming();
  testHudFormatAndGeometry();
  testH264DecoderInitialization();
  testShortcutEscapeHotkeys();
  testCtrlAltTemporarySuspendChord();
  testDirectStreamImeAndShiftInterception();
  testFullscreenHudZOrderAboveOwner();
  testHudDemotesBelowForeignWindowWhenNotForeground();
  testRemoteCursorNormalizationAndNativeHcursor();
  testDynamicWindowResolutionHelpers();
  testHudControlPanelSubLabels();
  testFixedResolutionAspectWindowLock();
  testHostUpdatingModalAndProtocolJson();
  testPortForwardHudAndJson();
  testFileTransferHudAndProtocolJson();
  testSessionEndedProtocolAndHud();
  std::printf("[test_direct_stream] PASS all DirectStream protocol, geometry, HUD, Z-order, shortcut, cursor, and MF H.264 decoder checks\n");
  return 0;
}
