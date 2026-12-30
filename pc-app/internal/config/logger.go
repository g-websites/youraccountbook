package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Logger 轻量日志：写入 logs/app.log，格式与 1.0 logging.basicConfig 对齐。
type Logger struct {
	mu sync.Mutex
	f  *os.File
}

func NewLogger(path string) *Logger {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return &Logger{}
	}
	return &Logger{f: f}
}

func (l *Logger) log(level, format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return
	}
	ts := time.Now().Format("2006-01-02 15:04:05,000")
	msg := fmt.Sprintf(format, args...)
	_, _ = fmt.Fprintf(l.f, "%s [%s] %s\n", ts, level, msg)
}

func (l *Logger) Infof(format string, args ...any)  { l.log("INFO", format, args...) }
func (l *Logger) Warnf(format string, args ...any)  { l.log("WARNING", format, args...) }
func (l *Logger) Errorf(format string, args ...any) { l.log("ERROR", format, args...) }

func (l *Logger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}
