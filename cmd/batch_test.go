package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ngavilan-dogfy/jira-cli/config"
	"github.com/ngavilan-dogfy/jira-cli/jira"
)

func TestParseBatchKeysSkipsHeaderAndComments(t *testing.T) {
	cfg = &config.Profile{Project: "PROJ"}
	defer func() { cfg = nil }()

	input := strings.Join([]string{
		"KEY\tTYPE\tSTATUS\tSUMMARY",
		"# comment line",
		"",
		"PROJ-10\tTask\tDone\tFirst",
		"42",
		"https://acme.atlassian.net/browse/PROJ-99",
	}, "\n")

	got, err := parseBatchKeys(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PROJ-10", "PROJ-42", "PROJ-99"}
	if len(got) != len(want) {
		t.Fatalf("parseBatchKeys() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestBatchInputIsAllOrNothing(t *testing.T) {
	input := "PROJ-1\nPROJ-2\t" + strings.Repeat("x", 70000) + "\nPROJ-3\n"
	if keys, err := parseBatchKeys(strings.NewReader(input)); err != nil || len(keys) != 3 {
		t.Fatalf("long TSV row: keys=%v err=%v", keys, err)
	}
	input = "PROJ-1\n" + strings.Repeat("x", 2<<20)
	if keys, err := parseBatchKeys(strings.NewReader(input)); err == nil || len(keys) != 0 {
		t.Fatalf("unsafe partial batch: keys=%v err=%v", keys, err)
	}
}

func TestBatchDryRunMakesNoAPICalls(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(500)
	}))
	defer srv.Close()

	oldClient, oldCfg := client, cfg
	oldDry, oldConc := batchDryRun, batchConcurrency
	defer func() {
		client, cfg = oldClient, oldCfg
		batchDryRun, batchConcurrency = oldDry, oldConc
	}()

	cfg = &config.Profile{Project: "PROJ"}
	client = jira.NewBasicClient(srv.URL, "u@x", "tok")
	batchDryRun = true
	batchConcurrency = 2

	batchCmd.SetIn(strings.NewReader("KEY\tSUMMARY\nPROJ-1\thello\nPROJ-2\tworld\n"))
	if err := batchCmd.RunE(batchCmd, []string{"move", "Done"}); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if called {
		t.Fatal("dry-run must not call the Jira API")
	}
}

func TestBatchLabelRemoveUsesAtomicUpdate(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]map[string]interface{}{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" {
			t.Errorf("unexpected method %s %s", r.Method, r.URL.Path)
			w.WriteHeader(405)
			return
		}
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		seen[r.URL.Path] = body
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer srv.Close()

	oldClient, oldCfg := client, cfg
	oldDry, oldConc := batchDryRun, batchConcurrency
	defer func() {
		client, cfg = oldClient, oldCfg
		batchDryRun, batchConcurrency = oldDry, oldConc
	}()

	cfg = &config.Profile{Project: "PROJ"}
	client = jira.NewBasicClient(srv.URL, "u@x", "tok")
	batchDryRun = false
	batchConcurrency = 4

	batchCmd.SetIn(strings.NewReader("KEY\nPROJ-1\nPROJ-2\n"))
	if err := batchCmd.RunE(batchCmd, []string{"label-rm", "stale"}); err != nil {
		t.Fatalf("batch label-rm failed: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 PUTs, got %d: %v", len(seen), seen)
	}
	for path, body := range seen {
		if _, ok := body["update"]; !ok {
			t.Errorf("%s payload missing atomic 'update' key: %v", path, body)
		}
	}
}
