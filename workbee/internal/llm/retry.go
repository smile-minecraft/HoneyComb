package llm

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Clock abstracts time so retry behaviour is testable without real delays.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// Sleep blocks for d, or until ctx ends, and returns ctx.Err when the wait
	// was cut short.
	Sleep(ctx context.Context, d time.Duration) error
}

// RealClock is the wall clock used in production.
type RealClock struct{}

// Now returns the current time.
func (RealClock) Now() time.Time { return time.Now() }

// Sleep waits for d or until ctx is done.
func (RealClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// RetryPolicy controls exponential backoff for transient request failures.
type RetryPolicy struct {
	// MaxAttempts is the number of retries after the first failed attempt.
	// Zero disables retrying.
	MaxAttempts int
	// BaseDelay is the delay before the first retry; each retry doubles it.
	BaseDelay time.Duration
	// MaxDelay caps a single delay, including server supplied Retry-After.
	MaxDelay time.Duration
	// Jitter spreads a delay across BaseDelay +/- Jitter (0 disables jitter,
	// the value is clamped to 1).
	Jitter float64
	// RetryAfterCap caps the value of a Retry-After header.
	RetryAfterCap time.Duration
	// Clock overrides time; nil uses RealClock.
	Clock Clock
	// Rand returns a value in [0,1) used for jitter; nil uses math/rand/v2.
	Rand func() float64
}

// DefaultRetryPolicy retries three times with exponential backoff starting at
// 500ms and capped at 30s.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts:   3,
		BaseDelay:     500 * time.Millisecond,
		MaxDelay:      30 * time.Second,
		Jitter:        0.2,
		RetryAfterCap: 60 * time.Second,
	}
}

// isZero reports whether the policy carries no configuration at all.
func (p RetryPolicy) isZero() bool {
	return p.MaxAttempts == 0 &&
		p.BaseDelay == 0 &&
		p.MaxDelay == 0 &&
		p.Jitter == 0 &&
		p.RetryAfterCap == 0 &&
		p.Clock == nil &&
		p.Rand == nil
}

// normalized fills unset fields with defaults and clamps invalid values.
func (p RetryPolicy) normalized() RetryPolicy {
	if p.MaxAttempts < 0 {
		p.MaxAttempts = 0
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = 500 * time.Millisecond
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = 30 * time.Second
	}
	if p.MaxDelay < p.BaseDelay {
		p.MaxDelay = p.BaseDelay
	}
	if p.Jitter < 0 {
		p.Jitter = 0
	}
	if p.Jitter > 1 {
		p.Jitter = 1
	}
	if p.RetryAfterCap <= 0 {
		p.RetryAfterCap = 60 * time.Second
	}
	if p.Clock == nil {
		p.Clock = RealClock{}
	}
	if p.Rand == nil {
		p.Rand = rand.Float64
	}
	return p
}

// delay returns the wait before retry number attempt (zero based). A server
// supplied retryAfter wins over exponential backoff.
func (p RetryPolicy) delay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > p.RetryAfterCap {
			return p.RetryAfterCap
		}
		return retryAfter
	}
	backoff := p.BaseDelay
	for i := 0; i < attempt && backoff < p.MaxDelay; i++ {
		backoff *= 2
	}
	if backoff > p.MaxDelay {
		backoff = p.MaxDelay
	}
	if p.Jitter > 0 {
		// Map rand [0,1) onto a multiplier inside [1-Jitter, 1+Jitter].
		factor := 1 - p.Jitter + 2*p.Jitter*p.Rand()
		backoff = time.Duration(float64(backoff) * factor)
	}
	if backoff < 0 {
		backoff = 0
	}
	if backoff > p.MaxDelay {
		backoff = p.MaxDelay
	}
	return backoff
}

// retryableStatus reports whether errStatusCode denotes a transient failure.
// Client errors other than 429 and 408 are permanent and never retried.
func retryableStatus(statusCode int) bool {
	switch {
	case statusCode == http.StatusTooManyRequests:
		return true
	case statusCode == http.StatusRequestTimeout:
		return true
	case statusCode >= http.StatusInternalServerError && statusCode <= 599:
		return true
	default:
		return false
	}
}

// retryableError reports whether a transport error is worth another attempt.
// Cancellation and deadline errors are terminal.
func retryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// doWithRetry performs newRequest until it yields a non retryable response or
// the policy runs out of attempts. A retryable response is returned as is once
// attempts are exhausted so the caller can build an APIError from the body.
func doWithRetry(ctx context.Context, policy RetryPolicy, client *http.Client, newRequest func() (*http.Request, error)) (*http.Response, error) {
	p := policy.normalized()
	if client == nil {
		client = &http.Client{}
	}
	for attempt := 0; ; attempt++ {
		req, err := newRequest()
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)

		var (
			retryAfter time.Duration
			retryable  bool
		)
		switch {
		case err != nil:
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			retryable = retryableError(err)
		case retryableStatus(resp.StatusCode):
			retryable = true
			retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), p.Clock.Now())
		default:
			return resp, nil
		}

		if !retryable || attempt >= p.MaxAttempts {
			return resp, err
		}
		if resp != nil {
			drainAndClose(resp.Body)
		}
		if sleepErr := p.Clock.Sleep(ctx, p.delay(attempt, retryAfter)); sleepErr != nil {
			return nil, sleepErr
		}
	}
}

// drainAndClose releases a discarded response body so the connection can be
// reused.
func drainAndClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 1<<16))
	_ = body.Close()
}

// parseRetryAfter decodes a Retry-After header holding either delay seconds or
// an HTTP date. It returns zero when the header is absent or unusable.
func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if deadline, err := http.ParseTime(value); err == nil {
		delay := deadline.Sub(now)
		if delay < 0 {
			return 0
		}
		return delay
	}
	return 0
}
