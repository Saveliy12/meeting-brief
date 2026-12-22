package meeting

import (
	"strings"
	"testing"
)

func TestNormalizeText(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		want      string
		wantRunes int
	}{
		{
			name:      "обычные внешние пробелы",
			input:     "  \t\n Аня подготовит макет. \r\n ",
			want:      "Аня подготовит макет.",
			wantRunes: 21,
		},
		{
			name:      "Unicode White_Space и U+FEFF по краям",
			input:     "\uFEFF\u0085\u00a0текст встречи\u2003\uFEFF",
			want:      "текст встречи",
			wantRunes: 13,
		},
		{
			name:      "внутренние пробелы и переносы сохраняются",
			input:     "  Аня:  привет\r\nБорис: пока  ",
			want:      "Аня:  привет\r\nБорис: пока",
			wantRunes: 25,
		},
		{
			name:      "U+FEFF внутри текста не удаляется",
			input:     "а\uFEFFб",
			want:      "а\uFEFFб",
			wantRunes: 3,
		},
		{
			name:      "эмодзи считается одной кодовой точкой",
			input:     "📌 Роман",
			want:      "📌 Роман",
			wantRunes: 7,
		},
		{
			name:      "только пробелы",
			input:     " \t\r\n\u00a0\uFEFF",
			want:      "",
			wantRunes: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, runes := NormalizeText(tt.input)
			if got != tt.want {
				t.Errorf("текст = %q, ожидалось %q", got, tt.want)
			}
			if runes != tt.wantRunes {
				t.Errorf("кодовых точек = %d, ожидалось %d", runes, tt.wantRunes)
			}
		})
	}
}

func TestNormalizeTextLimitBoundary(t *testing.T) {
	for _, tt := range []struct {
		name  string
		count int
	}{
		{name: "ровно 50000", count: 50000},
		{name: "50001", count: 50001},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := "  " + strings.Repeat("😀", tt.count) + "  "
			_, got := NormalizeText(input)
			if got != tt.count {
				t.Errorf("кодовых точек = %d, ожидалось %d", got, tt.count)
			}
		})
	}
}
