#pragma once

#include <cstdint>

namespace ldq::termui {

// Binary framing over Windows Named Pipe (\\.\pipe\ldq-term-ui-<pid>-<hex>):
//   [1 byte msgType][4 bytes payloadLen (uint32 LE)][payload bytes]
constexpr uint32_t kMaxFramePayload = 16u * 1024u * 1024u;

// Server (Go ldq-remote.exe) -> Client (C++ ldq-term-viewer.exe)
constexpr uint8_t kMsgInit         = 0x01; // JSON
constexpr uint8_t kMsgRouteStatus  = 0x02; // JSON
constexpr uint8_t kMsgSessions     = 0x03; // JSON
constexpr uint8_t kMsgTabOpened    = 0x04; // JSON
constexpr uint8_t kMsgTabData      = 0x05; // [4B localId LE][8B seq LE][raw bytes]
constexpr uint8_t kMsgTabTitle     = 0x06; // JSON
constexpr uint8_t kMsgTabExit      = 0x07; // JSON
constexpr uint8_t kMsgTabClosed    = 0x08; // JSON
constexpr uint8_t kMsgTabError     = 0x09; // JSON
constexpr uint8_t kMsgFocus        = 0x0A; // empty / JSON
constexpr uint8_t kMsgClose        = 0x0B; // empty / JSON
constexpr uint8_t kMsgCredsResult      = 0x0C; // JSON
constexpr uint8_t kMsgNetworkStatus    = 0x0D; // JSON
constexpr uint8_t kMsgStagePasteResult = 0x0E; // JSON {reqId, localId, ok, pasteText, stagedPaths, count, error, unsupported}

// Client (C++ ldq-term-viewer.exe) -> Server (Go ldq-remote.exe)
constexpr uint8_t kMsgOpenTab       = 0x11; // JSON
constexpr uint8_t kMsgTabInput      = 0x12; // [4B localId LE][raw bytes]
constexpr uint8_t kMsgTabResize     = 0x13; // [4B localId LE][2B cols LE][2B rows LE]
constexpr uint8_t kMsgTabKill       = 0x14; // JSON {localId, sessionId}
constexpr uint8_t kMsgTabDetach     = 0x15; // [4B localId LE]
constexpr uint8_t kMsgTabRename     = 0x16; // JSON {localId, sessionId, title}
constexpr uint8_t kMsgSyncSessions  = 0x17; // JSON {passive}
constexpr uint8_t kMsgSaveCreds     = 0x18; // JSON {username, password, domain, clear}
constexpr uint8_t kMsgTabReorder    = 0x19; // JSON {sessionIds: [...]}
constexpr uint8_t kMsgSwitchRoute   = 0x1A; // JSON {kind, addr}
constexpr uint8_t kMsgReconnect     = 0x1B; // JSON {}
constexpr uint8_t kMsgApplyNetCfg   = 0x1C; // JSON {transportMode?, autoSwitchRelay?, relayPoolIds?, reconnectNow}
constexpr uint8_t kMsgStagePaste    = 0x1D; // JSON {reqId, localId, paths: [...], kind, deleteAfterSend}

} // namespace ldq::termui
