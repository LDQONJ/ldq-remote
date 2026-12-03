package tunnel

// WindowsScancode represents a PS/2 Set-1 scancode and extended (E0) flag used by DirectStream MSG_KEY_EVENT.
type WindowsScancode struct {
	Code     uint16
	Extended bool
}

type scancodeMacEntry struct {
	win WindowsScancode
	mac uint16
}

// Carbon HIToolbox ANSI kVK_* constants <-> Windows Set-1 scancodes.
var baseKeymapEntries = []scancodeMacEntry{
	// Letters
	{WindowsScancode{0x1E, false}, 0x00}, // A
	{WindowsScancode{0x1F, false}, 0x01}, // S
	{WindowsScancode{0x20, false}, 0x02}, // D
	{WindowsScancode{0x21, false}, 0x03}, // F
	{WindowsScancode{0x23, false}, 0x04}, // H
	{WindowsScancode{0x22, false}, 0x05}, // G
	{WindowsScancode{0x2C, false}, 0x06}, // Z
	{WindowsScancode{0x2D, false}, 0x07}, // X
	{WindowsScancode{0x2E, false}, 0x08}, // C
	{WindowsScancode{0x2F, false}, 0x09}, // V
	{WindowsScancode{0x30, false}, 0x0B}, // B
	{WindowsScancode{0x10, false}, 0x0C}, // Q
	{WindowsScancode{0x11, false}, 0x0D}, // W
	{WindowsScancode{0x12, false}, 0x0E}, // E
	{WindowsScancode{0x13, false}, 0x0F}, // R
	{WindowsScancode{0x15, false}, 0x10}, // Y
	{WindowsScancode{0x14, false}, 0x11}, // T
	{WindowsScancode{0x18, false}, 0x1F}, // O
	{WindowsScancode{0x16, false}, 0x20}, // U
	{WindowsScancode{0x17, false}, 0x22}, // I
	{WindowsScancode{0x19, false}, 0x23}, // P
	{WindowsScancode{0x26, false}, 0x25}, // L
	{WindowsScancode{0x24, false}, 0x26}, // J
	{WindowsScancode{0x25, false}, 0x28}, // K
	{WindowsScancode{0x31, false}, 0x2D}, // N
	{WindowsScancode{0x32, false}, 0x2E}, // M

	// Top-row digits and symbols
	{WindowsScancode{0x02, false}, 0x12}, // 1
	{WindowsScancode{0x03, false}, 0x13}, // 2
	{WindowsScancode{0x04, false}, 0x14}, // 3
	{WindowsScancode{0x05, false}, 0x15}, // 4
	{WindowsScancode{0x07, false}, 0x16}, // 6
	{WindowsScancode{0x06, false}, 0x17}, // 5
	{WindowsScancode{0x0D, false}, 0x18}, // =
	{WindowsScancode{0x0A, false}, 0x19}, // 9
	{WindowsScancode{0x08, false}, 0x1A}, // 7
	{WindowsScancode{0x0C, false}, 0x1B}, // -
	{WindowsScancode{0x09, false}, 0x1C}, // 8
	{WindowsScancode{0x0B, false}, 0x1D}, // 0

	// Punctuation and control keys
	{WindowsScancode{0x1B, false}, 0x1E}, // ]
	{WindowsScancode{0x1A, false}, 0x21}, // [
	{WindowsScancode{0x1C, false}, 0x24}, // Return
	{WindowsScancode{0x28, false}, 0x27}, // '
	{WindowsScancode{0x27, false}, 0x29}, // ;
	{WindowsScancode{0x2B, false}, 0x2A}, // \
	{WindowsScancode{0x33, false}, 0x2B}, // ,
	{WindowsScancode{0x35, false}, 0x2C}, // /
	{WindowsScancode{0x34, false}, 0x2F}, // .
	{WindowsScancode{0x0F, false}, 0x30}, // Tab
	{WindowsScancode{0x39, false}, 0x31}, // Space
	{WindowsScancode{0x29, false}, 0x32}, // `
	{WindowsScancode{0x0E, false}, 0x33}, // Backspace (kVK_Delete)
	{WindowsScancode{0x01, false}, 0x35}, // Escape

	// Non-swapped physical modifiers
	{WindowsScancode{0x2A, false}, 0x38}, // Left Shift
	{WindowsScancode{0x3A, false}, 0x39}, // CapsLock
	{WindowsScancode{0x38, false}, 0x3A}, // Left Alt / Option
	{WindowsScancode{0x36, false}, 0x3C}, // Right Shift
	{WindowsScancode{0x38, true}, 0x3D},  // Right Alt / Option
	{WindowsScancode{0x5B, true}, 0x37},  // Left Win / Command (physical)
	{WindowsScancode{0x5C, true}, 0x36},  // Right Win / Command (physical)
	{WindowsScancode{0x1D, false}, 0x3B}, // Left Ctrl (physical)
	{WindowsScancode{0x1D, true}, 0x3E},  // Right Ctrl (physical)

	// Keypad
	{WindowsScancode{0x53, false}, 0x41}, // Keypad .
	{WindowsScancode{0x37, false}, 0x43}, // Keypad *
	{WindowsScancode{0x4E, false}, 0x45}, // Keypad +
	{WindowsScancode{0x45, false}, 0x47}, // NumLock / Keypad Clear
	{WindowsScancode{0x35, true}, 0x4B},  // Keypad /
	{WindowsScancode{0x1C, true}, 0x4C},  // Keypad Enter
	{WindowsScancode{0x4A, false}, 0x4E}, // Keypad -
	{WindowsScancode{0x52, false}, 0x52}, // Keypad 0
	{WindowsScancode{0x4F, false}, 0x53}, // Keypad 1
	{WindowsScancode{0x50, false}, 0x54}, // Keypad 2
	{WindowsScancode{0x51, false}, 0x55}, // Keypad 3
	{WindowsScancode{0x4B, false}, 0x56}, // Keypad 4
	{WindowsScancode{0x4C, false}, 0x57}, // Keypad 5
	{WindowsScancode{0x4D, false}, 0x58}, // Keypad 6
	{WindowsScancode{0x47, false}, 0x59}, // Keypad 7
	{WindowsScancode{0x48, false}, 0x5B}, // Keypad 8
	{WindowsScancode{0x49, false}, 0x5C}, // Keypad 9

	// Function keys
	{WindowsScancode{0x3F, false}, 0x60}, // F5
	{WindowsScancode{0x40, false}, 0x61}, // F6
	{WindowsScancode{0x41, false}, 0x62}, // F7
	{WindowsScancode{0x3D, false}, 0x63}, // F3
	{WindowsScancode{0x42, false}, 0x64}, // F8
	{WindowsScancode{0x43, false}, 0x65}, // F9
	{WindowsScancode{0x57, false}, 0x67}, // F11
	{WindowsScancode{0x44, false}, 0x6D}, // F10
	{WindowsScancode{0x58, false}, 0x6F}, // F12
	{WindowsScancode{0x3E, false}, 0x76}, // F4
	{WindowsScancode{0x3C, false}, 0x78}, // F2
	{WindowsScancode{0x3B, false}, 0x7A}, // F1

	// Navigation cluster
	{WindowsScancode{0x52, true}, 0x72}, // Insert / Help
	{WindowsScancode{0x47, true}, 0x73}, // Home
	{WindowsScancode{0x49, true}, 0x74}, // PageUp
	{WindowsScancode{0x53, true}, 0x75}, // Forward Delete
	{WindowsScancode{0x4F, true}, 0x77}, // End
	{WindowsScancode{0x51, true}, 0x79}, // PageDown
	{WindowsScancode{0x4B, true}, 0x7B}, // LeftArrow
	{WindowsScancode{0x4D, true}, 0x7C}, // RightArrow
	{WindowsScancode{0x50, true}, 0x7D}, // DownArrow
	{WindowsScancode{0x48, true}, 0x7E}, // UpArrow
}

var (
	winToMacKeymap map[WindowsScancode]uint16
	macToWinKeymap map[uint16]WindowsScancode
)

func init() {
	winToMacKeymap = make(map[WindowsScancode]uint16, len(baseKeymapEntries))
	macToWinKeymap = make(map[uint16]WindowsScancode, len(baseKeymapEntries))
	for _, entry := range baseKeymapEntries {
		winToMacKeymap[entry.win] = entry.mac
		macToWinKeymap[entry.mac] = entry.win
	}
}

// WindowsScancodeToMacKeyCode translates a Windows Set-1 scancode to a macOS Carbon CGKeyCode.
// When swapCmdCtrl is true, Left/Right Ctrl map to macOS Command and Left/Right Win map to macOS Control.
func WindowsScancodeToMacKeyCode(code uint16, extended bool, swapCmdCtrl bool) (uint16, bool) {
	if swapCmdCtrl {
		switch {
		case code == 0x1D && !extended: // Left Ctrl -> Command
			return 0x37, true
		case code == 0x1D && extended: // Right Ctrl -> Right Command
			return 0x36, true
		case code == 0x5B && extended: // Left Win -> Control
			return 0x3B, true
		case code == 0x5C && extended: // Right Win -> Right Control
			return 0x3E, true
		}
	}
	v, ok := winToMacKeymap[WindowsScancode{Code: code, Extended: extended}]
	return v, ok
}

// MacKeyCodeToWindowsScancode translates a macOS Carbon CGKeyCode to a Windows Set-1 scancode.
// When swapCmdCtrl is true, Command maps to Windows Ctrl and macOS Control maps to Windows Win.
func MacKeyCodeToWindowsScancode(macKeyCode uint16, swapCmdCtrl bool) (code uint16, extended bool, ok bool) {
	if swapCmdCtrl {
		switch macKeyCode {
		case 0x37: // Command -> Left Ctrl
			return 0x1D, false, true
		case 0x36: // Right Command -> Right Ctrl
			return 0x1D, true, true
		case 0x3B: // Control -> Left Win
			return 0x5B, true, true
		case 0x3E: // Right Control -> Right Win
			return 0x5C, true, true
		}
	}
	sc, ok := macToWinKeymap[macKeyCode]
	return sc.Code, sc.Extended, ok
}
