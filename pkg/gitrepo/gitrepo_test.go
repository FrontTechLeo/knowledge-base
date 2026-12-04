package gitrepo

import (
	"context"
	"strings"
	"testing"
)

func TestSanitizeRelPath(t *testing.T) {
	valid := []string{
		"knowledge/getting-started/welcome.md",
		"skills/personal/kb-quickstart/SKILL.md",
	}
	for _, p := range valid {
		got, err := SanitizeRelPath(p)
		if err != nil || got != p {
			t.Fatalf("expected valid path %s, got %s, err=%v", p, got, err)
		}
	}
	invalid := []string{
		"",
		"../etc/passwd",
		"knowledge/../../secret.md",
		".git/config",
		"skills/.git/hooks",
	}
	for _, p := range invalid {
		if _, err := SanitizeRelPath(p); err == nil {
			t.Fatalf("expected invalid path error for %q", p)
		}
	}
}

func TestRepoLifecycleCommitDiffTagRollback(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	r, err := New(dir, "", nil)
	if err != nil {
		t.Fatalf("New repo failed: %v", err)
	}

	// Starter content should be seeded
	entry, err := r.ReadFile("knowledge/getting-started/welcome.md")
	if err != nil || len(entry.Content) == 0 {
		t.Fatalf("expected starter welcome.md, err=%v", err)
	}

	// Write v1 & v2
	p := "knowledge/test/note.md"
	sha1, err := r.WriteFile(ctx, p, []byte("# Title\n\nVersion 1\n"), false, "test: v1")
	if err != nil || sha1 == "" {
		t.Fatalf("WriteFile v1 failed: %v", err)
	}
	sha2, err := r.WriteFile(ctx, p, []byte("# Title\n\nVersion 2\n"), false, "test: v2")
	if err != nil || sha2 == sha1 {
		t.Fatalf("WriteFile v2 failed: %v", err)
	}

	diff, err := r.GetDiff(ctx, p, sha1, sha2)
	if err != nil {
		t.Fatalf("GetDiff failed: %v", err)
	}
	if !strings.Contains(diff.Diff, "-Version 1") || !strings.Contains(diff.Diff, "+Version 2") {
		t.Fatalf("unexpected diff: %s", diff.Diff)
	}

	// Tag
	if _, err := r.CreateTag(ctx, "skill/kb-quickstart/v1.0.0", "first tag"); err != nil {
		t.Fatalf("CreateTag failed: %v", err)
	}
	tags, err := r.ListTagsForPrefix(ctx, "skill/kb-quickstart/")
	if err != nil || len(tags) != 1 || tags[0] != "skill/kb-quickstart/v1.0.0" {
		t.Fatalf("unexpected tags: %+v, err=%v", tags, err)
	}

	// Rollback
	sha3, rolled, err := r.Rollback(ctx, p, sha1)
	if err != nil || sha3 == "" {
		t.Fatalf("Rollback failed: %v", err)
	}
	if !strings.Contains(string(rolled), "Version 1") {
		t.Fatalf("expected rolled back content to contain Version 1, got %s", string(rolled))
	}

	// History
	hist, err := r.ListHistory(ctx, p, 10)
	if err != nil || len(hist) != 3 {
		t.Fatalf("expected 3 commits for %s, got %d (%v)", p, len(hist), err)
	}
}
