#pragma once

#include <windows.h>

#include <cstdint>
#include <functional>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <vector>

namespace ldq_viewer {

// Focus-aware low-level Win32 keyboard hook that intercepts all regular and system keys
// (including Win, Alt+*, Ctrl+*, Shift, F1-F24, PrintScreen, and third-party global hotkeys)
// ONLY while the remote viewer window is enabled, connected, foreground, and focused,
// preserving Ctrl+Alt escape chords and cleanly releasing held keys whenever focus leaves.
class ShortcutInterceptor {
 public:
  ShortcutInterceptor() = default;
  ~ShortcutInterceptor();

  ShortcutInterceptor(const ShortcutInterceptor&) = delete;
  ShortcutInterceptor& operator=(const ShortcutInterceptor&) = delete;

  struct HeldRemoteKey {
    DWORD vkCode = 0;
    LONG scanCode = 0;
    bool altDown = false;
  };

  using ReleaseKeysFn = std::function<void(const std::vector<HeldRemoteKey>& keysDescending)>;

  static constexpr ULONG_PTR kBypassMstscHookExtraInfo = static_cast<ULONG_PTR>(0x4321dcba);

  void init(
      HWND mainHwnd,
      UINT msgForwardScan,
      UINT msgToggleFullscreen,
      UINT msgOpenHudPanel,
      UINT msgToggleTempSuspend,
      UINT msgResync,
      ReleaseKeysFn onReleaseKeys);

  // Re-evaluates eligibility (setting && connected && !panelOpen && foreground && focused)
  // and installs or uninstalls WH_KEYBOARD_LL accordingly. If bypassWhenDisabled is true
  // (e.g., MsTscAx was connected with KeyboardHookMode=1 and interception is paused/off),
  // keeps WH_KEYBOARD_LL installed to bypass MsTscAx's hook back to local Windows. If
  // chordToggleEnabled is true, keeps the hook listening for Ctrl+Alt release and viewer
  // escape hotkeys while focused even when remote interception is paused or off.
  // When interceptImeKeys is true (DirectStream pure-scancode mode), Shift and Ctrl+Space
  // are swallowed locally and forwarded by scancode so the local host OS/IME cannot capture
  // Shift or Ctrl+Space for local Chinese/English mode switching.
  // Returns true if active remote interception state changed.
  bool syncState(
      bool settingEnabled,
      bool connected,
      bool panelOpen,
      bool bypassWhenDisabled = false,
      bool chordToggleEnabled = true,
      bool resumeOnCanvasClick = false,
      bool interceptImeKeys = false,
      bool interceptAllKeys = true);

  void setClickResumeExcludeWindows(std::vector<HWND> hwnds);

  static bool isCanvasClickToResume(
      HWND mainHwnd,
      HWND fgWnd,
      HWND hitWnd,
      POINT ptScreen,
      const std::vector<HWND>& excludeHudHwnds);

  // Synchronously checks whether the viewer window is connected, foreground, and focused.
  static bool isWindowFocusEligible(
      HWND mainHwnd,
      bool connected,
      bool panelOpen,
      const char** reasonOut = nullptr);

  static bool isGuiThreadFocusEligible(
      HWND mainHwnd,
      DWORD gtiFlags,
      HWND hwndActive,
      HWND hwndFocus,
      const char** reasonOut = nullptr);

  // Synchronously checks whether the target viewer window still owns foreground + focus right now
  // AND remote shortcut interception setting is enabled.
  static bool isWindowEligible(
      HWND mainHwnd,
      bool settingEnabled,
      bool connected,
      bool panelOpen,
      const char** reasonOut = nullptr);

  // Maps a low-level hook keystroke into an RDP scan code (with 0x100 extended bit).
  static LONG computeRdpScanCode(DWORD vkCode, DWORD scanCode, DWORD flags);

  static WPARAM packForwardWParam(DWORD vkCode, LONG scanCode);
  static LPARAM packForwardLParam(bool isUp, bool altDown, uint32_t releaseGeneration = 0);
  static void unpackForwardParams(
      WPARAM wp,
      LPARAM lp,
      UINT& vkCodeOut,
      LONG& scanCodeOut,
      bool& isUpOut,
      bool& altDownOut,
      uint32_t* releaseGenerationOut = nullptr);
  static bool shouldDropForwardedKey(
      bool isUp,
      bool interceptorActive,
      uint32_t packetGeneration,
      uint32_t currentGeneration);
  // Syncs the 0x80 "down" bit of L/R Shift, Ctrl, Alt, Win and aggregate VK_SHIFT/CONTROL/MENU
  // inside a 256-byte GetKeyboardState() table to the given async-down states, returning the
  // bitmask of modifier entries whose latched 0x80 bit was cleared (bit order matches indices).
  static uint32_t syncModifierKeyStateBytes(BYTE kb[256], const bool asyncDown[8], bool* changedOut = nullptr);

  // Pure key-state classifier exposed cleanly for direct unit testing.
  struct KeyDecision {
    bool swallow = false;
    bool forwardScan = false;
    DWORD vkCode = 0;
    LONG scanCode = 0;
    bool isUp = false;
    bool altDown = false;
    bool triggerToggleFullscreen = false;
    bool triggerOpenHud = false;
    bool triggerToggleTempSuspend = false;
  };
  KeyDecision evaluateKey(
      WPARAM wp,
      const KBDLLHOOKSTRUCT& kbd,
      bool altDown,
      bool ctrlDown,
      bool shiftDown = false,
      bool chordToggleEnabled = true,
      bool interceptShortcuts = true,
      bool interceptImeKeys = false,
      bool interceptAllKeys = true);
  std::vector<HeldRemoteKey> drainHeldKeys();
  uint32_t releaseGeneration() const { return releaseGeneration_; }
  uint32_t advanceReleaseGeneration() { return ++releaseGeneration_; }
  void resetCtrlAltChord();
  void promoteHookToFront();

  bool isActive() const { return active_; }
  void destroy();

 private:
  static LRESULT CALLBACK llHookProc(int nCode, WPARAM wp, LPARAM lp);
  static LRESULT CALLBACK llMouseProc(int nCode, WPARAM wp, LPARAM lp);
  bool handleHookEvent(WPARAM wp, const KBDLLHOOKSTRUCT& kbd);
  bool handleMouseHookEvent(WPARAM wp, const MSLLHOOKSTRUCT& ms);
  void installHook();
  void uninstallHookAndRelease();
  void installMouseHook();
  void uninstallMouseHook();

  static ShortcutInterceptor* instance_;

  HWND mainHwnd_ = nullptr;
  UINT msgForwardScan_ = 0;
  UINT msgToggleFullscreen_ = 0;
  UINT msgOpenHudPanel_ = 0;
  UINT msgToggleTempSuspend_ = 0;
  UINT msgResync_ = 0;
  ReleaseKeysFn onReleaseKeys_;
  std::vector<HWND> clickResumeExcludeHwnds_;

  HHOOK hook_ = nullptr;
  HHOOK mouseHook_ = nullptr;
  bool active_ = false;
  bool settingEnabled_ = true;
  bool connected_ = false;
  bool panelOpen_ = false;
  bool bypassWhenDisabled_ = false;
  bool chordToggleEnabled_ = true;
  bool interceptImeKeys_ = false;
  bool interceptAllKeys_ = true;

  uint8_t winDownMask_ = 0;   // bit 0 = LWin, bit 1 = RWin
  uint8_t ctrlDownMask_ = 0;  // bit 0 = LCtrl, bit 1 = RCtrl, bit 2 = VK_CONTROL
  uint8_t altDownMask_ = 0;   // bit 0 = LAlt, bit 1 = RAlt, bit 2 = VK_MENU
  bool pendingCtrlAltRelease_ = false;
  bool chordPolluted_ = false;
  ULONGLONG lastCtrlDownMs_ = 0;
  ULONGLONG lastAltDownMs_ = 0;
  std::unordered_map<DWORD, ULONGLONG> otherHeldKeys_;
  std::unordered_map<DWORD, HeldRemoteKey> swallowedRemoteKeys_;
  std::unordered_set<DWORD> locallyConsumedKeys_;
  std::string lastBlockReason_;
  HWND lastLoggedFgHwnd_ = nullptr;
  uint32_t releaseGeneration_ = 0;
};

}  // namespace ldq_viewer
