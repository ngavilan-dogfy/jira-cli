package config

import (
	"os"
	"testing"
	"time"
)

func TestLockProfileExcludesOtherHolders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	unlock, err := LockProfile("p", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LockProfile("p", 100*time.Millisecond); err == nil {
		t.Fatal("a second holder must wait for the first")
	}
	unlock()
	again, err := LockProfile("p", time.Second)
	if err != nil {
		t.Fatalf("lock should be free after release: %v", err)
	}
	again()
}

func TestSaveIsAtomicAndRoundTrips(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := &Profile{Name: "p", Project: "PROJ", AccessToken: "a", TokenExpiry: "2030-01-01T00:00:00Z"}
	if err := Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load("p")
	if err != nil || got.AccessToken != "a" || got.Project != "PROJ" {
		t.Fatalf("got %+v, %v", got, err)
	}
	entries, _ := os.ReadDir(ProfileDir())
	for _, e := range entries {
		if e.Name() != "p.yaml" {
			t.Errorf("leftover file %s", e.Name())
		}
	}
}

func TestEnvOnlyProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("JIRA_DOMAIN", "https://acme.atlassian.net/")
	t.Setenv("JIRA_EMAIL", "me@acme.com")
	t.Setenv("JIRA_TOKEN", "tok")
	t.Setenv("JIRA_PROJECT", "OPS")
	p, err := LoadActive()
	if err != nil {
		t.Fatal(err)
	}
	if p.Domain != "acme" || !p.IsAuthenticated() || p.Project != "OPS" || p.AuthMethod != "token" {
		t.Fatalf("got %+v", p)
	}
	t.Setenv("JIRA_TOKEN", "")
	if _, err := LoadActive(); err == nil {
		t.Fatal("incomplete env and no profile should fail")
	}
}

func TestValidateProfileName(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "../evil", "a/b", "a\\b", "bad name"} {
		if err := ValidateProfileName(bad); err == nil {
			t.Errorf("ValidateProfileName(%q) = nil, want error", bad)
		}
	}
	for _, good := range []string{"default", "work", "team-1.0_prod"} {
		if err := ValidateProfileName(good); err != nil {
			t.Errorf("ValidateProfileName(%q) = %v, want nil", good, err)
		}
	}
}

func TestEnvTokenOverridesOAuthProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := &Profile{
		Name:        "default",
		AuthMethod:  "oauth",
		CloudID:     "cloud-1",
		AccessToken: "oauth-tok",
		Domain:      "old",
		Project:     "OLD",
	}
	if err := Save(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIRA_DOMAIN", "https://ci.atlassian.net/")
	t.Setenv("JIRA_EMAIL", "bot@ci.com")
	t.Setenv("JIRA_TOKEN", "api-token")
	t.Setenv("JIRA_PROJECT", "CI")

	got, err := LoadActive()
	if err != nil {
		t.Fatal(err)
	}
	if got.AuthMethod != "token" || got.Domain != "ci" || got.Email != "bot@ci.com" || got.Token != "api-token" || got.Project != "CI" {
		t.Fatalf("expected env token override, got %+v", got)
	}
}

func TestProfileOverrideAndEnv(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := Save(&Profile{Name: "default", AuthMethod: "token", Domain: "a", Email: "a@a", Token: "t1"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(&Profile{Name: "work", AuthMethod: "token", Domain: "b", Email: "b@b", Token: "t2"}); err != nil {
		t.Fatal(err)
	}
	if err := SetActive("default"); err != nil {
		t.Fatal(err)
	}

	t.Setenv("JIRA_PROFILE", "work")
	if got := ActiveName(); got != "work" {
		t.Fatalf("ActiveName() with JIRA_PROFILE = %q, want work", got)
	}
	// Persisted active profile ("default") still cannot be deleted even while JIRA_PROFILE=work.
	if err := Delete("default"); err == nil {
		t.Fatal("expected error deleting persisted active profile")
	}

	SetOverrideProfile("default")
	defer SetOverrideProfile("")
	if got := ActiveName(); got != "default" {
		t.Fatalf("ActiveName() with override = %q, want default", got)
	}
}

func TestSetMaxResultsValidation(t *testing.T) {
	p := &Profile{}
	if err := p.Set("max_results", "abc"); err == nil {
		t.Error("expected error for non-integer max_results")
	}
	if err := p.Set("max_results", "0"); err == nil {
		t.Error("expected error for 0 max_results")
	}
	if err := p.Set("max_results", "-5"); err == nil {
		t.Error("expected error for negative max_results")
	}
	if err := p.Set("max_results", "50"); err != nil || p.MaxResults != 50 {
		t.Errorf("Set(50) = %v, MaxResults = %d", err, p.MaxResults)
	}
}
