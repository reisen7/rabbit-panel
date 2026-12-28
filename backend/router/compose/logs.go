package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/router/respond"
	"rabbit-panel/router/stream"
	"rabbit-panel/service/compose"
)

const maxComposeLogLineBytes = 64 * 1024

// sseDataLineWriter streams SSE `data:` lines while bounding per-line buffering,
// mirroring the container log stream behavior.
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

		space := maxComposeLogLineBytes - s.pending.Len()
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

func (r *handlers) handleComposeLogs(c *gin.Context) {
	project := c.Query("project")
	if err := filerepo.ValidateComposeProjectName(project); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	timestamps, ok := parseLogTimestamps(c.Query("timestamps"))
	if !ok {
		respond.Error(c, http.StatusBadRequest, "invalid timestamps option")
		return
	}
	opts, err := compose.ValidateProjectLogOptions(compose.ProjectLogOptions{
		Tail:       c.Query("tail"),
		Follow:     c.Query("follow") != "false",
		Timestamps: timestamps,
		Service:    c.Query("service"),
	})
	if err != nil {
		if errors.Is(err, compose.ErrInvalidLogOption) {
			respond.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !r.service.ProjectExists(project) {
		respond.Error(c, http.StatusNotFound, "Compose project not found")
		return
	}
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		respond.Error(c, http.StatusInternalServerError, "streaming not supported")
		return
	}

	c.Header("X-Log-Timestamps", strconv.FormatBool(timestamps))
	stream.SetSSEHeaders(c.Writer)

	writer := newSSEDataLineWriter(c.Writer, flusher, opts.Follow)
	streamErr := r.service.StreamProjectLogs(c.Request.Context(), project, opts, writer)
	writer.FlushRemainder()
	if streamErr != nil {
		if errors.Is(streamErr, context.Canceled) {
			return
		}
		fmt.Fprintf(c.Writer, "event: error\ndata: %s\n\n", sanitizeSSEData(streamErr.Error()))
		fmt.Fprintf(c.Writer, "event: done\ndata: failed\n\n")
		flusher.Flush()
		return
	}
	fmt.Fprintf(c.Writer, "event: done\ndata: success\n\n")
	flusher.Flush()
}

func parseLogTimestamps(raw string) (bool, bool) {
	switch raw {
	case "", "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}
