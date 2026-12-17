package jira

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// All workers using a client share one budget. No admission lock is held
// while waiting for the server, a cooldown, or context cancellation.
const maxParallel = 8

type requestGate struct {
	mu                       sync.Mutex
	active, limit, successes int
	blockedUntil             time.Time
	changed                  chan struct{}
	requests, limited        int
}

func (g *requestGate) enter(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.mu.Lock()
		if g.limit == 0 {
			g.limit = maxParallel
		}
		remaining := time.Until(g.blockedUntil)
		if remaining > 0 {
			g.mu.Unlock()
			// Long pauses are handed back to the caller, never retried early.
			if remaining > 30*time.Second {
				return &APIError{Status: 429, Message: fmt.Sprintf("rate limited, retry after %s", remaining.Round(time.Second))}
			}
			if err := sleepContext(ctx, remaining); err != nil {
				return err
			}
			continue
		}
		if g.active < g.limit {
			g.active++
			g.requests++
			g.mu.Unlock()
			return nil
		}
		if g.changed == nil {
			g.changed = make(chan struct{})
		}
		wake := g.changed
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		}
	}
}

func (g *requestGate) leave(status int, cooldown time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active--
	if status == http.StatusTooManyRequests {
		g.limited++
		g.limit = max(1, g.limit/2)
		g.successes = 0
		if until := time.Now().Add(cooldown); until.After(g.blockedUntil) {
			g.blockedUntil = until
		}
	} else if status >= 200 && status < 300 && g.limit < maxParallel && !time.Now().Before(g.blockedUntil) {
		g.successes++
		if g.successes >= 2*g.limit {
			g.limit++
			g.successes = 0
		}
	}
	if g.changed != nil {
		close(g.changed)
		g.changed = nil
	}
}

// RequestCounts returns API attempts and 429 responses for this client.
func (c *Client) RequestCounts() (int, int) {
	c.gate.mu.Lock()
	defer c.gate.mu.Unlock()
	return c.gate.requests, c.gate.limited
}

// SetReadOnly is configured before the command starts. It protects preview
// mode even if a future command forgets to short-circuit a write.
func (c *Client) SetReadOnly(v bool) { c.readOnly = v }

type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("jira API error %d: %s", e.Status, e.Message) }
