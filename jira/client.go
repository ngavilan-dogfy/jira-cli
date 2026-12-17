package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Client struct {
	gate       requestGate
	readOnly   bool
	apiURL     string
	browseURL  string
	httpClient *http.Client
	auth       authConfig
	ctx        context.Context

	// tokenMu serializes OAuth token refreshes. The TUI fires requests from
	// several goroutines at once; without it, an expired token triggers
	// concurrent refreshes and Atlassian's rotating refresh tokens reject
	// every call but the first.
	tokenMu sync.Mutex
	// tokenSync extends that to other processes (parallel agents).
	tokenSync *TokenSync
}

// TokenSync coordinates OAuth refreshes across processes sharing one
// profile. Lock serializes refreshers; Reload returns the tokens currently
// stored, which another process may have refreshed a moment ago — reusing
// them avoids spending a refresh token someone else already rotated.
type TokenSync struct {
	Lock   func() (unlock func(), err error)
	Reload func() (accessToken, refreshToken string, expiry time.Time, err error)
}

// SetTokenSync enables cross-process refresh coordination.
func (c *Client) SetTokenSync(s *TokenSync) { c.tokenSync = s }

// SetTransport sends every request through rt: the demo site answers in
// memory this way, without a network.
func (c *Client) SetTransport(rt http.RoundTripper) { c.httpClient.Transport = rt }

// SetContext attaches a base context to the client so in-flight HTTP requests,
// retry backoffs, and polling can be cancelled (e.g. on Ctrl+C).
func (c *Client) SetContext(ctx context.Context) { c.ctx = ctx }

func (c *Client) ctxOrBg() context.Context {
	if c.ctx != nil {
		return c.ctx
	}
	return context.Background()
}

type authConfig struct {
	method       string // "basic" or "oauth"
	email        string
	token        string
	accessToken  string
	refreshToken string
	clientID     string
	clientSecret string
	tokenExpiry  time.Time
	onRefresh    func(accessToken, refreshToken string, expiry time.Time)
}

func NewBasicClient(baseURL, email, token string) *Client {
	return &Client{
		apiURL:     baseURL,
		browseURL:  baseURL,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		auth: authConfig{
			method: "basic",
			email:  email,
			token:  token,
		},
	}
}

func NewOAuthClient(cloudID, browseURL, accessToken, refreshToken, clientID, clientSecret string, expiry time.Time, onRefresh func(string, string, time.Time)) *Client {
	return &Client{
		apiURL:     fmt.Sprintf("https://api.atlassian.com/ex/jira/%s", cloudID),
		browseURL:  browseURL,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		auth: authConfig{
			method:       "oauth",
			accessToken:  accessToken,
			refreshToken: refreshToken,
			clientID:     clientID,
			clientSecret: clientSecret,
			tokenExpiry:  expiry,
			onRefresh:    onRefresh,
		},
	}
}

func (c *Client) do(method, path string, body interface{}) ([]byte, error) {
	return c.doRequest(method, path, body, false)
}

func (c *Client) doRequest(method, path string, body interface{}, idempotent bool) ([]byte, error) {
	return c.doRequestContext(c.ctxOrBg(), method, path, body, idempotent)
}

func (c *Client) doRequestContext(ctx context.Context, method, path string, body interface{}, idempotent bool) ([]byte, error) {
	if c.readOnly && method != "GET" && !(method == "POST" && path == "/rest/api/3/search/jql") {
		return nil, fmt.Errorf("dry-run blocked Jira write (%s)", method)
	}
	if c.auth.method == "oauth" {
		if err := c.ensureValidToken(); err != nil {
			return nil, err
		}
	}

	var bodyData []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyData = data
	}

	const maxAttempts = 3
	var lastErr error
	retried401 := false

	for attempt := 0; attempt < maxAttempts; attempt++ {
		var bodyReader io.Reader
		if bodyData != nil {
			bodyReader = bytes.NewReader(bodyData)
		}

		req, err := http.NewRequestWithContext(ctx, method, c.apiURL+path, bodyReader)
		if err != nil {
			return nil, err
		}

		var usedToken string
		if c.auth.method == "oauth" {
			usedToken = c.currentAccessToken()
			req.Header.Set("Authorization", "Bearer "+usedToken)
		} else {
			req.SetBasicAuth(c.auth.email, c.auth.token)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		if err := c.gate.enter(ctx); err != nil {
			return nil, err
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			c.gate.leave(0, 0)
			return nil, err
		}
		respBody, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		delay := retryDelay(resp.Header.Get("Retry-After"), attempt)
		c.gate.leave(resp.StatusCode, delay)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode == 401 && c.auth.method == "oauth" {
			if !retried401 {
				retried401 = true
				if err := c.forceRefreshToken(usedToken); err == nil {
					attempt-- // don't consume a retry slot on token refresh
					continue
				}
			}
			return nil, &APIError{Status: 401, Message: "unauthorized — run 'jira setup' to sign in again"}
		}

		// Retry on rate limiting (any method — the request was not processed)
		// and on server errors for read-only / idempotent requests.
		if resp.StatusCode == 429 || (resp.StatusCode >= 500 && (method == "GET" || idempotent)) {
			lastErr = parseAPIError(resp.StatusCode, respBody)
			if attempt < maxAttempts-1 {
				// A 429 already paused every worker through the shared gate.
				if resp.StatusCode != 429 {
					if delay > 30*time.Second {
						return nil, lastErr
					}
					if err := sleepContext(ctx, delay); err != nil {
						return nil, err
					}
				}
				continue
			}
			return nil, lastErr
		}

		if resp.StatusCode >= 400 {
			return nil, parseAPIError(resp.StatusCode, respBody)
		}

		return respBody, nil
	}

	return nil, lastErr
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// parseAPIError turns Jira's error payload ({"errorMessages":[...],"errors":{...}})
// into a readable one-line error instead of a raw JSON dump.
func parseAPIError(status int, body []byte) error {
	var payload struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		var parts []string
		parts = append(parts, payload.ErrorMessages...)
		for field, msg := range payload.Errors {
			parts = append(parts, fmt.Sprintf("%s: %s", field, msg))
		}
		if len(parts) > 0 {
			return &APIError{Status: status, Message: strings.Join(parts, "; ")}
		}
	}
	raw := strings.TrimSpace(string(body))
	if len([]rune(raw)) > 300 {
		raw = truncateRunes(raw, 300) + "…"
	}
	if raw == "" {
		raw = http.StatusText(status)
	}
	return &APIError{Status: status, Message: raw}
}

// retryDelay honors the Retry-After header (seconds) when present, otherwise
// exponential backoff: 500ms, 1s, 2s...
func retryDelay(retryAfter string, attempt int) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		return time.Duration(min(secs, 86400)) * time.Second
	}
	if date, err := http.ParseTime(strings.TrimSpace(retryAfter)); err == nil && date.After(time.Now()) {
		return time.Until(date)
	}
	return time.Duration(500*(1<<attempt)) * time.Millisecond
}

func (c *Client) currentAccessToken() string {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	return c.auth.accessToken
}

// tokenFresh reports whether the access token is good for 2 more minutes.
func (c *Client) tokenFresh() bool {
	return c.auth.tokenExpiry.IsZero() || time.Now().Before(c.auth.tokenExpiry.Add(-2*time.Minute))
}

func (c *Client) ensureValidToken() error {
	return c.refreshToken(false, "")
}

func (c *Client) forceRefreshToken(failedToken string) error {
	return c.refreshToken(true, failedToken)
}

func (c *Client) refreshToken(force bool, failedToken string) error {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()

	if !force && c.tokenFresh() {
		return nil
	}
	if force && failedToken != "" && c.auth.accessToken != failedToken && c.tokenFresh() {
		return nil // another goroutine already refreshed
	}

	if s := c.tokenSync; s != nil {
		if s.Lock != nil {
			unlock, err := s.Lock()
			if err != nil {
				return fmt.Errorf("could not acquire token refresh lock: %w", err)
			}
			defer unlock()
		}
		if s.Reload != nil {
			if at, rt, exp, err := s.Reload(); err == nil && at != "" && rt != "" {
				c.auth.accessToken, c.auth.refreshToken, c.auth.tokenExpiry = at, rt, exp
				if (!force || at != failedToken) && c.tokenFresh() {
					return nil // another process refreshed while we waited
				}
			}
		}
	}

	if c.auth.refreshToken == "" {
		return fmt.Errorf("token expired — run 'jira setup' to sign in again")
	}

	tokens, err := RefreshToken(c.auth.clientID, c.auth.clientSecret, c.auth.refreshToken)
	if err != nil {
		return fmt.Errorf("token refresh failed: %w — run 'jira setup' to sign in again", err)
	}

	c.auth.accessToken = tokens.AccessToken
	if tokens.RefreshToken != "" {
		c.auth.refreshToken = tokens.RefreshToken
	}
	c.auth.tokenExpiry = time.Now().Add(time.Duration(tokens.ExpiresIn) * time.Second)

	if c.auth.onRefresh != nil {
		c.auth.onRefresh(c.auth.accessToken, c.auth.refreshToken, c.auth.tokenExpiry)
	}

	return nil
}

var searchFields = []string{"summary", "status", "priority", "issuetype", "assignee", "reporter", "created", "updated", "duedate", "resolution", "description", "labels", "parent", "components", "issuelinks", "subtasks", "attachment"}

// Search runs a JQL query and returns up to maxResults issues, transparently
// paginating (the API caps each page at 100) until done or exhausted.
func (c *Client) Search(jql string, maxResults int) (*SearchResult, error) {
	return c.SearchFields(jql, maxResults, searchFields...)
}

// SearchFields selects the same fields on every page. List views do not
// need full descriptions, attachment metadata or issue links.
func (c *Client) SearchFields(jql string, maxResults int, fields ...string) (*SearchResult, error) {
	if len(fields) == 0 {
		fields = searchFields
	}
	out := &SearchResult{IsLast: true}
	pageToken := ""

	for len(out.Issues) < maxResults {
		pageSize := maxResults - len(out.Issues)
		if pageSize > 100 {
			pageSize = 100
		}
		page, err := c.searchPage(jql, pageSize, pageToken, fields)
		if err != nil {
			return nil, err
		}
		out.Issues = append(out.Issues, page.Issues...)
		out.IsLast = page.IsLast
		out.NextPageToken = page.NextPageToken
		if page.IsLast || page.NextPageToken == "" || len(page.Issues) == 0 {
			break
		}
		pageToken = page.NextPageToken
	}
	return out, nil
}

func (c *Client) searchPage(jql string, maxResults int, pageToken string, fields []string) (*SearchResult, error) {
	body := map[string]interface{}{
		"jql":        jql,
		"maxResults": maxResults,
		"fields":     fields,
	}
	if pageToken != "" {
		body["nextPageToken"] = pageToken
	}

	data, err := c.doRequest("POST", "/rest/api/3/search/jql", body, true)
	if err != nil {
		return nil, err
	}

	var result SearchResult
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	if hasCustom(fields) {
		var extra struct {
			Issues []rawIssue `json:"issues"`
		}
		if err := json.Unmarshal(data, &extra); err != nil {
			return nil, err
		}
		for i, row := range extra.Issues {
			result.Issues[i].Custom = row.custom(fields)
		}
	}
	return &result, nil
}

func (c *Client) GetIssue(key string) (*Issue, error) {
	return c.getIssue(c.ctxOrBg(), key)
}

// GetIssueFields restricts an issue read to the fields the caller uses.
func (c *Client) GetIssueFields(key string, fields ...string) (*Issue, error) {
	return c.getIssue(c.ctxOrBg(), key, fields...)
}

// GetIssueDetail excludes unused custom fields and the embedded first page
// of comments. The comment endpoint handles limits, ordering and pagination.
func (c *Client) GetIssueDetail(key string) (*Issue, error) {
	return c.GetIssueFields(key, searchFields...)
}

func (c *Client) getIssue(ctx context.Context, key string, fields ...string) (*Issue, error) {
	path := "/rest/api/3/issue/" + url.PathEscape(key)
	if len(fields) != 0 {
		path += "?fields=" + url.QueryEscape(strings.Join(fields, ","))
	}
	data, err := c.doRequestContext(ctx, "GET", path, nil, false)
	if err != nil {
		return nil, err
	}

	var issue Issue
	if err := json.Unmarshal(data, &issue); err != nil {
		return nil, err
	}
	if hasCustom(fields) {
		var extra rawIssue
		if err := json.Unmarshal(data, &extra); err != nil {
			return nil, err
		}
		issue.Custom = extra.custom(fields)
	}
	return &issue, nil
}

type rawIssue struct {
	Fields map[string]json.RawMessage `json:"fields"`
}

func hasCustom(fields []string) bool {
	for _, name := range fields {
		if strings.HasPrefix(name, "customfield_") {
			return true
		}
	}
	return false
}
func (r rawIssue) custom(fields []string) map[string]json.RawMessage {
	values := make(map[string]json.RawMessage)
	for _, name := range fields {
		if strings.HasPrefix(name, "customfield_") {
			values[name] = r.Fields[name]
		}
	}
	return values
}

// GetComments returns up to max comments, oldest first. The default is 100.
func (c *Client) GetComments(key string, max int) (*CommentsResult, error) {
	if max <= 0 {
		max = 100
	}
	return c.readComments(key, max)
}

// GetAllComments includes every page. Never use a partial thread to select
// a comment for editing, even if a later page is empty or fails to load.
func (c *Client) GetAllComments(key string) (*CommentsResult, error) {
	return c.readComments(key, 0)
}

func (c *Client) readComments(key string, limit int) (*CommentsResult, error) {
	var out CommentsResult
	seen := make(map[string]bool)
	for {
		offset := len(out.Comments)
		size := 100
		if limit > 0 {
			size = min(size, limit-offset)
		}
		path := fmt.Sprintf("/rest/api/3/issue/%s/comment?orderBy=created&startAt=%d&maxResults=%d", url.PathEscape(key), offset, size)
		data, err := c.do("GET", path, nil)
		if err != nil {
			return nil, err
		}
		var page CommentsResult
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, err
		}
		if offset > 0 && page.Total != out.Total {
			return nil, fmt.Errorf("comment list changed or incomplete on %s, retry the read", key)
		}
		out.Total = page.Total
		for _, cm := range page.Comments {
			if cm.ID == "" {
				return nil, fmt.Errorf("missing comment ID on %s", key)
			}
			if seen[cm.ID] {
				return nil, fmt.Errorf("repeated comment %s on %s, retry the read", cm.ID, key)
			}
			seen[cm.ID] = true
			out.Comments = append(out.Comments, cm)
			if limit > 0 && len(out.Comments) == limit {
				return &out, nil
			}
		}
		if len(out.Comments) >= out.Total {
			return &out, nil
		}
		if len(page.Comments) == 0 {
			return nil, fmt.Errorf("incomplete comment list on %s", key)
		}
	}
}

// GetComment fetches a single comment by ID.
func (c *Client) GetComment(key, commentID string) (*Comment, error) {
	data, err := c.do("GET", "/rest/api/3/issue/"+url.PathEscape(key)+"/comment/"+url.PathEscape(commentID), nil)
	if err != nil {
		return nil, err
	}
	var comment Comment
	return &comment, json.Unmarshal(data, &comment)
}

func (c *Client) AddComment(key, body string) error {
	_, err := c.AddCommentResult(key, body)
	return err
}

// AddCommentResult posts a markdown comment (with issue-aware mention
// resolution) and returns the created comment (including its ID).
func (c *Client) AddCommentResult(key, body string) (*Comment, error) {
	adf, err := c.MarkdownToADFForIssue(key, body)
	if err != nil {
		return nil, err
	}
	data, err := c.do("POST", "/rest/api/3/issue/"+url.PathEscape(key)+"/comment", map[string]interface{}{"body": adf})
	if err != nil {
		return nil, err
	}
	var created Comment
	if len(data) > 0 {
		_ = json.Unmarshal(data, &created)
	}
	return &created, nil
}

// ReplyToComment replies to an existing comment (parentID). It first tries
// native threading via parentId on POST /comment. If Jira Cloud rejects
// parentId (400) or silently drops it (returns empty parentId), it falls back
// gracefully by quoting the parent comment, mentioning its author, and linking
// to ?focusedCommentId=<parentID>.
// A non-nil comment alongside an error means the POST already succeeded.
// Report the partial result without retrying the POST.
func (c *Client) ReplyToComment(key, parentID, body string) (*Comment, bool, error) {
	adf, err := c.MarkdownToADFForIssue(key, body)
	if err != nil {
		return nil, false, err
	}

	payload := map[string]interface{}{
		"body":     adf,
		"parentId": parentID,
	}
	data, err := c.do("POST", "/rest/api/3/issue/"+url.PathEscape(key)+"/comment", payload)
	if err == nil {
		var created Comment
		if len(data) > 0 {
			_ = json.Unmarshal(data, &created)
		}
		if created.ParentID != "" {
			return &created, true, nil
		}
		// Jira accepted the POST but silently stripped parentId (flat comment).
		// Enrich the created comment in place with a quote + mention of the parent
		// so there are no duplicate comments and thread context is preserved.
		if created.ID == "" {
			return &created, false, fmt.Errorf("Jira did not return a comment ID")
		}
		parent, err := c.GetComment(key, parentID)
		if err != nil {
			return &created, false, fmt.Errorf("cannot read parent %s: %w", parentID, err)
		}
		quoted := formatQuotedReply(c.BrowseURL(key), parent, body)
		if err := c.EditComment(key, created.ID, quoted); err != nil {
			return &created, false, fmt.Errorf("cannot add the quote: %w", err)
		}
		return &created, false, nil
	}

	// Only fall back when the rejected field was parentId. Do not silently
	// post a standalone comment when its parent is missing or inaccessible.
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || !strings.Contains(strings.ToLower(apiErr.Message), "parentid") {
		return nil, false, err
	}
	parent, err := c.GetComment(key, parentID)
	if err != nil {
		return nil, false, fmt.Errorf("cannot read parent %s: %w", parentID, err)
	}
	created, err := c.AddCommentResult(key, formatQuotedReply(c.BrowseURL(key), parent, body))
	return created, false, err
}

// formatQuotedReply builds a clean markdown reply quoting a snippet of the
// parent comment, linking directly to it, and mentioning its author if the
// reply doesn't already mention them.
func formatQuotedReply(issueURL string, parent *Comment, reply string) string {
	var b strings.Builder
	author := parent.Author.DisplayName
	if author == "" {
		author = "comment"
	}
	link := fmt.Sprintf("[#%s](%s?focusedCommentId=%s)", parent.ID, issueURL, parent.ID)
	snippet := strings.TrimSpace(ADFToText(parent.Body))
	snippet = strings.ReplaceAll(snippet, "\n", " ")
	if len([]rune(snippet)) > 160 {
		snippet = truncateRunes(snippet, 160) + "…"
	}
	if snippet != "" {
		fmt.Fprintf(&b, "> **%s** (%s): %s\n\n", author, link, snippet)
	} else {
		fmt.Fprintf(&b, "> In reply to **%s** (%s)\n\n", author, link)
	}

	// Mention the parent author so they get notified, unless already mentioned.
	if parent.Author.AccountID != "" &&
		!strings.Contains(reply, parent.Author.AccountID) &&
		!strings.Contains(strings.ToLower(reply), "@["+strings.ToLower(author)+"]") {
		fmt.Fprintf(&b, "@[%s](%s) ", author, parent.Author.AccountID)
	}
	b.WriteString(reply)
	return b.String()
}

func (c *Client) GetTransitions(key string) ([]Transition, error) {
	data, err := c.do("GET", "/rest/api/3/issue/"+url.PathEscape(key)+"/transitions", nil)
	if err != nil {
		return nil, err
	}

	var result TransitionsResult
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}

	return result.Transitions, nil
}

func (c *Client) DoTransition(key, transitionID string) error {
	body := map[string]interface{}{
		"transition": map[string]string{
			"id": transitionID,
		},
	}

	_, err := c.do("POST", "/rest/api/3/issue/"+url.PathEscape(key)+"/transitions", body)
	return err
}

func (c *Client) GetMyself() (*Myself, error) {
	data, err := c.do("GET", "/rest/api/3/myself", nil)
	if err != nil {
		return nil, err
	}

	var myself Myself
	return &myself, json.Unmarshal(data, &myself)
}

func (c *Client) GetProjects() ([]Project, error) {
	const pageSize = 50
	var all []Project
	startAt := 0

	for {
		path := fmt.Sprintf("/rest/api/3/project/search?orderBy=name&startAt=%d&maxResults=%d", startAt, pageSize)
		data, err := c.do("GET", path, nil)
		if err != nil {
			if startAt == 0 {
				// Fallback for older servers or test stubs implementing /rest/api/3/project.
				legacy, err2 := c.do("GET", "/rest/api/3/project?orderBy=name&maxResults=50", nil)
				if err2 != nil {
					return nil, err
				}
				var projects []Project
				return projects, json.Unmarshal(legacy, &projects)
			}
			return nil, err
		}

		var page struct {
			Values []Project `json:"values"`
			IsLast bool      `json:"isLast"`
			Total  int       `json:"total"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Values...)
		if page.IsLast || len(page.Values) == 0 || (page.Total > 0 && len(all) >= page.Total) {
			break
		}
		startAt += len(page.Values)
	}
	return all, nil
}

func (c *Client) AssignIssue(key, accountID string) error {
	body := map[string]interface{}{
		"accountId": accountID,
	}
	if accountID == "" {
		body["accountId"] = nil
	}
	_, err := c.do("PUT", "/rest/api/3/issue/"+url.PathEscape(key)+"/assignee", body)
	return err
}

// CreateFields validates the same payload for a preview and a real create.
func (c *Client) CreateFields(projectKey, issueType, summary, parentKey, description, dueDate string) (map[string]any, error) {
	fields := map[string]interface{}{
		"project":   map[string]string{"key": projectKey},
		"issuetype": map[string]string{"name": issueType},
		"summary":   summary,
	}
	if parentKey != "" {
		fields["parent"] = map[string]string{"key": parentKey}
	}
	if description != "" {
		adf, err := c.MarkdownToADF(description)
		if err != nil {
			return nil, err
		}
		fields["description"] = adf
	}
	if dueDate != "" {
		fields["duedate"] = dueDate
	}

	return fields, nil
}

func (c *Client) CreateIssue(projectKey, issueType, summary, parentKey, description, dueDate string) (*Issue, error) {
	fields, err := c.CreateFields(projectKey, issueType, summary, parentKey, description, dueDate)
	if err != nil {
		return nil, err
	}
	data, err := c.do("POST", "/rest/api/3/issue", map[string]any{"fields": fields})
	if err != nil {
		return nil, err
	}

	var result Issue
	return &result, json.Unmarshal(data, &result)
}

func (c *Client) GetPriorities() ([]NameField, error) {
	data, err := c.do("GET", "/rest/api/3/priority", nil)
	if err != nil {
		return nil, err
	}

	var priorities []NameField
	return priorities, json.Unmarshal(data, &priorities)
}

func (c *Client) SearchUsers(projectKey string) ([]UserField, error) {
	data, err := c.do("GET", "/rest/api/3/user/assignable/search?project="+url.QueryEscape(projectKey)+"&maxResults=100", nil)
	if err != nil {
		return nil, err
	}

	var users []UserField
	return users, json.Unmarshal(data, &users)
}

func (c *Client) GetIssueTypes(projectKey string) ([]IssueTypeMeta, error) {
	data, err := c.do("GET", "/rest/api/3/issue/createmeta/"+url.PathEscape(projectKey)+"/issuetypes", nil)
	if err != nil {
		return nil, err
	}

	var result struct {
		IssueTypes []IssueTypeMeta `json:"issueTypes"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		// Fallback: try parsing as plain array
		var types []IssueTypeMeta
		if err2 := json.Unmarshal(data, &types); err2 != nil {
			return nil, err
		}
		return types, nil
	}
	return result.IssueTypes, nil
}

func (c *Client) DeleteIssue(key string) error {
	_, err := c.do("DELETE", "/rest/api/3/issue/"+url.PathEscape(key), nil)
	return err
}

func (c *Client) EditIssue(key string, fields map[string]interface{}) error {
	_, err := c.do("PUT", "/rest/api/3/issue/"+url.PathEscape(key), map[string]interface{}{"fields": fields})
	return err
}

// UpdateLabels atomically adds and/or removes labels on an issue in a single
// API call using Jira's update operations (no GET-modify-PUT race).
func (c *Client) UpdateLabels(key string, add, remove []string) error {
	ops := make([]map[string]string, 0, len(add)+len(remove))
	for _, l := range add {
		ops = append(ops, map[string]string{"add": l})
	}
	for _, l := range remove {
		ops = append(ops, map[string]string{"remove": l})
	}
	if len(ops) == 0 {
		return nil
	}
	_, err := c.do("PUT", "/rest/api/3/issue/"+url.PathEscape(key), map[string]interface{}{
		"update": map[string]interface{}{
			"labels": ops,
		},
	})
	return err
}

func (c *Client) BrowseURL(key string) string {
	return c.browseURL + "/browse/" + key
}

func (c *Client) GetLinkTypes() ([]IssueLinkType, error) {
	data, err := c.do("GET", "/rest/api/3/issueLinkType", nil)
	if err != nil {
		return nil, err
	}
	var result struct {
		IssueLinkTypes []IssueLinkType `json:"issueLinkTypes"`
	}
	return result.IssueLinkTypes, json.Unmarshal(data, &result)
}

func (c *Client) LinkIssues(inwardKey, outwardKey, linkTypeName string) error {
	body := map[string]interface{}{
		"type":         map[string]string{"name": linkTypeName},
		"inwardIssue":  map[string]string{"key": inwardKey},
		"outwardIssue": map[string]string{"key": outwardKey},
	}
	_, err := c.do("POST", "/rest/api/3/issueLink", body)
	return err
}
