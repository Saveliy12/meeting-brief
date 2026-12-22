package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"meetingapp/internal/meeting"
)

type stubAnalyzer struct {
	gotText string
	result  meeting.Result
}

func (s *stubAnalyzer) Analyze(_ context.Context, text string) (meeting.Result, error) {
	s.gotText = text
	return s.result, nil
}

func TestLoadConfig(t *testing.T) {
	const secret = "test-secret-key"

	tests := []struct {
		name     string
		port     string
		key      string
		provider string
		baseURL  string
		model    string
		trusted  string
		want     config
		wantErr  string
	}{
		{
			name: "значения по умолчанию",
			key:  secret,
			want: config{port: defaultPort, llmAPIKey: secret},
		},
		{
			name:     "явные порт, провайдер, base URL и модель",
			port:     "9090",
			key:      secret,
			provider: "  groq  ",
			baseURL:  "  https://proxy.example/v1  ",
			model:    "  custom-model  ",
			trusted:  " 127.0.0.1, 10.0.0.0/8 ",
			want: config{
				port:              9090,
				llmAPIKey:         secret,
				llmProvider:       "groq",
				llmBaseURL:        "https://proxy.example/v1",
				llmModel:          "custom-model",
				trustedProxyCIDRs: "127.0.0.1, 10.0.0.0/8",
			},
		},
		{
			name: "ключ обрезается по краям",
			key:  "  " + secret + " \n",
			want: config{port: defaultPort, llmAPIKey: secret},
		},
		{
			name:    "ключ отсутствует",
			wantErr: "LLM_API_KEY is required",
		},
		{
			name:    "ключ состоит только из пробелов",
			key:     " \t\n",
			wantErr: "LLM_API_KEY is required",
		},
		{
			name:    "порт не число",
			port:    "http",
			key:     secret,
			wantErr: "PORT must be an integer between 1 and 65535",
		},
		{
			name:    "порт равен нулю",
			port:    "0",
			key:     secret,
			wantErr: "PORT must be an integer between 1 and 65535",
		},
		{
			name:    "порт отрицательный",
			port:    "-1",
			key:     secret,
			wantErr: "PORT must be an integer between 1 and 65535",
		},
		{
			name:    "порт больше 65535",
			port:    "65536",
			key:     secret,
			wantErr: "PORT must be an integer between 1 and 65535",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PORT", tt.port)
			t.Setenv("LLM_API_KEY", tt.key)
			t.Setenv("LLM_PROVIDER", tt.provider)
			t.Setenv("LLM_BASE_URL", tt.baseURL)
			t.Setenv("LLM_MODEL", tt.model)
			t.Setenv("TRUSTED_PROXY_CIDRS", tt.trusted)

			got, err := loadConfig()
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("ожидалась ошибка %q, получена конфигурация: %#v", tt.wantErr, got)
				}
				if err.Error() != tt.wantErr {
					t.Errorf("получена ошибка %q, ожидалось %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("текст ошибки содержит секрет: %q", err)
				}
				if got != (config{}) {
					t.Errorf("при ошибке ожидалась нулевая конфигурация, получено: %#v", got)
				}
				return
			}

			if err != nil {
				t.Fatalf("неожиданная ошибка: %v", err)
			}
			if got != tt.want {
				t.Errorf("получено %#v, ожидалось %#v", got, tt.want)
			}
		})
	}
}

func TestAnalyzeRoute(t *testing.T) {
	analyzer := &stubAnalyzer{
		result: meeting.Result{Summary: []string{"Итог"}, Tasks: []meeting.Task{}},
	}
	srv := httptest.NewServer(newHandler(analyzer, nil))
	defer srv.Close()

	resp, err := srv.Client().Post(
		srv.URL+"/api/analyze",
		"application/json",
		strings.NewReader(`{"text":"  Аня подготовит макет.  "}`),
	)
	if err != nil {
		t.Fatalf("запрос не выполнен: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("статус = %d, ожидался 200", resp.StatusCode)
	}
	if analyzer.gotText != "Аня подготовит макет." {
		t.Errorf("в анализатор передан текст %q", analyzer.gotText)
	}
}

func TestServeGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := serve(ctx, config{port: 0}, &stubAnalyzer{}, nil); err != nil {
		t.Fatalf("serve вернул ошибку при штатной остановке: %v", err)
	}
}

func TestHealthz(t *testing.T) {
	srv := httptest.NewServer(newHandler(nil, nil))
	defer srv.Close()

	tests := []struct {
		name          string
		method        string
		wantStatus    int
		wantBody      string
		wantEmptyBody bool
		wantAllow     bool
	}{
		{
			name:       "GET возвращает статус",
			method:     http.MethodGet,
			wantStatus: http.StatusOK,
			wantBody:   "{\"status\":\"ok\"}\n",
		},
		{
			name:          "HEAD возвращает статус без тела",
			method:        http.MethodHead,
			wantStatus:    http.StatusOK,
			wantEmptyBody: true,
		},
		{
			name:       "POST получает 405",
			method:     http.MethodPost,
			wantStatus: http.StatusMethodNotAllowed,
			wantAllow:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(tt.method, srv.URL+"/healthz", nil)
			if err != nil {
				t.Fatalf("не удалось создать запрос: %v", err)
			}

			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("запрос не выполнен: %v", err)
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("не удалось прочитать тело ответа: %v", err)
			}

			if resp.StatusCode != tt.wantStatus {
				t.Errorf("получен статус %d, ожидался %d", resp.StatusCode, tt.wantStatus)
			}
			if tt.wantBody != "" && string(body) != tt.wantBody {
				t.Errorf("получено тело %q, ожидалось %q", body, tt.wantBody)
			}
			if tt.wantEmptyBody && len(body) != 0 {
				t.Errorf("ожидалось пустое тело, получено %q", body)
			}

			if tt.wantStatus == http.StatusOK {
				if got := resp.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
					t.Errorf("Content-Type = %q, ожидалось application/json; charset=utf-8", got)
				}
				if got := resp.Header.Get("Cache-Control"); got != "no-store" {
					t.Errorf("Cache-Control = %q, ожидалось no-store", got)
				}
			}

			if tt.wantAllow {
				allow := resp.Header.Get("Allow")
				if !strings.Contains(allow, "GET") || !strings.Contains(allow, "HEAD") {
					t.Errorf("Allow = %q, ожидались методы GET и HEAD", allow)
				}
			}
		})
	}
}
