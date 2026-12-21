package notify

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"
)

const (
	eventQueueCapacity    = 64
	deliveryQueueCapacity = 64
)

var (
	ErrEventQueueFull   = errors.New("notification event queue is full")
	ErrEventQueueClosed = errors.New("notification event queue is closed")
)

type deliveryPolicy struct {
	attempts   int
	timeout    time.Duration
	retryDelay time.Duration
}

func (p deliveryPolicy) withDefaults() deliveryPolicy {
	if p.attempts <= 0 {
		p.attempts = 3
	}
	if p.timeout <= 0 {
		p.timeout = 15 * time.Second
	}
	if p.retryDelay <= 0 {
		p.retryDelay = 500 * time.Millisecond
	}
	return p
}

type transientDeliveryError struct{ error }

func deliveryHTTPError(status int, err error) error {
	if status == 408 || status == 429 || status >= 500 {
		return transientDeliveryError{err}
	}
	return err
}

// EnqueueEvent accepts an event without waiting for any notification channel.
// One consumer evaluates events in order; an independent worker per channel
// handles delivery. The originating HTTP request never owns delivery.
func (s *Service) EnqueueEvent(ev ContainerAlertEvent) error {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if s.eventQueueClosed {
		return ErrEventQueueClosed
	}
	if s.eventQueue == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s.deliveryCancel = cancel
		s.eventQueue = make(chan ContainerAlertEvent, eventQueueCapacity)
		s.deliveryDone = make(chan struct{})
		go s.runEventQueue(ctx, s.eventQueue, s.deliveryDone, s.deliveryPolicy)
	}
	select {
	case s.eventQueue <- normalizeAlertEvent(ev, s.now()):
		return nil
	default:
		return ErrEventQueueFull
	}
}

func (s *Service) runEventQueue(ctx context.Context, queue <-chan ContainerAlertEvent, done chan<- struct{}, policy deliveryPolicy) {
	defer close(done)
	showdoc := make(chan alertDelivery, deliveryQueueCapacity)
	webhook := make(chan alertDelivery, deliveryQueueCapacity)
	var workers sync.WaitGroup
	workers.Go(func() { s.runChannelQueue(ctx, showdocChannel, showdoc, policy) })
	workers.Go(func() { s.runChannelQueue(ctx, webhookChannel, webhook, policy) })
	for ev := range queue {
		if ctx.Err() != nil {
			log.Printf("[Notify] 关闭期限到达，放弃 %d 个待评估事件", len(queue)+1)
			break
		}
		s.dispatchEvent(ev, func(channel string, job alertDelivery) {
			if channel == showdocChannel {
				enqueueDelivery(showdoc, channel, job)
			} else {
				enqueueDelivery(webhook, channel, job)
			}
		})
	}
	// Only the event consumer sends to and closes the delivery queues.
	close(showdoc)
	close(webhook)
	workers.Wait()
}

func enqueueDelivery(queue chan<- alertDelivery, channel string, job alertDelivery) {
	select {
	case queue <- job:
	default:
		// Degrade to a log on overflow: writing history here would make event
		// evaluation and the other channel wait for repository IO.
		log.Printf("[Notify] %s 投递队列已满，丢弃告警，仅记日志 (%s/%s %s)",
			channel, job.event.NodeID, job.event.ContainerName, job.alert.eventType)
	}
}

func (s *Service) runChannelQueue(ctx context.Context, channel string, queue <-chan alertDelivery, policy deliveryPolicy) {
	for job := range queue {
		if ctx.Err() != nil {
			log.Printf("[Notify] 关闭期限到达，放弃 %d 个待投递 %s 告警", len(queue)+1, channel)
			return
		}
		_ = s.deliverAlertWithPolicy(ctx, channel, job.event, job.alert, job.send, policy)
	}
}

// Close drains accepted events until the shutdown deadline, then cancels any
// in-flight delivery. New submissions are rejected even during the drain.
func (s *Service) Close(ctx context.Context) {
	if s == nil {
		return
	}
	s.queueMu.Lock()
	if !s.eventQueueClosed {
		s.eventQueueClosed = true
		if s.eventQueue != nil {
			close(s.eventQueue)
		}
	}
	done, cancel := s.deliveryDone, s.deliveryCancel
	s.queueMu.Unlock()
	if done == nil {
		return
	}
	defer cancel()
	select {
	case <-done:
	case <-ctx.Done():
		cancel()
		<-done
	}
}
