package llm

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestSSEReader(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input string
		want  []sseEvent
	}{
		{
			name:  "single data frame",
			input: "data: hello\n\n",
			want:  []sseEvent{{Data: "hello"}},
		},
		{
			name:  "named event",
			input: "event: message_start\ndata: {}\n\n",
			want:  []sseEvent{{Event: "message_start", Data: "{}"}},
		},
		{
			name:  "multi line data join",
			input: "data: a\ndata: b\n\n",
			want:  []sseEvent{{Data: "a\nb"}},
		},
		{
			name:  "comment line ignored",
			input: ": keep-alive\n\ndata: x\n\n",
			want:  []sseEvent{{Data: "x"}},
		},
		{
			name:  "crlf frames",
			input: "event: e\r\ndata: x\r\n\r\n",
			want:  []sseEvent{{Event: "e", Data: "x"}},
		},
		{
			name:  "id field preserved",
			input: "id: 7\ndata: x\n\n",
			want:  []sseEvent{{ID: "7", Data: "x"}},
		},
		{
			name:  "value without leading space",
			input: "data:x\n\n",
			want:  []sseEvent{{Data: "x"}},
		},
		{
			name:  "unknown field ignored",
			input: "retry: 3000\ndata: x\n\n",
			want:  []sseEvent{{Data: "x"}},
		},
		{
			name:  "final frame without trailing newline",
			input: "data: tail",
			want:  []sseEvent{{Data: "tail"}},
		},
		{
			name:  "two consecutive frames",
			input: "data: a\n\ndata: b\n\n",
			want:  []sseEvent{{Data: "a"}, {Data: "b"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			reader := newSSEReader(strings.NewReader(tc.input))
			var got []sseEvent
			for {
				frame, err := reader.next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatalf("next: %v", err)
				}
				got = append(got, frame)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %d frames, want %d: %#v", len(got), len(tc.want), got)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("frame %d = %#v, want %#v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestSSEReaderEmptyStream(t *testing.T) {
	t.Parallel()

	reader := newSSEReader(strings.NewReader(""))
	if _, err := reader.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("next on empty stream = %v, want io.EOF", err)
	}
}
