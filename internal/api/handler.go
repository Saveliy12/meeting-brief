// Package api реализует HTTP-контракт разбора встречи.
package api

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"meetingapp/internal/llm"
	"meetingapp/internal/meeting"
)

const maxRequestBodyBytes = 1 << 20

type Analyzer interface {
	Analyze(ctx context.Context, text string) (meeting.Result, error)
}

type Handler struct {
	analyzer       Analyzer
	limiter        *rateLimiter
	trustedProxies []netip.Prefix
}

func NewHandler(analyzer Analyzer, limit int, window time.Duration, trustedProxies []netip.Prefix) http.Handler {
	return &Handler{
		analyzer:       analyzer,
		limiter:        newRateLimiter(limit, window, time.Now),
		trustedProxies: trustedProxies,
	}
}

type analyzeRequest struct {
	Text *string `json:"text"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	w = sw
	defer func() {
		slog.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	}()

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Этот метод не поддерживается.")
		return
	}

	allowed, retryAfter := h.limiter.allow(clientIP(r, h.trustedProxies))
	if !allowed {
		seconds := int((retryAfter + time.Second - 1) / time.Second)
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		writeError(w, http.StatusTooManyRequests, "rate_limited",
			fmt.Sprintf("Слишком много запросов. Попробуйте снова через %d с.", seconds))
		return
	}

	if !isJSONContentType(r.Header.Get("Content-Type")) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "Запрос слишком большой. Максимальный размер — 1 МиБ.")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.")
		return
	}

	var req analyzeRequest
	if err := json.Unmarshal(body, &req, json.RejectUnknownMembers(true)); err != nil || req.Text == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Не удалось прочитать запрос. Проверьте формат данных и попробуйте снова.")
		return
	}

	snapshot, runeCount := meeting.NormalizeText(*req.Text)
	if runeCount == 0 {
		writeError(w, http.StatusBadRequest, "empty_text", "Введите текст встречи.")
		return
	}
	if runeCount > meeting.MaxTextRunes {
		writeError(w, http.StatusBadRequest, "text_too_long", "Текст встречи длиннее 50 000 символов. Сократите его и попробуйте снова.")
		return
	}

	result, err := h.analyzer.Analyze(r.Context(), snapshot)
	if err != nil {
		writeAnalyzeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeAnalyzeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка сервера. Попробуйте ещё раз.")
	case errors.Is(err, llm.ErrRequestRejected):
		writeError(w, http.StatusBadGateway, "llm_request_rejected", "Текст слишком большой для выбранной модели. Сократите его и попробуйте снова.")
	case errors.Is(err, llm.ErrTimeout):
		writeError(w, http.StatusGatewayTimeout, "llm_timeout", "Разбор занял слишком много времени. Попробуйте ещё раз.")
	case errors.Is(err, llm.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "llm_unavailable", "Сервис разбора временно недоступен. Попробуйте позже.")
	case errors.Is(err, llm.ErrBadResponse), errors.Is(err, llm.ErrEmptyContent), errors.Is(err, meeting.ErrInvalidResult):
		writeError(w, http.StatusBadGateway, "llm_bad_response", "Не удалось разобрать ответ модели. Попробуйте ещё раз.")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "Внутренняя ошибка сервера. Попробуйте ещё раз.")
	}
}

func isJSONContentType(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && mediaType == "application/json"
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorEnvelope{Error: errorBody{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
