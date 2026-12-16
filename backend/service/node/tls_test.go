package node

import (
	"testing"
)

func TestParseNodeAddress(t *testing.T) {
	cases := []struct {
		in         string
		wantScheme string
		wantHost   string
	}{
		{"192.168.1.20:10001", "http", "192.168.1.20:10001"},
		{"https://192.168.1.20:10001", "https", "192.168.1.20:10001"},
		{"https://worker-1:10001/", "https", "worker-1:10001"},
		{"HTTP://worker-1:10001", "http", "worker-1:10001"},
		{"worker-1:10001", "http", "worker-1:10001"},
		{"  ", "http", ""},
	}
	for _, c := range cases {
		scheme, host := ParseNodeAddress(c.in)
		if scheme != c.wantScheme || host != c.wantHost {
			t.Errorf("ParseNodeAddress(%q) = (%q, %q), want (%q, %q)", c.in, scheme, host, c.wantScheme, c.wantHost)
		}
	}
}

func TestWithNodeScheme(t *testing.T) {
	cases := []struct{ in, scheme, want string }{
		{"1.2.3.4:10001", "https", "https://1.2.3.4:10001"},
		{"1.2.3.4:10001", "", "1.2.3.4:10001"},
		{"https://1.2.3.4:10001", "https", "https://1.2.3.4:10001"},
		{"", "https", ""},
	}
	for _, c := range cases {
		if got := WithNodeScheme(c.in, c.scheme); got != c.want {
			t.Errorf("WithNodeScheme(%q, %q) = %q, want %q", c.in, c.scheme, got, c.want)
		}
	}
}

func TestHostPortOnly(t *testing.T) {
	cases := []struct{ in, port, want string }{
		{"https://192.168.1.20:10001", "10001", "192.168.1.20:10001"},
		{"192.168.1.20", "10001", "192.168.1.20:10001"},
		{"", "10001", ""},
	}
	for _, c := range cases {
		if got := hostPortOnly(c.in, c.port); got != c.want {
			t.Errorf("hostPortOnly(%q, %q) = %q, want %q", c.in, c.port, got, c.want)
		}
	}
}

func TestNodeTransportSingleton(t *testing.T) {
	t1 := NodeTransport()
	t2 := NodeTransport()
	if t1 == nil || t2 == nil {
		t.Fatal("NodeTransport returned nil")
	}
	if t1 != t2 {
		t.Fatal("NodeTransport should return a cached singleton *http.Transport")
	}
	if t1.ForceAttemptHTTP2 {
		t.Fatal("NodeTransport must disable ForceAttemptHTTP2 for WebSocket compatibility")
	}
	if t1.MaxIdleConns <= 0 || t1.MaxIdleConnsPerHost <= 0 {
		t.Fatalf("unexpected idle pool config: MaxIdleConns=%d MaxIdleConnsPerHost=%d", t1.MaxIdleConns, t1.MaxIdleConnsPerHost)
	}
}
