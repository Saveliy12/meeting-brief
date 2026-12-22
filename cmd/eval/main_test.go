package main

import (
	"strings"
	"testing"
)

func TestAllCases(t *testing.T) {
	cases := allCases()
	if len(cases) != 14 {
		t.Fatalf("ожидалось 14 кейсов, получено %d", len(cases))
	}

	seen := make(map[string]bool, len(cases))
	for _, c := range cases {
		if seen[c.ID] {
			t.Errorf("кейс %s повторяется", c.ID)
		}
		seen[c.ID] = true
		if c.Input == "" {
			t.Errorf("%s: пустой ввод", c.ID)
		}
		if c.Expectation == "" {
			t.Errorf("%s: пустое ожидание", c.ID)
		}
	}
	for _, id := range []string{"E01", "E02", "E03", "E04", "E05", "E06", "E07", "E08", "E09", "E10", "E11", "E12", "E13", "E14"} {
		if !seen[id] {
			t.Errorf("отсутствует кейс %s", id)
		}
	}
}

func TestLongMeeting(t *testing.T) {
	input := longMeeting()
	if !strings.HasPrefix(input, "Миша подготовит отчёт.\n") {
		t.Error("E10 должен начинаться с поручения Миши и переноса строки")
	}
	if !strings.HasSuffix(input, "\nЛиза отправит письмо завтра.") {
		t.Error("E10 должен заканчиваться поручением Лизы с переносом строки перед ним")
	}
	if got := strings.Count(input, "Обсудили текущую статистику проекта. "); got != 900 {
		t.Errorf("в E10 ожидалось 900 повторов, получено %d", got)
	}
}

func TestSelectCases(t *testing.T) {
	got, err := selectCases(" e02, E11 ")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(got) != 2 || got[0].ID != "E02" || got[1].ID != "E11" {
		t.Errorf("получено %#v", got)
	}

	all, err := selectCases("")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(all) != 14 {
		t.Errorf("без -only ожидались все 14 кейсов, получено %d", len(all))
	}

	if _, err := selectCases("E01,E99"); err == nil {
		t.Error("ожидалась ошибка для неизвестного кейса")
	}
	if _, err := selectCases(","); err == nil {
		t.Error("ожидалась ошибка для пустого списка идентификаторов")
	}
}
