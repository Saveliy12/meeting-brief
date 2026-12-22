package meeting

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"testing"
)

func stringPtr(s string) *string {
	return &s
}

func TestFromModelRejectsInvalidResponses(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "пустой ввод", raw: ``},
		{name: "корневой массив", raw: `[]`},
		{name: "корневая строка", raw: `"текст"`},
		{name: "корневой null", raw: `null`},
		{name: "обрезанный JSON", raw: `{"summary":["Итог"],"tasks":[`},
		{name: "два JSON-значения подряд", raw: `{"summary":["Итог"],"tasks":[]}{"summary":["Ещё"],"tasks":[]}`},
		{name: "некорректный UTF-8", raw: string([]byte{'{', '"', 0xff, '"', ':', '1', '}'})},

		{name: "повторяющийся ключ summary", raw: `{"summary":["Первый"],"tasks":[],"summary":["Второй"]}`},
		{name: "повторяющийся ключ tasks не теряет задачи", raw: `{"summary":["Обсудили релиз"],"tasks":[{"title":"Подготовить макет"}],"tasks":[]}`},
		{name: "повторяющийся ключ внутри задачи", raw: `{"summary":["Итог"],"tasks":[{"title":"Первая","title":"Вторая"}]}`},

		{name: "summary с неверным регистром", raw: `{"Summary":["Итог"],"tasks":[]}`},
		{name: "tasks с неверным регистром", raw: `{"summary":["Итог"],"Tasks":[]}`},
		{name: "title с неверным регистром", raw: `{"summary":["Итог"],"tasks":[{"Title":"Задача"}]}`},
		{name: "assignee с неверным регистром", raw: `{"summary":["Итог"],"tasks":[{"title":"Задача","Assignee":"Аня"}]}`},

		{name: "неизвестное поле верхнего уровня", raw: `{"summary":["Итог"],"tasks":[],"notes":"лишнее"}`},
		{name: "неизвестное поле задачи", raw: `{"summary":["Итог"],"tasks":[{"title":"Задача","priority":"high"}]}`},

		{name: "summary отсутствует", raw: `{"tasks":[]}`},
		{name: "summary равен null", raw: `{"summary":null,"tasks":[]}`},
		{name: "summary пустой массив", raw: `{"summary":[],"tasks":[]}`},
		{name: "summary содержит больше пяти пунктов", raw: `{"summary":["1","2","3","4","5","6"],"tasks":[]}`},
		{name: "summary содержит пустую строку", raw: `{"summary":["Итог",""],"tasks":[]}`},
		{name: "summary содержит только пробелы", raw: `{"summary":["Итог"," \t\n"],"tasks":[]}`},
		{name: "summary не массив", raw: `{"summary":"Итог","tasks":[]}`},
		{name: "элемент summary не строка", raw: `{"summary":[1],"tasks":[]}`},
		{name: "элемент summary равен null", raw: `{"summary":[null],"tasks":[]}`},

		{name: "tasks отсутствует", raw: `{"summary":["Итог"]}`},
		{name: "tasks равен null", raw: `{"summary":["Итог"],"tasks":null}`},
		{name: "tasks не массив", raw: `{"summary":["Итог"],"tasks":{}}`},
		{name: "элемент tasks равен null", raw: `{"summary":["Итог"],"tasks":[null]}`},

		{name: "title отсутствует", raw: `{"summary":["Итог"],"tasks":[{}]}`},
		{name: "title равен null", raw: `{"summary":["Итог"],"tasks":[{"title":null}]}`},
		{name: "title пустой", raw: `{"summary":["Итог"],"tasks":[{"title":""}]}`},
		{name: "title только из пробелов", raw: `{"summary":["Итог"],"tasks":[{"title":" \t "}]}`},
		{name: "title не строка", raw: `{"summary":["Итог"],"tasks":[{"title":42}]}`},

		{name: "assignee не строка", raw: `{"summary":["Итог"],"tasks":[{"title":"Задача","assignee":42}]}`},
		{name: "due не строка", raw: `{"summary":["Итог"],"tasks":[{"title":"Задача","due":true}]}`},
		{name: "evidence не строка", raw: `{"summary":["Итог"],"tasks":[{"title":"Задача","evidence":["фраза"]}]}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := FromModel([]byte(tt.raw), "")
			if err == nil {
				t.Fatalf("ожидалась ошибка, получен результат: %#v", result)
			}
			if !errors.Is(err, ErrInvalidResult) {
				t.Fatalf("ошибка %q не оборачивает ErrInvalidResult", err)
			}
			if result.Summary != nil || result.Tasks != nil {
				t.Errorf("при ошибке ожидался нулевой Result, получен: %#v", result)
			}
		})
	}
}

func TestFromModelNormalizesValidResult(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		source string
		want   Result
	}{
		{
			name: "обязательные поля без необязательных",
			raw:  `{"summary":["Обсудили релиз"],"tasks":[{"title":"Подготовить макет"}]}`,
			want: Result{
				Summary: []string{"Обсудили релиз"},
				Tasks:   []Task{{Title: "Подготовить макет"}},
			},
		},
		{
			name: "внешние пробелы обрезаются, внутренние сохраняются",
			raw:  `{"summary":["  Обсудили релиз  "],"tasks":[{"title":"  Подготовить  финальный макет  ","assignee":"  Аня  ","due":" к пятнице "}]}`,
			want: Result{
				Summary: []string{"Обсудили релиз"},
				Tasks: []Task{{
					Title:    "Подготовить  финальный макет",
					Assignee: stringPtr("Аня"),
					Due:      stringPtr("к пятнице"),
				}},
			},
		},
		{
			name:   "пустые необязательные поля превращаются в null",
			raw:    `{"summary":["Итог"],"tasks":[{"title":"Задача","assignee":"","due":" \t\n","evidence":""}]}`,
			source: "Задача",
			want: Result{
				Summary: []string{"Итог"},
				Tasks:   []Task{{Title: "Задача"}},
			},
		},
		{
			name:   "null в необязательных полях остаётся null",
			raw:    `{"summary":["Итог"],"tasks":[{"title":"Задача","assignee":null,"due":null,"evidence":null}]}`,
			source: "Задача",
			want: Result{
				Summary: []string{"Итог"},
				Tasks:   []Task{{Title: "Задача"}},
			},
		},
		{
			name:   "несколько пунктов резюме сохраняют порядок",
			raw:    `{"summary":[" Первый ","Второй","Третий","Четвёртый","Пятый"],"tasks":[]}`,
			source: "",
			want: Result{
				Summary: []string{"Первый", "Второй", "Третий", "Четвёртый", "Пятый"},
				Tasks:   []Task{},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromModel([]byte(tt.raw), tt.source)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("получено %#v, ожидалось %#v", got, tt.want)
			}
		})
	}
}

func TestFromModelVerifiesEvidence(t *testing.T) {
	tests := []struct {
		name     string
		source   string
		evidence string
		wantKept bool
	}{
		{
			name:     "точное уникальное вхождение",
			source:   "Аня подготовит макет.",
			evidence: "Аня подготовит макет",
			wantKept: true,
		},
		{
			name:     "регистр учитывается",
			source:   "Аня подготовит макет",
			evidence: "аня подготовит макет",
		},
		{
			name:     "кириллица и кавычки",
			source:   "Аня — подготовит макет «Главная».",
			evidence: "подготовит макет «Главная»",
			wantKept: true,
		},
		{
			name:     "эмодзи перед цитатой",
			source:   "📌 Роман поправит подпись «Вход».",
			evidence: "Роман поправит подпись «Вход»",
			wantKept: true,
		},
		{
			name:     "CRLF в цитате сохраняется",
			source:   "Аня подготовит макет.\r\nБорис проверит форму.",
			evidence: "макет.\r\nБорис",
			wantKept: true,
		},
		{
			name:     "LF не совпадает с CRLF",
			source:   "Аня подготовит макет.\r\nБорис проверит форму.",
			evidence: "макет.\nБорис",
		},
		{
			name:     "HTML-теги и метасимволы ищутся буквально",
			source:   `<b>Света</b> проверит (a+b).*`,
			evidence: `(a+b).*`,
			wantKept: true,
		},
		{
			name:     "HTML в цитате сохраняется дословно",
			source:   `<b>Света</b> проверит ссылку`,
			evidence: `<b>Света</b> проверит`,
			wantKept: true,
		},
		{
			name:     "фраза отсутствует",
			source:   "Аня подготовит макет",
			evidence: "Борис проверит форму",
		},
		{
			name:     "изменён один символ",
			source:   "Аня подготовит макет",
			evidence: "Аня подготовит макеты",
		},
		{
			name:     "повторяющаяся фраза",
			source:   "Вера сверит цифры. Вера сверит цифры.",
			evidence: "Вера сверит цифры",
		},
		{
			name:     "перекрывающиеся вхождения",
			source:   "ааа",
			evidence: "аа",
		},
		{
			name:     "пробелы по краям не обрезаются при точном совпадении",
			source:   "Аня  подготовит макет",
			evidence: "  подготовит ",
			wantKept: true,
		},
		{
			name:     "пробелы по краям не помогают при несовпадении",
			source:   "Аня подготовит макет",
			evidence: " Аня подготовит ",
		},
		{
			name:     "цитата только из пробелов отклоняется",
			source:   "Аня   подготовит макет",
			evidence: "   ",
		},
		{
			name:     "цитата только из табуляции отклоняется",
			source:   "Аня\tподготовит",
			evidence: "\t",
		},
		{
			name:     "цитата только из неразрывного пробела отклоняется",
			source:   "Аня\u00a0подготовит",
			evidence: "\u00a0",
		},
		{
			name:     "пустая цитата",
			source:   "Аня подготовит макет",
			evidence: "",
		},
		{
			name:     "пустой исходник",
			source:   "",
			evidence: "Аня подготовит макет",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := jsonv2.Marshal(Result{
				Summary: []string{"Итог"},
				Tasks: []Task{{
					Title:    "Задача",
					Evidence: &tt.evidence,
				}},
			})
			if err != nil {
				t.Fatalf("не удалось подготовить JSON: %v", err)
			}

			got, err := FromModel(data, tt.source)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if len(got.Tasks) != 1 || got.Tasks[0].Title != "Задача" {
				t.Fatalf("задача должна сохраниться, получено: %#v", got.Tasks)
			}

			evidence := got.Tasks[0].Evidence
			if !tt.wantKept {
				if evidence != nil {
					t.Errorf("ожидался evidence = nil, получено %q", *evidence)
				}
				return
			}
			if evidence == nil {
				t.Fatal("ожидалась подтверждённая цитата, получен nil")
			}
			if *evidence != tt.evidence {
				t.Errorf("цитата изменена: получено %q, ожидалось %q", *evidence, tt.evidence)
			}
		})
	}
}

func TestResultJSONContract(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		source string
		want   string
	}{
		{
			name: "пустой список задач сериализуется как массив",
			raw:  `{"summary":["Встреча прошла в офисе."],"tasks":[]}`,
			want: `{"summary":["Встреча прошла в офисе."],"tasks":[]}`,
		},
		{
			name:   "все необязательные поля присутствуют",
			raw:    `{"summary":["Команда договорилась выпустить первую версию в пятницу."],"tasks":[{"title":"Подготовить макет","assignee":"Аня","evidence":"Аня подготовит макет"}]}`,
			source: "Аня подготовит макет.",
			want:   `{"summary":["Команда договорилась выпустить первую версию в пятницу."],"tasks":[{"title":"Подготовить макет","assignee":"Аня","due":null,"evidence":"Аня подготовит макет"}]}`,
		},
		{
			name:   "неподтверждённая цитата сериализуется как null",
			raw:    `{"summary":["Итог"],"tasks":[{"title":"Проверить форму","evidence":"Аня подготовит макет"}]}`,
			source: "Борис проверит форму.",
			want:   `{"summary":["Итог"],"tasks":[{"title":"Проверить форму","assignee":null,"due":null,"evidence":null}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := FromModel([]byte(tt.raw), tt.source)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			got, err := jsonv2.Marshal(&result)
			if err != nil {
				t.Fatalf("не удалось сериализовать результат: %v", err)
			}
			if string(got) != tt.want {
				t.Errorf("получено %s, ожидалось %s", got, tt.want)
			}
		})
	}
}
