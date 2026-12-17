package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ErrPollTimeout is returned (wrapped) by PollStatus when the deadline elapses
// without reaching any target status.
var ErrPollTimeout = errors.New("timeout")

// transferClient returns an HTTP client without a short total timeout, for
// large attachment uploads and downloads, while preserving custom transports.
func (c *Client) transferClient() *http.Client {
	return &http.Client{Transport: c.httpClient.Transport}
}

// AddWatcher subscribes accountID (or the current user if empty) to issue key.
func (c *Client) AddWatcher(key, accountID string) error {
	// The API expects a raw JSON string body — not an object.
	var body interface{}
	if accountID != "" {
		body = accountID
	}
	_, err := c.do("POST", "/rest/api/3/issue/"+url.PathEscape(key)+"/watchers", body)
	return err
}

// RemoveWatcher unsubscribes accountID from issue key.
func (c *Client) RemoveWatcher(key, accountID string) error {
	path := "/rest/api/3/issue/" + url.PathEscape(key) + "/watchers"
	if accountID != "" {
		path += "?accountId=" + url.QueryEscape(accountID)
	}
	_, err := c.do("DELETE", path, nil)
	return err
}

// AddAttachment streams files to an issue as multipart/form-data without
// buffering them in RAM. Returns the attachment metadata.
func (c *Client) AddAttachment(key string, paths []string) ([]Attachment, error) {
	if c.readOnly {
		return nil, fmt.Errorf("dry-run blocked attachment upload")
	}
	if c.auth.method == "oauth" {
		if err := c.ensureValidToken(); err != nil {
			return nil, err
		}
	}

	// Open all files up front so missing/unreadable files fail before sending.
	files := make([]*os.File, 0, len(paths))
	closeAll := func() {
		for _, f := range files {
			f.Close()
		}
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("open %s: %w", p, err)
		}
		files = append(files, f)
	}

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()

	go func() {
		defer closeAll()
		for i, f := range files {
			part, err := mw.CreateFormFile("file", filepath.Base(paths[i]))
			if err != nil {
				pw.CloseWithError(err)
				return
			}
			if _, err := io.Copy(part, f); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		if err := mw.Close(); err != nil {
			pw.CloseWithError(err)
			return
		}
		pw.Close()
	}()

	req, err := http.NewRequestWithContext(c.ctxOrBg(), "POST", c.apiURL+"/rest/api/3/issue/"+url.PathEscape(key)+"/attachments", pr)
	if err != nil {
		pr.Close()
		return nil, err
	}
	if c.auth.method == "oauth" {
		req.Header.Set("Authorization", "Bearer "+c.currentAccessToken())
	} else {
		req.SetBasicAuth(c.auth.email, c.auth.token)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Atlassian-Token", "no-check")
	req.Header.Set("Accept", "application/json")

	resp, err := c.transferClient().Do(req)
	if err != nil {
		pr.Close()
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, parseAPIError(resp.StatusCode, data)
	}

	var atts []Attachment
	return atts, json.Unmarshal(data, &atts)
}

// EditComment replaces the body of an existing comment.
func (c *Client) EditComment(key, commentID, body string) error {
	adf, err := c.MarkdownToADFForIssue(key, body)
	if err != nil {
		return err
	}
	_, err = c.do("PUT", "/rest/api/3/issue/"+url.PathEscape(key)+"/comment/"+url.PathEscape(commentID), map[string]interface{}{"body": adf})
	return err
}

// DeleteComment removes a comment.
func (c *Client) DeleteComment(key, commentID string) error {
	_, err := c.do("DELETE", "/rest/api/3/issue/"+url.PathEscape(key)+"/comment/"+url.PathEscape(commentID), nil)
	return err
}

// GetRemoteLinks returns external links attached to an issue (Confluence
// pages, web links, integration-created links).
func (c *Client) GetRemoteLinks(key string) ([]RemoteLink, error) {
	data, err := c.do("GET", "/rest/api/3/issue/"+url.PathEscape(key)+"/remotelink", nil)
	if err != nil {
		return nil, err
	}
	var links []RemoteLink
	return links, json.Unmarshal(data, &links)
}

// GetWatchers returns who watches an issue.
func (c *Client) GetWatchers(key string) (*WatchersResult, error) {
	data, err := c.do("GET", "/rest/api/3/issue/"+url.PathEscape(key)+"/watchers", nil)
	if err != nil {
		return nil, err
	}
	var result WatchersResult
	return &result, json.Unmarshal(data, &result)
}

// GetWorklogs returns time logged on an issue.
func (c *Client) GetWorklogs(key string, max int) ([]Worklog, error) {
	if max <= 0 || max > 100 {
		max = 100
	}
	data, err := c.do("GET", fmt.Sprintf("/rest/api/3/issue/%s/worklog?maxResults=%d", url.PathEscape(key), max), nil)
	if err != nil {
		return nil, err
	}
	var result struct {
		Worklogs []Worklog `json:"worklogs"`
	}
	return result.Worklogs, json.Unmarshal(data, &result)
}

// GetFields returns all Jira fields (system + custom), useful to discover
// custom field IDs (story points, teams...).
func (c *Client) GetFields() ([]FieldMeta, error) {
	data, err := c.do("GET", "/rest/api/3/field", nil)
	if err != nil {
		return nil, err
	}
	var fields []FieldMeta
	return fields, json.Unmarshal(data, &fields)
}

// GetDevStatus returns branches, pull requests and commits linked to an
// issue via the development-tool integration (GitHub etc.). It uses an
// internal Jira endpoint; callers should treat errors as "no dev info".
func (c *Client) GetDevStatus(issueID string) (*DevStatus, error) {
	out := &DevStatus{}

	type prJSON struct {
		Name       string `json:"name"`
		URL        string `json:"url"`
		Status     string `json:"status"`
		LastUpdate string `json:"lastUpdate"`
		Author     struct {
			Name string `json:"name"`
		} `json:"author"`
		Source struct {
			Branch string `json:"branch"`
		} `json:"source"`
	}
	type branchJSON struct {
		Name       string `json:"name"`
		URL        string `json:"url"`
		Repository struct {
			Name string `json:"name"`
		} `json:"repository"`
	}
	type commitJSON struct {
		Message string `json:"message"`
		URL     string `json:"url"`
		Author  struct {
			Name string `json:"name"`
		} `json:"author"`
		AuthorTimestamp string `json:"authorTimestamp"`
	}

	fetch := func(dataType string) ([]byte, error) {
		return c.do("GET", fmt.Sprintf("/rest/dev-status/1.0/issue/detail?issueId=%s&applicationType=GitHub&dataType=%s", url.QueryEscape(issueID), dataType), nil)
	}

	parsePRs := func(data []byte) {
		var resp struct {
			Detail []struct {
				PullRequests []prJSON `json:"pullRequests"`
			} `json:"detail"`
		}
		if json.Unmarshal(data, &resp) == nil {
			for _, d := range resp.Detail {
				for _, pr := range d.PullRequests {
					out.PullRequests = append(out.PullRequests, DevPullRequest{
						Name:         pr.Name,
						URL:          pr.URL,
						Status:       pr.Status,
						Author:       pr.Author.Name,
						LastUpdate:   pr.LastUpdate,
						SourceBranch: pr.Source.Branch,
					})
				}
			}
		}
	}

	parseBranches := func(data []byte) {
		var resp struct {
			Detail []struct {
				Branches []branchJSON `json:"branches"`
			} `json:"detail"`
		}
		if json.Unmarshal(data, &resp) == nil {
			for _, d := range resp.Detail {
				for _, b := range d.Branches {
					out.Branches = append(out.Branches, DevBranch{
						Name:       b.Name,
						URL:        b.URL,
						Repository: b.Repository.Name,
					})
				}
			}
		}
	}

	parseRepos := func(data []byte) {
		var resp struct {
			Detail []struct {
				Repositories []struct {
					Name    string       `json:"name"`
					Commits []commitJSON `json:"commits"`
				} `json:"repositories"`
			} `json:"detail"`
		}
		if json.Unmarshal(data, &resp) == nil {
			for _, d := range resp.Detail {
				for _, repo := range d.Repositories {
					for _, cm := range repo.Commits {
						out.Commits = append(out.Commits, DevCommit{
							Message:    cm.Message,
							URL:        cm.URL,
							Author:     cm.Author.Name,
							Timestamp:  cm.AuthorTimestamp,
							Repository: repo.Name,
						})
					}
				}
			}
		}
	}

	// OAuth scopes normally refuse the internal dev-status endpoint; probe once
	// before fanning out so we don't waste 3 calls on every OAuth request.
	if c.auth.method == "oauth" {
		data, err := fetch("pullrequest")
		if err != nil {
			return out, nil
		}
		parsePRs(data)
		var wg sync.WaitGroup
		var branchData, repoData []byte
		wg.Add(2)
		go func() {
			defer wg.Done()
			branchData, _ = fetch("branch")
		}()
		go func() {
			defer wg.Done()
			repoData, _ = fetch("repository")
		}()
		wg.Wait()
		if branchData != nil {
			parseBranches(branchData)
		}
		if repoData != nil {
			parseRepos(repoData)
		}
		return out, nil
	}

	var wg sync.WaitGroup
	var prData, branchData, repoData []byte
	wg.Add(3)
	go func() {
		defer wg.Done()
		prData, _ = fetch("pullrequest")
	}()
	go func() {
		defer wg.Done()
		branchData, _ = fetch("branch")
	}()
	go func() {
		defer wg.Done()
		repoData, _ = fetch("repository")
	}()
	wg.Wait()
	if prData != nil {
		parsePRs(prData)
	}
	if branchData != nil {
		parseBranches(branchData)
	}
	if repoData != nil {
		parseRepos(repoData)
	}

	return out, nil
}

// DownloadAttachment fetches an attachment's binary content to destPath
// atomically without overwriting an existing file or imposing a short total timeout.
// It goes through the API gateway (works for both OAuth and basic auth);
// the endpoint redirects to a signed media URL, and Go drops the auth
// header on the cross-host redirect, which is what the media host expects.
func (c *Client) DownloadAttachment(attachmentID, destPath string) error {
	if c.auth.method == "oauth" {
		if err := c.ensureValidToken(); err != nil {
			return err
		}
	}

	req, err := http.NewRequestWithContext(c.ctxOrBg(), "GET", c.apiURL+"/rest/api/3/attachment/content/"+url.PathEscape(attachmentID), nil)
	if err != nil {
		return err
	}
	if c.auth.method == "oauth" {
		req.Header.Set("Authorization", "Bearer "+c.currentAccessToken())
	} else {
		req.SetBasicAuth(c.auth.email, c.auth.token)
	}

	resp, err := c.transferClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("download failed (%d): %s", resp.StatusCode, string(body))
	}

	dir := filepath.Dir(destPath)
	tmp, err := os.CreateTemp(dir, ".jira-dl-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Link publishes the completed file only if destPath is still free.
	// The temp file lives in the same directory and is always unlinked.
	return os.Link(tmpName, destPath)
}

// GetChangelog returns the most recent maxResults field-change events for an
// issue (in chronological order). Jira returns changelog pages oldest-first,
// so when total > maxResults we jump straight to the tail page.
func (c *Client) GetChangelog(key string, maxResults int) ([]Changelog, error) {
	if maxResults <= 0 {
		maxResults = 50
	}
	vals, total, err := c.GetChangelogPage(key, 0, maxResults)
	if err != nil {
		return nil, err
	}
	if total > maxResults {
		tail, _, err := c.GetChangelogPage(key, total-maxResults, maxResults)
		if err != nil {
			return nil, err
		}
		return tail, nil
	}
	return vals, nil
}

// GetChangelogPage returns one page of an issue's change history (oldest
// first, as the API orders it) plus the total number of entries, so callers
// can jump straight to the most recent page.
func (c *Client) GetChangelogPage(key string, startAt, maxResults int) ([]Changelog, int, error) {
	path := fmt.Sprintf("/rest/api/3/issue/%s/changelog?startAt=%d&maxResults=%d", url.PathEscape(key), startAt, maxResults)
	data, err := c.do("GET", path, nil)
	if err != nil {
		return nil, 0, err
	}
	var result struct {
		Total  int         `json:"total"`
		Values []Changelog `json:"values"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, 0, err
	}
	return result.Values, result.Total, nil
}

// GetProjectStatuses returns the statuses of a project's workflows (the
// union across issue types), each with its status category.
func (c *Client) GetProjectStatuses(projectKey string) ([]StatusField, error) {
	data, err := c.do("GET", "/rest/api/3/project/"+url.PathEscape(projectKey)+"/statuses", nil)
	if err != nil {
		return nil, err
	}
	var byType []struct {
		Statuses []StatusField `json:"statuses"`
	}
	if err := json.Unmarshal(data, &byType); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []StatusField
	for _, t := range byType {
		for _, s := range t.Statuses {
			if !seen[s.Name] {
				seen[s.Name] = true
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// PollStatus waits until the issue reaches one of the target statuses or the
// timeout elapses. Returns the final status name.
func (c *Client) PollStatus(key string, targets []string, timeout, interval time.Duration) (string, error) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	parent := c.ctxOrBg()
	deadline := time.Now().Add(timeout)
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	matchSet := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		matchSet[normalizeStatus(t)] = struct{}{}
	}
	var last string
	checkDeadline := func() error {
		if err := parent.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%w waiting for %s to reach %v (last status: %s)", ErrPollTimeout, key, targets, last)
		}
		return nil
	}
	for {
		if err := checkDeadline(); err != nil {
			return last, err
		}
		issue, err := c.getIssue(ctx, key, "status")
		// Do not accept a matching status observed after the deadline.
		if expired := checkDeadline(); expired != nil {
			return last, expired
		}
		if err != nil {
			return last, err
		}
		last = issue.Fields.Status.Name
		if _, ok := matchSet[normalizeStatus(last)]; ok {
			return last, nil
		}
		if err := sleepContext(ctx, interval); err != nil {
			if expired := checkDeadline(); expired != nil {
				return last, expired
			}
			return last, err
		}
	}
}

func normalizeStatus(s string) string {
	// case-insensitive, trim spaces
	out := ""
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			out += string(r + 32)
		} else if r == ' ' || r == '_' || r == '-' {
			continue
		} else {
			out += string(r)
		}
	}
	return out
}
