package views

import (
	"reflect"
	"strings"
	"unicode"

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
