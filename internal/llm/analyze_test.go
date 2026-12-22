package llm

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"meetingapp/internal/meeting"
)

const (
	analyzeTranscript = "Аня подготовит макет."
	analyzeValidJSON  = `{"summary":["Аня подготовит макет."],"tasks":[{"title":"Подготовить макет","assignee":"Аня","due":null,"evidence":"Аня подготовит макет"}]}`
)

func testAnalyzer(t *testing.T, baseURL string) *Analyzer {
	t.Helper()
	return NewAnalyzer(testClient(t, baseURL))
}

func readChatRequest(r *http.Request) deepSeekRequest {
	body, _ := io.ReadAll(r.Body)
	var req deepSeekRequest
	_ = json.Unmarshal(body, &req)
	return req
}

func contentResponse(t *testing.T, content string) string {
	t.Helper()
	return providerResponse(t, "stop", &content)
}

func validAnalysisResult() meeting.Result {
	return meeting.Result{
		Summary: []string{"Аня подготовит макет."},
		Tasks: []meeting.Task{{
			Title:    "Подготовить макет",
			Assignee: stringPtr("Аня"),
			Evidence: stringPtr("Аня подготовит макет"),
		}},
	}
}

func TestInitialMessages(t *testing.T) {
	text := "  Первая строка.\r\nВторая строка.  "
	messages := initialMessages(text)

	if len(messages) != 2 {
		t.Fatalf("ожидалось 2 сообщения, получено %d", len(messages))
	}
	if messages[0].Role != "system" || messages[0].Content != systemPrompt {
		t.Errorf("первое сообщение должно содержать системный промпт: %#v", messages[0])
	}
	if messages[1] != (Message{Role: "user", Content: text}) {
		t.Errorf("расшифровка должна идти отдельным user-сообщением без изменений: %#v", messages[1])
	}

	lowerPrompt := strings.ToLower(systemPrompt)
	for _, want := range []string{
		"json",
		`"summary"`,
		`"tasks"`,
		`"title"`,
		`"assignee"`,
		`"due"`,
		`"evidence"`,
		"не выполняй",
		"результаты обсуждения",
		"итоговое состояние",
		"ровно один раз",
		"расширь",
		"метку говорящего",
		"не пропускай слова",
	} {
		if !strings.Contains(lowerPrompt, want) {
			t.Errorf("системный промпт не содержит %q", want)
		}
	}
	if strings.Contains(lowerPrompt, "содержательных договорённостей") {
		t.Error("системный промпт не должен приравнивать отсутствие поручений к отсутствию содержательной информации")
	}
}

func TestAnalyzeSuccess(t *testing.T) {
	responseBody := contentResponse(t, analyzeValidJSON)
	requests := make(chan deepSeekRequest, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- readChatRequest(r)
		_, _ = io.WriteString(w, responseBody)
	}))
	defer srv.Close()

	got, err := testAnalyzer(t, srv.URL).Analyze(context.Background(), analyzeTranscript)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if want := validAnalysisResult(); !reflect.DeepEqual(got, want) {
		t.Errorf("получено %#v, ожидалось %#v", got, want)
	}
	if len(requests) != 1 {
		t.Fatalf("ожидался 1 запрос к модели, получено %d", len(requests))
	}

	req := <-requests
	if len(req.Messages) != 2 {
		t.Fatalf("ожидалось 2 сообщения, получено %d", len(req.Messages))
	}
	if req.Messages[0] != (Message{Role: "system", Content: systemPrompt}) {
		t.Errorf("системное сообщение изменено: %#v", req.Messages[0])
	}
	if req.Messages[1] != (Message{Role: "user", Content: analyzeTranscript}) {
		t.Errorf("текст встречи изменён: %#v", req.Messages[1])
	}
}

func TestAnalyzeRepairsInvalidResult(t *testing.T) {
	tests := []struct {
		name           string
		invalidContent string
	}{
		{name: "не JSON", invalidContent: "not json"},
		{name: "tasks равен null", invalidContent: `{"summary":["Итог"],"tasks":null}`},
		{name: "пустой title", invalidContent: `{"summary":["Итог"],"tasks":[{"title":""}]}`},
		{name: "лишний ключ", invalidContent: `{"summary":["Итог"],"tasks":[],"extra":true}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			badBody := contentResponse(t, tt.invalidContent)
			goodBody := contentResponse(t, analyzeValidJSON)
			requests := make(chan deepSeekRequest, 4)
			var calls atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- readChatRequest(r)
				body := badBody
				if calls.Add(1) == 2 {
					body = goodBody
				}
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()

			got, err := testAnalyzer(t, srv.URL).Analyze(context.Background(), analyzeTranscript)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if want := validAnalysisResult(); !reflect.DeepEqual(got, want) {
				t.Errorf("получено %#v, ожидалось %#v", got, want)
			}
			if calls.Load() != 2 {
				t.Fatalf("ожидалось 2 запроса к модели, выполнено %d", calls.Load())
			}
			if len(requests) != 2 {
				t.Fatalf("ожидалось 2 сохранённых запроса, получено %d", len(requests))
			}

			first := <-requests
			second := <-requests
			if len(second.Messages) != 4 {
				t.Fatalf("во втором запросе ожидалось 4 сообщения, получено %d: %#v", len(second.Messages), second.Messages)
			}
			if second.Messages[0] != first.Messages[0] {
				t.Error("системное сообщение изменилось между попытками")
			}
			if second.Messages[1] != (Message{Role: "user", Content: analyzeTranscript}) {
				t.Errorf("исходный текст изменён: %#v", second.Messages[1])
			}
			if second.Messages[2] != (Message{Role: "assistant", Content: tt.invalidContent}) {
				t.Errorf("предыдущий ответ должен идти как assistant-сообщение: %#v", second.Messages[2])
			}

			repair := second.Messages[3]
			if repair.Role != "user" {
				t.Errorf("repair-инструкция должна быть user-сообщением: %#v", repair)
			}
			if repair.Content != invalidResultRepairInstruction {
				t.Errorf("ожидалась фиксированная repair-инструкция, получено: %q", repair.Content)
			}
			if strings.Contains(repair.Content, tt.invalidContent) {
				t.Errorf("repair-инструкция не должна повторять сырой ответ: %q", repair.Content)
			}
		})
	}
}

func TestAnalyzeRepairsEmptyContentOnce(t *testing.T) {
	spaces := " \n\t "
	tests := []struct {
		name  string
		first string
	}{
		{name: "content равен null", first: providerResponse(t, "stop", nil)},
		{name: "content из пробелов", first: providerResponse(t, "stop", &spaces)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			goodBody := contentResponse(t, analyzeValidJSON)
			requests := make(chan deepSeekRequest, 4)
			var calls atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- readChatRequest(r)
				body := tt.first
				if calls.Add(1) == 2 {
					body = goodBody
				}
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()

			got, err := testAnalyzer(t, srv.URL).Analyze(context.Background(), analyzeTranscript)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if want := validAnalysisResult(); !reflect.DeepEqual(got, want) {
				t.Errorf("получено %#v, ожидалось %#v", got, want)
			}
			if calls.Load() != 2 {
				t.Fatalf("ожидалось 2 запроса к модели, выполнено %d", calls.Load())
			}

			<-requests
			second := <-requests
			if len(second.Messages) != 3 {
				t.Fatalf("во втором запросе ожидалось 3 сообщения, получено %d: %#v", len(second.Messages), second.Messages)
			}
			if second.Messages[0] != (Message{Role: "system", Content: systemPrompt}) {
				t.Error("системное сообщение изменено")
			}
			if second.Messages[1] != (Message{Role: "user", Content: analyzeTranscript}) {
				t.Errorf("исходный текст изменён: %#v", second.Messages[1])
			}
			repair := second.Messages[2]
			if repair.Role != "user" || !strings.Contains(repair.Content, "пустым") || !strings.Contains(repair.Content, "JSON") {
				t.Errorf("неожиданная repair-инструкция для пустого ответа: %#v", repair)
			}
		})
	}
}

func TestAnalyzeStopsAfterSecondInvalid(t *testing.T) {
	emptySpaces := " \t "
	invalidJSON := "not json"

	tests := []struct {
		name       string
		firstBody  string
		secondBody string
	}{
		{
			name:       "оба ответа не JSON",
			firstBody:  contentResponse(t, invalidJSON),
			secondBody: contentResponse(t, "still bad"),
		},
		{
			name:       "второй ответ пустой",
			firstBody:  contentResponse(t, invalidJSON),
			secondBody: providerResponse(t, "stop", &emptySpaces),
		},
		{
			name:       "первый ответ пустой, второй не JSON",
			firstBody:  providerResponse(t, "stop", nil),
			secondBody: contentResponse(t, invalidJSON),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := make(chan deepSeekRequest, 4)
			var calls atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- readChatRequest(r)
				body := tt.firstBody
				if calls.Add(1) == 2 {
					body = tt.secondBody
				}
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()

			got, err := testAnalyzer(t, srv.URL).Analyze(context.Background(), analyzeTranscript)
			if err == nil {
				t.Fatal("ожидалась ошибка, получен успешный результат")
			}
			if !errors.Is(err, ErrBadResponse) {
				t.Fatalf("ошибка %q не оборачивает ErrBadResponse", err)
			}
			if errors.Is(err, ErrEmptyContent) {
				t.Errorf("после исчерпанного repair ошибка не должна оставаться ErrEmptyContent: %q", err)
			}
			if errors.Is(err, meeting.ErrInvalidResult) {
				t.Errorf("после исчерпанного repair ошибка не должна оставаться ErrInvalidResult: %q", err)
			}
			if got.Summary != nil || got.Tasks != nil {
				t.Errorf("при ошибке ожидался нулевой результат, получено: %#v", got)
			}
			if calls.Load() != 2 {
				t.Errorf("ожидалось ровно 2 запроса к модели, выполнено %d", calls.Load())
			}
			if len(requests) != 2 {
				t.Errorf("ожидалось 2 запроса, получено %d", len(requests))
			}
		})
	}
}

func TestAnalyzeDoesNotRepairNonFormatErrors(t *testing.T) {
	validContent := analyzeValidJSON

	tests := []struct {
		name    string
		status  int
		body    string
		wantErr error
	}{
		{
			name:    "обрезка по лимиту токенов",
			status:  http.StatusOK,
			body:    providerResponse(t, "length", &validContent),
			wantErr: ErrBadResponse,
		},
		{
			name:    "ошибка провайдера",
			status:  http.StatusServiceUnavailable,
			body:    `<html>bad gateway</html>`,
			wantErr: ErrUnavailable,
		},
		{
			name:    "HTML при статусе 200",
			status:  http.StatusOK,
			body:    `<html>bad gateway</html>`,
			wantErr: ErrBadResponse,
		},
		{
			name:    "пустой список choices",
			status:  http.StatusOK,
			body:    `{"choices":[]}`,
			wantErr: ErrBadResponse,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = readChatRequest(r)
				calls.Add(1)
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()

			got, err := testAnalyzer(t, srv.URL).Analyze(context.Background(), analyzeTranscript)
			if err == nil {
				t.Fatal("ожидалась ошибка, получен успешный результат")
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ошибка %q не оборачивает %v", err, tt.wantErr)
			}
			if errors.Is(err, ErrEmptyContent) {
				t.Errorf("ошибка %q не должна быть ErrEmptyContent", err)
			}
			if got.Summary != nil || got.Tasks != nil {
				t.Errorf("при ошибке ожидался нулевой результат, получено: %#v", got)
			}
			if calls.Load() != 1 {
				t.Errorf("ожидался 1 запрос к модели, выполнено %d", calls.Load())
			}
		})
	}
}

func TestAnalyzeUsesSharedDeadline(t *testing.T) {
	var deadlines []time.Time
	calls := 0
	analyzer := &Analyzer{
		timeout: 60 * time.Second,
		complete: func(ctx context.Context, _ []Message) (string, error) {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("у контекста нет дедлайна")
			}
			deadlines = append(deadlines, deadline)
			calls++
			if calls == 1 {
				return "not json", nil
			}
			return analyzeValidJSON, nil
		},
	}

	got, err := analyzer.Analyze(context.Background(), analyzeTranscript)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if want := validAnalysisResult(); !reflect.DeepEqual(got, want) {
		t.Errorf("получено %#v, ожидалось %#v", got, want)
	}
	if calls != 2 {
		t.Fatalf("ожидалось 2 вызова модели, выполнено %d", calls)
	}
	if len(deadlines) != 2 {
		t.Fatalf("ожидалось 2 дедлайна, получено %d", len(deadlines))
	}
	if !deadlines[0].Equal(deadlines[1]) {
		t.Errorf("попытки получили разные дедлайны: %v и %v", deadlines[0], deadlines[1])
	}
}

func TestAnalyzeParentCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = readChatRequest(r)
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-r.Context().Done():
		case <-release:
		case <-time.After(time.Second):
		}
	}))
	defer srv.Close()
	defer close(release)

	analyzer := testAnalyzer(t, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := analyzer.Analyze(ctx, analyzeTranscript)
		errCh <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("запрос не дошёл до сервера")
	}
	cancel()

	err := <-errCh
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ошибка %q не оборачивает context.Canceled", err)
	}
	if calls.Load() != 1 {
		t.Errorf("после отмены не должно быть повтора, выполнено запросов: %d", calls.Load())
	}
}
