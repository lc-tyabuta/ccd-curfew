// Package logging emits bounded structured operational events to the service's
// stdout/stderr streams. The journal, not CCD Curfew, owns rotation/retention.
package logging

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"unicode/utf8"
)

type Logger struct {
	value  *slog.Logger
	level  slog.Level
	writer *trackingWriter
}

type trackingWriter struct {
	output io.Writer
	mu     sync.Mutex
	err    error
}

func (w *trackingWriter) Write(contents []byte) (int, error) {
	written, err := w.output.Write(contents)
	if err != nil {
		w.mu.Lock()
		w.err = err
		w.mu.Unlock()
	}
	return written, err
}

func (w *trackingWriter) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

func New(output io.Writer, level string) *Logger {
	slogLevel := slog.LevelInfo
	if strings.EqualFold(level, "verbose") {
		slogLevel = slog.LevelDebug
	}
	writer := &trackingWriter{output: output}
	handler := slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: slogLevel})
	return &Logger{value: slog.New(handler), level: slogLevel, writer: writer}
}

func (l *Logger) Err() error {
	if l == nil || l.writer == nil {
		return nil
	}
	return l.writer.Err()
}

func (l *Logger) Event(event string, attributes ...any) {
	if l == nil || l.value == nil {
		return
	}
	values := make([]any, 0, len(attributes)+2)
	values = append(values, "event", event)
	values = append(values, attributes...)
	l.value.Log(context.Background(), slog.LevelInfo, event, values...)
}

func (l *Logger) Error(event string, err error, attributes ...any) {
	if l == nil || l.value == nil {
		return
	}
	values := make([]any, 0, len(attributes)+4)
	values = append(values, "event", event)
	if err != nil {
		values = append(values, "error", bounded(err.Error(), 512))
	}
	values = append(values, attributes...)
	l.value.Log(context.Background(), slog.LevelError, event, values...)
}

func (l *Logger) Debug(event string, attributes ...any) {
	if l == nil || l.value == nil || l.level > slog.LevelDebug {
		return
	}
	values := append([]any{"event", event}, attributes...)
	l.value.Log(context.Background(), slog.LevelDebug, event, values...)
}

func bounded(value string, maximum int) string {
	if maximum <= 0 {
		return ""
	}
	value = strings.ToValidUTF8(value, "\uFFFD")
	if len(value) <= maximum {
		return value
	}
	end := maximum
	for end > 0 && !utf8.ValidString(value[:end]) {
		end--
	}
	return value[:end]
}
