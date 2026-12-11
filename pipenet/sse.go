package pipenet

import (
	"bufio"
	"io"
	"strings"
)

// An Event is one server-sent event.
type Event struct {
	ID    string // the last id field seen, which persists across events
	Event string // the event field, or "" for the default "message"
	Data  string // data fields joined by newlines
}

// An EventReader reads server-sent events from a text/event-stream
// body, following the WHATWG HTML event stream format: fields are
// "name: value" lines, comment lines start with a colon, and a blank
// line ends an event. The retry field is ignored.
type EventReader struct {
	r  *bufio.Reader
	id string
}

// NewEventReader returns an EventReader reading from r.
func NewEventReader(r io.Reader) *EventReader {
	return &EventReader{r: bufio.NewReader(r)}
}

// Next returns the next complete event. A stream that ends cleanly
// between events returns io.EOF; one that ends inside an event, which
// is how a mid-stream disconnect shows, returns
// [io.ErrUnexpectedEOF] and discards the partial event, as a browser
// does. An event with no data field is not dispatched.
func (r *EventReader) Next() (Event, error) {
	var (
		ev      Event
		data    []string
		started bool
	)
	for {
		line, err := r.r.ReadString('\n')
		if err != nil {
			if err == io.EOF && line == "" && !started {
				return Event{}, io.EOF
			}
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return Event{}, err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if data == nil {
				started = false
				ev.Event = ""
				continue
			}
			ev.ID = r.id
			ev.Data = strings.Join(data, "\n")
			return ev, nil
		}
		started = true
		if strings.HasPrefix(line, ":") {
			continue
		}
		name, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch name {
		case "data":
			data = append(data, value)
		case "event":
			ev.Event = value
		case "id":
			if !strings.Contains(value, "\x00") {
				r.id = value
			}
		}
	}
}
