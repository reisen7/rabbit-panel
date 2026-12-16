package stream

import (
	"net/http"
	"strings"

	ws "github.com/gorilla/websocket"
)

var upgrader = ws.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     CheckOrigin,
}

func CheckOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	host := r.Host
	// Allow same-origin and Vite dev proxy (localhost:3000 -> backend)
	if origin == "" {
		return true
	}
	// Production: exact host match
	if origin == "http://"+host || origin == "https://"+host {
		return true
	}
	// Dev proxy: Vite on :3000 proxies to backend
	if origin == "http://localhost:3000" && strings.HasPrefix(host, "localhost:") {
		return true
	}
	return false
}

func Upgrade(w http.ResponseWriter, r *http.Request) (*ws.Conn, error) {
	return upgrader.Upgrade(w, r, nil)
}
