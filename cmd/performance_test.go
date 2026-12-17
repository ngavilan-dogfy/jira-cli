package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ngavilan-dogfy/jira-cli/jira"
)

func TestExportWindowKeepsOrderAndHandlesFailures(t *testing.T) {
	for _, denied := range []bool{false, true} {
		t.Run(fmt.Sprintf("denied=%v", denied), func(t *testing.T) {
			// Make the first response wait for the other three reads. A
			// sequential implementation must fail rather than hang forever.
			var arrived atomic.Int32
			ready := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/comment") {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
					return
				}
				key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/"), "/comment")
				if arrived.Add(1) == exportWindow {
					close(ready)
				}
				if key == "PROJ-1" {
					select {
					case <-ready:
					case <-time.After(3 * time.Second):
						t.Error("the first issue blocked the entire export")
					}
				}
				if denied && key == "PROJ-2" {
					w.WriteHeader(403)
					return
				}
				fmt.Fprintf(w, `{"total":1,"comments":[{"id":%q}]}`, key)
			}))
			defer srv.Close()
			issues := make([]jira.Issue, exportWindow)
			for i := range issues {
				issues[i].Key = fmt.Sprintf("PROJ-%d", i+1)
			}
			got, err := loadExportComments(jira.NewBasicClient(srv.URL, "u@x", "fake"), issues)
			if denied {
				if err == nil || !strings.Contains(err.Error(), "PROJ-2") {
					t.Fatalf("unreported export error: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for i, is := range issues {
				if got[i] == nil || len(got[i].Comments) != 1 || got[i].Comments[0].ID != is.Key {
					t.Fatalf("mismatched comments for %s: %+v", is.Key, got[i])
				}
			}
		})
	}
}

func TestListFieldsRetainedOnEveryPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var query struct {
			Fields []string `json:"fields"`
			Token  string   `json:"nextPageToken"`
		}
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if strings.Join(query.Fields, ",") != "summary,status,priority,issuetype,assignee,parent,created,updated,duedate,labels" {
			t.Errorf("unexpected list fields %v", query.Fields)
		}
		if query.Token == "" {
			fmt.Fprint(w, `{"issues":[{"key":"PROJ-1"}],"isLast":false,"nextPageToken":"p2"}`)
		} else {
			fmt.Fprint(w, `{"issues":[{"key":"PROJ-2"}],"isLast":true}`)
		}
	}))
	defer srv.Close()
	got, err := jira.NewBasicClient(srv.URL, "u@x", "fake").SearchFields("project = PROJ", 2, listFields...)
	if err != nil || len(got.Issues) != 2 || got.Issues[1].Key != "PROJ-2" {
		t.Fatalf("paged list: %+v %v", got, err)
	}
}

func TestTransitionsJSONNeedsOnlyOneRead(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/rest/api/3/issue/PROJ-1/transitions" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		fmt.Fprint(w, `{"transitions":[]}`)
	}))
	defer srv.Close()
	prev, flag := client, transitionsJSON
	defer func() { client, transitionsJSON = prev, flag }()
	client, transitionsJSON = jira.NewBasicClient(srv.URL, "u@x", "fake"), true
	if err := transitionsCmd.RunE(transitionsCmd, []string{"PROJ-1"}); err != nil || calls.Load() != 1 {
		t.Fatalf("calls=%d err=%v", calls.Load(), err)
	}
}
