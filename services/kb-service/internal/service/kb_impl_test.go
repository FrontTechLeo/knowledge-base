package service

import (
	"strings"
	"testing"
)

func TestExtractMarkdownSection(t *testing.T) {
	md := `# Root

Intro

## First Section

Alpha
Beta

### Subsection

Nested

## Second Section

Gamma
`
	sec := extractMarkdownSection(md, "First Section")
	if !strings.Contains(sec, "Alpha") || !strings.Contains(sec, "Nested") || strings.Contains(sec, "Gamma") {
		t.Fatalf("unexpected extracted section:\n%s", sec)
	}
}

func TestRedactRemoteURL(t *testing.T) {
	u := "http://gitea_admin:supersecret123@local-gitea:3000/gitea_admin/kb-content.git"
	got := redactRemoteURL(u)
	if strings.Contains(got, "supersecret123") || !strings.Contains(got, "local-gitea:3000") {
		t.Fatalf("unexpected redacted url: %q", got)
	}
}
