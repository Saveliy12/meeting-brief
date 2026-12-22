package llm

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func stringPtr(s string) *string {
	return &s
}

func testClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	client, err := New(Config{BaseURL: baseURL, APIKey: "test-key"})
	if err != nil {
		t.Fatalf("не удалось создать клиент: %v", err)
	}
	return client
}

func newServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func completeWithBody(t *testing.T, body string) (string, error) {
	t.Helper()
	srv := newServer(t, http.StatusOK, body)
	return testClient(t, srv.URL).Complete(context.Background(), []Message{{Role: "user", Content: "текст"}})
}

func providerResponse(t *testing.T, finishReason string, content *string) string {
	t.Helper()
	type message struct {
		Content *string `json:"content"`
	}
	type choice struct {
		FinishReason string  `json:"finish_reason"`
		Message      message `json:"message"`
	}
	type response struct {
		Choices []choice `json:"choices"`
	}

	data, err := json.Marshal(response{Choices: []choice{{
		FinishReason: finishReason,
		Message:      message{Content: content},
	}}})
	if err != nil {
		t.Fatalf("не удалось подготовить ответ провайдера: %v", err)
	}
	return string(data)
}

func TestNew(t *testing.T) {
	t.Run("значения по умолчанию и обрезка ключа", func(t *testing.T) {
		client, err := New(Config{APIKey: "  secret-key  "})
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		if client.endpoint != DefaultBaseURL+"/chat/completions" {
			t.Errorf("endpoint = %q", client.endpoint)
		}
		if client.model != DefaultModel {
			t.Errorf("model = %q, ожидалось %q", client.model, DefaultModel)
		}
		if client.apiKey != "secret-key" {
			t.Errorf("apiKey = %q", client.apiKey)
		}
	})

	t.Run("значения Groq по умолчанию", func(t *testing.T) {
		client, err := New(Config{Provider: "groq", APIKey: "gsk_test"})
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		if client.endpoint != DefaultGroqBaseURL+"/chat/completions" {
			t.Errorf("endpoint = %q", client.endpoint)
		}
		if client.model != DefaultGroqModel {
			t.Errorf("model = %q, ожидалось %q", client.model, DefaultGroqModel)
		}
		if client.provider != providerGroq {
			t.Errorf("provider = %q", client.provider)
		}
	})

	t.Run("значения Gemini по умолчанию", func(t *testing.T) {
		client, err := New(Config{Provider: "gemini", APIKey: "AIza_test"})
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		if client.endpoint != DefaultGeminiBaseURL+"/chat/completions" {
			t.Errorf("endpoint = %q", client.endpoint)
		}
		if client.model != DefaultGeminiModel {
			t.Errorf("model = %q, ожидалось %q", client.model, DefaultGeminiModel)
		}
		if client.provider != providerGemini {
			t.Errorf("provider = %q", client.provider)
		}
	})

	t.Run("базовый URL с путём и завершающим слешем", func(t *testing.T) {
		client, err := New(Config{
			BaseURL: "https://proxy.example/v1/",
			APIKey:  "secret-key",
			Model:   "custom-model",
		})
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		if client.endpoint != "https://proxy.example/v1/chat/completions" {
			t.Errorf("endpoint = %q", client.endpoint)
		}
		if client.model != "custom-model" {
			t.Errorf("model = %q", client.model)
		}
	})

	t.Run("HTTP разрешён только для loopback", func(t *testing.T) {
		for _, baseURL := range []string{
			"http://localhost:8080",
			"http://127.0.0.1:8080",
			"http://127.0.0.2:8080",
			"http://[::1]:8080",
		} {
			client, err := New(Config{BaseURL: baseURL, APIKey: "secret-key"})
			if err != nil {
				t.Errorf("%s: неожиданная ошибка: %v", baseURL, err)
				continue
			}
			if client.endpoint != baseURL+"/chat/completions" {
				t.Errorf("%s: endpoint = %q", baseURL, client.endpoint)
			}
		}
	})

	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "нет ключа", cfg: Config{BaseURL: "https://api.deepseek.com"}},
		{name: "ключ из пробелов", cfg: Config{BaseURL: "https://api.deepseek.com", APIKey: " \t "}},
		{name: "относительный URL", cfg: Config{BaseURL: "api.deepseek.com", APIKey: "secret-key"}},
		{name: "неподдерживаемая схема", cfg: Config{BaseURL: "ftp://api.deepseek.com", APIKey: "secret-key"}},
		{name: "URL без хоста", cfg: Config{BaseURL: "https://", APIKey: "secret-key"}},
		{name: "URL с query", cfg: Config{BaseURL: "https://api.deepseek.com/?x=1", APIKey: "secret-key"}},
		{name: "URL с fragment", cfg: Config{BaseURL: "https://api.deepseek.com/#x", APIKey: "secret-key"}},
		{name: "URL с credentials", cfg: Config{BaseURL: "https://user:pass@api.deepseek.com", APIKey: "secret-key"}},
		{name: "HTTP для внешнего хоста", cfg: Config{BaseURL: "http://api.deepseek.com", APIKey: "secret-key"}},
		{name: "HTTP для частного IP", cfg: Config{BaseURL: "http://192.168.1.10:8080", APIKey: "secret-key"}},
		{name: "HTTP с замаскированным localhost", cfg: Config{BaseURL: "http://localhost.evil", APIKey: "secret-key"}},
		{name: "HTTP с замаскированным loopback", cfg: Config{BaseURL: "http://127.0.0.1.evil", APIKey: "secret-key"}},
		{name: "неизвестный провайдер", cfg: Config{Provider: "other", BaseURL: "https://api.example.com", APIKey: "secret-key"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, err := New(tt.cfg)
			if err == nil {
				t.Fatalf("ожидалась ошибка, получен клиент: %#v", client)
			}
			if tt.cfg.APIKey != "" && strings.Contains(err.Error(), tt.cfg.APIKey) {
				t.Errorf("текст ошибки содержит ключ: %q", err)
			}
		})
	}
}

func TestCompleteRequest(t *testing.T) {
	type capturedRequest struct {
		method      string
		path        string
		auth        string
		contentType string
		accept      string
		body        []byte
	}
	capturedCh := make(chan capturedRequest, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedCh <- capturedRequest{
			method:      r.Method,
			path:        r.URL.Path,
			auth:        r.Header.Get("Authorization"),
			contentType: r.Header.Get("Content-Type"),
			accept:      r.Header.Get("Accept"),
			body:        body,
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"ok\":true}"}}]}`)
	}))
	defer srv.Close()

	client, err := New(Config{
		BaseURL: srv.URL + "/v1/",
		APIKey:  "test-key",
		Model:   "deepseek-v4-pro",
	})
	if err != nil {
		t.Fatalf("не удалось создать клиент: %v", err)
	}

	messages := []Message{
		{Role: "system", Content: "системная инструкция"},
		{Role: "user", Content: "текст встречи"},
	}
	got, err := client.Complete(context.Background(), messages)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if got != `{"ok":true}` {
		t.Errorf("content = %q", got)
	}

	captured := <-capturedCh
	if captured.method != http.MethodPost {
		t.Errorf("метод = %q, ожидался POST", captured.method)
	}
	if captured.path != "/v1/chat/completions" {
		t.Errorf("путь = %q", captured.path)
	}
	if captured.auth != "Bearer test-key" {
		t.Errorf("Authorization = %q", captured.auth)
	}
	if captured.contentType != "application/json" {
		t.Errorf("Content-Type = %q", captured.contentType)
	}
	if captured.accept != "application/json" {
		t.Errorf("Accept = %q", captured.accept)
	}

	var raw map[string]any
	if err := json.Unmarshal(captured.body, &raw); err != nil {
		t.Fatalf("тело запроса не JSON: %v", err)
	}
	if len(raw) != 5 {
		t.Errorf("ожидалось 5 полей запроса, получено %d: %v", len(raw), raw)
	}
	for _, key := range []string{"temperature", "stream", "tools", "tool_choice"} {
		if _, ok := raw[key]; ok {
			t.Errorf("поле %q не должно отправляться", key)
		}
	}

	var payload struct {
		Model          string         `json:"model"`
		Messages       []Message      `json:"messages"`
		Thinking       thinkingOption `json:"thinking"`
		ResponseFormat responseFormat `json:"response_format"`
		MaxTokens      int            `json:"max_tokens"`
	}
	if err := json.Unmarshal(captured.body, &payload); err != nil {
		t.Fatalf("не удалось разобрать тело запроса: %v", err)
	}
	if payload.Model != "deepseek-v4-pro" {
		t.Errorf("model = %q", payload.Model)
	}
	if !reflect.DeepEqual(payload.Messages, messages) {
		t.Errorf("messages = %#v, ожидалось %#v", payload.Messages, messages)
	}
	if payload.Thinking.Type != "disabled" {
		t.Errorf("thinking.type = %q", payload.Thinking.Type)
	}
	if payload.ResponseFormat.Type != "json_object" {
		t.Errorf("response_format.type = %q", payload.ResponseFormat.Type)
	}
	if payload.MaxTokens != maxOutputTokens {
		t.Errorf("max_tokens = %d, ожидалось %d", payload.MaxTokens, maxOutputTokens)
	}
}

func TestCompleteRequestOpenAICompatible(t *testing.T) {
	tests := []struct {
		name      string
		provider  string
		basePath  string
		apiKey    string
		wantModel string
		wantPath  string
	}{
		{
			name:      "Groq",
			provider:  "groq",
			basePath:  "/openai/v1",
			apiKey:    "gsk_test",
			wantModel: DefaultGroqModel,
			wantPath:  "/openai/v1/chat/completions",
		},
		{
			name:      "Gemini",
			provider:  "gemini",
			basePath:  "/v1beta/openai",
			apiKey:    "AIza_test",
			wantModel: DefaultGeminiModel,
			wantPath:  "/v1beta/openai/chat/completions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			type capturedRequest struct {
				path string
				auth string
				body []byte
			}
			capturedCh := make(chan capturedRequest, 1)
			responseBody := providerResponse(t, "stop", stringPtr("ok"))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				capturedCh <- capturedRequest{
					path: r.URL.Path,
					auth: r.Header.Get("Authorization"),
					body: body,
				}
				_, _ = io.WriteString(w, responseBody)
			}))
			defer srv.Close()

			client, err := New(Config{
				Provider: tt.provider,
				BaseURL:  srv.URL + tt.basePath,
				APIKey:   tt.apiKey,
			})
			if err != nil {
				t.Fatalf("не удалось создать клиент: %v", err)
			}
			messages := []Message{{Role: "system", Content: "инструкция"}, {Role: "user", Content: "текст"}}
			got, err := client.Complete(context.Background(), messages)
			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if got != "ok" {
				t.Errorf("content = %q", got)
			}

			captured := <-capturedCh
			if captured.path != tt.wantPath {
				t.Errorf("путь = %q, ожидался %q", captured.path, tt.wantPath)
			}
			if captured.auth != "Bearer "+tt.apiKey {
				t.Errorf("Authorization = %q", captured.auth)
			}

			var raw map[string]any
			if err := json.Unmarshal(captured.body, &raw); err != nil {
				t.Fatalf("тело запроса не JSON: %v", err)
			}
			if len(raw) != 4 {
				t.Errorf("ожидалось 4 поля запроса, получено %d: %v", len(raw), raw)
			}
			for _, key := range []string{"thinking", "max_tokens", "temperature", "stream", "tools"} {
				if _, ok := raw[key]; ok {
					t.Errorf("поле %q не должно отправляться", key)
				}
			}

			var payload struct {
				Model               string         `json:"model"`
				Messages            []Message      `json:"messages"`
				ResponseFormat      responseFormat `json:"response_format"`
				MaxCompletionTokens int            `json:"max_completion_tokens"`
			}
			if err := json.Unmarshal(captured.body, &payload); err != nil {
				t.Fatalf("не удалось разобрать тело запроса: %v", err)
			}
			if payload.Model != tt.wantModel {
				t.Errorf("model = %q, ожидалось %q", payload.Model, tt.wantModel)
			}
			if !reflect.DeepEqual(payload.Messages, messages) {
				t.Errorf("messages = %#v", payload.Messages)
			}
			if payload.ResponseFormat.Type != "json_object" {
				t.Errorf("response_format.type = %q", payload.ResponseFormat.Type)
			}
			if payload.MaxCompletionTokens != maxOutputTokens {
				t.Errorf("max_completion_tokens = %d", payload.MaxCompletionTokens)
			}
		})
	}
}

func TestCompleteAcceptsValidResponse(t *testing.T) {
	t.Run("ведущие пустые строки и неизвестные поля", func(t *testing.T) {
		body := "\n\n" + `{"id":"abc","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"ok","reasoning_content":null}}],"usage":{"total_tokens":7},"extra":"ignored"}` + "\n"
		got, err := completeWithBody(t, body)
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		if got != "ok" {
			t.Errorf("content = %q, ожидалось %q", got, "ok")
		}
	})

	t.Run("content возвращается без изменений", func(t *testing.T) {
		content := "  {\"summary\":[\"ok\"],\"tasks\":[]}\n"
		got, err := completeWithBody(t, providerResponse(t, "stop", &content))
		if err != nil {
			t.Fatalf("неожиданная ошибка: %v", err)
		}
		if got != content {
			t.Errorf("content изменён: получено %q, ожидалось %q", got, content)
		}
	})
}

func TestCompleteResponseErrors(t *testing.T) {
	text := "текст"
	empty := ""
	spaces := " \n\t "

	tests := []struct {
		name    string
		body    string
		wantErr error
	}{
		{name: "повреждённый JSON конверта", body: `{`, wantErr: ErrBadResponse},
		{name: "HTML при статусе 200", body: `<html>bad gateway</html>`, wantErr: ErrBadResponse},
		{name: "пустое тело", body: ``, wantErr: ErrBadResponse},
		{name: "choices отсутствует", body: `{}`, wantErr: ErrBadResponse},
		{name: "choices пустой", body: `{"choices":[]}`, wantErr: ErrBadResponse},
		{name: "choices не массив", body: `{"choices":{}}`, wantErr: ErrBadResponse},
		{
			name:    "несколько choices",
			body:    `{"choices":[{"finish_reason":"stop","message":{"content":"a"}},{"finish_reason":"stop","message":{"content":"b"}}]}`,
			wantErr: ErrBadResponse,
		},
		{
			name:    "content не строка",
			body:    `{"choices":[{"finish_reason":"stop","message":{"content":42}}]}`,
			wantErr: ErrBadResponse,
		},
		{name: "finish_reason length", body: providerResponse(t, "length", &text), wantErr: ErrBadResponse},
		{name: "finish_reason length с пустым content", body: providerResponse(t, "length", &empty), wantErr: ErrBadResponse},
		{name: "finish_reason content_filter", body: providerResponse(t, "content_filter", &text), wantErr: ErrBadResponse},
		{name: "finish_reason tool_calls", body: providerResponse(t, "tool_calls", &text), wantErr: ErrBadResponse},
		{name: "finish_reason insufficient_system_resource", body: providerResponse(t, "insufficient_system_resource", &text), wantErr: ErrBadResponse},
		{name: "finish_reason aborted", body: providerResponse(t, "aborted", &text), wantErr: ErrBadResponse},
		{name: "finish_reason отсутствует", body: providerResponse(t, "", &text), wantErr: ErrBadResponse},
		{name: "message отсутствует", body: `{"choices":[{"finish_reason":"stop"}]}`, wantErr: ErrBadResponse},
		{name: "message равен null", body: `{"choices":[{"finish_reason":"stop","message":null}]}`, wantErr: ErrBadResponse},
		{name: "message пустой объект", body: `{"choices":[{"finish_reason":"stop","message":{}}]}`, wantErr: ErrEmptyContent},
		{name: "content null при stop", body: providerResponse(t, "stop", nil), wantErr: ErrEmptyContent},
		{name: "content пустой при stop", body: providerResponse(t, "stop", &empty), wantErr: ErrEmptyContent},
		{name: "content из пробелов при stop", body: providerResponse(t, "stop", &spaces), wantErr: ErrEmptyContent},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := completeWithBody(t, tt.body)
			if err == nil {
				t.Fatal("ожидалась ошибка, получен успешный результат")
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ошибка %q не оборачивает %v", err, tt.wantErr)
			}

			other := ErrEmptyContent
			if tt.wantErr == ErrEmptyContent {
				other = ErrBadResponse
			}
			if errors.Is(err, other) {
				t.Errorf("ошибка %q не должна оборачивать %v", err, other)
			}
		})
	}
}

func TestCompleteProviderStatuses(t *testing.T) {
	tests := []struct {
		status  int
		wantErr error
	}{
		{status: 400, wantErr: ErrUnavailable},
		{status: 401, wantErr: ErrUnavailable},
		{status: 402, wantErr: ErrUnavailable},
		{status: 403, wantErr: ErrUnavailable},
		{status: 408, wantErr: ErrUnavailable},
		{status: 413, wantErr: ErrRequestRejected},
		{status: 422, wantErr: ErrUnavailable},
		{status: 429, wantErr: ErrUnavailable},
		{status: 500, wantErr: ErrUnavailable},
		{status: 503, wantErr: ErrUnavailable},
		{status: 504, wantErr: ErrUnavailable},
	}

	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			srv := newServer(t, tt.status, `<html>provider-secret-body</html>`)
			client := testClient(t, srv.URL)

			_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "текст"}})
			if err == nil {
				t.Fatal("ожидалась ошибка, получен успешный результат")
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ошибка %q не оборачивает %v", err, tt.wantErr)
			}
			if errors.Is(err, ErrBadResponse) || errors.Is(err, ErrEmptyContent) || errors.Is(err, ErrTimeout) {
				t.Errorf("ошибка %q классифицирована неверно", err)
			}
			if tt.wantErr == ErrUnavailable && errors.Is(err, ErrRequestRejected) {
				t.Errorf("ошибка %q не должна быть ErrRequestRejected", err)
			}
			if tt.wantErr == ErrRequestRejected && errors.Is(err, ErrUnavailable) {
				t.Errorf("ошибка %q не должна быть ErrUnavailable", err)
			}
			if strings.Contains(err.Error(), "provider-secret-body") {
				t.Errorf("текст ошибки содержит тело ответа провайдера: %q", err)
			}
			if strings.Contains(err.Error(), "test-key") {
				t.Errorf("текст ошибки содержит ключ: %q", err)
			}
		})
	}
}

func TestCompleteRedirectNotFollowed(t *testing.T) {
	body := providerResponse(t, "stop", stringPtr("ok"))
	var targetCalled atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetCalled.Store(true)
		_, _ = io.WriteString(w, body)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	client := testClient(t, redirector.URL)
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "текст"}})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка %q не оборачивает ErrUnavailable", err)
	}
	if targetCalled.Load() {
		t.Error("клиент последовал за редиректом")
	}
}

func TestCompleteRejectsOversizedResponse(t *testing.T) {
	_, err := completeWithBody(t, strings.Repeat(" ", maxResponseBytes+1))
	if !errors.Is(err, ErrBadResponse) {
		t.Fatalf("ошибка %q не оборачивает ErrBadResponse", err)
	}
}

func TestCompleteNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	baseURL := srv.URL
	srv.Close()

	client := testClient(t, baseURL)
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "текст"}})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ошибка %q не оборачивает ErrUnavailable", err)
	}
	for _, secret := range []string{baseURL, "/chat/completions", "test-key"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("текст ошибки содержит %q: %q", secret, err)
		}
	}
}

func TestCompleteTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	client := testClient(t, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := client.Complete(ctx, []Message{{Role: "user", Content: "текст"}})
	if err == nil {
		t.Fatal("ожидалась ошибка таймаута")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("ошибка %q не оборачивает ErrTimeout", err)
	}
	if errors.Is(err, ErrUnavailable) || errors.Is(err, ErrBadResponse) {
		t.Errorf("ошибка %q классифицирована неверно", err)
	}
	for _, secret := range []string{srv.URL, "/chat/completions", "test-key"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("текст ошибки содержит %q: %q", secret, err)
		}
	}
}

func TestCompleteCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	client := testClient(t, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := client.Complete(ctx, []Message{{Role: "user", Content: "текст"}})
		errCh <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("запрос не дошёл до сервера")
	}
	cancel()

	err := <-errCh
	if err == nil {
		t.Fatal("ожидалась ошибка отмены")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ошибка %q не оборачивает context.Canceled", err)
	}
	if errors.Is(err, ErrTimeout) || errors.Is(err, ErrUnavailable) {
		t.Errorf("отмена классифицирована как ошибка провайдера: %q", err)
	}
}
