package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// streamBufferSize is how many decoded events are buffered for the consumer.
const streamBufferSize = 64

// maxErrorBodyBytes caps how much of an error response body is inspected.
const maxErrorBodyBytes = 64 * 1024

// transport carries the connection details shared by every provider adapter.
type transport struct {
	provider Provider
	baseURL  string
	client   *http.Client
	retry    RetryPolicy
	headers  http.Header
	// tokenSource, when set, supplies the bearer credential of every request.
	// It is read per attempt so a token refresh that happened since the client
	// was built, or since the previous attempt, is picked up.
	tokenSource CodexTokenProvider
}

// post sends a JSON body to url, retrying transient failures, and returns the
// first response that is not retryable.
func (t *transport) post(ctx context.Context, url string, body []byte) (*http.Response, error) {
	newRequest := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("llm: build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		for key, values := range t.headers {
			for _, value := range values {
				req.Header.Set(key, value)
			}
		}
		if err := t.applyTokenSource(ctx, req); err != nil {
			return nil, err
		}
		return req, nil
	}
	return doWithRetry(ctx, t.retry, t.client, newRequest)
}

// applyTokenSource sets the bearer credential a token source hands out. It
// runs immediately before the request is sent so a refresh performed by the
// source is visible to the request instead of being frozen into the headers of
// the client.
func (t *transport) applyTokenSource(ctx context.Context, req *http.Request) error {
	if t.tokenSource == nil {
		return nil
	}
	token, err := t.tokenSource.Token(ctx)
	if err != nil {
		return fmt.Errorf("llm: resolve access token: %w", err)
	}
	if access := strings.TrimSpace(token.AccessToken); access != "" {
		req.Header.Set("Authorization", "Bearer "+access)
	}
	return nil
}

// streamHandler decodes protocol specific frames into unified events.
type streamHandler interface {
	// event translates one frame. done reports that the protocol signalled the
	// end of the stream, and err reports an undecodable or failed frame.
	event(frame sseEvent) (events []StreamEvent, done bool, err error)
	// eof returns the events that close a stream which ended without an
	// explicit protocol terminator.
	eof() []StreamEvent
}

// pumpSSE decodes body into out and closes out when the stream ends.
func pumpSSE(ctx context.Context, body io.ReadCloser, out chan<- StreamEvent, handler streamHandler) {
	defer close(out)

	// Closing the body unblocks a read stuck on a stalled connection as soon
	// as the caller cancels ctx. The watcher exits with the pump so it cannot
	// outlive it.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = body.Close()
		case <-stop:
		}
	}()
	defer func() { _ = body.Close() }()

	emit := func(events ...StreamEvent) bool {
		for _, ev := range events {
			select {
			case out <- ev:
			case <-ctx.Done():
				return false
			}
		}
		return true
	}

	reader := newSSEReader(body)
	for {
		frame, err := reader.next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				emit(handler.eof()...)
				return
			}
			if ctx.Err() != nil {
				// The caller cancelled; the request context carries the reason.
				return
			}
			emit(StreamEvent{Kind: EventError, Err: fmt.Errorf("llm: read stream: %w", err)})
			return
		}

		events, done, handleErr := handler.event(frame)
		if !emit(events...) {
			return
		}
		if handleErr != nil {
			emit(StreamEvent{Kind: EventError, Err: handleErr})
			return
		}
		if done {
			return
		}
	}
}

// responseError converts a failed response into an *APIError and closes it.
func responseError(provider Provider, resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()

	apiErr := &APIError{Provider: provider, StatusCode: resp.StatusCode}
	if retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); retryAfter > 0 {
		apiErr.RetryAfter = retryAfter
	}

	var envelope struct {
		Message string `json:"message"`
		Error   *struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil {
		switch {
		case envelope.Error != nil && envelope.Error.Message != "":
			apiErr.Message = envelope.Error.Message
			apiErr.Type = envelope.Error.Type
			if apiErr.Type == "" {
				apiErr.Type = envelope.Error.Status
			}
		case envelope.Message != "":
			apiErr.Message = envelope.Message
		}
	}
	if apiErr.Message == "" {
		apiErr.Message = truncateString(strings.TrimSpace(string(raw)), 512)
	}
	return apiErr
}

// truncateString shortens s to at most max bytes without splitting a rune.
func truncateString(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
