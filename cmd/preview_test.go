package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngavilan-dogfy/jira-cli/config"
	"github.com/ngavilan-dogfy/jira-cli/jira"
	"github.com/spf13/cobra"
)

func TestWritePreviewsDoNotMutate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("preview sent %s", r.Method)
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/rest/api/3/issue/PROJ-7":
			fmt.Fprint(w, `{"key":"PROJ-7","fields":{"summary":"Sample","labels":["old"]}}`)
		case "/rest/api/3/issue/PROJ-7/transitions":
			fmt.Fprint(w, `{"transitions":[{"id":"4","name":"Finish","to":{"name":"Done"}}]}`)
		case "/rest/api/3/myself":
			fmt.Fprint(w, `{"accountId":"ana"}`)
		default:
			t.Errorf("unexpected read %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir) // A branch preview must never run git.
	f := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(f, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	prev, conf := client, cfg
	defer func() { client, cfg = prev, conf }()
	client = jira.NewBasicClient(srv.URL, "u@x", "fake")
	client.SetReadOnly(true)
	cfg = &config.Profile{Project: "PROJ"}
	for _, tc := range []struct {
		c    *cobra.Command
		args []string
	}{
		{createCmd, []string{"Sample"}},
		{assignCmd, []string{"7", "ana"}},
		{unassignCmd, []string{"7"}},
		{attachCmd, []string{"7", f}},
		{moveCmd, []string{"7", "Done"}},
		{deleteCmd, []string{"7"}},
		{commentCmd, []string{"7", "hello"}},
		{commentEditCmd, []string{"7", "100", "hello"}},
		{commentRmCmd, []string{"7", "100"}},
		{linkCmd, []string{"7", "8"}},
		{labelAddCmd, []string{"7", "new"}},
		{labelRemoveCmd, []string{"7", "old"}},
		{watchCmd, []string{"7"}},
		{unwatchCmd, []string{"7"}},
		{branchCmd, []string{"7"}},
		{editCmd, []string{"7"}},
	} {
		t.Run(tc.c.Name(), func(t *testing.T) {
			flag := tc.c.Flags().Lookup("dry-run")
			if flag == nil {
				t.Fatal("missing --dry-run")
			}
			saved, changed := flag.Value.String(), flag.Changed
			defer func() { _ = flag.Value.Set(saved); flag.Changed = changed }()
			if err := tc.c.Flags().Set("dry-run", "true"); err != nil {
				t.Fatal(err)
			}
			if tc.c == editCmd {
				old := editSummary
				defer func() { editSummary = old }()
				editSummary = "Updated"
			}
			dest, err := os.CreateTemp(dir, "preview-*.json")
			if err != nil {
				t.Fatal(err)
			}
			defer dest.Close()
			old := os.Stdout
			os.Stdout = dest
			defer func() { os.Stdout = old }()
			if err := tc.c.RunE(tc.c, tc.args); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(dest.Name())
			var output struct {
				DryRun bool `json:"dryRun"`
			}
			if err != nil || json.Unmarshal(b, &output) != nil || !output.DryRun || strings.Contains(string(b), "good-token") {
				t.Fatalf("invalid preview for %s", tc.c.Name())
			}
		})
	}
}
