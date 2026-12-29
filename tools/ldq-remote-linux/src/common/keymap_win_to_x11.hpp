#pragma once

#include <cstdint>

namespace ldq::keymap {

// Maps Windows Set-1 scancode (+ extended flag) to Linux evdev keycode (input-event-codes.h).
// For X11 XTestFakeKeyEvent using the evdev keyboard model, X11 keycode = evdev + 8.
inline uint16_t win_scancode_to_evdev(uint16_t sc, bool extended) {
  if (!extended) {
    // Non-extended Set-1 scancodes 0x01..0x58 map 1:1 to Linux evdev KEY_* codes.
    switch (sc) {
      case 0x01: case 0x02: case 0x03: case 0x04: case 0x05: case 0x06: case 0x07: case 0x08:
      case 0x09: case 0x0A: case 0x0B: case 0x0C: case 0x0D: case 0x0E: case 0x0F:
      case 0x10: case 0x11: case 0x12: case 0x13: case 0x14: case 0x15: case 0x16: case 0x17:
      case 0x18: case 0x19: case 0x1A: case 0x1B: case 0x1C: case 0x1D:
      case 0x1E: case 0x1F: case 0x20: case 0x21: case 0x22: case 0x23: case 0x24: case 0x25:
      case 0x26: case 0x27: case 0x28: case 0x29: case 0x2A: case 0x2B:
      case 0x2C: case 0x2D: case 0x2E: case 0x2F: case 0x30: case 0x31: case 0x32: case 0x33:
      case 0x34: case 0x35: case 0x36: case 0x37: case 0x38: case 0x39: case 0x3A:
      case 0x3B: case 0x3C: case 0x3D: case 0x3E: case 0x3F: case 0x40: case 0x41: case 0x42:
      case 0x43: case 0x44: case 0x46:
      case 0x47: case 0x48: case 0x49: case 0x4A: case 0x4B: case 0x4C: case 0x4D: case 0x4E:
      case 0x4F: case 0x50: case 0x51: case 0x52: case 0x53:
      case 0x56: case 0x57: case 0x58:
        return sc;
      // On Windows WM_KEYDOWN / lParam bit 24, Pause is (0x45, extended=false) while NumLock is (0x45, extended=true).
      case 0x45: return 119; // KEY_PAUSE
      case 0x59: return 117; // KEY_KPEQUAL
      case 0x64: return 183; // KEY_F13
      case 0x65: return 184; // KEY_F14
      case 0x66: return 185; // KEY_F15
      case 0x67: return 186; // KEY_F16
      case 0x68: return 187; // KEY_F17
      case 0x69: return 188; // KEY_F18
      case 0x6A: return 189; // KEY_F19
      case 0x6B: return 190; // KEY_F20
      case 0x73: return 89;  // KEY_RO
      case 0x7E: return 121; // KEY_KPCOMMA
      case 0x7D: return 124; // KEY_YEN
      default: return 0;
    }
  }

  switch (sc) {
    case 0x1C: return 96;  // KEY_KPENTER
    case 0x1D: return 97;  // KEY_RIGHTCTRL
    case 0x35: return 98;  // KEY_KPSLASH
    case 0x37: return 99;  // KEY_SYSRQ (PrintScreen)
    case 0x38: return 100; // KEY_RIGHTALT
    case 0x45: return 69;  // KEY_NUMLOCK
    case 0x47: return 102; // KEY_HOME
    case 0x48: return 103; // KEY_UP
    case 0x49: return 104; // KEY_PAGEUP
    case 0x4B: return 105; // KEY_LEFT
    case 0x4D: return 106; // KEY_RIGHT
    case 0x4F: return 107; // KEY_END
    case 0x50: return 108; // KEY_DOWN
    case 0x51: return 109; // KEY_PAGEDOWN
    case 0x52: return 110; // KEY_INSERT
    case 0x53: return 111; // KEY_DELETE
    case 0x5B: return 125; // KEY_LEFTMETA (Super_L)
    case 0x5C: return 126; // KEY_RIGHTMETA (Super_R)
    case 0x5D: return 127; // KEY_COMPOSE (Menu)
    default: return 0;
  }
}

inline unsigned int win_scancode_to_x11_keycode(uint16_t sc, bool extended) {
  uint16_t evdev = win_scancode_to_evdev(sc, extended);
  return evdev == 0 ? 0U : static_cast<unsigned int>(evdev + 8);
}

inline bool is_modifier_or_lock_scancode(uint16_t sc, bool extended) {
  if (!extended) {
    switch (sc) {
      case 0x1D:  // Left Ctrl
      case 0x2A:  // Left Shift
      case 0x36:  // Right Shift
      case 0x38:  // Left Alt
      case 0x3A:  // CapsLock
      case 0x45:  // Pause
      case 0x46:  // ScrollLock
        return true;
      default:
        return false;
    }
  }
  switch (sc) {
    case 0x1D:  // Right Ctrl
    case 0x37:  // PrintScreen
    case 0x38:  // Right Alt / AltGr
    case 0x45:  // NumLock
    case 0x5B:  // Left Super / Win
    case 0x5C:  // Right Super / Win
      return true;
    default:
      return false;
  }
}

// Returns the X11 KeySym (from <X11/keysym.h>) for keys whose X11 keycodes differ between
// XKB "evdev" rules (physical desktops) and "base"/"xfree86" rules (dummy Xorg, XRDP, VNC).
// Callers should prefer XKeysymToKeycode(dpy, sym) when non-zero, falling back to
// win_scancode_to_x11_keycode(sc, extended).
inline unsigned long win_scancode_to_x11_keysym(uint16_t sc, bool extended) {
  if (!extended) {
    switch (sc) {
      case 0x45: return 0xFF13UL; // XK_Pause
      case 0x59: return 0xFFBDUL; // XK_KP_Equal
      default: return 0UL;
    }
  }
  switch (sc) {
    case 0x1C: return 0xFF8DUL; // XK_KP_Enter
    case 0x1D: return 0xFFE4UL; // XK_Control_R
    case 0x35: return 0xFFAFUL; // XK_KP_Divide
    case 0x37: return 0xFF61UL; // XK_Print
    case 0x38: return 0xFFEAUL; // XK_Alt_R
    case 0x45: return 0xFF7FUL; // XK_Num_Lock
    case 0x47: return 0xFF50UL; // XK_Home
    case 0x48: return 0xFF52UL; // XK_Up
    case 0x49: return 0xFF55UL; // XK_Prior (Page_Up)
    case 0x4B: return 0xFF51UL; // XK_Left
    case 0x4D: return 0xFF53UL; // XK_Right
    case 0x4F: return 0xFF57UL; // XK_End
    case 0x50: return 0xFF54UL; // XK_Down
    case 0x51: return 0xFF56UL; // XK_Next (Page_Down)
    case 0x52: return 0xFF63UL; // XK_Insert
    case 0x53: return 0xFFFFUL; // XK_Delete
    case 0x5B: return 0xFFEBUL; // XK_Super_L
    case 0x5C: return 0xFFECUL; // XK_Super_R
    case 0x5D: return 0xFF67UL; // XK_Menu
    default: return 0UL;
  }
}

}  // namespace ldq::keymap
