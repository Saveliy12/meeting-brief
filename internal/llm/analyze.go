package llm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"meetingapp/internal/meeting"
)

const defaultAnalysisTimeout = 60 * time.Second

// Analyzer выполняет первичный запрос к модели и при необходимости один repair.
type Analyzer struct {
	complete func(context.Context, []Message) (string, error)
	timeout  time.Duration
}

// NewAnalyzer создаёт анализатор с общим бюджетом 60 секунд на запрос.
func NewAnalyzer(client *Client) *Analyzer {
	return &Analyzer{
		complete: client.Complete,
		timeout:  defaultAnalysisTimeout,
	}
}

// Analyze разбирает текст встречи через модель. text — точный снимок текста,
// который отправляется модели и используется для проверки цитат.
//
// Один контекст с общим дедлайном используется для первичного запроса и,
// при ошибке формата, для единственного repair-запроса.
func (a *Analyzer) Analyze(ctx context.Context, text string) (meeting.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	messages := initialMessages(text)
	content, err := a.complete(ctx, messages)
	if err == nil {
		result, parseErr := meeting.FromModel([]byte(content), text)
		if parseErr == nil {
			return result, nil
		}
		if !errors.Is(parseErr, meeting.ErrInvalidResult) {
			return meeting.Result{}, parseErr
		}

		messages = append(messages,
			Message{Role: "assistant", Content: content},
			Message{Role: "user", Content: invalidResultRepairInstruction},
		)
	} else if errors.Is(err, ErrEmptyContent) {
		messages = append(messages, Message{Role: "user", Content: emptyContentRepairInstruction})
	} else {
		return meeting.Result{}, err
	}

	content, err = a.complete(ctx, messages)
	if err != nil {
		if errors.Is(err, ErrEmptyContent) {
			return meeting.Result{}, fmt.Errorf("%w: empty content after repair", ErrBadResponse)
		}
		return meeting.Result{}, err
	}

	result, err := meeting.FromModel([]byte(content), text)
	if err != nil {
		return meeting.Result{}, fmt.Errorf("%w: invalid content after repair", ErrBadResponse)
	}
	return result, nil
}
