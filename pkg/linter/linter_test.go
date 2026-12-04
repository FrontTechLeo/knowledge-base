package linter

import (
	"strings"
	"testing"
)

func TestLintSkillValid(t *testing.T) {
	content := `---
name: kb-quickstart
description: Use this skill when onboarding a repository to the Knowledge Base platform.
delivery: local
tags:
  - onboarding
  - docs
---

# Quickstart

Run [hello](./scripts/hello.sh) and inspect [usage](./references/usage.md).
`
	files := map[string]bool{
		"SKILL.md":           true,
		"scripts/hello.sh":   true,
		"references/usage.md": true,
	}
	parsed, warnings := LintSkill("kb-quickstart", content, files)
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings, got %+v", warnings)
	}
	if parsed.Delivery != "local" || parsed.Name != "kb-quickstart" || len(parsed.Tags) != 2 {
		t.Fatalf("unexpected parsed metadata: %+v", parsed)
	}
}

func TestLintSkillWarningsAndErrors(t *testing.T) {
	longBody := strings.Repeat("line\n", 510)
	content := "---\nname: Bad_Name\ndescription: short\ndelivery: invalid\n---\n\n[broken](./scripts/missing.sh)\n" + longBody
	_, warnings := LintSkill("my-skill", content, map[string]bool{"SKILL.md": true})

	codes := map[string]bool{}
	for _, w := range warnings {
		codes[w.Code] = true
	}
	for _, expected := range []string{"INVALID_NAME", "NAME_SLUG_MISMATCH", "SHORT_DESCRIPTION", "INVALID_DELIVERY", "BODY_TOO_LONG", "BROKEN_REL_LINK"} {
		if !codes[expected] {
			t.Errorf("expected lint code %s, got %+v", expected, warnings)
		}
	}
}

func TestParseMarkdownKB(t *testing.T) {
	content := `---
title: 中文检索测试文档
tags: [mysql, ngram]
visibility: public
---

# 忽略的副标题

这是一段用于验证摘要提取的中文正文内容。
`
	parsed := ParseMarkdown(content, "fallback")
	if parsed.Title != "中文检索测试文档" || parsed.Visibility != "public" {
		t.Fatalf("unexpected parsed metadata: %+v", parsed)
	}
	if !strings.Contains(parsed.Summary, "中文正文内容") {
		t.Fatalf("unexpected summary: %q", parsed.Summary)
	}
	updated := SetFrontmatterField(content, "visibility", "private")
	if ParseMarkdown(updated, "fallback").Visibility != "private" {
		t.Fatalf("SetFrontmatterField did not update visibility: %s", updated)
	}
}
