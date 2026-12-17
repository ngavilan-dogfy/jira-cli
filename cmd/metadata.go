package cmd

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ngavilan-dogfy/jira-cli/config"
	"github.com/spf13/cobra"
)

const metadataTTL = 5 * time.Minute

func addCacheFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("refresh", false, "Refresh the five-minute metadata cache from Jira")
	cmd.Flags().Bool("no-cache", false, "Bypass metadata cache reads and writes")
	cmd.MarkFlagsMutuallyExclusive("refresh", "no-cache")
}

func metadataPath(p *config.Profile, kind string) string {
	root, err := os.UserCacheDir()
	if err != nil || p == nil {
		return ""
	}
	// Hash the identity boundary, including the credential so token rotation,
	// a profile switch or a new sign-in can never expose another user's data.
	account := strings.Join([]string{p.Name, p.Domain, apiBaseFor(p), p.Project, p.AuthMethod, p.Email, p.Token, p.AccessToken}, "\x00")
	return filepath.Join(root, "jira-cli", "metadata-v1", fmt.Sprintf("%x-%s.json", sha256.Sum256([]byte(account)), kind))
}

func cachedMetadata[T any](cmd *cobra.Command, fetch func() ([]T, error)) ([]T, error) {
	bypass, _ := cmd.Flags().GetBool("no-cache")
	refresh, _ := cmd.Flags().GetBool("refresh")
	path := metadataPath(cfg, cmd.Name())
	if bypass || path == "" {
		return fetch()
	}
	if !refresh {
		if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && fi.Size() <= 16<<20 {
			if age := time.Since(fi.ModTime()); age >= 0 && age < metadataTTL {
				var out []T
				if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &out) == nil && out != nil {
					return out, nil
				}
			}
		}
	}
	out, err := fetch()
	if err != nil {
		// Never silently fall back to stale data after a denial.
		_ = os.Remove(path)
		return nil, err
	}
	if data, err := json.Marshal(out); err == nil && len(data) <= 16<<20 {
		storeMetadata(path, data)
	}
	return out, nil
}

func storeMetadata(path string, data []byte) {
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			if fi, err := entry.Info(); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) >= metadataTTL {
				_ = os.Remove(filepath.Join(dir, entry.Name()))
			}
		}
	}
	f, err := os.CreateTemp(dir, ".meta-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(data)
	if err := f.Close(); err == nil && werr == nil {
		_ = os.Rename(f.Name(), path)
	}
}
