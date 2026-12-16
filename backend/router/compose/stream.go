package compose

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// sseLogWriter 按行把命令输出转发为 SSE "log" 事件并立即 flush，
// 让前端在执行过程中就能看到实时输出，而不是等命令结束。
type sseLogWriter struct {
	w       io.Writer
	flusher http.Flusher
	mu      sync.Mutex
	pending bytes.Buffer
}

func (s *sseLogWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending.Write(p)
	for {
		data := s.pending.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSpace(string(data[:idx]))
		s.pending.Next(idx + 1)
		if line != "" {
			s.emit(line)
		}
	}
	return len(p), nil
}

func (s *sseLogWriter) emit(line string) {
	fmt.Fprintf(s.w, "event: log\n")
	fmt.Fprintf(s.w, "data: %s\n\n", line)
	s.flusher.Flush()
}

func (s *sseLogWriter) flushPending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if line := strings.TrimSpace(s.pending.String()); line != "" {
		s.emit(line)
	}
	s.pending.Reset()
}
