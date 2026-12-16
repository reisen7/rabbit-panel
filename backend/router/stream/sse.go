package stream

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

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
