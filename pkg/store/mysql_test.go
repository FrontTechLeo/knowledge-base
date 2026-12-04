package store

import (
	"strings"
	"testing"
)

func TestSearchHelpers(t *testing.T) {
	if got := domainPrefix("guides"); got != "knowledge/guides/" {
		t.Fatalf("unexpected domainPrefix: %q", got)
	}
	if got := escapeLike(`a%b_c\d`); got != `a\%b\_c\\d` {
		t.Fatalf("unexpected escapeLike: %q", got)
	}
	doc := DocumentRow{
		Title:     "测试文档",
		Summary:   "摘要",
		ContentMD: "前面有很多文字，这里包含核心关键词 MySQL ngram 中文检索用于测试切片高亮生成逻辑。",
	}
	snip := buildSnippet(doc, "ngram")
	if !strings.Contains(snip, "ngram") {
		t.Fatalf("expected snippet to contain query, got %q", snip)
	}
}
