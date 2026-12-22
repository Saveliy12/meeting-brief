package api

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"meetingapp/internal/llm"
	"meetingapp/internal/meeting"
)

type analyzerFunc func(context.Context, string) (meeting.Result, error)

func (f analyzerFunc) Analyze(ctx context.Context, text string) (meeting.Result, error) {
	return f(ctx, text)
}

func strPtr(s string) *string {
	return &s
}

func newTestHandler(analyzer Analyzer, limit int, window time.Duration, now func() time.Time) *Handler {
	return &Handler{
		analyzer: analyzer,
		limiter:  newRateLimiter(limit, window, now),
	}
}

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func doRequest(t *testing.T, h http.Handler, method, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/analyze", strings.NewReader(body))
	req.RemoteAddr = "203.0.113.10:1234"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorEnvelope {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("тело ошибки не JSON: %v; тело: %q", err, rec.Body.String())
	}
	return envelope
}

func TestHandlerSuccess(t *testing.T) {
	var gotText string
	want := meeting.Result{
		Summary: []string{"Аня подготовит макет."},
		Tasks: []meeting.Task{{
			Title:    "Подготовить макет",
			Assignee: strPtr("Аня"),
			Evidence: strPtr("Аня подготовит макет"),
		}},
	}
	h := newTestHandler(analyzerFunc(func(_ context.Context, text string) (meeting.Result, error) {
		gotText = text
		return want, nil
	}), 10, time.Minute, fixedClock(time.Unix(1000, 0)))

	rec := doRequest(t, h, http.MethodPost, "application/json; charset=utf-8", `{"text":"  \uFEFFАня подготовит макет.  "}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("статус = %d, ожидался 200; тело: %s", rec.Code, rec.Body.String())
	}
	if gotText != "Аня подготовит макет." {
		t.Errorf("в анализатор передан текст %q, ожидался нормализованный снимок", gotText)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}

	var got meeting.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("ответ не JSON: %v", err)
	}
	if got.Summary[0] != want.Summary[0] || len(got.Tasks) != 1 || got.Tasks[0].Title != want.Tasks[0].Title {
		t.Errorf("получен неожиданный результат: %#v", got)
	}
	if got.Tasks[0].Due != nil {
		t.Errorf("due должен сериализоваться как null, получено: %#v", got.Tasks[0].Due)
	}
}

func TestHandlerRejectsInvalidRequests(t *testing.T) {
	tooLong := `{"text":"` + strings.Repeat("😀", meeting.MaxTextRunes+1) + `"}`

	tests := []struct {
		name        string
		method      string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
		wantMessage string
		wantAllow   string
	}{
		{
			name:        "GET не поддерживается",
			method:      http.MethodGet,
			contentType: "application/json",
			wantStatus:  http.StatusMethodNotAllowed,
			wantCode:    "method_not_allowed",
			wantMessage: "Этот метод не поддерживается.",
			wantAllow:   http.MethodPost,
		},
		{
			name:        "неверный Content-Type",
			method:      http.MethodPost,
			contentType: "text/plain",
			body:        `{"text":"Аня подготовит макет."}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "без Content-Type",
			method:      http.MethodPost,
			body:        `{"text":"Аня подготовит макет."}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "повреждённый JSON",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "корневой массив",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `[]`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "два JSON-объекта подряд",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":"первый"}{"text":"второй"}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "текст после JSON-объекта",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":"Аня подготовит макет."} лишнее`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "нет поля text",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "text равен null",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":null}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "text не строка",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":42}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "неизвестное поле",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":"Аня подготовит макет.","extra":1}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "повторяющийся ключ",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":"первый","text":"второй"}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "invalid_request",
			wantMessage: "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.",
		},
		{
			name:        "пустой текст",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":""}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "empty_text",
			wantMessage: "Введите текст встречи.",
		},
		{
			name:        "текст только из пробелов и U+FEFF",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        `{"text":" \t\n\uFEFF"}`,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "empty_text",
			wantMessage: "Введите текст встречи.",
		},
		{
			name:        "текст длиннее лимита",
			method:      http.MethodPost,
			contentType: "application/json",
			body:        tooLong,
			wantStatus:  http.StatusBadRequest,
			wantCode:    "text_too_long",
			wantMessage: "Текст встречи длиннее 50 000 символов. Сократите его и попробуйте снова.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			h := newTestHandler(analyzerFunc(func(context.Context, string) (meeting.Result, error) {
				called = true
				return meeting.Result{Summary: []string{"не должно вызываться"}, Tasks: []meeting.Task{}}, nil
			}), 100, time.Minute, fixedClock(time.Unix(1000, 0)))

			rec := doRequest(t, h, tt.method, tt.contentType, tt.body)

			if called {
				t.Error("анализатор не должен вызываться при ошибке запроса")
			}
			if rec.Code != tt.wantStatus {
				t.Errorf("статус = %d, ожидался %d; тело: %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			envelope := decodeError(t, rec)
			if envelope.Error.Code != tt.wantCode {
				t.Errorf("code = %q, ожидался %q", envelope.Error.Code, tt.wantCode)
			}
			if envelope.Error.Message != tt.wantMessage {
				t.Errorf("message = %q, ожидалось %q", envelope.Error.Message, tt.wantMessage)
			}
			if tt.wantAllow != "" && rec.Header().Get("Allow") != tt.wantAllow {
				t.Errorf("Allow = %q, ожидался %q", rec.Header().Get("Allow"), tt.wantAllow)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q", got)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
		})
	}
}

func TestHandlerAcceptsMaxTextLength(t *testing.T) {
	input := "  " + strings.Repeat("😀", meeting.MaxTextRunes) + "  "
	body, err := json.Marshal(map[string]string{"text": input})
	if err != nil {
		t.Fatalf("не удалось подготовить запрос: %v", err)
	}

	var gotRunes int
	h := newTestHandler(analyzerFunc(func(_ context.Context, text string) (meeting.Result, error) {
		gotRunes = utf8.RuneCountInString(text)
		return meeting.Result{Summary: []string{"Итог"}, Tasks: []meeting.Task{}}, nil
	}), 100, time.Minute, fixedClock(time.Unix(1000, 0)))

	rec := doRequest(t, h, http.MethodPost, "application/json", string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("статус = %d, ожидался 200; тело: %s", rec.Code, rec.Body.String())
	}
	if gotRunes != meeting.MaxTextRunes {
		t.Errorf("в анализатор передано %d кодовых точек, ожидалось %d", gotRunes, meeting.MaxTextRunes)
	}
}

func TestHandlerRejectsOversizedBody(t *testing.T) {
	called := false
	h := newTestHandler(analyzerFunc(func(context.Context, string) (meeting.Result, error) {
		called = true
		return meeting.Result{Summary: []string{"Итог"}, Tasks: []meeting.Task{}}, nil
	}), 100, time.Minute, fixedClock(time.Unix(1000, 0)))

	body := `{"text":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}`
	rec := doRequest(t, h, http.MethodPost, "application/json", body)

	if called {
		t.Error("анализатор не должен вызываться при слишком большом теле")
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("статус = %d, ожидался 413; тело: %s", rec.Code, rec.Body.String())
	}
	envelope := decodeError(t, rec)
	if envelope.Error.Code != "request_too_large" {
		t.Errorf("code = %q", envelope.Error.Code)
	}
	if envelope.Error.Message != "Запрос слишком большой. Максимальный размер — 1 МиБ." {
		t.Errorf("message = %q", envelope.Error.Message)
	}
}

func TestHandlerBodySizeBoundary(t *testing.T) {
	called := 0
	h := newTestHandler(analyzerFunc(func(context.Context, string) (meeting.Result, error) {
		called++
		return meeting.Result{Summary: []string{"Итог"}, Tasks: []meeting.Task{}}, nil
	}), 100, time.Minute, fixedClock(time.Unix(1000, 0)))

	base := `{"text":"ok"}`
	exact := base + strings.Repeat(" ", maxRequestBodyBytes-len(base))
	rec := doRequest(t, h, http.MethodPost, "application/json", exact)
	if rec.Code != http.StatusOK {
		t.Fatalf("тело ровно 1 МиБ: статус = %d, ожидался 200; тело: %s", rec.Code, rec.Body.String())
	}
	if called != 1 {
		t.Fatalf("анализатор вызван %d раз, ожидалось 1", called)
	}

	rec = doRequest(t, h, http.MethodPost, "application/json", exact+" ")
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("тело 1 МиБ + 1 байт: статус = %d, ожидался 413", rec.Code)
	}
	if called != 1 {
		t.Errorf("анализатор не должен вызываться при превышении лимита")
	}
}

func TestHandlerCanceledError(t *testing.T) {
	h := newTestHandler(analyzerFunc(func(context.Context, string) (meeting.Result, error) {
		return meeting.Result{}, context.Canceled
	}), 100, time.Minute, fixedClock(time.Unix(1000, 0)))

	rec := doRequest(t, h, http.MethodPost, "application/json", `{"text":"Аня подготовит макет."}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("статус = %d, ожидался 500; тело: %s", rec.Code, rec.Body.String())
	}
	if envelope := decodeError(t, rec); envelope.Error.Code != "internal_error" {
		t.Errorf("code = %q", envelope.Error.Code)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/analyze", strings.NewReader(`{"text":"Аня подготовит макет."}`)).WithContext(ctx)
	req.RemoteAddr = "203.0.113.10:1234"
	req.Header.Set("Content-Type", "application/json")
	canceledRec := httptest.NewRecorder()
	h.ServeHTTP(canceledRec, req)
	if canceledRec.Body.Len() != 0 {
		t.Errorf("при отменённом контексте клиента ответ не должен писаться: %q", canceledRec.Body.String())
	}
}

func TestHandlerMapsAnalyzerErrors(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantStatus  int
		wantCode    string
		wantMessage string
	}{
		{
			name:        "таймаут",
			err:         fmt.Errorf("wrapped: %w", llm.ErrTimeout),
			wantStatus:  http.StatusGatewayTimeout,
			wantCode:    "llm_timeout",
			wantMessage: "Разбор занял слишком много времени. Попробуйте ещё раз.",
		},
		{
			name:        "провайдер недоступен",
			err:         fmt.Errorf("wrapped: %w", llm.ErrUnavailable),
			wantStatus:  http.StatusServiceUnavailable,
			wantCode:    "llm_unavailable",
			wantMessage: "Сервис разбора временно недоступен. Попробуйте позже.",
		},
		{
			name:        "провайдер отклонил запрос",
			err:         fmt.Errorf("wrapped: %w", llm.ErrRequestRejected),
			wantStatus:  http.StatusBadGateway,
			wantCode:    "llm_request_rejected",
			wantMessage: "Текст слишком большой для выбранной модели. Сократите его и попробуйте снова.",
		},
		{
			name:        "непригодный ответ модели",
			err:         fmt.Errorf("wrapped: %w", llm.ErrBadResponse),
			wantStatus:  http.StatusBadGateway,
			wantCode:    "llm_bad_response",
			wantMessage: "Не удалось разобрать ответ модели. Попробуйте ещё раз.",
		},
		{
			name:        "пустой content",
			err:         llm.ErrEmptyContent,
			wantStatus:  http.StatusBadGateway,
			wantCode:    "llm_bad_response",
			wantMessage: "Не удалось разобрать ответ модели. Попробуйте ещё раз.",
		},
		{
			name:        "невалидный результат",
			err:         meeting.ErrInvalidResult,
			wantStatus:  http.StatusBadGateway,
			wantCode:    "llm_bad_response",
			wantMessage: "Не удалось разобрать ответ модели. Попробуйте ещё раз.",
		},
		{
			name:        "внутренняя ошибка",
			err:         errors.New("secret internal detail"),
			wantStatus:  http.StatusInternalServerError,
			wantCode:    "internal_error",
			wantMessage: "Внутренняя ошибка сервера. Попробуйте ещё раз.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHandler(analyzerFunc(func(context.Context, string) (meeting.Result, error) {
				return meeting.Result{}, tt.err
			}), 100, time.Minute, fixedClock(time.Unix(1000, 0)))

			rec := doRequest(t, h, http.MethodPost, "application/json", `{"text":"Аня подготовит макет."}`)

			if rec.Code != tt.wantStatus {
				t.Errorf("статус = %d, ожидался %d; тело: %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			envelope := decodeError(t, rec)
			if envelope.Error.Code != tt.wantCode {
				t.Errorf("code = %q, ожидался %q", envelope.Error.Code, tt.wantCode)
			}
			if envelope.Error.Message != tt.wantMessage {
				t.Errorf("message = %q, ожидалось %q", envelope.Error.Message, tt.wantMessage)
			}
			if strings.Contains(rec.Body.String(), "secret internal detail") {
				t.Errorf("ответ раскрывает внутреннюю ошибку: %s", rec.Body.String())
			}
		})
	}
}

func TestHandlerRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	calls := 0
	h := newTestHandler(analyzerFunc(func(context.Context, string) (meeting.Result, error) {
		calls++
		return meeting.Result{Summary: []string{"Итог"}, Tasks: []meeting.Task{}}, nil
	}), 2, time.Minute, func() time.Time { return now })

	body := `{"text":"Аня подготовит макет."}`
	for i := 0; i < 2; i++ {
		rec := doRequest(t, h, http.MethodPost, "application/json", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("запрос %d: статус = %d, ожидался 200", i+1, rec.Code)
		}
	}

	rec := doRequest(t, h, http.MethodPost, "application/json", body)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("статус = %d, ожидался 429; тело: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "60" {
		t.Errorf("Retry-After = %q, ожидалось 60", got)
	}
	envelope := decodeError(t, rec)
	if envelope.Error.Code != "rate_limited" {
		t.Errorf("code = %q", envelope.Error.Code)
	}
	if envelope.Error.Message != "Слишком много запросов. Попробуйте снова через 60 с." {
		t.Errorf("message = %q", envelope.Error.Message)
	}
	if calls != 2 {
		t.Errorf("анализатор вызван %d раз, ожидалось 2", calls)
	}

	now = now.Add(30 * time.Second)
	rec = doRequest(t, h, http.MethodPost, "application/json", body)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("через 30 с статус = %d, ожидался 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, ожидалось 30", got)
	}

	now = now.Add(30 * time.Second)
	rec = doRequest(t, h, http.MethodPost, "application/json", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("после окна статус = %d, ожидался 200; тело: %s", rec.Code, rec.Body.String())
	}
}

func TestAnalyzeEndToEndWithFakeProvider(t *testing.T) {
	content := `{"summary":["Аня подготовит макет."],"tasks":[{"title":"Подготовить макет","assignee":"Аня","due":null,"evidence":"Аня подготовит макет"}]}`
	type message struct {
		Content string `json:"content"`
	}
	type choice struct {
		FinishReason string  `json:"finish_reason"`
		Message      message `json:"message"`
	}
	type response struct {
		Choices []choice `json:"choices"`
	}
	responseBody, err := json.Marshal(response{Choices: []choice{{
		FinishReason: "stop",
		Message:      message{Content: content},
	}}})
	if err != nil {
		t.Fatalf("не удалось подготовить ответ провайдера: %v", err)
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, string(responseBody))
	}))
	defer upstream.Close()

	client, err := llm.New(llm.Config{BaseURL: upstream.URL, APIKey: "test-key"})
	if err != nil {
		t.Fatalf("не удалось создать клиент: %v", err)
	}
	h := NewHandler(llm.NewAnalyzer(client), 10, time.Minute, nil)

	rec := doRequest(t, h, http.MethodPost, "application/json", `{"text":"  Аня подготовит макет.  "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("статус = %d, ожидался 200; тело: %s", rec.Code, rec.Body.String())
	}

	var result meeting.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("ответ не JSON: %v", err)
	}
	if len(result.Summary) != 1 || result.Summary[0] != "Аня подготовит макет." {
		t.Errorf("неожиданное резюме: %#v", result.Summary)
	}
	if len(result.Tasks) != 1 {
		t.Fatalf("ожидалась 1 задача, получено %d", len(result.Tasks))
	}
	task := result.Tasks[0]
	if task.Title != "Подготовить макет" || task.Assignee == nil || *task.Assignee != "Аня" {
		t.Errorf("неожиданная задача: %#v", task)
	}
	if task.Due != nil {
		t.Errorf("due должен быть null, получено: %#v", task.Due)
	}
	if task.Evidence == nil || *task.Evidence != "Аня подготовит макет" {
		t.Errorf("неожиданная цитата: %#v", task.Evidence)
	}
}

func TestAnalyzeEndToEndProviderFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `<html>provider-secret-body</html>`)
	}))
	defer upstream.Close()

	client, err := llm.New(llm.Config{BaseURL: upstream.URL, APIKey: "test-key"})
	if err != nil {
		t.Fatalf("не удалось создать клиент: %v", err)
	}
	h := NewHandler(llm.NewAnalyzer(client), 10, time.Minute, nil)

	rec := doRequest(t, h, http.MethodPost, "application/json", `{"text":"Аня подготовит макет."}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("статус = %d, ожидался 503; тело: %s", rec.Code, rec.Body.String())
	}
	envelope := decodeError(t, rec)
	if envelope.Error.Code != "llm_unavailable" {
		t.Errorf("code = %q", envelope.Error.Code)
	}
	for _, secret := range []string{"provider-secret-body", upstream.URL, "test-key"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("ответ содержит %q: %s", secret, rec.Body.String())
		}
	}
}
