// Package meeting задаёт контракт результата разбора встречи.
package meeting

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidResult означает, что ответ модели не соответствует контракту результата.
var ErrInvalidResult = errors.New("invalid model result")

// Result — каноническая форма результата для ответа модели и публичного JSON.
type Result struct {
	Summary []string `json:"summary"`
	Tasks   []Task   `json:"tasks"`
}

// Task — одно поручение с необязательными ответственными, сроком и цитатой.
type Task struct {
	Title    string  `json:"title"`
	Assignee *string `json:"assignee"`
	Due      *string `json:"due"`
	Evidence *string `json:"evidence"`
}

// FromModel разбирает сырой content ответа модели и точный снимок отправленного
// текста. Возвращает результат, готовый для json.Marshal клиенту. Любая ошибка
// структуры оборачивает ErrInvalidResult; неподтверждённая цитата ошибкой не является.
func FromModel(data []byte, source string) (Result, error) {
	var result Result

	// json/v2 отклоняет повторяющиеся ключи и учитывает регистр имён.
	// RejectUnknownMembers нужен и для имён не в том регистре: иначе, например,
	// "Assignee" был бы молча проигнорирован и ответственный пропал бы из задачи.
	if err := jsonv2.Unmarshal(data, &result, jsonv2.RejectUnknownMembers(true)); err != nil {
		return Result{}, fmt.Errorf("%w: malformed JSON or schema mismatch", ErrInvalidResult)
	}

	if len(result.Summary) < 1 || len(result.Summary) > 5 {
		return Result{}, fmt.Errorf("%w: summary must contain 1 to 5 items", ErrInvalidResult)
	}
	for i := range result.Summary {
		item := strings.TrimSpace(result.Summary[i])
		if item == "" {
			return Result{}, fmt.Errorf("%w: summary item %d must not be empty", ErrInvalidResult, i+1)
		}
		result.Summary[i] = item
	}

	// Массив, включая [], декодируется в non-nil срез. Отсутствующий tasks и null дают nil.
	if result.Tasks == nil {
		return Result{}, fmt.Errorf("%w: tasks is required", ErrInvalidResult)
	}
	for i := range result.Tasks {
		task := &result.Tasks[i]

		title := strings.TrimSpace(task.Title)
		if title == "" {
			return Result{}, fmt.Errorf("%w: task %d: title must not be empty", ErrInvalidResult, i+1)
		}
		task.Title = title
		task.Assignee = trimmedOrNil(task.Assignee)
		task.Due = trimmedOrNil(task.Due)

		if task.Evidence == nil || !uniqueQuote(source, *task.Evidence) {
			task.Evidence = nil
		}
	}

	return result, nil
}

func trimmedOrNil(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// uniqueQuote сообщает, что quote содержит не только пробельные символы и
// встречается в source ровно один раз. Сама quote не обрезается: подтверждённый
// текст должен дословно совпадать с исходником.
func uniqueQuote(source, quote string) bool {
	if strings.TrimSpace(quote) == "" {
		return false
	}
	first := strings.Index(source, quote)
	return first >= 0 && first == strings.LastIndex(source, quote)
}
