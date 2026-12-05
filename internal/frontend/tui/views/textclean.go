package views

import (
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// keepsLines names the fields whose text is shown as lines (a file's content, an edit's old and new
// text, a whole reply): they keep newlines and tabs. Every other string is shown on one line.
var keepsLines = map[string]bool{"Content": true, "OldString": true, "NewString": true, "OutputText": true}

// shownCopy returns a copy of v with every exported string in it, in nested structs, pointers and
// slices too, made safe to draw: escape codes removed, so a transcript cannot recolor, clear or retitle
// the terminal, and control characters turned into spaces (newlines and tabs kept in keepsLines fields).
// It walks the fields by reflection so a text field added later is cleaned without anyone listing it.
// v itself is not changed; ids and paths lose nothing they could legitimately hold.
func shownCopy(v any) any {
	if v == nil {
		return nil
	}
	c := reflect.New(reflect.TypeOf(v)).Elem()
	c.Set(reflect.ValueOf(v))
	cleanValue(c, false)
	return c.Interface()
}

func cleanValue(v reflect.Value, keep bool) {
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			if keep {
				v.SetString(shownBlock(v.String()))
			} else {
				v.SetString(shownText(v.String()))
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if f := v.Type().Field(i); f.IsExported() {
				cleanValue(v.Field(i), keepsLines[f.Name])
			}
		}
	case reflect.Pointer:
		if !v.IsNil() && v.CanSet() {
			p := reflect.New(v.Type().Elem())
			p.Elem().Set(v.Elem())
			cleanValue(p.Elem(), keep)
			v.Set(p)
		}
	case reflect.Slice:
		if !v.IsNil() && v.CanSet() {
			s := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			reflect.Copy(s, v)
			for i := 0; i < s.Len(); i++ {
				cleanValue(s.Index(i), keep)
			}
			v.Set(s)
		}
	}
}

// shownText is transcript text made safe to put on one terminal line: escape codes removed and every
// control character (newline, tab, bell) turned into a space.
func shownText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(s))
}

// shownBlock is shownText for text whose lines matter: newlines and tabs stay.
func shownBlock(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(s))
}

// TerminalSafe is a frame made safe to hand to the terminal: colour codes (CSI ... m with numeric
// parameters) and line breaks stay; every other escape sequence (window title, clipboard, hyperlink,
// cursor move, screen clear, device strings), 8-bit control codes and other control characters go, and
// a tab becomes a space. The TUI's own views draw only colours, so this changes nothing they draw;
// what it removes can only have come from a transcript, a command's output or another program.
func TerminalSafe(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == 0x1b:
			i = skipEscape(s, i, &b)
		case c == '\n':
			b.WriteByte(c)
			i++
		case c == '\t':
			b.WriteByte(' ')
			i++
		case c < 0x20 || c == 0x7f:
			i++
		case c >= 0x80:
			r, n := utf8.DecodeRuneInString(s[i:])
			// C1 controls (U+0080 to U+009F) go, and so does a byte that is not UTF-8: some terminals
			// read a raw 0x9b as CSI.
			if (r < 0x80 || r > 0x9f) && (r != utf8.RuneError || n != 1) {
				b.WriteString(s[i : i+n])
			}
			i += n
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// skipEscape handles the escape sequence at s[i]: a colour code is copied to b, anything else dropped.
// It returns the index after the sequence.
func skipEscape(s string, i int, b *strings.Builder) int {
	if i+1 >= len(s) {
		return len(s)
	}
	switch s[i+1] {
	case '[': // CSI: parameters and intermediates (0x20 to 0x3F), then one final byte
		j := i + 2
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j >= len(s) {
			return len(s)
		}
		if s[j] == 'm' && strings.Trim(s[i+2:j], "0123456789;:") == "" {
			b.WriteString(s[i : j+1])
		}
		return j + 1
	case ']', 'P', 'X', '^', '_': // OSC and the device strings: up to BEL or ST (ESC \)
		for j := i + 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	default: // a two-byte escape (ESC 7, ESC =, ...)
		return i + 2
	}
}
