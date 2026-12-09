package main

import "strings"

// asciiFold maps a non-ASCII rune to a plain ASCII stand-in.
// Runes that are not listed are dropped. The map is filled in init
// from short groups so the list stays readable.
var asciiFold map[rune]string

func init() {
	asciiFold = make(map[rune]string)
	add := func(to, letters string) {
		for _, r := range letters {
			asciiFold[r] = to
		}
	}
	// Accented Latin letters become the base letter. A BBS terminal
	// only draws bytes 0-127, and the door's model reads ASCII.
	add("A", "ÀÁÂÃÄÅ")
	add("a", "àáâãäå")
	add("AE", "Æ")
	add("ae", "æ")
	add("C", "Ç")
	add("c", "ç")
	add("E", "ÈÉÊË")
	add("e", "èéêë")
	add("I", "ÌÍÎÏ")
	add("i", "ìíîï")
	add("N", "Ñ")
	add("n", "ñ")
	add("O", "ÒÓÔÕÖØ")
	add("o", "òóôõöø")
	add("OE", "Œ")
	add("oe", "œ")
	add("ss", "ß")
	add("U", "ÙÚÛÜ")
	add("u", "ùúûü")
	add("Y", "ÝŸ")
	add("y", "ýÿ")

	// Punctuation uses code points so the source does not depend on
	// which quote a font draws. Smart quotes and dashes are the ones
	// word processors put in pages.
	for _, r := range []rune{'\u2018', '\u2019', '\u201A', '\u201B'} {
		asciiFold[r] = "'"
	}
	for _, r := range []rune{'\u201C', '\u201D', '\u201E', '\u201F', '\u00AB', '\u00BB'} {
		asciiFold[r] = `"`
	}
	for _, r := range []rune{'\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212'} {
		asciiFold[r] = "-"
	}
	asciiFold['\u2026'] = "..."
	asciiFold['\u2022'] = "*"
	asciiFold['\u00B7'] = "*"
	asciiFold['\u00D7'] = "x"
	asciiFold['\u00F7'] = "/"

	// Unicode spaces become a normal space so words do not glue
	// together when the original character is dropped.
	for _, r := range []rune{
		'\u00A0', '\u2000', '\u2001', '\u2002', '\u2003', '\u2004',
		'\u2005', '\u2006', '\u2007', '\u2008', '\u2009', '\u200A',
		'\u202F', '\u205F', '\u3000',
	} {
		asciiFold[r] = " "
	}
}

// toASCII returns s as 7-bit text.
//
// A newline is kept. A tab becomes a space. Every other control
// character, including escape and DEL, is dropped. Common punctuation
// and Western European accented letters are folded. Emoji and anything
// else with no entry is removed.
//
// This does not decode HTML entities. The HTML parser already turned
// &amp; into & before this runs.
func toASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7F:
			// Other controls would confuse a terminal if this text
			// were ever shown raw.
		case r < 0x7F:
			b.WriteRune(r)
		default:
			if repl, ok := asciiFold[r]; ok {
				b.WriteString(repl)
			}
		}
	}
	return b.String()
}
