package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/proxy/cache"
)

// limiter holds how many requests each service is answering, for services that
// take only so many at once. A request beyond that waits in line, first come
// first served, and its body stays unread meanwhile.
type limiter struct {
	mu       sync.Mutex
	services map[uuid.UUID]*line
}

type line struct {
	running int
	// max is the limit the latest request came with, so a changed limit holds
	// for those already in line.
	max     int
	waiting []chan struct{}
}

// enter waits for a place at a service and returns what gives it back, or
// false when the line is full, the wait is over or the caller has gone.
func (l *limiter) enter(ctx context.Context, service uuid.UUID, limit cache.Limit) (leave func(), ok bool) {
	l.mu.Lock()
	if l.services == nil {
		l.services = map[uuid.UUID]*line{}
	}
	q := l.services[service]
	if q == nil {
		q = &line{}
		l.services[service] = q
	}
	q.max = limit.AtOnce
	q.admit()
	leave = func() { l.leave(service) }
	if q.running < q.max && len(q.waiting) == 0 {
		q.running++
		l.mu.Unlock()
		return leave, true
	}
	if len(q.waiting) >= limit.Waiting {
		l.mu.Unlock()
		return nil, false
	}
	turn := make(chan struct{})
	q.waiting = append(q.waiting, turn)
	l.mu.Unlock()

	timer := time.NewTimer(time.Duration(limit.WaitSecs) * time.Second)
	defer timer.Stop()
	select {
	case <-turn:
		return leave, true
	case <-timer.C:
	case <-ctx.Done():
	}
	l.mu.Lock()
	for i, c := range q.waiting {
		if c == turn {
			q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
			l.mu.Unlock()
			return nil, false
		}
	}
	l.mu.Unlock()
	// Its turn came at the same moment: the place is held, so it is used.
	return leave, true
}

// admit gives free places to those first in line. The lock is held.
func (q *line) admit() {
	for q.running < q.max && len(q.waiting) > 0 {
		q.running++
		close(q.waiting[0])
		q.waiting = q.waiting[1:]
	}
}

func (l *limiter) leave(service uuid.UUID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	q := l.services[service]
	q.running--
	q.admit()
	if q.running == 0 && len(q.waiting) == 0 {
		delete(l.services, service)
	}
}

// retryAfterSecs is when a caller turned away is told to try again.
const retryAfterSecs = 5

// busy answers a request its service has no place for.
func (h *Handler) busy(w http.ResponseWriter, r *http.Request, hostname string, entry cache.TargetEntry) {
	w.Header().Set("Retry-After", fmt.Sprint(retryAfterSecs))
	w.Header().Set("Cache-Control", "no-store")
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		b, _ := json.Marshal(map[string]any{"error": "busy", "retry_after": retryAfterSecs})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write(b)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprintf(w, unavailablePage, h.brandName(r.Context(), hostname, entry.OrgID), html.EscapeString(hostname),
		http.StatusServiceUnavailable, "Busy", "It is answering as many requests as it takes at once. Try again in a few seconds.")
}
