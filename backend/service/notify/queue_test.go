package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type queueRoundTripper func(*http.Request) (*http.Response, error)

func (f queueRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func queueResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}
func TestQueuedDeliveryRetriesSlowChannelIndependentlyAndSavesHistory(t *testing.T) {
	s, _ := newTestNotifyService(t, "http://showdoc.example.test")
	s.deliveryPolicy = deliveryPolicy{attempts: 2, timeout: 100 * time.Millisecond, retryDelay: time.Millisecond}
	var showCalls atomic.Int32
	showStarted, webhookSent := make(chan struct{}), make(chan struct{})
	s.client = &http.Client{Transport: queueRoundTripper(func(r *http.Request) (*http.Response, error) {
		if showCalls.Add(1) == 1 {
			close(showStarted)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return queueResponse(http.StatusOK, `{"error_code":0}`), nil
	})}
	s.webhookClient = &http.Client{Transport: queueRoundTripper(func(r *http.Request) (*http.Response, error) {
		close(webhookSent)
		return queueResponse(http.StatusNoContent, ""), nil
	})}
	cfg := s.Settings()
	cfg.Webhook = &WebhookConfig{Enabled: true, URL: "http://webhook.example.test"}
	if _, err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background()) })
	if err := s.EnqueueEvent(ContainerAlertEvent{NodeID: "node", ContainerName: "app", Action: "die", ExitCode: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-showStarted:
	case <-time.After(time.Second):
		t.Fatal("Showdoc not started")
	}
	select {
	case <-webhookSent:
	case <-time.After(time.Second):
		t.Fatal("Webhook blocked by Showdoc")
	}
	s.Close(context.Background())
	if showCalls.Load() != 2 {
		t.Fatalf("attempts=%d", showCalls.Load())
	}
	history, err := s.History(10)
	if err != nil || len(history) != 2 {
		t.Fatalf("history=%+v %v", history, err)
	}
	for _, r := range history {
		if r.Status != "sent" {
			t.Fatalf("history status=%+v", r)
		}
	}
	select {
	case <-s.deliveryDone:
	default:
		t.Fatal("delivery queue did not exit")
	}
	if err := s.EnqueueEvent(ContainerAlertEvent{}); !errors.Is(err, ErrEventQueueClosed) {
		t.Fatalf("enqueue after close=%v", err)
	}
}
func TestEventQueueRejectsWhenEvaluationBacklogIsFull(t *testing.T) {
	s := &Service{}
	t.Cleanup(func() { s.Close(context.Background()) })
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	ev := ContainerAlertEvent{NodeID: "node", ContainerName: "app", Action: "die", ExitCode: 1}
	if err := s.EnqueueEvent(ev); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(s.eventQueue) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("event evaluation not started")
		}
		runtime.Gosched()
	}
	for i := 0; i < eventQueueCapacity; i++ {
		if err := s.EnqueueEvent(ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.EnqueueEvent(ev); !errors.Is(err, ErrEventQueueFull) {
		t.Fatalf("queue full=%v", err)
	}
}

func TestSlowWebhookDoesNotBlockLaterEventsOrShowdoc(t *testing.T) {
	s, _ := newTestNotifyService(t, "http://showdoc.example.test")
	s.deliveryPolicy = deliveryPolicy{attempts: 1, timeout: time.Minute}
	cfg := s.Settings()
	cfg.Webhook = &WebhookConfig{Enabled: true, URL: "http://webhook.example.test"}
	if _, err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	webhookStarted, webhookStopped := make(chan struct{}), make(chan struct{})
	s.webhookClient = &http.Client{Transport: queueRoundTripper(func(r *http.Request) (*http.Response, error) {
		close(webhookStarted)
		<-r.Context().Done()
		close(webhookStopped)
		return nil, r.Context().Err()
	})}
	const burstSize = 16
	const eventCount = eventQueueCapacity + 2*burstSize
	showdocTitles := make(chan string, eventCount)
	s.client = &http.Client{Transport: queueRoundTripper(func(r *http.Request) (*http.Response, error) {
		var data struct{ Title string }
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			return nil, err
		}
		showdocTitles <- data.Title
		return queueResponse(http.StatusOK, `{"error_code":0}`), nil
	})}
	t.Cleanup(func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s.Close(ctx)
	})
	enqueue := func(i int) {
		t.Helper()
		event := ContainerAlertEvent{NodeID: "node", ContainerName: fmt.Sprintf("app-%d", i), Action: "die", ExitCode: 1}
		if err := s.EnqueueEvent(event); err != nil {
			t.Fatalf("enqueue event %d during stalled Webhook: %v", i, err)
		}
	}
	checkShowdoc := func(i int) {
		t.Helper()
		select {
		case title := <-showdocTitles:
			if !strings.HasSuffix(title, fmt.Sprintf(" / app-%d", i)) {
				t.Fatalf("out-of-order Showdoc delivery %d: %s", i, title)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("Showdoc event %d blocked by Webhook", i)
		}
	}
	enqueue(0)
	select {
	case <-webhookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("Webhook not started")
	}
	checkShowdoc(0)
	for start := 1; start < eventCount; start += burstSize {
		end := min(start+burstSize, eventCount)
		for i := start; i < end; i++ {
			enqueue(i)
		}
		for i := start; i < end; i++ {
			checkShowdoc(i)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	s.Close(ctx)
	select {
	case <-webhookStopped:
	default:
		t.Fatal("Close did not cancel and join the stalled Webhook")
	}
	history, err := s.History(eventCount + 1)
	if err != nil || len(history) != eventCount+1 {
		t.Fatalf("history count=%d, want %d: %v", len(history), eventCount+1, err)
	}
	webhookFailures := 0
	for _, rec := range history {
		if strings.HasPrefix(rec.Title, "[Webhook] ") && rec.Status == "failed" {
			webhookFailures++
		}
	}
	if webhookFailures != 1 {
		t.Fatalf("expected one failed in-flight Webhook after Close, got %d", webhookFailures)
	}
}

func TestConcurrentQueueSubmitAndClose(t *testing.T) {
	svc := New()
	// Empty events are ignored without network access.
	if err := svc.EnqueueEvent(ContainerAlertEvent{}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 100; j++ {
				err := svc.EnqueueEvent(ContainerAlertEvent{})
				if err != nil && !errors.Is(err, ErrEventQueueClosed) && !errors.Is(err, ErrEventQueueFull) {
					t.Errorf("enqueue: %v", err)
				}
			}
		}()
	}
	close(start)
	svc.Close(context.Background())
	wg.Wait()
	if err := svc.EnqueueEvent(ContainerAlertEvent{}); !errors.Is(err, ErrEventQueueClosed) {
		t.Fatalf("enqueue after close=%v", err)
	}
}
