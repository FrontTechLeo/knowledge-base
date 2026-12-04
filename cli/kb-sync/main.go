package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type manifestResponse struct {
	GeneratedAt string `json:"generated_at"`
	Skills      []struct {
		Slug        string `json:"slug"`
		Scope       string `json:"scope"`
		Description string `json:"description"`
		VersionTag  string `json:"version_tag"`
		BundleHash  string `json:"bundle_hash"`
	} `json:"skills"`
}

type managedState struct {
	Slugs     []string `json:"slugs"`
	UpdatedAt string   `json:"updated_at"`
}

func main() {
	baseURL := flag.String("url", envOr("KB_URL", "http://127.0.0.1:3800"), "Knowledge Base base URL")
	token := flag.String("token", os.Getenv("KB_AUTH_TOKEN"), "Optional Bearer auth token")
	agentsDir := flag.String("agents-dir", filepath.Join(homeDir(), ".agents", "skills"), "Shared agents skills root (~/.agents/skills)")
	geminiDir := flag.String("gemini-dir", filepath.Join(homeDir(), ".gemini", "config", "skills"), "Antigravity skills root (~/.gemini/config/skills)")
	dryRun := flag.Bool("dry-run", false, "Print manifest without modifying local directories")
	flag.Parse()

	client := &http.Client{Timeout: 30 * time.Second}
	manifestURL := strings.TrimRight(*baseURL, "/") + "/api/skills/manifest"
	req, _ := http.NewRequest(http.MethodGet, manifestURL, nil)
	if *token != "" {
		req.Header.Set("Authorization", "Bearer "+*token)
	}
	resp, err := client.Do(req)
	if err != nil {
		fatalf("fetch manifest failed (%s): %v", manifestURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		fatalf("manifest HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var manifest manifestResponse
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		fatalf("decode manifest failed: %v", err)
	}

	if *dryRun {
		fmt.Printf("Found %d local skills on %s:\n", len(manifest.Skills), *baseURL)
		for _, s := range manifest.Skills {
			fmt.Printf("  - %s (%s) [%s]\n", s.Slug, s.Scope, short(s.BundleHash))
		}
		return
	}

	bundleURL := strings.TrimRight(*baseURL, "/") + "/api/skills/bundle.tar.gz"
	req2, _ := http.NewRequest(http.MethodGet, bundleURL, nil)
	if *token != "" {
		req2.Header.Set("Authorization", "Bearer "+*token)
	}
	resp2, err := client.Do(req2)
	if err != nil {
		fatalf("fetch bundle failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp2.Body)
		fatalf("bundle HTTP %d: %s", resp2.StatusCode, strings.TrimSpace(string(body)))
	}

	if err := os.MkdirAll(*agentsDir, 0o755); err != nil {
		fatalf("create %s: %v", *agentsDir, err)
	}
	if err := os.MkdirAll(*geminiDir, 0o755); err != nil {
		fatalf("create %s: %v", *geminiDir, err)
	}

	// Read previous managed slugs so stale KB-managed skills are pruned while manual skills stay untouched.
	statePath := filepath.Join(*agentsDir, ".kb-managed.json")
	prevManaged := loadManagedState(statePath)
	nextManaged := map[string]bool{}
	for _, s := range manifest.Skills {
		nextManaged[s.Slug] = true
	}

	// Remove previously managed skills that are no longer in local bundle (deleted or switched to mcp-only).
	for _, oldSlug := range prevManaged.Slugs {
		if !nextManaged[oldSlug] {
			_ = os.RemoveAll(filepath.Join(*agentsDir, oldSlug))
			_ = os.RemoveAll(filepath.Join(*geminiDir, oldSlug))
			fmt.Printf("[-] Removed %s (deleted or mcp-only)\n", oldSlug)
		}
	}

	// Stage extraction into temporary directory per slug to avoid partial updates.
	tmpRoot, err := os.MkdirTemp("", "kb-sync-*")
	if err != nil {
		fatalf("create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpRoot)

	gzr, err := gzip.NewReader(resp2.Body)
	if err != nil {
		fatalf("open gzip stream: %v", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	extractedSlugs := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			fatalf("read tar entry: %v", err)
		}
		clean := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(hdr.Name, "./")))
		if clean == "." || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
			continue
		}
		parts := strings.Split(clean, "/")
		if len(parts) == 0 || parts[0] == "" {
			continue
		}
		extractedSlugs[parts[0]] = true

		target := filepath.Join(tmpRoot, filepath.FromSlash(clean))
		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0o755); err != nil {
				fatalf("mkdir %s: %v", target, err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			fatalf("mkdir parent %s: %v", target, err)
		}
		mode := os.FileMode(hdr.Mode) & 0o777
		if mode == 0 {
			mode = 0o644
		}
		outFile, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			fatalf("write %s: %v", target, err)
		}
		if _, err := io.Copy(outFile, tr); err != nil {
			_ = outFile.Close()
			fatalf("copy %s: %v", target, err)
		}
		_ = outFile.Close()
		_ = os.Chmod(target, mode)
	}

	var finalSlugs []string
	for _, s := range manifest.Skills {
		finalSlugs = append(finalSlugs, s.Slug)
		srcSlugDir := filepath.Join(tmpRoot, s.Slug)
		dstSlugDir := filepath.Join(*agentsDir, s.Slug)
		_ = os.RemoveAll(dstSlugDir)
		if extractedSlugs[s.Slug] {
			if err := copyDir(srcSlugDir, dstSlugDir); err != nil {
				fatalf("install %s: %v", s.Slug, err)
			}
		}

		// Maintain symlink in ~/.gemini/config/skills/<slug> -> ~/.agents/skills/<slug>
		gemLink := filepath.Join(*geminiDir, s.Slug)
		if info, err := os.Lstat(gemLink); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(gemLink)
			} else {
				_ = os.RemoveAll(gemLink)
			}
		}
		if err := os.Symlink(dstSlugDir, gemLink); err != nil {
			// Fallback to copy if symlinks are unsupported
			if err2 := copyDir(dstSlugDir, gemLink); err2 != nil {
				fatalf("link %s: %v", gemLink, err2)
			}
		}
		fmt.Printf("[+] Synced %s (%s) -> %s & %s\n", s.Slug, s.Scope, dstSlugDir, gemLink)
	}

	saveManagedState(statePath, managedState{
		Slugs:     finalSlugs,
		UpdatedAt: time.Now().Format(time.RFC3339),
	})
	fmt.Printf("Done: %d local skill(s) synced. (mcp-only skills skipped intentionally)\n", len(finalSlugs))
}

func loadManagedState(path string) managedState {
	var st managedState
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func saveManagedState(path string, st managedState) {
	data, _ := json.MarshalIndent(st, "", "  ")
	_ = os.WriteFile(path, data, 0o644)
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := info.Mode() & 0o777
		if err := os.WriteFile(target, data, mode); err != nil {
			return err
		}
		return os.Chmod(target, mode)
	})
}

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return os.Getenv("HOME")
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "kb-sync error: "+format+"\n", args...)
	os.Exit(1)
}
