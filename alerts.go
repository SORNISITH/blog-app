package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const alertPause = 10 * time.Minute

// alerts [Private]: log handler that also sends errors by email, at most one each 10 minutes.
type alerts struct {
	slog.Handler
	state *alertState
}

// alertState [Private]: remembers the last email.
type alertState struct {
	mu      sync.Mutex
	last    time.Time
	skipped int
	send    func(text string) error
}

// newAlerts [Private]: wraps a log handler.
func newAlerts(next slog.Handler, send func(text string) error) alerts {
	return alerts{next, &alertState{send: send}}
}

// Handle [Public]: writes the log line and sends errors.
func (a alerts) Handle(ctx context.Context, record slog.Record) error {
	if record.Level >= slog.LevelError {
		a.state.alert(record)
	}
	return a.Handler.Handle(ctx, record)
}

// WithAttrs [Public]: keeps the alerts on loggers with extra values.
func (a alerts) WithAttrs(attrs []slog.Attr) slog.Handler {
	return alerts{a.Handler.WithAttrs(attrs), a.state}
}

// WithGroup [Public]: keeps the alerts on loggers with a group.
func (a alerts) WithGroup(name string) slog.Handler {
	return alerts{a.Handler.WithGroup(name), a.state}
}

// alert [Private]: sends one error, or counts it during the pause.
func (s *alertState) alert(record slog.Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.last) < alertPause {
		s.skipped++
		return
	}
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n%s\n", record.Time.Format(time.RFC1123), record.Message)
	record.Attrs(func(attr slog.Attr) bool {
		fmt.Fprintf(&text, "%s: %v\n", attr.Key, attr.Value)
		return true
	})
	fmt.Fprintf(&text, "\nOther errors since the last email: %d. See the log.\n", s.skipped)
	s.last, s.skipped = time.Now(), 0
	go func() {
		// A warning, because an error here would start another alert.
		if err := s.send(text.String()); err != nil {
			slog.Warn("alert email failed", "error", err)
		}
	}()
}
