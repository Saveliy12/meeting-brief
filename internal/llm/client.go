// Package llm реализует транспорт OpenAI-совместимых Chat Completions:
// DeepSeek, Groq и Gemini.
package llm

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

const (
	DefaultBaseURL       = "https://api.deepseek.com"
	DefaultModel         = "deepseek-v4-pro"
	DefaultGroqBaseURL   = "https://api.groq.com/openai/v1"
	DefaultGroqModel     = "openai/gpt-oss-120b"
	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	DefaultGeminiModel   = "gemini-3.5-flash-lite"

	maxOutputTokens  = 4096
	maxResponseBytes = 1 << 20
)

const (
	providerDeepSeek = "deepseek"
	providerGroq     = "groq"
	providerGemini   = "gemini"
)

var (
	// ErrUnavailable означает сетевую ошибку или неуспешный HTTP-статус провайдера.
	ErrUnavailable = errors.New("llm unavailable")
	// ErrTimeout означает исчерпание времени ожидания.
	ErrTimeout = errors.New("llm timed out")
	// ErrRequestRejected означает, что провайдер отклонил запрос из-за размера (413).
	ErrRequestRejected = errors.New("llm rejected the request")
	// ErrBadResponse означает непригодный ответ провайдера или ненормальное завершение генерации.
	ErrBadResponse = errors.New("llm returned an unusable response")
	// ErrEmptyContent означает нормально завершённую генерацию с пустым content.
	// В отличие от ErrBadResponse, такой ответ можно повторить с repair-запросом.
	ErrEmptyContent = errors.New("llm returned empty content")
)

type Config struct {
	Provider string
	BaseURL  string
	APIKey   string
	Model    string
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Client struct {
	provider   string
	endpoint   string
	apiKey     string
	model      string
	httpClient *http.Client
}

func New(cfg Config) (*Client, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, errors.New("LLM_API_KEY is required")
	}

	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = providerDeepSeek
	}
	if provider != providerDeepSeek && provider != providerGroq && provider != providerGemini {
		return nil, errors.New("LLM_PROVIDER must be deepseek, groq, or gemini")
	}

	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		switch provider {
		case providerGroq:
			baseURL = DefaultGroqBaseURL
		case providerGemini:
			baseURL = DefaultGeminiBaseURL
		default:
			baseURL = DefaultBaseURL
		}
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return nil, errors.New("LLM_BASE_URL must be an absolute https URL (http is allowed only for loopback)")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if parsed.Host == "" || (scheme != "https" && scheme != "http") {
		return nil, errors.New("LLM_BASE_URL must be an absolute https URL (http is allowed only for loopback)")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("LLM_BASE_URL must not contain credentials, query, or fragment")
	}
	if scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return nil, errors.New("LLM_BASE_URL must use https for non-loopback hosts")
	}

	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		switch provider {
		case providerGroq:
			model = DefaultGroqModel
		case providerGemini:
			model = DefaultGeminiModel
		default:
			model = DefaultModel
		}
	}

	return &Client{
		provider: provider,
		endpoint: strings.TrimRight(parsed.String(), "/") + "/chat/completions",
		apiKey:   apiKey,
		model:    model,
		httpClient: &http.Client{
			// Не следовать редиректам: иначе POST может превратиться в GET,
			// а прокси-ошибка — неожиданно привести на другой адрес.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

type thinkingOption struct {
	Type string `json:"type"`
}

type responseFormat struct {
	Type string `json:"type"`
}

type deepSeekRequest struct {
	Model          string         `json:"model"`
	Messages       []Message      `json:"messages"`
	Thinking       thinkingOption `json:"thinking"`
	ResponseFormat responseFormat `json:"response_format"`
	MaxTokens      int            `json:"max_tokens"`
}

type openAICompatibleRequest struct {
	Model               string         `json:"model"`
	Messages            []Message      `json:"messages"`
	ResponseFormat      responseFormat `json:"response_format"`
	MaxCompletionTokens int            `json:"max_completion_tokens"`
}

type chatResponse struct {
	Choices []chatChoice `json:"choices"`
}

type chatChoice struct {
	FinishReason string       `json:"finish_reason"`
	Message      *chatMessage `json:"message"`
}

type chatMessage struct {
	Content *string `json:"content"`
}

// Complete отправляет сообщения настроенному провайдеру и возвращает content ответа.
// Дедлайн и отмена задаются контекстом: клиент не добавляет собственный таймаут.
func (c *Client) Complete(ctx context.Context, messages []Message) (string, error) {
	var (
		payload []byte
		err     error
	)
	if c.provider == providerGroq || c.provider == providerGemini {
		payload, err = json.Marshal(openAICompatibleRequest{
			Model:               c.model,
			Messages:            messages,
			ResponseFormat:      responseFormat{Type: "json_object"},
			MaxCompletionTokens: maxOutputTokens,
		})
	} else {
		payload, err = json.Marshal(deepSeekRequest{
			Model:          c.model,
			Messages:       messages,
			Thinking:       thinkingOption{Type: "disabled"},
			ResponseFormat: responseFormat{Type: "json_object"},
			MaxTokens:      maxOutputTokens,
		})
	}
	if err != nil {
		return "", fmt.Errorf("encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", classifyTransportError(err)
	}
	defer resp.Body.Close()

	// Статус проверяется до чтения и разбора тела: HTML-ошибка прокси — не ответ модели.
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusRequestEntityTooLarge:
		return "", fmt.Errorf("%w: provider returned HTTP %d", ErrRequestRejected, resp.StatusCode)
	default:
		return "", fmt.Errorf("%w: provider returned HTTP %d", ErrUnavailable, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return "", classifyTransportError(err)
	}
	if len(body) > maxResponseBytes {
		return "", fmt.Errorf("%w: response exceeds %d bytes", ErrBadResponse, maxResponseBytes)
	}

	var decoded chatResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", fmt.Errorf("%w: malformed provider response", ErrBadResponse)
	}
	if len(decoded.Choices) != 1 {
		return "", fmt.Errorf("%w: expected one choice, got %d", ErrBadResponse, len(decoded.Choices))
	}

	choice := decoded.Choices[0]
	// Причина завершения проверяется до content: обрезка по токенам не должна
	// выглядеть как пустой ответ, который можно исправить repair-повтором.
	if choice.FinishReason != "stop" {
		return "", fmt.Errorf("%w: generation did not finish normally", ErrBadResponse)
	}
	if choice.Message == nil {
		return "", fmt.Errorf("%w: provider response has no message", ErrBadResponse)
	}
	if choice.Message.Content == nil || strings.TrimSpace(*choice.Message.Content) == "" {
		return "", ErrEmptyContent
	}

	return *choice.Message.Content, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func classifyTransportError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: request timed out", ErrTimeout)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("request canceled: %w", context.Canceled)
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%w: request timed out", ErrTimeout)
	}
	return fmt.Errorf("%w: request failed", ErrUnavailable)
}
