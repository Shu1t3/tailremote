package transport

import (
	"encoding/binary"
	"math"
	"regexp"
)

var keyCode = regexp.MustCompile("^[A-Za-z][A-Za-z0-9]{0,47}$")

// Exact binary subset produced by web/input-sender.js. No commands, JSON,
// clipboard, transfers, or system shortcuts are handled by this adapter.
func validInput(b []byte) bool {
	if len(b) < 2 {
		return false
	}
	switch b[0] {
	case 1:
		return len(b) == 10 && binary.LittleEndian.Uint32(b[6:]) != 0
	case 2, 3:
		return len(b) == 11 && b[2] <= 4 && binary.LittleEndian.Uint32(b[7:]) != 0
	case 4:
		if len(b) != 15 || b[2] > 3 {
			return false
		}
		for _, i := range []int{7, 11} {
			f := math.Float32frombits(binary.LittleEndian.Uint32(b[i:]))
			if !(f >= -1e6 && f <= 1e6) {
				return false
			}
		}
		return true
	case 5, 6:
		return len(b) > 4 && b[2] <= 1 && int(b[3]) == len(b)-4 && keyCode.Match(b[4:])
	}
	return false
}

// ValidInput applies the same binary allowlist before a native host injects input.
func ValidInput(data []byte) bool { return validInput(data) }
