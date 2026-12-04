package linter

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	slugRegexp    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	relLinkRegexp = regexp.MustCompile(`\]\((\./[^)#\s]+)`)
)

// Warning represents a single lint finding on a SKILL.md or knowledge document.
type Warning struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Line    int32  `json:"line"`
}

// ParsedDoc contains extracted frontmatter metadata and body from Markdown content.
type ParsedDoc struct {
	HasFrontmatter bool
	Title          string
	Name           string
	Description    string
	Delivery       string // local | mcp-only
	Visibility     string // public | private
	Summary        string
	Tags           []string
	Body           string
	LineCount      int32
	BodyStartLine  int32
}

// ParseMarkdown splits optional YAML frontmatter and extracts metadata for Skills and KB documents.
func ParseMarkdown(content string, fallbackTitle string) ParsedDoc {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	res := ParsedDoc{
		Delivery:      "local",
		Visibility:    "private",
		LineCount:     int32(len(lines)),
		Body:          normalized,
		BodyStartLine: 1,
	}

	if strings.HasPrefix(normalized, "---\n") {
		rest := normalized[4:]
		if idx := strings.Index(rest, "\n---\n"); idx >= 0 {
			fmRaw := rest[:idx]
			res.Body = rest[idx+5:]
			res.HasFrontmatter = true
			res.BodyStartLine = int32(strings.Count(fmRaw, "\n") + 3)
			parseFrontmatterYAML(fmRaw, &res)
		} else if strings.HasSuffix(rest, "\n---") {
			fmRaw := strings.TrimSuffix(rest, "\n---")
			res.Body = ""
			res.HasFrontmatter = true
			res.BodyStartLine = int32(strings.Count(fmRaw, "\n") + 3)
			parseFrontmatterYAML(fmRaw, &res)
		}
	}

	if res.Title == "" {
		if res.Name != "" {
			res.Title = res.Name
		} else {
			res.Title = extractHeadingTitle(res.Body)
		}
	}
	if res.Title == "" {
		res.Title = fallbackTitle
	}

	if res.Summary == "" {
		if res.Description != "" {
			res.Summary = truncateRunes(res.Description, 220)
		} else {
			res.Summary = extractFirstParagraph(res.Body)
		}
	}

	if res.Delivery == "" {
		res.Delivery = "local"
	}
	if res.Visibility != "public" {
		res.Visibility = "private"
	}

	return res
}

// SetFrontmatterField updates or inserts a scalar key inside YAML frontmatter, creating frontmatter if absent.
func SetFrontmatterField(content, key, value string) string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return fmt.Sprintf("---\n%s: %s\n---\n\n%s", key, value, normalized)
	}
	rest := normalized[4:]
	idx := strings.Index(rest, "\n---\n")
	suffix := ""
	fmRaw := ""
	if idx >= 0 {
		fmRaw = rest[:idx]
		suffix = rest[idx+5:]
	} else if strings.HasSuffix(rest, "\n---") {
		fmRaw = strings.TrimSuffix(rest, "\n---")
		suffix = ""
	} else {
		return fmt.Sprintf("---\n%s: %s\n---\n\n%s", key, value, normalized)
	}

	lines := strings.Split(fmRaw, "\n")
	replaced := false
	prefix := key + ":"
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), prefix) {
			lines[i] = fmt.Sprintf("%s: %s", key, value)
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, fmt.Sprintf("%s: %s", key, value))
	}
	return "---\n" + strings.Join(lines, "\n") + "\n---\n" + suffix
}

func parseFrontmatterYAML(raw string, out *ParsedDoc) {
	var data map[string]any
	if err := yaml.Unmarshal([]byte(raw), &data); err != nil || data == nil {
		return
	}
	if v, ok := data["name"].(string); ok {
		out.Name = strings.TrimSpace(v)
	}
	if v, ok := data["title"].(string); ok {
		out.Title = strings.TrimSpace(v)
	}
	if v, ok := data["description"].(string); ok {
		out.Description = strings.TrimSpace(v)
	}
	if v, ok := data["delivery"].(string); ok {
		out.Delivery = strings.TrimSpace(strings.ToLower(v))
	}
	if v, ok := data["visibility"].(string); ok {
		vis := strings.TrimSpace(strings.ToLower(v))
		if vis == "public" || vis == "private" {
			out.Visibility = vis
		}
	}
	if v, ok := data["summary"].(string); ok {
		out.Summary = strings.TrimSpace(v)
	}
	if tagsRaw, ok := data["tags"]; ok {
		out.Tags = extractStringSlice(tagsRaw)
	}
}

func extractStringSlice(v any) []string {
	switch tv := v.(type) {
	case []any:
		out := make([]string, 0, len(tv))
		for _, item := range tv {
			if s, ok := item.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case []string:
		return tv
	case string:
		parts := strings.Split(tv, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
		return out
	default:
		return nil
	}
}

func extractHeadingTitle(body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
	}
	return ""
}

func extractFirstParagraph(body string) string {
	var buf []string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(buf) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "```") {
			if len(buf) > 0 {
				break
			}
			continue
		}
		buf = append(buf, trimmed)
	}
	return truncateRunes(strings.Join(buf, " "), 220)
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "..."
}

// LintSkill validates a SKILL.md document against standard multi-agent skill conventions.
func LintSkill(slug string, content string, existingFiles map[string]bool) (ParsedDoc, []Warning) {
	parsed := ParseMarkdown(content, slug)
	warnings := make([]Warning, 0)

	if !parsed.HasFrontmatter {
		warnings = append(warnings, Warning{
			Level:   "error",
			Code:    "MISSING_FRONTMATTER",
			Message: "SKILL.md must begin with YAML frontmatter delimited by ---",
			Line:    1,
		})
		return parsed, warnings
	}

	if parsed.Name == "" {
		warnings = append(warnings, Warning{
			Level:   "error",
			Code:    "MISSING_NAME",
			Message: "Frontmatter field 'name' is required",
			Line:    2,
		})
	} else {
		if !slugRegexp.MatchString(parsed.Name) {
			warnings = append(warnings, Warning{
				Level:   "error",
				Code:    "INVALID_NAME",
				Message: "Skill 'name' must be lowercase alphanumeric and hyphens only (1-64 chars)",
				Line:    2,
			})
		}
		if slug != "" && parsed.Name != slug {
			warnings = append(warnings, Warning{
				Level:   "warning",
				Code:    "NAME_SLUG_MISMATCH",
				Message: fmt.Sprintf("Frontmatter name %q differs from folder slug %q", parsed.Name, slug),
				Line:    2,
			})
		}
	}

	descLen := len([]rune(parsed.Description))
	if parsed.Description == "" {
		warnings = append(warnings, Warning{
			Level:   "error",
			Code:    "MISSING_DESCRIPTION",
			Message: "Frontmatter field 'description' is required so agents know when to trigger this skill",
			Line:    3,
		})
	} else if descLen < 15 {
		warnings = append(warnings, Warning{
			Level:   "warning",
			Code:    "SHORT_DESCRIPTION",
			Message: "Description is very short (<15 chars); clearly state what it does and when to use it",
			Line:    3,
		})
	} else if descLen > 1024 {
		warnings = append(warnings, Warning{
			Level:   "warning",
			Code:    "LONG_DESCRIPTION",
			Message: "Description exceeds 1024 chars and risks inflating agent initial prompt budgets",
			Line:    3,
		})
	}

	if parsed.Delivery != "" && parsed.Delivery != "local" && parsed.Delivery != "mcp-only" {
		warnings = append(warnings, Warning{
			Level:   "error",
			Code:    "INVALID_DELIVERY",
			Message: fmt.Sprintf("Invalid delivery %q; expected 'local' or 'mcp-only'", parsed.Delivery),
			Line:    4,
		})
	}

	bodyLines := strings.Split(strings.TrimRight(parsed.Body, "\n"), "\n")
	if len(bodyLines) > 500 {
		warnings = append(warnings, Warning{
			Level:   "warning",
			Code:    "BODY_TOO_LONG",
			Message: fmt.Sprintf("SKILL.md body has %d lines (>500 recommended); move bulky docs into references/", len(bodyLines)),
			Line:    parsed.BodyStartLine,
		})
	}

	if existingFiles != nil {
		for i, line := range strings.Split(parsed.Body, "\n") {
			matches := relLinkRegexp.FindAllStringSubmatch(line, -1)
			for _, m := range matches {
				rel := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(m[1], "./")))
				if !existingFiles[rel] {
					warnings = append(warnings, Warning{
						Level:   "warning",
						Code:    "BROKEN_REL_LINK",
						Message: fmt.Sprintf("Referenced relative file %q does not exist in skill bundle", rel),
						Line:    parsed.BodyStartLine + int32(i),
					})
				}
			}
		}
	}

	return parsed, warnings
}
