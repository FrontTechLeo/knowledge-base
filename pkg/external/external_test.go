package external

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"knowledge-base/pkg/gitrepo"
)

func TestFetchCheckAndForkExternalSkill(t *testing.T) {
	ctx := context.Background()

	// Create a local upstream git repository with file:// URL
	upstreamDir := t.TempDir()
	mustGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = upstreamDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	mustGit("init", "-b", "main")
	mustGit("config", "user.name", "Upstream")
	mustGit("config", "user.email", "up@local")
	skillDir := filepath.Join(upstreamDir, "skills", "demo-ext")
	if err := os.MkdirAll(filepath.Join(skillDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo-ext\ndescription: Upstream external skill for integration testing.\n---\n\n# V1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "scripts", "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit("add", "-A")
	mustGit("commit", "-m", "v1")
	sha1 := mustGit("rev-parse", "HEAD")

	repoURL := "file://" + upstreamDir
	res, err := FetchSkill(ctx, repoURL, "main", "skills/demo-ext", "")
	if err != nil {
		t.Fatalf("FetchSkill failed: %v", err)
	}
	if res.Slug != "demo-ext" || res.PinnedSHA != sha1 || len(res.Files) != 2 {
		t.Fatalf("unexpected FetchSkill result: %+v", res)
	}

	// Store into local Repo
	kbRepo, err := gitrepo.New(t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kbRepo.WriteSkillBatch(ctx, "skills/external/"+res.Slug, res.Files, "import"); err != nil {
		t.Fatal(err)
	}

	// Advance upstream
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: demo-ext\ndescription: Upstream external skill v2 updated.\n---\n\n# V2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit("add", "-A")
	mustGit("commit", "-m", "v2")
	sha2 := mustGit("rev-parse", "HEAD")

	latest, hasUpdate, diffText, err := CheckUpstream(ctx, kbRepo, res.Slug, repoURL, "main", "skills/demo-ext", sha1)
	if err != nil {
		t.Fatalf("CheckUpstream failed: %v", err)
	}
	if !hasUpdate || latest != sha2 || !strings.Contains(diffText, "+# V2") {
		t.Fatalf("expected update diff to V2, latest=%s hasUpdate=%v diff=%s", latest, hasUpdate, diffText)
	}
}
