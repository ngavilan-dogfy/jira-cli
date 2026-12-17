package jira

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGateBackoffSharedAndRecovery(t *testing.T) {
	var g requestGate
	ctx := context.Background()
	if err := g.enter(ctx); err != nil {
		t.Fatal(err)
	}
	g.leave(429, time.Second)
	if g.limit != maxParallel/2 || g.limited != 1 {
		t.Fatalf("limit=%d 429s=%d", g.limit, g.limited)
	}
	short, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if err := g.enter(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("worker ignored cooldown: %v", err)
	}
	g.blockedUntil = time.Time{}
	for i := 0; i < maxParallel; i++ {
		if err := g.enter(ctx); err != nil {
			t.Fatal(err)
		}
		g.leave(200, 0)
	}
	if g.limit != maxParallel/2+1 {
		t.Fatalf("limit did not recover: %d", g.limit)
	}
	for i := 0; i < g.limit; i++ {
		if err := g.enter(ctx); err != nil {
			t.Fatal(err)
		}
	}
	timeout, stop := context.WithTimeout(ctx, 10*time.Millisecond)
	defer stop()
	if err := g.enter(timeout); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("admitted excess worker: %v", err)
	}
	for g.active > 0 {
		g.leave(200, 0)
	}
}

func TestLongRetryAfterDoesNotReplayWrites(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "180")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	c := NewBasicClient(srv.URL, "a@b", "fake")
	var api *APIError
	if err := c.AssignIssue("PROJ-7", "a"); !errors.As(err, &api) || api.Status != 429 {
		t.Fatalf("expected 429: %v", err)
	}
	if n, r := c.RequestCounts(); n != 1 || r != 1 {
		t.Fatalf("attempts=%d 429s=%d", n, r)
	}
}

func TestReadOnlyGuardRejectsMutations(t *testing.T) {
	c := NewBasicClient("http://127.0.0.1:1", "a@b", "fake")
	c.SetReadOnly(true)
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		if _, err := c.do(method, "/rest/api/3/issue/PROJ-1", nil); err == nil {
			t.Errorf("%s allowed", method)
		}
	}
	if _, err := c.AddAttachment("PROJ-1", nil); err == nil {
		t.Error("allowed upload")
	}
	if n, _ := c.RequestCounts(); n != 0 {
		t.Errorf("sent %d requests", n)
	}
}

func TestRawCustomFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issue := `{"key":"PROJ-1","fields":{"customfield_10":9223372036854775807,"customfield_11":"unrequested"}}`
		if r.Method == "POST" {
			issue = `{"issues":[` + issue + `],"isLast":true}`
		}
		_, _ = w.Write([]byte(issue))
	}))
	defer srv.Close()
	c := NewBasicClient(srv.URL, "a@b", "fake")
	item, err := c.GetIssueFields("PROJ-1", "customfield_10")
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.SearchFields("project=PROJ", 1, "customfield_10")
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range []*Issue{item, &list.Issues[0]} {
		if len(i.Custom) != 1 || string(i.Custom["customfield_10"]) != "9223372036854775807" {
			t.Fatalf("raw custom fields: %v", i.Custom)
		}
	}
}
