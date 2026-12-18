package llm

import (
	"bufio"
	"io"
	"strings"
)

// sseEvent is one dispatched Server-Sent Events frame.
type sseEvent struct {
	// Event is the frame name from an "event:" field.
	Event string
	// Data is the payload built from every "data:" field of the frame.
	Data string
	// ID is the frame identifier from an "id:" field.
	ID string
}

// sseReader decodes a text/event-stream body into frames.
type sseReader struct {
	r *bufio.Reader
}

// newSSEReader wraps r in a frame reader sized for long data lines.
func newSSEReader(r io.Reader) *sseReader {
	return &sseReader{r: bufio.NewReaderSize(r, 64*1024)}
}

// next returns the next frame and io.EOF once the stream is drained.
// Comment lines and unknown fields are ignored.
func (s *sseReader) next() (sseEvent, error) {
	var event sseEvent
	var data []string
	// hasPending reports whether the current frame has collected any field.
	hasPending := func() bool {
		return len(data) > 0 || event.Event != "" || event.ID != ""
	}
	for {
		line, readErr := s.r.ReadString('\n')
		if readErr != nil && line == "" {
			if hasPending() {
				event.Data = strings.Join(data, "\n")
				return event, nil
			}
			return sseEvent{}, readErr
		}

		switch trimmed := strings.TrimRight(line, "\r\n"); {
		case trimmed == "":
			if hasPending() {
				event.Data = strings.Join(data, "\n")
				return event, nil
			}
		case strings.HasPrefix(trimmed, ":"):
			// Comment line, used by providers as a keep-alive.
		default:
			field, value, found := strings.Cut(trimmed, ":")
			if !found {
				field, value = trimmed, ""
			}
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				event.Event = value
			case "data":
				data = append(data, value)
			case "id":
				event.ID = value
			}
		}

		if readErr != nil {
			// The stream ended on a line without a trailing newline.
			if hasPending() {
				event.Data = strings.Join(data, "\n")
				return event, nil
			}
			return sseEvent{}, readErr
		}
	}
}
