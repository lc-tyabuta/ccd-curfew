package render

import (
	"fmt"
	"strings"
	"unicode"
)

// SanitizeTerminalText makes untrusted text inert before terminal width
// measurement, truncation, styling, or plain output. Printable Unicode is
// preserved; every control rune is rendered as visible ASCII notation.
func SanitizeTerminalText(value string) string {
	var output strings.Builder
	for _, character := range value {
		if isBidiFormatting(character) {
			fmt.Fprintf(&output, `\u{%04X}`, character)
			continue
		}
		if !unicode.IsControl(character) {
			output.WriteRune(character)
			continue
		}
		switch character {
		case '\n':
			output.WriteString(`\n`)
		case '\r':
			output.WriteString(`\r`)
		case '\t':
			output.WriteString(`\t`)
		default:
			if character <= 0xff {
				fmt.Fprintf(&output, `\x%02X`, character)
			} else {
				fmt.Fprintf(&output, `\u{%04X}`, character)
			}
		}
	}
	return output.String()
}

func isBidiFormatting(character rune) bool {
	return character == '\u061c' || character == '\u200e' || character == '\u200f' ||
		character >= '\u202a' && character <= '\u202e' ||
		character >= '\u2066' && character <= '\u2069'
}
