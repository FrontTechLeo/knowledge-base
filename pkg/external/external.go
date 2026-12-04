package external

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"knowledge-base/pkg/gitrepo"
	"knowledge-base/pkg/linter"
)

var slugCleanRe = regexp.MustCompile(`[^a-z0-9-]+`)

// ImportResult returns the extracted skill files and upstream pinned SHA.
type ImportResult struct {
	Slug      string
	Branch    string
	Subdir    string
	PinnedSHA string
	Files     []gitrepo.FileEntry
}

// ManifestFile models skills-manifest.yaml stored in the Git SSOT repository.
type ManifestFile struct {
	Version         int              `yaml:"version"`
	ExternalSources []ManifestSource `yaml:"external_sources"`
}

// ManifestSource represents a single pinned external skill entry in skills-manifest.yaml.
type ManifestSource struct {
	Slug      string `yaml:"slug"`
	RepoURL   string `yaml:"repo_url"`
	Branch    string `yaml:"branch"`
	Subdir    string `yaml:"subdir"`
	PinnedSHA string `yaml:"pinned_sha"`
	SyncMode  string `yaml:"sync_mode"`
}

// DeriveSlug returns a valid lowercase hyphenated slug from explicit input, subdir, or repo URL.
func DeriveSlug(explicit, subdir, repoURL string) string {
	candidate := strings.TrimSpace(explicit)
	if candidate == "" && subdir != "" && subdir != "." {
		candidate = filepath.Base(filepath.Clean(subdir))
	}
	if candidate == "" {
		base := filepath.Base(strings.TrimSuffix(strings.TrimSpace(repoURL), "/"))
		candidate = strings.TrimSuffix(base, ".git")
	}
	candidate = strings.ToLower(candidate)
	candidate = strings.ReplaceAll(candidate, "_", "-")
	candidate = slugCleanRe.ReplaceAllString(candidate, "-")
	candidate = strings.Trim(candidate, "-")
	if candidate == "" {
		return "external-skill"
	}
	return candidate
}

// ValidateRepoURL checks that a repository URL is safe to pass to git.
func ValidateRepoURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" || strings.HasPrefix(u, "-") {
		return "", errors.New("invalid repository URL")
	}
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "ssh://") || strings.HasPrefix(u, "git@") || strings.HasPrefix(u, "file://") {
		return u, nil
	}
	return "", errors.New("repository URL must use https://, http://, ssh://, git@, or file://")
}

// FetchSkill clones the upstream repository at branch into a temp dir, reads subdir, and verifies SKILL.md exists.
func FetchSkill(ctx context.Context, repoURL, branch, subdir, slug string) (*ImportResult, error) {
	safeURL, err := ValidateRepoURL(repoURL)
	if err != nil {
		return nil, err
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = "main"
	}
	if strings.HasPrefix(branch, "-") {
		return nil, errors.New("invalid branch name")
	}
	subdir = normalizeSubdir(subdir)
	slug = DeriveSlug(slug, subdir, safeURL)

	tmpDir, err := os.MkdirTemp("", "kb-ext-clone-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	cloneCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	// Clone shallow; if specified branch doesn't exist, retry default HEAD.
	if _, err := runGit(cloneCtx, "", "clone", "--depth", "1", "--branch", branch, safeURL, tmpDir); err != nil {
		_ = os.RemoveAll(tmpDir)
		_ = os.MkdirAll(tmpDir, 0o755)
		if _, err2 := runGit(cloneCtx, "", "clone", "--depth", "1", safeURL, tmpDir); err2 != nil {
			return nil, fmt.Errorf("clone %s failed: %w", safeURL, err2)
		}
		// Resolve actual default branch name
		if b, errB := runGit(cloneCtx, tmpDir, "rev-parse", "--abbrev-ref", "HEAD"); errB == nil {
			if trimmed := strings.TrimSpace(b); trimmed != "" && trimmed != "HEAD" {
				branch = trimmed
			}
		}
	}

	headOut, err := runGit(cloneCtx, tmpDir, "rev-parse", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("resolve HEAD sha: %w", err)
	}
	pinnedSHA := strings.TrimSpace(headOut)

	srcDir := tmpDir
	if subdir != "." {
		srcDir = filepath.Join(tmpDir, filepath.FromSlash(subdir))
	}
	// Ensure srcDir stays inside tmpDir
	absTmp, _ := filepath.Abs(tmpDir)
	absSrc, _ := filepath.Abs(srcDir)
	if absSrc != absTmp && !strings.HasPrefix(absSrc, absTmp+string(filepath.Separator)) {
		return nil, errors.New("subdir escapes cloned repository")
	}

	skillMDPath := filepath.Join(srcDir, "SKILL.md")
	if _, err := os.Stat(skillMDPath); err != nil {
		return nil, fmt.Errorf("SKILL.md not found in %s (subdir=%s)", safeURL, subdir)
	}

	var files []gitrepo.FileEntry
	err = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		files = append(files, gitrepo.FileEntry{
			RelPath:    rel,
			Content:    data,
			SizeBytes:  int64(len(data)),
			SHA256:     hex.EncodeToString(sum[:]),
			Executable: info.Mode()&0o111 != 0,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &ImportResult{
		Slug:      slug,
		Branch:    branch,
		Subdir:    subdir,
		PinnedSHA: pinnedSHA,
		Files:     files,
	}, nil
}

// CheckUpstream checks the latest commit SHA on the upstream branch and computes a diff against the current local files if updated.
func CheckUpstream(ctx context.Context, repo *gitrepo.Repo, slug, repoURL, branch, subdir, pinnedSHA string) (latestSHA string, hasUpdate bool, diffText string, err error) {
	safeURL, err := ValidateRepoURL(repoURL)
	if err != nil {
		return "", false, "", err
	}
	if branch == "" {
		branch = "main"
	}

	lsCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := runGit(lsCtx, "", "ls-remote", safeURL, "refs/heads/"+branch)
	if err != nil {
		return "", false, "", err
	}
	fields := strings.Fields(strings.TrimSpace(out))
	if len(fields) == 0 {
		// Try HEAD
		out2, err2 := runGit(lsCtx, "", "ls-remote", safeURL, "HEAD")
		if err2 != nil {
			return "", false, "", err2
		}
		fields = strings.Fields(strings.TrimSpace(out2))
		if len(fields) == 0 {
			return "", false, "", fmt.Errorf("branch %s not found on remote", branch)
		}
	}
	latestSHA = fields[0]
	if latestSHA == pinnedSHA {
		return latestSHA, false, "", nil
	}

	// Fetch upstream snapshot to generate an informative SKILL.md diff preview.
	fetched, err := FetchSkill(ctx, safeURL, branch, subdir, slug)
	if err != nil {
		return latestSHA, true, "", err
	}
	var upstreamSkillMD []byte
	for _, f := range fetched.Files {
		if f.RelPath == "SKILL.md" {
			upstreamSkillMD = f.Content
			break
		}
	}
	localEntry, err := repo.ReadFile(fmt.Sprintf("skills/external/%s/SKILL.md", slug))
	var localSkillMD []byte
	if err == nil {
		localSkillMD = localEntry.Content
	}
	diffText = computeSimpleUnifiedDiff(localSkillMD, upstreamSkillMD, "local/SKILL.md", "upstream/SKILL.md")
	return fetched.PinnedSHA, fetched.PinnedSHA != pinnedSHA, diffText, nil
}

// UpsertManifest updates skills-manifest.yaml inside the Git SSOT repository.
func UpsertManifest(ctx context.Context, repo *gitrepo.Repo, src ManifestSource) error {
	var manifest ManifestFile
	if existing, err := repo.ReadFile("skills-manifest.yaml"); err == nil {
		_ = yaml.Unmarshal(existing.Content, &manifest)
	}
	if manifest.Version == 0 {
		manifest.Version = 1
	}
	replaced := false
	for i := range manifest.ExternalSources {
		if manifest.ExternalSources[i].Slug == src.Slug {
			manifest.ExternalSources[i] = src
			replaced = true
			break
		}
	}
	if !replaced {
		manifest.ExternalSources = append(manifest.ExternalSources, src)
	}
	data, err := yaml.Marshal(&manifest)
	if err != nil {
		return err
	}
	_, err = repo.WriteFile(ctx, "skills-manifest.yaml", data, false, "chore: update skills-manifest.yaml for "+src.Slug)
	return err
}

// InjectForkName rewrites the frontmatter name when forking an external skill to personal/<targetSlug>.
func InjectForkName(content []byte, targetSlug string) []byte {
	parsed := linter.ParseMarkdown(string(content), targetSlug)
	if !parsed.HasFrontmatter {
		return content
	}
	text := strings.ReplaceAll(string(content), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "name:") {
			lines[i] = "name: " + targetSlug
			return []byte(strings.Join(lines, "\n"))
		}
	}
	return content
}

func normalizeSubdir(subdir string) string {
	s := strings.TrimSpace(strings.ReplaceAll(subdir, "\\", "/"))
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return "."
	}
	clean := filepath.ToSlash(filepath.Clean(s))
	if strings.HasPrefix(clean, "..") {
		return "."
	}
	return clean
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func computeSimpleUnifiedDiff(oldBytes, newBytes []byte, oldLabel, newLabel string) string {
	tmpDir, err := os.MkdirTemp("", "kb-ext-diff-*")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(tmpDir)
	p1 := filepath.Join(tmpDir, "local_SKILL.md")
	p2 := filepath.Join(tmpDir, "upstream_SKILL.md")
	_ = os.WriteFile(p1, oldBytes, 0o644)
	_ = os.WriteFile(p2, newBytes, 0o644)

	cmd := exec.Command("git", "diff", "--no-index", "--", p1, p2)
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run() // git diff --no-index exits 1 when differences exist
	res := strings.ReplaceAll(out.String(), p1, oldLabel)
	res = strings.ReplaceAll(res, p2, newLabel)
	return res
}
