package tui

import "unicode/utf8"

// KeyKind identifies a normalized terminal input event.
type KeyKind int

const (
	KeyNone KeyKind = iota
	KeyRune
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyTab
	KeyShiftTab
	KeyEsc
	KeyCtrlC
	KeyEnter
)

// Key represents one parsed keypress.
type Key struct {
	Kind KeyKind
	Rune rune
}

// ParseKey decodes the first keypress from raw terminal bytes and returns the bytes consumed.
func ParseKey(buf []byte) (Key, int) {
	if len(buf) == 0 {
		return Key{Kind: KeyNone}, 0
	}

	b := buf[0]
	switch b {
	case 0x03: // Ctrl-C
		return Key{Kind: KeyCtrlC}, 1
	case '\t':
		return Key{Kind: KeyTab}, 1
	case '\r', '\n':
		return Key{Kind: KeyEnter}, 1
	case 0x1b: // Escape or CSI / SS3 sequence
		if len(buf) == 1 {
			return Key{Kind: KeyEsc}, 1
		}
		if buf[1] == '[' && len(buf) >= 3 {
			switch buf[2] {
			case 'A':
				return Key{Kind: KeyUp}, 3
			case 'B':
				return Key{Kind: KeyDown}, 3
			case 'C':
				return Key{Kind: KeyRight}, 3
			case 'D':
				return Key{Kind: KeyLeft}, 3
			case 'Z':
				return Key{Kind: KeyShiftTab}, 3
			}
			// Skip unknown CSI sequence up to its final byte (0x40..0x7E).
			for i := 2; i < len(buf); i++ {
				if buf[i] >= 0x40 && buf[i] <= 0x7e {
					return Key{Kind: KeyNone}, i + 1
				}
			}
			return Key{Kind: KeyNone}, len(buf)
		}
		if buf[1] == 'O' && len(buf) >= 3 {
			switch buf[2] {
			case 'A':
				return Key{Kind: KeyUp}, 3
			case 'B':
				return Key{Kind: KeyDown}, 3
			case 'C':
				return Key{Kind: KeyRight}, 3
			case 'D':
				return Key{Kind: KeyLeft}, 3
			}
			return Key{Kind: KeyNone}, 3
		}
		return Key{Kind: KeyEsc}, 1
	default:
		if b >= 0x20 && b < 0x7f {
			return Key{Kind: KeyRune, Rune: rune(b)}, 1
		}
		if b >= 0x80 && utf8.FullRune(buf) {
			r, sz := utf8.DecodeRune(buf)
			if r != utf8.RuneError || sz > 1 {
				return Key{Kind: KeyRune, Rune: r}, sz
			}
		}
		return Key{Kind: KeyNone}, 1
	}
}
