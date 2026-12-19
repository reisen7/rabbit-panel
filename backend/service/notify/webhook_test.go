package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLegacyConfigLoadsWithWebhookDisabledAndMasksSavedHeaders(t *testing.T) {
	s, _ := newTestNotifyService(t, "")
	if err := os.WriteFile(s.path, []byte(`{"enabled":true,"token":"LegacyToken123","all_containers":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.load(); err != nil {
		t.Fatal(err)
	}
	cfg := s.Settings()
	if !cfg.Enabled || !cfg.HasToken || cfg.Webhook.Enabled || cfg.Webhook.Method != "POST" {
		t.Fatalf("legacy settings: %+v, webhook %+v", cfg, cfg.Webhook)
	}
	const secret = "Bearer test-secret"
	cfg.Webhook = &WebhookConfig{Enabled: true, URL: "https://example.test/hooks", Headers: map[string]string{"authorization": secret}}
	saved, err := s.Save(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Webhook.Headers["Authorization"] != webhookHeaderMask {
		t.Fatal("header not masked")
	}
	for _, headers := range []map[string]string{nil, {"Authorization": ""}, saved.Webhook.Headers} {
		saved.Webhook.Headers = headers
		saved, err = s.Save(saved)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.load(); err != nil {
			t.Fatal(err)
		}
		if s.config.webhook().Headers["Authorization"] != secret {
			t.Fatal("saved secret was lost")
		}
		public, err := json.Marshal(s.Settings())
		if err != nil || strings.Contains(string(public), secret) {
			t.Fatalf("secret in public settings, marshal error %v", err)
		}
	}
}

func TestWebhookTemplateEscapesValuesWithoutChangingJSONStructure(t *testing.T) {
	content := "quote \" and newline\n{{title}}"
	body, err := webhookPayload(`{"message":["prefix {{content}}","{{title}}"],"counter":9007199254740993}`, map[string]string{"content": content, "title": "Title"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Message []string
		Counter json.Number
	}
	if err := json.Unmarshal(body, &got); err != nil || len(got.Message) != 2 || got.Message[0] != "prefix "+content || got.Message[1] != "Title" || got.Counter != "9007199254740993" {
		t.Fatalf("payload=%s err=%v", body, err)
	}
	if _, err := webhookPayload(`{"x":{{content}}}`, nil); err == nil {
		t.Fatal("accepted non-string placeholder")
	}
}

func TestWebhookIPPolicyRejectsSpecialAddressesEvenWithPrivateAccess(t *testing.T) {
	for _, addr := range []string{"0.0.0.0", "::", "127.0.0.2", "::1", "::ffff:127.0.0.1", "169.254.169.254", "fe80::1", "fd00:ec2::254", "224.0.0.1", "ff02::1"} {
		if isWebhookIPAllowed(netip.MustParseAddr(addr), true) {
			t.Errorf("allowed %s", addr)
		}
	}
	for _, addr := range []string{"10.0.0.1", "172.16.0.1", "192.168.1.1", "fd00::1"} {
		ip := netip.MustParseAddr(addr)
		if isWebhookIPAllowed(ip, false) || !isWebhookIPAllowed(ip, true) {
			t.Errorf("private policy incorrect: %s", ip)
		}
	}
	if !isWebhookIPAllowed(netip.MustParseAddr("8.8.8.8"), false) {
		t.Fatal("public IP blocked")
	}
	dial := newWebhookClient(true).Transport.(*http.Transport).DialContext
	conn, err := dial(context.Background(), "tcp", "localhost:1")
	if conn != nil {
		conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "目标地址受限") {
		t.Fatalf("dial did not reject resolved loopback: %v", err)
	}
	for _, raw := range []string{"file:///somewhere", "http://127.0.0.1", "http://169.254.169.254", "http://[fe80::1]"} {
		if _, err := parseWebhookURL(raw, true); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

// Route a test hostname to the local server without relaxing production address policy.
func useWebhookServer(s *Service, server *httptest.Server) {
	s.webhookClient = &http.Client{Timeout: time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != "webhook.example.test:80" {
				return nil, errors.New("unexpected destination")
			}
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}}
}

func TestWebhookAndShowdocFanOutWithIndependentHistory(t *testing.T) {
	showdoc := (&fakeShowdoc{}).server(t)
	svc, _ := newTestNotifyService(t, showdoc.URL)
	reqs := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		reqs <- r.Method + " " + body["event"] + " " + r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/fail":
			w.WriteHeader(http.StatusBadGateway)
		case "/redirect":
			http.Redirect(w, r, "http://169.254.169.254/", http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	useWebhookServer(svc, server)
	cfg := svc.Settings()
	cfg.Webhook = &WebhookConfig{Enabled: true, URL: "http://webhook.example.test/fail", Method: "PUT", Headers: map[string]string{"Authorization": "test secret"}}
	if _, err := svc.Save(cfg); err != nil {
		t.Fatal(err)
	}
	svc.HandleEvent(context.Background(), ContainerAlertEvent{NodeName: "node", ContainerName: "web", Action: "health_status: unhealthy"})
	if len(reqs) != 1 || <-reqs != "PUT unhealthy test secret" {
		t.Fatal("webhook alert missing")
	}
	history, err := svc.History(10)
	if err != nil || len(history) != 2 {
		t.Fatalf("history=%+v %v", history, err)
	}
	statuses := map[string]string{}
	for _, r := range history {
		if strings.HasPrefix(r.Title, "[Webhook] ") {
			statuses["webhook"] = r.Status
		} else {
			statuses["showdoc"] = r.Status
		}
	}
	if statuses["webhook"] != "failed" || statuses["showdoc"] != "sent" {
		t.Fatalf("statuses %v", statuses)
	}
	cfg.Webhook.URL = "http://webhook.example.test/test"
	cfg.Webhook.Headers = map[string]string{"Authorization": ""}
	if err := svc.TestChannels(context.Background(), TestRequest{Channel: "webhook", Webhook: cfg.Webhook}); err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 1 || <-reqs != "PUT test test secret" {
		t.Fatal("webhook test missing")
	}
	cfg.Webhook.URL = "http://webhook.example.test/redirect"
	if err := svc.TestChannels(context.Background(), TestRequest{Channel: "all", Webhook: cfg.Webhook}); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("redirect was not rejected: %v", err)
	}
	if len(reqs) != 1 || <-reqs != "PUT test test secret" {
		t.Fatal("redirect test missing")
	}
}
