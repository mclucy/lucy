// Package log records operational diagnostics independently of user reports.
package log

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// Logger owns one diagnostic destination and its optional terminal mirror.
// A nil Logger records nothing.
type Logger struct {
	mu         sync.Mutex
	file       *os.File
	path       string
	diagnostic *slog.Logger
	mirror     *slog.Logger
}

// DefaultDirectory names the per-user directory that holds Lucy's diagnostic
// records.
func DefaultDirectory() string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(os.Getenv("APPDATA"), "lucy", "logs")
	case "darwin":
		return filepath.Join(os.Getenv("HOME"), "Library", "Logs", "lucy")
	case "linux":
		return filepath.Join(os.Getenv("HOME"), ".local", "share", "lucy", "logs")
	default:
		return "logs"
	}
}

func DefaultFile() string {
	return filepath.Join(DefaultDirectory(), "lucy.log")
}

// New records all diagnostic levels in path. The level selects which records
// reach mirror; a nil mirror leaves diagnostics in the file only.
func New(path, level string, mirror io.Writer) (*Logger, error) {
	threshold, err := parseLevel(level)
	if err != nil {
		return nil, err
	}
	if path == "" {
		path = DefaultFile()
	}
	file, err := openLogFile(path)
	if err != nil {
		return nil, err
	}
	logger := &Logger{
		file:       file,
		path:       path,
		diagnostic: slog.New(textHandler(file, slog.LevelDebug)),
	}
	if mirror != nil {
		logger.mirror = slog.New(textHandler(mirror, threshold))
	}
	return logger, nil
}

func openLogFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log file %q: %w", path, err)
	}
	return file, nil
}

func parseLevel(level string) (slog.Level, error) {
	// The charm logger accepted a fatal level. No record uses it.
	if strings.EqualFold(level, "fatal") {
		return slog.LevelError + 1, nil
	}
	var value slog.Level
	if err := value.UnmarshalText([]byte(level)); err != nil {
		return 0, fmt.Errorf("log level: %w", err)
	}
	return value, nil
}

func textHandler(destination io.Writer, level slog.Level) slog.Handler {
	return slog.NewTextHandler(destination, &slog.HandlerOptions{Level: level})
}

func (l *Logger) Info(content any, fields ...any) {
	l.write(slog.LevelInfo, content, fields...)
}

func (l *Logger) Debug(content any, fields ...any) {
	l.write(slog.LevelDebug, content, fields...)
}

func (l *Logger) Warn(err error) {
	if err != nil {
		l.write(slog.LevelWarn, err)
	}
}

func (l *Logger) Error(err error) {
	if err != nil {
		l.write(slog.LevelError, err)
	}
}

func (l *Logger) write(level slog.Level, content any, fields ...any) {
	if l == nil {
		return
	}
	message := fmt.Sprint(content)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	l.diagnostic.Log(context.Background(), level, message, fields...)
	if l.mirror != nil {
		l.mirror.Log(context.Background(), level, message, fields...)
	}
}

func (l *Logger) FilePath() string {
	if l == nil {
		return ""
	}
	return l.path
}

func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	l.diagnostic = nil
	l.mirror = nil
	if err != nil {
		return fmt.Errorf("close log file %q: %w", l.path, err)
	}
	return nil
}
