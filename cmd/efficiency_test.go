package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngavilan-dogfy/jira-cli/config"
	"github.com/ngavilan-dogfy/jira-cli/jira"
	"github.com/spf13/cobra"
)

func TestMetadataScopeAndExpiry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("LocalAppData", dir)
	old := cfg
	defer func() { cfg = old }()
	cfg = &config.Profile{Name: "local", Domain: "example", Project: "PROJ", Email: "a@example.invalid", Token: "fake"}
	cmd := &cobra.Command{Use: "users"}
	addCacheFlags(cmd)
	calls := 0
	fetch := func() ([]int, error) { calls++; return []int{calls}, nil }
	check := func(want int) {
		t.Helper()
		got, err := cachedMetadata(cmd, fetch)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("cache: %v err=%v want=%d", got, err, want)
		}
	}
	check(1)
	check(1)
	path := metadataPath(cfg, "users")
	if strings.Contains(path, "fake") || strings.Contains(path, cfg.Email) {
		t.Fatal("identity in file name")
	}
	ts := time.Now().Add(-metadataTTL - time.Minute)
	if err := os.Chtimes(path, ts, ts); err != nil {
		t.Fatal(err)
	}
	check(2)
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	check(3)
	cfg.Project = "OPS"
	check(4)
	cfg.Token = "different"
	check(5)
	cfg.Domain = "another"
	check(6)
	cfg.Name = "another"
	check(7)
	cmd.Flags().Set("refresh", "true")
	check(8)
	cmd.Flags().Set("refresh", "false")
	check(8)
	cmd.Flags().Set("no-cache", "true")
	check(9)
	cmd.Flags().Set("no-cache", "false")
	check(8)
	cmd.Flags().Set("refresh", "true")
	if _, err := cachedMetadata(cmd, func() ([]int, error) { return nil, errors.New("denied") }); err == nil {
		t.Fatal("hidden error")
	}
	cmd.Flags().Set("refresh", "false")
	check(10)
}

func TestSelectionAndReducedContext(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/rest/api/3/issue/PROJ-7" || r.URL.Query().Get("fields") != "status,issuetype,customfield_99" {
			t.Errorf("unneeded request: %s", r.URL)
		}
		fmt.Fprint(w, `{"key":"PROJ-7","fields":{"summary":"hidden","status":{"name":"Done"},"issuetype":{"name":"Task"},"customfield_99":42}}`)
	}))
	defer srv.Close()
	prev := client
	defer func() { client = prev }()
	client = jira.NewBasicClient(srv.URL, "u@x", "fake")
	s, err := parseSelection("context", []string{"key", "status", "type", "customfield_99", "status"}, true)
	if err != nil {
		t.Fatal(err)
	}
	row := loadContext("PROJ-7", s, true)
	if row.err != nil || calls.Load() != 1 {
		t.Fatalf("row=%v reads=%d", row.err, calls.Load())
	}
	b, err := json.Marshal(row.value)
	if err != nil || string(b) != `{"customfield_99":42,"key":"PROJ-7","status":"Done","type":"Task"}` {
		t.Fatalf("value %s, error %v", b, err)
	}
	if _, err := parseSelection("ls", []string{"comments"}, false); err == nil {
		t.Error("invalid ls field accepted")
	}
	if _, err := parseSelection("context", []string{"customfield_abc"}, false); err == nil {
		t.Error("invalid custom field accepted")
	}
}

func TestDoctorTimingsAndAPIError(t *testing.T) {
	srv := fakeSite(t)
	useFakeSite(t, srv)
	p := &config.Profile{Name: "default", AuthMethod: "token", Domain: "acme", Email: "ana@acme.com", Token: "good-token", Project: "OPS"}
	report := &perfReport{}
	jiraChecksTimed(p, func(_ string, fn func()) { fn() }, report)
	var names []string
	for _, tm := range report.Timings {
		names = append(names, tm.Name)
	}
	if !reflect.DeepEqual(names, []string{"site", "signin", "projects", "search"}) || report.Requests < 3 || report.RateLimits != 0 {
		t.Fatalf("timings: %+v", report)
	}
	got := commandError(fmt.Errorf("load: %w", &jira.APIError{Status: 403, Message: "forbidden"}))["error"].(map[string]any)
	if got["httpStatus"] != 403 || got["code"] != "jira_api" {
		t.Fatalf("error: %v", got)
	}
}
