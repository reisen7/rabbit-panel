package stream

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// SetSSEHeaders 设置事件流的响应头，不提交响应。
func SetSSEHeaders(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
}

// WriteJSON 以正确的 JSON 编码写一条 SSE data 行并 flush，
// 避免手工拼接转义不全（反斜杠、控制字符、换行都会破坏 JSON/SSE 格式）。
func WriteJSON(w io.Writer, flusher http.Flusher, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}
