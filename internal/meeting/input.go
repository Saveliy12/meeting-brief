package meeting

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxTextRunes = 50000

// NormalizeText удаляет внешние Unicode White_Space и U+FEFF и возвращает
// снимок текста вместе с числом кодовых точек в нём.
func NormalizeText(text string) (string, int) {
	snapshot := strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\uFEFF'
	})
	return snapshot, utf8.RuneCountInString(snapshot)
}
