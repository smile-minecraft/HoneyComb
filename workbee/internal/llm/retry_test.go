package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock records requested sleeps instead of waiting.
type fakeClock struct {
	now time.Time

	mu     sync.Mutex
	sleeps []time.Duration
	err    error
}

// newFakeClock returns a clock frozen at a fixed instant.
func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

// Now implements Clock.
func (c *fakeClock) Now() time.Time { return c.now }

// Sleep implements Clock without waiting.
func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.sleeps = append(c.sleeps, d)
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return ctx.Err()
}

// recorded returns a copy of the requested sleeps.
func (c *fakeClock) recorded() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.sleeps))
	copy(out, c.sleeps)
	return out
}

// testRetryPolicy returns a fast policy whose zero jitter offset makes delays
// deterministic.
func testRetryPolicy(clock Clock) RetryPolicy {
	return RetryPolicy{
		MaxAttempts: 3,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    time.Second,
		Jitter:      0.2,
		Clock:       clock,
		Rand:        func() float64 { return 0.5 },
	}
}

// statusSequence replies with each status in turn and streams a single text
// chunk once the sequence is exhausted.
func statusSequence(t *testing.T, statuses []int, headers map[string]string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(attempts.Add(1)) - 1
		if index < len(statuses) {
			if headers != nil && statuses[index] != http.StatusOK {
				for key, value := range headers {
					w.Header().Set(key, value)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statuses[index])
			_, _ = io.WriteString(w, `{"error":{"message":"upstream busy","type":"server_error"}}`)
			return
		}
		writeFrames(w,
			dataFrame(`{"choices":[{"index":0,"delta":{"content":"ok"}}]}`),
			dataFrame("[DONE]"),
		)
	}))
	t.Cleanup(server.Close)
	return server, &attempts
}

func TestOpenAIStreamRetriesTransientStatus(t *testing.T) {
	t.Parallel()

	server, attempts := statusSequence(t, []int{http.StatusTooManyRequests, http.StatusServiceUnavailable}, nil)
	clock := newFakeClock()
	client := newTestClient(t, Options{
		Provider: ProviderOpenAI,
		BaseURL:  server.URL,
		APIKey:   "test-key",
		Retry:    testRetryPolicy(clock),
	})

	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	if got := textOf(events); got != "ok" {
		t.Errorf("text = %q, want %q", got, "ok")
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	want := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	if got := clock.recorded(); !reflect.DeepEqual(got, want) {
		t.Errorf("sleeps = %v, want %v", got, want)
	}
}

func TestOpenAIStreamRespectsRetryAfter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		retryAfter string
		policyCap  time.Duration
		wantSleep  time.Duration
	}{
		{
			name:       "seconds value",
			retryAfter: "2",
			wantSleep:  2 * time.Second,
		},
		{
			name:       "capped by the policy",
			retryAfter: "3600",
			policyCap:  30 * time.Second,
			wantSleep:  30 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			server, _ := statusSequence(t, []int{http.StatusTooManyRequests}, map[string]string{"Retry-After": tc.retryAfter})
			clock := newFakeClock()
			policy := testRetryPolicy(clock)
			policy.RetryAfterCap = tc.policyCap
			client := newTestClient(t, Options{
				Provider: ProviderOpenAI,
				BaseURL:  server.URL,
				Retry:    policy,
			})

			events := streamEvents(t, client, StreamRequest{
				Model:    "gpt-4.1",
				Messages: []Message{TextMessage(RoleUser, "hi")},
			})
			if got := textOf(events); got != "ok" {
				t.Errorf("text = %q, want %q", got, "ok")
			}
			want := []time.Duration{tc.wantSleep}
			if got := clock.recorded(); !reflect.DeepEqual(got, want) {
				t.Errorf("sleeps = %v, want %v", got, want)
			}
		})
	}
}

func TestStreamDoesNotRetryClientErrors(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			server, attempts := statusSequence(t, []int{status}, nil)
			clock := newFakeClock()
			client := newTestClient(t, Options{
				Provider: ProviderOpenAI,
				BaseURL:  server.URL,
				Retry:    testRetryPolicy(clock),
			})

			_, err := client.Stream(context.Background(), StreamRequest{
				Model:    "gpt-4.1",
				Messages: []Message{TextMessage(RoleUser, "hi")},
			})
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("Stream error = %v, want *APIError", err)
			}
			if apiErr.StatusCode != status {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, status)
			}
			if apiErr.Message != "upstream busy" {
				t.Errorf("Message = %q, want %q", apiErr.Message, "upstream busy")
			}
			if apiErr.Retryable() {
				t.Error("Retryable() = true, want false")
			}
			if got := attempts.Load(); got != 1 {
				t.Errorf("attempts = %d, want 1", got)
			}
			if got := clock.recorded(); len(got) != 0 {
				t.Errorf("sleeps = %v, want none", got)
			}
		})
	}
}

func TestStreamRetryExhaustion(t *testing.T) {
	t.Parallel()

	server, attempts := statusSequence(t, []int{
		http.StatusInternalServerError,
		http.StatusInternalServerError,
		http.StatusInternalServerError,
		http.StatusInternalServerError,
	}, nil)
	clock := newFakeClock()
	policy := testRetryPolicy(clock)
	policy.MaxAttempts = 2
	client := newTestClient(t, Options{
		Provider: ProviderOpenAI,
		BaseURL:  server.URL,
		Retry:    policy,
	})

	_, err := client.Stream(context.Background(), StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("Stream error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusInternalServerError {
		t.Errorf("StatusCode = %d, want 500", apiErr.StatusCode)
	}
	if !apiErr.Retryable() {
		t.Error("Retryable() = false, want true")
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	want := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	if got := clock.recorded(); !reflect.DeepEqual(got, want) {
		t.Errorf("sleeps = %v, want %v", got, want)
	}
}

// temporaryError is a transient transport failure.
type temporaryError struct{}

// Error implements error.
func (temporaryError) Error() string { return "temporary network failure" }

// Timeout implements net.Error.
func (temporaryError) Timeout() bool { return true }

// Temporary reports that the failure is transient.
func (temporaryError) Temporary() bool { return true }

// flakyTransport fails the first failures round trips before delegating.
type flakyTransport struct {
	failures int
	next     http.RoundTripper
	attempts atomic.Int32
}

// RoundTrip implements http.RoundTripper.
func (f *flakyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if int(f.attempts.Add(1)) <= f.failures {
		return nil, temporaryError{}
	}
	return f.next.RoundTrip(req)
}

func TestStreamRetriesTransientTransportErrors(t *testing.T) {
	t.Parallel()

	server, _ := statusSequence(t, nil, nil)
	transport := &flakyTransport{failures: 2, next: http.DefaultTransport}
	clock := newFakeClock()
	client := newTestClient(t, Options{
		Provider:   ProviderOpenAI,
		BaseURL:    server.URL,
		HTTPClient: &http.Client{Transport: transport},
		Retry:      testRetryPolicy(clock),
	})

	events := streamEvents(t, client, StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})

	if got := textOf(events); got != "ok" {
		t.Errorf("text = %q, want %q", got, "ok")
	}
	if got := transport.attempts.Load(); got != 3 {
		t.Errorf("transport attempts = %d, want 3", got)
	}
	want := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond}
	if got := clock.recorded(); !reflect.DeepEqual(got, want) {
		t.Errorf("sleeps = %v, want %v", got, want)
	}
}

func TestStreamStopsWhenContextEndsDuringBackoff(t *testing.T) {
	t.Parallel()

	server, attempts := statusSequence(t, []int{http.StatusServiceUnavailable}, nil)
	clock := newFakeClock()
	clock.err = context.Canceled
	client := newTestClient(t, Options{
		Provider: ProviderOpenAI,
		BaseURL:  server.URL,
		Retry:    testRetryPolicy(clock),
	})

	_, err := client.Stream(context.Background(), StreamRequest{
		Model:    "gpt-4.1",
		Messages: []Message{TextMessage(RoleUser, "hi")},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Stream error = %v, want context.Canceled", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
	if got := clock.recorded(); !reflect.DeepEqual(got, []time.Duration{10 * time.Millisecond}) {
		t.Errorf("sleeps = %v, want one 10ms wait", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{name: "delay seconds", value: "2", want: 2 * time.Second},
		{name: "padded seconds", value: " 5 ", want: 5 * time.Second},
		{name: "zero seconds", value: "0", want: 0},
		{name: "negative seconds", value: "-3", want: 0},
		{name: "empty", value: "", want: 0},
		{name: "garbage", value: "soon", want: 0},
		{name: "http date", value: now.Add(90 * time.Second).Format(http.TimeFormat), want: 90 * time.Second},
		{name: "past http date", value: now.Add(-90 * time.Second).Format(http.TimeFormat), want: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := parseRetryAfter(tc.value, now); got != tc.want {
				t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestRetryDelay(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		policy     RetryPolicy
		attempt    int
		retryAfter time.Duration
		want       time.Duration
	}{
		{
			name:    "first attempt without jitter",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond, Rand: func() float64 { return 0.5 }},
			attempt: 0,
			want:    100 * time.Millisecond,
		},
		{
			name:    "second attempt doubles",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond, Rand: func() float64 { return 0.5 }},
			attempt: 1,
			want:    200 * time.Millisecond,
		},
		{
			name:    "delay is capped",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond, Rand: func() float64 { return 0.5 }},
			attempt: 4,
			want:    500 * time.Millisecond,
		},
		{
			name:    "jitter lowers the delay",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond, Jitter: 0.5, Rand: func() float64 { return 0 }},
			attempt: 0,
			want:    50 * time.Millisecond,
		},
		{
			name:    "jitter raises the delay",
			policy:  RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond, Jitter: 0.5, Rand: func() float64 { return 1 }},
			attempt: 0,
			want:    150 * time.Millisecond,
		},
		{
			name:       "retry after wins over backoff",
			policy:     RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond, RetryAfterCap: 30 * time.Second, Rand: func() float64 { return 0.5 }},
			attempt:    3,
			retryAfter: 3 * time.Second,
			want:       3 * time.Second,
		},
		{
			name:       "retry after is capped",
			policy:     RetryPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond, RetryAfterCap: 30 * time.Second, Rand: func() float64 { return 0.5 }},
			attempt:    0,
			retryAfter: time.Hour,
			want:       30 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.policy.normalized().delay(tc.attempt, tc.retryAfter); got != tc.want {
				t.Errorf("delay(attempt %d, retryAfter %v) = %v, want %v", tc.attempt, tc.retryAfter, got, tc.want)
			}
		})
	}
}

func TestRetryPolicyDefaults(t *testing.T) {
	t.Parallel()

	if !(RetryPolicy{}).isZero() {
		t.Error("zero RetryPolicy reported isZero() = false")
	}
	if (DefaultRetryPolicy()).isZero() {
		t.Error("DefaultRetryPolicy reported isZero() = true")
	}
	normalized := (RetryPolicy{MaxAttempts: -1}).normalized()
	if normalized.MaxAttempts != 0 {
		t.Errorf("normalized MaxAttempts = %d, want 0", normalized.MaxAttempts)
	}
	if normalized.BaseDelay != 500*time.Millisecond {
		t.Errorf("normalized BaseDelay = %v, want 500ms", normalized.BaseDelay)
	}
	if normalized.MaxDelay != 30*time.Second {
		t.Errorf("normalized MaxDelay = %v, want 30s", normalized.MaxDelay)
	}
	if normalized.Clock == nil || normalized.Rand == nil {
		t.Error("normalized policy left Clock or Rand unset")
	}
}
