package client

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSocketPathLengthUsesPlatformBytes(t *testing.T) {
	for _, tc := range []struct {
		goos string
		max  int
	}{
		{"darwin", 103},
		{"linux", 107},
		{"windows", 107},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			path := "/" + strings.Repeat("é", (tc.max-1)/2)
			if err := checkSocketPathLength(path, tc.goos); err != nil {
				t.Fatalf("maximum path of %d bytes was rejected: %v", len(path), err)
			}
			if err := checkSocketPathLength(path+"x", tc.goos); !errors.Is(err, ErrInvalidConfig) ||
				!strings.Contains(err.Error(), "HONEYCOMB_SOCKET") {
				t.Fatalf("overlong path error = %v, want the socket override", err)
			}
		})
	}
}

func TestIsLoopbackHost(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{host: "127.0.0.1", want: true},
		{host: "127.1.2.3", want: true},
		{host: "localhost", want: true},
		{host: "LOCALHOST", want: true},
		{host: "::1", want: true},
		{host: "[::1]", want: true},
		{host: "10.0.0.5", want: false},
		{host: "honeycomb.example.com", want: false},
		{host: "", want: false},
	}
	for _, tc := range cases {
		if got := isLoopbackHost(tc.host); got != tc.want {
			t.Fatalf("isLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestHTTPBaseFromAddress(t *testing.T) {
	cases := []struct {
		name   string
		addr   string
		want   string
		wantIs error
	}{
		{name: "loopback with port", addr: "127.0.0.1:7727", want: "http://127.0.0.1:7727"},
		{name: "localhost with scheme", addr: "http://localhost:7727", want: "http://localhost:7727"},
		{name: "ipv6 loopback", addr: "http://[::1]:7727", want: "http://[::1]:7727"},
		{name: "empty", addr: "", wantIs: ErrInvalidConfig},
		{name: "no port", addr: "127.0.0.1", wantIs: ErrInvalidConfig},
		{name: "https scheme", addr: "https://127.0.0.1:7727", wantIs: ErrInsecureEndpoint},
		{name: "public host", addr: "10.0.0.5:7727", wantIs: ErrInsecureEndpoint},
		{name: "public name", addr: "honeycomb.example.com:7727", wantIs: ErrInsecureEndpoint},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := httpBaseFromAddress(tc.addr)
			if tc.wantIs != nil {
				if !errors.Is(err, tc.wantIs) {
					t.Fatalf("httpBaseFromAddress(%q) error = %v, want %v", tc.addr, err, tc.wantIs)
				}
				return
			}
			if err != nil {
				t.Fatalf("httpBaseFromAddress(%q) error = %v", tc.addr, err)
			}
			if got != tc.want {
				t.Fatalf("httpBaseFromAddress(%q) = %q, want %q", tc.addr, got, tc.want)
			}
		})
	}
}

func TestRemoteBaseFromURL(t *testing.T) {
	cases := []struct {
		name   string
		url    string
		allow  bool
		want   string
		wantIs error
	}{
		{name: "https", url: "https://honeycomb.tailnet.ts.net", want: "https://honeycomb.tailnet.ts.net"},
		{name: "https with port", url: "https://honeycomb.tailnet.ts.net:8443", want: "https://honeycomb.tailnet.ts.net:8443"},
		{name: "wss normalises to https", url: "wss://honeycomb.tailnet.ts.net", want: "https://honeycomb.tailnet.ts.net"},
		{name: "bare host", url: "honeycomb.tailnet.ts.net", want: "https://honeycomb.tailnet.ts.net"},
		{name: "plain http rejected", url: "http://honeycomb.tailnet.ts.net", wantIs: ErrInsecureEndpoint},
		{name: "plain loopback rejected without opt in", url: "http://127.0.0.1:7727", wantIs: ErrInsecureEndpoint},
		{name: "plain loopback allowed with opt in", url: "http://127.0.0.1:7727", allow: true, want: "http://127.0.0.1:7727"},
		{name: "plain public allowed never", url: "http://honeycomb.tailnet.ts.net", allow: true, wantIs: ErrInsecureEndpoint},
		{name: "empty", url: "", wantIs: ErrInvalidConfig},
		{name: "ftp", url: "ftp://honeycomb.tailnet.ts.net", wantIs: ErrInvalidConfig},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := remoteBaseFromURL(tc.url, tc.allow)
			if tc.wantIs != nil {
				if !errors.Is(err, tc.wantIs) {
					t.Fatalf("remoteBaseFromURL(%q, %v) error = %v, want %v", tc.url, tc.allow, err, tc.wantIs)
				}
				return
			}
			if err != nil {
				t.Fatalf("remoteBaseFromURL(%q, %v) error = %v", tc.url, tc.allow, err)
			}
			if got != tc.want {
				t.Fatalf("remoteBaseFromURL(%q, %v) = %q, want %q", tc.url, tc.allow, got, tc.want)
			}
		})
	}
}

func TestWSBaseFromHTTP(t *testing.T) {
	cases := []struct {
		name   string
		base   string
		want   string
		wantIs error
	}{
		{name: "http", base: "http://127.0.0.1:7727", want: "ws://127.0.0.1:7727/ws"},
		{name: "https", base: "https://honeycomb.tailnet.ts.net", want: "wss://honeycomb.tailnet.ts.net/ws"},
		{name: "unix placeholder", base: "http://honeycomb.local", want: "ws://honeycomb.local/ws"},
		{name: "bad scheme", base: "ftp://127.0.0.1", wantIs: ErrInvalidConfig},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := wsBaseFromHTTP(tc.base)
			if tc.wantIs != nil {
				if !errors.Is(err, tc.wantIs) {
					t.Fatalf("wsBaseFromHTTP(%q) error = %v, want %v", tc.base, err, tc.wantIs)
				}
				return
			}
			if err != nil {
				t.Fatalf("wsBaseFromHTTP(%q) error = %v", tc.base, err)
			}
			if got != tc.want {
				t.Fatalf("wsBaseFromHTTP(%q) = %q, want %q", tc.base, got, tc.want)
			}
		})
	}
}

func TestReconnectPolicyDelay(t *testing.T) {
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: 1, want: 100 * time.Millisecond},
		{attempt: 2, want: 200 * time.Millisecond},
		{attempt: 3, want: 400 * time.Millisecond},
		{attempt: 40, want: 30 * time.Second},
	}
	policy := ReconnectPolicy{}
	for _, tc := range cases {
		if got := policy.delay(tc.attempt); got != tc.want {
			t.Fatalf("delay(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
	if !(ReconnectPolicy{MaxAttempts: 2}).exhausted(2) {
		t.Fatal("exhausted(2) = false with MaxAttempts 2, want true")
	}
	if (ReconnectPolicy{}).exhausted(1000) {
		t.Fatal("exhausted() = true with unlimited retries, want false")
	}
	tight := ReconnectPolicy{MinDelay: time.Second, MaxDelay: time.Second}
	if got := tight.delay(5); got != time.Second {
		t.Fatalf("delay(5) = %v, want the capped second", got)
	}
}

func TestAdvanceSeqNeverLowers(t *testing.T) {
	var cursor atomic.Int64
	advanceSeq(&cursor, 5)
	advanceSeq(&cursor, 2)
	if cursor.Load() != 5 {
		t.Fatalf("cursor = %d, want 5", cursor.Load())
	}
	advanceSeq(&cursor, 9)
	if cursor.Load() != 9 {
		t.Fatalf("cursor = %d, want 9", cursor.Load())
	}
}
