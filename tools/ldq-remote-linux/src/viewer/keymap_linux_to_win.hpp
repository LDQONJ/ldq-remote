#pragma once

#include <gdk/gdkkeysyms.h>

#include <cstdint>

namespace ldq_viewer::keymap {

struct WinScancode {
  uint16_t code = 0;
  bool extended = false;
  bool valid() const { return code != 0; }
};

// Maps Linux evdev keycode (hardware_keycode - 8 under X11/Wayland evdev XKB) to Windows AT Set-1 scancode.
inline WinScancode evdevToWinScancode(uint16_t evdev) {
  // 1..68 (KEY_ESC..KEY_F10), 70..83 (KEY_SCROLLLOCK..KEY_KPDOT), 86..88 (102ND, F11, F12) map 1:1.
  if ((evdev >= 1 && evdev <= 68) ||
      (evdev >= 70 && evdev <= 83) ||
      (evdev >= 86 && evdev <= 88)) {
    return {evdev, false};
  }
  switch (evdev) {
    case 69:  return {0x45, true};   // KEY_NUMLOCK
    case 89:  return {0x73, false};  // KEY_RO
    case 96:  return {0x1C, true};   // KEY_KPENTER
    case 97:  return {0x1D, true};   // KEY_RIGHTCTRL
    case 98:  return {0x35, true};   // KEY_KPSLASH
    case 99:  return {0x37, true};   // KEY_SYSRQ (PrintScreen)
    case 100: return {0x38, true};   // KEY_RIGHTALT
    case 102: return {0x47, true};   // KEY_HOME
    case 103: return {0x48, true};   // KEY_UP
    case 104: return {0x49, true};   // KEY_PAGEUP
    case 105: return {0x4B, true};   // KEY_LEFT
    case 106: return {0x4D, true};   // KEY_RIGHT
    case 107: return {0x4F, true};   // KEY_END
    case 108: return {0x50, true};   // KEY_DOWN
    case 109: return {0x51, true};   // KEY_PAGEDOWN
    case 110: return {0x52, true};   // KEY_INSERT
    case 111: return {0x53, true};   // KEY_DELETE
    case 117: return {0x59, false};  // KEY_KPEQUAL
    case 119: return {0x45, false};  // KEY_PAUSE
    case 121: return {0x7E, false};  // KEY_KPCOMMA
    case 124: return {0x7D, false};  // KEY_YEN
    case 125: return {0x5B, true};   // KEY_LEFTMETA (Super_L)
    case 126: return {0x5C, true};   // KEY_RIGHTMETA (Super_R)
    case 127: return {0x5D, true};   // KEY_COMPOSE (Menu)
    case 183: return {0x64, false};  // KEY_F13
    case 184: return {0x65, false};  // KEY_F14
    case 185: return {0x66, false};  // KEY_F15
    case 186: return {0x67, false};  // KEY_F16
    case 187: return {0x68, false};  // KEY_F17
    case 188: return {0x69, false};  // KEY_F18
    case 189: return {0x6A, false};  // KEY_F19
    case 190: return {0x6B, false};  // KEY_F20
    default:  return {0, false};
  }
}

// Disambiguates special keys whose X11 keycode differs between XKB "evdev" and "base"/"xfree86" rules.
inline WinScancode gdkSpecialKeyvalToWinScancode(unsigned int keyval) {
  switch (keyval) {
    case GDK_KEY_KP_Enter:  return {0x1C, true};
    case GDK_KEY_KP_Divide: return {0x35, true};
    case GDK_KEY_KP_Multiply: return {0x37, false};
    case GDK_KEY_KP_Subtract: return {0x4A, false};
    case GDK_KEY_KP_Add:    return {0x4E, false};
    case GDK_KEY_KP_Equal:  return {0x59, false};
    case GDK_KEY_KP_0: case GDK_KEY_KP_Insert:    return {0x52, false};
    case GDK_KEY_KP_1: case GDK_KEY_KP_End:       return {0x4F, false};
    case GDK_KEY_KP_2: case GDK_KEY_KP_Down:      return {0x50, false};
    case GDK_KEY_KP_3: case GDK_KEY_KP_Page_Down: return {0x51, false};
    case GDK_KEY_KP_4: case GDK_KEY_KP_Left:      return {0x4B, false};
    case GDK_KEY_KP_5: case GDK_KEY_KP_Begin:     return {0x4C, false};
    case GDK_KEY_KP_6: case GDK_KEY_KP_Right:     return {0x4D, false};
    case GDK_KEY_KP_7: case GDK_KEY_KP_Home:      return {0x47, false};
    case GDK_KEY_KP_8: case GDK_KEY_KP_Up:        return {0x48, false};
    case GDK_KEY_KP_9: case GDK_KEY_KP_Page_Up:   return {0x49, false};
    case GDK_KEY_KP_Decimal: case GDK_KEY_KP_Delete: return {0x53, false};
    case GDK_KEY_Num_Lock:  return {0x45, true};
    case GDK_KEY_Pause: case GDK_KEY_Break: return {0x45, false};
    case GDK_KEY_Print: case GDK_KEY_Sys_Req: return {0x37, true};
    case GDK_KEY_Control_L: return {0x1D, false};
    case GDK_KEY_Control_R: return {0x1D, true};
    case GDK_KEY_Alt_L:     return {0x38, false};
    case GDK_KEY_Alt_R: case GDK_KEY_ISO_Level3_Shift: return {0x38, true};
    case GDK_KEY_Shift_L:   return {0x2A, false};
    case GDK_KEY_Shift_R:   return {0x36, false};
    case GDK_KEY_Super_L:   return {0x5B, true};
    case GDK_KEY_Super_R:   return {0x5C, true};
    case GDK_KEY_Menu:      return {0x5D, true};
    case GDK_KEY_Home:      return {0x47, true};
    case GDK_KEY_Up:        return {0x48, true};
    case GDK_KEY_Page_Up:   return {0x49, true};
    case GDK_KEY_Left:      return {0x4B, true};
    case GDK_KEY_Right:     return {0x4D, true};
    case GDK_KEY_End:       return {0x4F, true};
    case GDK_KEY_Down:      return {0x50, true};
    case GDK_KEY_Page_Down: return {0x51, true};
    case GDK_KEY_Insert:    return {0x52, true};
    case GDK_KEY_Delete:    return {0x53, true};
    default:                return {0, false};
  }
}

inline WinScancode gdkEventToWinScancode(uint16_t hardwareKeycode, unsigned int keyval) {
  // Check unambiguous special/keypad/navigation keyvals first so non-evdev X11 servers (e.g. Xvnc/XRDP) work too.
  WinScancode sp = gdkSpecialKeyvalToWinScancode(keyval);
  if (sp.valid()) return sp;
  if (hardwareKeycode >= 8) {
    WinScancode ev = evdevToWinScancode(static_cast<uint16_t>(hardwareKeycode - 8));
    if (ev.valid()) return ev;
  }
  // Fallback for basic ASCII/function keyvals if hardware_keycode is synthetic/virtual.
  switch (keyval) {
    case GDK_KEY_Escape:    return {0x01, false};
    case GDK_KEY_BackSpace: return {0x0E, false};
    case GDK_KEY_Tab: case GDK_KEY_ISO_Left_Tab: return {0x0F, false};
    case GDK_KEY_Return:    return {0x1C, false};
    case GDK_KEY_space:     return {0x39, false};
    case GDK_KEY_Caps_Lock: return {0x3A, false};
    case GDK_KEY_Scroll_Lock: return {0x46, false};
    case GDK_KEY_F1:  return {0x3B, false};
    case GDK_KEY_F2:  return {0x3C, false};
    case GDK_KEY_F3:  return {0x3D, false};
    case GDK_KEY_F4:  return {0x3E, false};
    case GDK_KEY_F5:  return {0x3F, false};
    case GDK_KEY_F6:  return {0x40, false};
    case GDK_KEY_F7:  return {0x41, false};
    case GDK_KEY_F8:  return {0x42, false};
    case GDK_KEY_F9:  return {0x43, false};
    case GDK_KEY_F10: return {0x44, false};
    case GDK_KEY_F11: return {0x57, false};
    case GDK_KEY_F12: return {0x58, false};
    default: break;
  }
  return {0, false};
}

inline bool isAndroidLocalImeAllowedKeyval(unsigned int keyval, bool ctrlDown, bool altDown, bool imeComposing) {
  if (imeComposing) return false;
  switch (keyval) {
    case GDK_KEY_Shift_L: case GDK_KEY_Shift_R:
    case GDK_KEY_Control_L: case GDK_KEY_Control_R:
    case GDK_KEY_Alt_L: case GDK_KEY_Alt_R:
    case GDK_KEY_Super_L: case GDK_KEY_Super_R:
      return true;
    default: break;
  }
  if (!ctrlDown && !altDown) {
    switch (keyval) {
      case GDK_KEY_BackSpace:
      case GDK_KEY_Return:
      case GDK_KEY_KP_Enter:
      case GDK_KEY_Escape:
      case GDK_KEY_Tab:
      case GDK_KEY_ISO_Left_Tab:
      case GDK_KEY_Left: case GDK_KEY_Right:
      case GDK_KEY_Up: case GDK_KEY_Down:
      case GDK_KEY_Delete: case GDK_KEY_Home: case GDK_KEY_End:
        return true;
      default:
        return false;
    }
  }
  if (ctrlDown && !altDown) {
    switch (keyval) {
      case GDK_KEY_a: case GDK_KEY_A:
      case GDK_KEY_c: case GDK_KEY_C:
      case GDK_KEY_v: case GDK_KEY_V:
      case GDK_KEY_x: case GDK_KEY_X:
      case GDK_KEY_z: case GDK_KEY_Z:
      case GDK_KEY_y: case GDK_KEY_Y:
        return true;
      default:
        return false;
    }
  }
  return false;
}

}  // namespace ldq_viewer::keymap
