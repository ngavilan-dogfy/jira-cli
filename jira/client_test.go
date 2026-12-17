package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseAPIError(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{
			name:   "errorMessages",
			status: 400,
			body:   `{"errorMessages":["Issue does not exist or you do not have permission to see it."],"errors":{}}`,
			want:   "jira API error 400: Issue does not exist or you do not have permission to see it.",
		},
		{
			name:   "field errors",
			status: 400,
			body:   `{"errorMessages":[],"errors":{"priority":"Priority is required."}}`,
			want:   "jira API error 400: priority: Priority is required.",
		},
		{
			name:   "both",
			status: 400,
			body:   `{"errorMessages":["Something broke"],"errors":{"summary":"too long"}}`,
			want:   "jira API error 400: Something broke; summary: too long",
		},
		{
			name:   "non-JSON body",
			status: 502,
			body:   "Bad Gateway",
			want:   "jira API error 502: Bad Gateway",
		},
		{
			name:   "empty body",
			status: 503,
			body:   "",
			want:   "jira API error 503: Service Unavailable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseAPIError(tc.status, []byte(tc.body)).Error()
			if got != tc.want {
				t.Errorf("parseAPIError(%d, %q)\n  got:  %s\n  want: %s", tc.status, tc.body, got, tc.want)
			}
		})
	}
}

func TestParseAPIErrorTruncatesLongBodies(t *testing.T) {
	long := strings.Repeat("x", 1000)
	got := parseAPIError(500, []byte(long)).Error()
	if len(got) > 400 {
		t.Errorf("expected truncated error, got %d chars", len(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("expected truncation marker, got: %s", got[len(got)-20:])
	}
}

func TestSearchPaginates(t *testing.T) {
	var requests []map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		json.NewDecoder(r.Body).Decode(&body)
		requests = append(requests, body)

		page := len(requests)
		// Return a full page, like the real API does when more data exists.
		pageSize := int(body["maxResults"].(float64))
		items := make([]string, pageSize)
		for i := range items {
			items[i] = fmt.Sprintf(`{"key":"PROJ-%d","fields":{"summary":"a","status":{"name":"Done"},"issuetype":{"name":"Task"}}}`, (page-1)*100+i)
		}
		isLast := page >= 3
		next := fmt.Sprintf(`"token-%d"`, page)
		if isLast {
			next = `""`
		}
		fmt.Fprintf(w, `{"issues":[%s],"isLast":%t,"nextPageToken":%s}`, strings.Join(items, ","), isLast, next)
	}))
	defer server.Close()

	c := NewBasicClient(server.URL, "test@example.com", "token")
	result, err := c.Search("project = PROJ", 250)
	if err != nil {
		t.Fatal(err)
	}

	if len(requests) != 3 {
		t.Errorf("expected 3 page requests, got %d", len(requests))
	}
	if len(result.Issues) != 250 {
		t.Errorf("expected 250 accumulated issues, got %d", len(result.Issues))
	}
	if !result.IsLast {
		t.Error("expected IsLast=true after exhausting pages")
	}
	// First page must not send a token; later pages must carry it forward.
	if _, ok := requests[0]["nextPageToken"]; ok {
		t.Error("first request should not include nextPageToken")
	}
	if tok := requests[1]["nextPageToken"]; tok != "token-1" {
		t.Errorf("second request token = %v, want token-1", tok)
	}
	// Page sizes: 100, 100, 50 to honor maxResults=250.
	if size := requests[2]["maxResults"].(float64); size != 50 {
		t.Errorf("third page size = %v, want 50", size)
	}
}

func TestSearchStopsAtMaxResults(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"issues":[{"key":"PROJ-1","fields":{"summary":"a","status":{"name":"Done"},"issuetype":{"name":"Task"}}}],"isLast":false,"nextPageToken":"t"}`)
	}))
	defer server.Close()

	c := NewBasicClient(server.URL, "test@example.com", "token")
	result, err := c.Search("project = PROJ", 1)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("expected 1 request for maxResults=1, got %d", calls)
	}
	if result.IsLast {
		t.Error("expected IsLast=false when more pages exist")
	}
}

func TestDoRetriesOn429(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			fmt.Fprint(w, `{"errorMessages":["rate limited"]}`)
			return
		}
		fmt.Fprint(w, `{"accountId":"abc","displayName":"Test"}`)
	}))
	defer server.Close()

	c := NewBasicClient(server.URL, "test@example.com", "token")
	me, err := c.GetMyself()
	if err != nil {
		t.Fatalf("expected success after retries, got: %v", err)
	}
	if calls != 3 {
		t.Errorf("expected 3 attempts, got %d", calls)
	}
	if me.AccountID != "abc" {
		t.Errorf("unexpected result: %+v", me)
	}
}

func TestRetryDelay(t *testing.T) {
	if d := retryDelay("3", 0); d != 3*time.Second {
		t.Errorf("Retry-After 3 → want 3s, got %v", d)
	}
	if d := retryDelay("9999", 0); d != 9999*time.Second {
		t.Errorf("Retry-After must not be shortened, got %v", d)
	}
	if d := retryDelay("", 0); d != 500*time.Millisecond {
		t.Errorf("attempt 0 → want 500ms, got %v", d)
	}
	if d := retryDelay("", 1); d != time.Second {
		t.Errorf("attempt 1 → want 1s, got %v", d)
	}
	if d := retryDelay("garbage", 2); d != 2*time.Second {
		t.Errorf("attempt 2 → want 2s, got %v", d)
	}
}

// Several processes (agents) share one profile. With an expired token they
// must refresh once: Atlassian refresh tokens rotate, so reusing the old one
// fails and would log everyone out.
func TestTokenRefreshIsSharedAcrossProcesses(t *testing.T) {
	var mu sync.Mutex
	current := "rt-0"
	refreshes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		if r.Form.Get("refresh_token") != current {
			w.WriteHeader(403)
			w.Write([]byte(`{"error":"unauthorized_client","error_description":"refresh_token is invalid"}`))
			return
		}
		refreshes++
		current = fmt.Sprintf("rt-%d", refreshes)
		fmt.Fprintf(w, `{"access_token":"at-%d","refresh_token":%q,"expires_in":3600}`, refreshes, current)
	}))
	defer srv.Close()
	old := refreshURL
	refreshURL = srv.URL
	defer func() { refreshURL = old }()

	// The "disk": what every process reads and writes, behind the lock.
	var disk struct {
		sync.Mutex
		at, rt string
		exp    time.Time
	}
	disk.at, disk.rt, disk.exp = "at-0", "rt-0", time.Now().Add(-time.Hour)
	var fileLock sync.Mutex

	newProc := func() *Client {
		disk.Lock()
		at, rt, exp := disk.at, disk.rt, disk.exp
		disk.Unlock()
		c := NewOAuthClient("cloud", "https://x", at, rt, "id", "secret", exp, func(at, rt string, exp time.Time) {
			disk.Lock()
			disk.at, disk.rt, disk.exp = at, rt, exp
			disk.Unlock()
		})
		c.SetTokenSync(&TokenSync{
			Lock: func() (func(), error) { fileLock.Lock(); return fileLock.Unlock, nil },
			Reload: func() (string, string, time.Time, error) {
				disk.Lock()
				defer disk.Unlock()
				return disk.at, disk.rt, disk.exp, nil
			},
		})
		return c
	}

	procs := []*Client{newProc(), newProc(), newProc(), newProc()}
	var wg sync.WaitGroup
	errs := make([]error, len(procs))
	for i, c := range procs {
		wg.Add(1)
		go func(i int, c *Client) {
			defer wg.Done()
			errs[i] = c.ensureValidToken()
		}(i, c)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("process %d: %v", i, err)
		}
		if got := procs[i].currentAccessToken(); got != "at-1" {
			t.Errorf("process %d uses %q, want the shared at-1", i, got)
		}
	}
	if refreshes != 1 {
		t.Fatalf("expected exactly one refresh, got %d", refreshes)
	}
}

func TestParseAPIErrorUTF8Truncation(t *testing.T) {
	body := strings.Repeat("áéíóúñ🚀", 100)
	got := parseAPIError(500, []byte(body)).Error()
	if !utf8.ValidString(got) {
		t.Fatalf("truncated error is not valid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix, got %q", got)
	}
}

func TestSearchRetries5xxOnPOST(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(503)
			fmt.Fprint(w, "temporary outage")
			return
		}
		fmt.Fprint(w, `{"issues":[{"key":"PROJ-1","fields":{"summary":"ok","status":{"name":"Done"},"issuetype":{"name":"Task"}}}],"isLast":true}`)
	}))
	defer srv.Close()

	c := NewBasicClient(srv.URL, "u@x", "tok")
	res, err := c.Search("project = PROJ", 10)
	if err != nil {
		t.Fatalf("Search should retry 503 on POST: %v", err)
	}
	if calls != 2 || len(res.Issues) != 1 {
		t.Fatalf("calls=%d issues=%d, want 2 and 1", calls, len(res.Issues))
	}
}

func TestOAuth401ForcesRefreshAndRetries(t *testing.T) {
	refreshes := 0
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshes++
		fmt.Fprint(w, `{"access_token":"fresh-at","refresh_token":"fresh-rt","expires_in":3600}`)
	}))
	defer authSrv.Close()
	old := refreshURL
	refreshURL = authSrv.URL
	defer func() { refreshURL = old }()

	apiCalls := 0
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		if r.Header.Get("Authorization") != "Bearer fresh-at" {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"accountId":"u1","displayName":"Ana"}`)
	}))
	defer apiSrv.Close()

	c := NewOAuthClient("cloud", "https://x", "stale-at", "rt-1", "cid", "sec", time.Now().Add(time.Hour), nil)
	c.apiURL = apiSrv.URL
	me, err := c.GetMyself()
	if err != nil {
		t.Fatalf("expected 401 retry to succeed: %v", err)
	}
	if refreshes != 1 || apiCalls != 2 || me.AccountID != "u1" {
		t.Fatalf("refreshes=%d apiCalls=%d me=%+v", refreshes, apiCalls, me)
	}
}

func TestTokenSyncLockFailureFailsClosed(t *testing.T) {
	c := NewOAuthClient("cloud", "https://x", "old", "rt", "cid", "sec", time.Now().Add(-time.Hour), nil)
	c.SetTokenSync(&TokenSync{
		Lock: func() (func(), error) { return nil, errors.New("lock timeout") },
	})
	if err := c.ensureValidToken(); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatalf("expected lock error, got %v", err)
	}
}

func TestGetProjectsPaginates(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/rest/api/3/project/search" {
			w.WriteHeader(404)
			return
		}
		if r.URL.Query().Get("startAt") == "0" {
			fmt.Fprint(w, `{"values":[{"id":"1","key":"A","name":"Alpha"}],"isLast":false,"total":2}`)
			return
		}
		fmt.Fprint(w, `{"values":[{"id":"2","key":"B","name":"Beta"}],"isLast":true,"total":2}`)
	}))
	defer srv.Close()

	c := NewBasicClient(srv.URL, "u@x", "tok")
	projects, err := c.GetProjects()
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(projects) != 2 || projects[1].Key != "B" {
		t.Fatalf("calls=%d projects=%+v", calls, projects)
	}
}

func TestGetChangelogFetchesLatestEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("startAt") == "0" {
			fmt.Fprint(w, `{"total":5,"values":[{"id":"1"},{"id":"2"}]}`)
			return
		}
		if r.URL.Query().Get("startAt") == "3" {
			fmt.Fprint(w, `{"total":5,"values":[{"id":"4"},{"id":"5"}]}`)
			return
		}
		w.WriteHeader(400)
	}))
	defer srv.Close()

	c := NewBasicClient(srv.URL, "u@x", "tok")
	got, err := c.GetChangelog("PROJ-1", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "4" || got[1].ID != "5" {
		t.Fatalf("expected latest events [4,5], got %+v", got)
	}
}

func TestAddAndDownloadAttachment(t *testing.T) {
	var uploaded []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/rest/api/3/issue/PROJ-1/attachments":
			mr, err := r.MultipartReader()
			if err != nil {
				w.WriteHeader(400)
				return
			}
			part, err := mr.NextPart()
			if err != nil {
				w.WriteHeader(400)
				return
			}
			uploaded, _ = io.ReadAll(part)
			fmt.Fprint(w, `[{"id":"att-1","filename":"hello.txt","size":11}]`)
		case r.Method == "GET" && r.URL.Path == "/rest/api/3/attachment/content/att-1":
			w.Write(uploaded)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(src, []byte("hello world"), 0600); err != nil {
		t.Fatal(err)
	}

	c := NewBasicClient(srv.URL, "u@x", "tok")
	atts, err := c.AddAttachment("PROJ-1", []string{src})
	if err != nil || len(atts) != 1 || atts[0].ID != "att-1" {
		t.Fatalf("AddAttachment = %+v, %v", atts, err)
	}

	dst := filepath.Join(dir, "out.txt")
	if err := c.DownloadAttachment("att-1", dst); err != nil {
		t.Fatal(err)
	}
	if err := c.DownloadAttachment("att-1", dst); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second download must not replace the first: %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "hello world" {
		t.Fatalf("downloaded = %q, %v", string(data), err)
	}
}

func TestPollStatusTimeoutAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"key":"PROJ-1","fields":{"status":{"name":"In Progress"}}}`)
	}))
	defer srv.Close()

	c := NewBasicClient(srv.URL, "u@x", "tok")
	_, err := c.PollStatus("PROJ-1", []string{"Done"}, 10*time.Millisecond, 5*time.Millisecond)
	if !errors.Is(err, ErrPollTimeout) {
		t.Fatalf("expected ErrPollTimeout, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.SetContext(ctx)
	_, err = c.PollStatus("PROJ-1", []string{"Done"}, time.Minute, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestOAuthCallbackPageEscapesHTML(t *testing.T) {
	out := page("Err", `<script>alert("xss")</script>`)
	if strings.Contains(out, "<script>") {
		t.Fatalf("expected HTML to be escaped, got: %s", out)
	}
}

func TestCommentUnmarshalFlexibleParentID(t *testing.T) {
	var c1, c2 Comment
	if err := json.Unmarshal([]byte(`{"id":"2","parentId":"1"}`), &c1); err != nil || c1.ParentID != "1" {
		t.Fatalf("string parentId: %+v, %v", c1, err)
	}
	if err := json.Unmarshal([]byte(`{"id":"2","parentId":10001}`), &c2); err != nil || c2.ParentID != "10001" {
		t.Fatalf("numeric parentId: %+v, %v", c2, err)
	}
}

func TestReplyToCommentNativeAndFallbacks(t *testing.T) {
	t.Run("native thread succeeds", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/rest/api/3/issue/PROJ-1/comment" {
				fmt.Fprint(w, `{"id":"200","parentId":"100"}`)
				return
			}
			w.WriteHeader(404)
		}))
		defer srv.Close()

		c := NewBasicClient(srv.URL, "u@x", "tok")
		got, threaded, err := c.ReplyToComment("PROJ-1", "100", "Looks good")
		if err != nil || !threaded || got.ID != "200" {
			t.Fatalf("got=%+v threaded=%v err=%v", got, threaded, err)
		}
	})

	t.Run("400 on parentId falls back to quoted reply with mention", func(t *testing.T) {
		var postedBody string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "POST" && r.URL.Path == "/rest/api/3/issue/PROJ-1/comment":
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), `"parentId"`) {
					w.WriteHeader(400)
					fmt.Fprint(w, `{"errorMessages":["Unexpected field parentId"]}`)
					return
				}
				postedBody = string(raw)
				fmt.Fprint(w, `{"id":"201"}`)
			case r.Method == "GET" && r.URL.Path == "/rest/api/3/issue/PROJ-1/comment/100":
				fmt.Fprint(w, `{"id":"100","author":{"accountId":"ana-1","displayName":"Ana"},"body":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Can you check staging?"}]}]}}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer srv.Close()

		c := NewBasicClient(srv.URL, "u@x", "tok")
		got, threaded, err := c.ReplyToComment("PROJ-1", "100", "Checked, all green.")
		if err != nil || threaded || got.ID != "201" {
			t.Fatalf("got=%+v threaded=%v err=%v", got, threaded, err)
		}
		if !strings.Contains(postedBody, `"type":"mention"`) || !strings.Contains(postedBody, "focusedCommentId=100") {
			t.Fatalf("expected quoted fallback with mention + link, got: %s", postedBody)
		}
	})

	t.Run("silently stripped parentId enriches comment in place", func(t *testing.T) {
		edited := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "POST" && r.URL.Path == "/rest/api/3/issue/PROJ-1/comment":
				fmt.Fprint(w, `{"id":"202"}`) // no parentId returned
			case r.Method == "GET" && r.URL.Path == "/rest/api/3/issue/PROJ-1/comment/100":
				fmt.Fprint(w, `{"id":"100","author":{"accountId":"ana-1","displayName":"Ana"},"body":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Original question"}]}]}}`)
			case r.Method == "PUT" && r.URL.Path == "/rest/api/3/issue/PROJ-1/comment/202":
				edited = true
				w.WriteHeader(200)
			default:
				w.WriteHeader(404)
			}
		}))
		defer srv.Close()

		c := NewBasicClient(srv.URL, "u@x", "tok")
		got, threaded, err := c.ReplyToComment("PROJ-1", "100", "Done")
		if err != nil || threaded || got.ID != "202" || !edited {
			t.Fatalf("got=%+v threaded=%v edited=%v err=%v", got, threaded, edited, err)
		}
	})
}

func TestCommentPagesAreCompleteOrFail(t *testing.T) {
	for _, tc := range []struct {
		name   string
		second string
		valid  bool
	}{
		{"complete", `{"total":3,"comments":[{"id":"3"}]}`, true},
		{"page missing", `{"total":3,"comments":[]}`, false},
		{"duplicate", `{"total":3,"comments":[{"id":"2"}]}`, false},
		{"thread changed", `{"total":4,"comments":[{"id":"3"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("orderBy") != "created" {
					t.Error("not sorted by creation time")
				}
				switch r.URL.Query().Get("startAt") {
				case "0":
					fmt.Fprint(w, `{"total":3,"comments":[{"id":"1"},{"id":"2"}]}`)
				case "2":
					fmt.Fprint(w, tc.second)
				default:
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			c := NewBasicClient(srv.URL, "u@x", "tok")
			page, err := c.GetComments("PROJ-1", 2)
			if err != nil || page.Total != 3 || len(page.Comments) != 2 {
				t.Fatalf("limit: %+v %v", page, err)
			}
			all, err := c.GetAllComments("PROJ-1")
			if !tc.valid {
				if err == nil || all != nil {
					t.Fatalf("expected no usable partial result: %+v %v", all, err)
				}
				return
			}
			if err != nil || len(all.Comments) != 3 || all.Comments[2].ID != "3" {
				t.Fatalf("all comments: %+v %v", all, err)
			}
		})
	}
}

func TestReplyKeepsIDWhenQuoteFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "POST":
			fmt.Fprint(w, `{"id":"202"}`)
		case "GET":
			fmt.Fprint(w, `{"id":"100","author":{"displayName":"Ana"}}`)
		case "PUT":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	c := NewBasicClient(srv.URL, "u@x", "tok")
	created, threaded, err := c.ReplyToComment("PROJ-1", "100", "Reviewed")
	if created == nil || created.ID != "202" || threaded || err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected a partial reply, got %+v %v %v", created, threaded, err)
	}
}

func TestPollDeadlineDuringRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
			fmt.Fprint(w, `{"fields":{"status":{"name":"Done"}}}`)
		}
	}))
	defer srv.Close()
	c := NewBasicClient(srv.URL, "u@x", "tok")
	status, err := c.PollStatus("PROJ-1", []string{"Done"}, 50*time.Millisecond, time.Second)
	if status != "" || !errors.Is(err, ErrPollTimeout) {
		t.Fatalf("accepted late response: %q %v", status, err)
	}
}
