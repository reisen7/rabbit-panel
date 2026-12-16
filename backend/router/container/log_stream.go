package container

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const maxContainerLogLineBytes = 64 * 1024

// sseDataLineWriter 按行流式写出 SSE `data: <line>\n\n`，限制单行缓冲避免超长无换行日志撑爆内存。
type sseDataLineWriter struct {
	w          io.Writer
	flusher    http.Flusher
	flushEvery int
	written    int
	pending    bytes.Buffer
}

func newSSEDataLineWriter(w io.Writer, flusher http.Flusher, immediate bool) *sseDataLineWriter {
	flushEvery := 32
	if immediate {
		flushEvery = 1
	}
	return &sseDataLineWriter{
		w:          w,
		flusher:    flusher,
		flushEvery: flushEvery,
	}
}

func (s *sseDataLineWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		if idx >= 0 {
			chunk := p[:idx]
			p = p[idx+1:]
			if s.pending.Len() == 0 {
				if err := s.emit(string(chunk)); err != nil {
					return total - len(p), err
				}
			} else {
				s.pending.Write(chunk)
				line := s.pending.String()
				s.pending.Reset()
				if err := s.emit(line); err != nil {
					return total - len(p), err
				}
			}
			continue
		}

		// 无换行片段：按 maxContainerLogLineBytes 截断分片输出，保证内存占用有上界
		space := maxContainerLogLineBytes - s.pending.Len()
		if len(p) < space {
			s.pending.Write(p)
			break
		}
		if space > 0 {
			s.pending.Write(p[:space])
			p = p[space:]
		}
		line := s.pending.String()
		s.pending.Reset()
		if err := s.emit(line); err != nil {
			return total - len(p), err
		}
	}
	return total, nil
}

func (s *sseDataLineWriter) emit(raw string) error {
	line := strings.TrimRight(raw, "\r\n\t ")
	if line == "" {
		return nil
	}
	if _, err := fmt.Fprintf(s.w, "data: %s\n\n", line); err != nil {
		return err
	}
	s.written++
	if s.written >= s.flushEvery {
		s.flusher.Flush()
		s.written = 0
	}
	return nil
}

func (s *sseDataLineWriter) FlushRemainder() {
	if s.pending.Len() > 0 {
		_ = s.emit(s.pending.String())
		s.pending.Reset()
	}
	s.flusher.Flush()
	s.written = 0
}
