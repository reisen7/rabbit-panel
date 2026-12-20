package node

import (
	"fmt"
	"io"
)

// ReadWorkerResponse consumes at most one byte beyond the limit so oversized
// responses are rejected even if a complete JSON value appears at the start.
func ReadWorkerResponse(body io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read worker response: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("worker response exceeds %d bytes", maxBytes)
	}
	return data, nil
}
