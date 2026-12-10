package pr

import (
	"encoding/json"
	"slices"
	"testing"
)

// Bodies as the bots wrote them on column/column PRs.
const (
	linearLinkback = "<!-- linear-linkback -->\n<details>\n<summary><a href=\"https://linear.app/column-na/issue/ENG-1/x\">ENG-1 X</a>" +
		"</summary>\n<p>\n\nThe ticket.\n</p>\n</details>\n<!-- linear-review-link -->\n<p><a href=\"https://linear.app/r\">Review in Linear</a></p>\n"
	codexSummaryClean = "<!-- codex-pull-request-review-summary -->\n<!-- codex-review-state:v1 {\"code_review\":{\"commit_sha\":\"8a91e44\"," +
		"\"has_any_findings\":false,\"has_unresolved_findings\":false,\"status\":\"completed\"},\"security_review\":{\"commit_sha\":null," +
		"\"has_any_findings\":null,\"has_unresolved_findings\":null,\"status\":null}} -->\n\n<details>\n<summary><strong>Codex Review Summary" +
		"</strong>: ✅ Completed</summary>\n\n| Review | Status |\n| --- | --- |\n</details>"
	codexReceiptBody = "<!-- codex-review-receipt:v1 -->\n\n\n### 💡 Codex Review\n\nHere are some automated review suggestions for this pull request." +
		"\n\n**Reviewed commit:** `5e9b0c9d30`\n\n<details> <summary>ℹ️ About Codex in GitHub</summary>\n<br/>\n</details>"
	codexFindingBody = "**<sub><sub>![P2 Badge](https://img.shields.io/badge/P2-yellow?style=flat)</sub></sub>  Apply the rule to incoming transfers too**" +
		"\n\nThe incoming leg falls through to the UTC date.\n\nUseful? React with 👍 / 👎.\n\n<!-- codex-code-review-finding:v1 -->"
)

func codexSummary(state string) string {
	return "<!-- codex-pull-request-review-summary -->\n<!-- codex-review-state:v1 " + state + " -->\n\n<details></details>"
}

func TestCommentsTriageBots(t *testing.T) {
	type c = map[string]any
	comment := func(id int, author, body string) c {
		return c{"databaseId": id, "url": "u", "body": body, "createdAt": "2026-12-09T12:00:00Z", "author": c{"login": author}}
	}
	node := c{
		"author": c{"login": "ben"},
		"comments": c{"nodes": []c{
			comment(601, "linear-code", linearLinkback),
			comment(602, "chatgpt-codex-connector", codexSummaryClean),
			comment(603, "chatgpt-codex-connector", codexSummary(`{"code_review":{"has_any_findings":true,"status":"completed"}}`)),
			comment(604, "chatgpt-codex-connector", codexSummary(`{"code_review":{"has_any_findings":null,"status":"in_progress"}}`)),
			comment(605, "chatgpt-codex-connector", codexSummary(`{"code_review":{"has_any_findings":false,"status":"completed"},`+
				`"security_review":{"has_any_findings":true,"status":"completed"}}`)),
			comment(606, "alice", "Can this reuse the cursor?"),
			comment(607, "alice", "Keep `<!-- linear-linkback -->` out of the template."),
		}},
		"reviews": c{"nodes": []c{
			{"databaseId": 501, "url": "u", "state": "COMMENTED", "body": codexReceiptBody, "submittedAt": "2026-12-09T12:01:00Z",
				"author":   c{"login": "chatgpt-codex-connector"},
				"comments": c{"totalCount": 1, "nodes": []c{comment(701, "chatgpt-codex-connector", codexFindingBody)}}},
			{"databaseId": 502, "url": "u", "state": "COMMENTED", "body": codexReceiptBody, "submittedAt": "2026-12-09T12:02:00Z",
				"author":   c{"login": "chatgpt-codex-connector"},
				"comments": c{"totalCount": 3, "nodes": []c{}}},
		}},
	}
	raw, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	var n prNode
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatal(err)
	}
	var got []Comment
	for _, cm := range n.comments("ben") {
		cm.At = cm.At.UTC()
		got = append(got, cm)
	}
	want := []string{
		"comment:602 Codex quiet Codex: no findings",
		"comment:606 alice loud Can this reuse the cursor?",
		"comment:607 alice loud Keep `<!-- linear-linkback -->` out of the template.",
		"review_comment:701 Codex loud P2: Apply the rule to incoming transfers too\n\nThe incoming leg falls through to the UTC date.",
		"review:502 chatgpt-codex-connector loud (3 more line comments in this review on GitHub)",
	}
	var lines []string
	for _, cm := range got {
		loud := "loud"
		if cm.Quiet {
			loud = "quiet"
		}
		lines = append(lines, cm.ID+" "+cm.Author+" "+loud+" "+cm.Body)
	}
	if !slices.Equal(lines, want) {
		t.Errorf("comments =\n%q\nwant\n%q", lines, want)
	}
}
