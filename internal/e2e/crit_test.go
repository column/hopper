package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestReviewInCrit: v on Ben's review card has the daemon run crit on the
// box's loopback in the task's worktree, and hopper up forwards a laptop
// port to it. Ben's comment and Finish Review reach the coder as a thread on
// the card's diff; in the next round, finishing with no comments approves.
func TestReviewInCrit(t *testing.T) {
	origin := gitorigin.New(t)
	worktrees := filepath.Join(t.TempDir(), "worktrees")
	critState := t.TempDir()
	d := startDaemonWith(t, setup{rules: reviewRoundsRules(), env: []string{"FAKECRIT_DIR=" + critState}, config: fmt.Sprintf(`worktrees_dir: %q
default_repo: hopper
repos:
  hopper: {path: %q}
`, worktrees, origin.Clone)})
	l := startPageLaptop(t, d)

	task := d.queueTask("e2e: review in crit")
	card, _ := d.card(task, 1)
	var review struct {
		URL  string `json:"url"`
		Card string `json:"card"`
	}
	l.page("POST", "/api/tasks/"+task+"/crit", nil, &review)
	if review.Card != card.ID || !strings.HasPrefix(review.URL, "http://localhost:") {
		t.Fatalf("crit review = %+v, want card %s on a laptop port of localhost", review, card.ID)
	}
	if page := fetch(t, review.URL); !strings.Contains(page, "fake crit") || !strings.Contains(page, "round 1") {
		t.Fatalf("crit through the forward: %q", page)
	}
	post := func(path, body string) {
		t.Helper()
		resp, err := http.Post(strings.TrimSuffix(review.URL, "/")+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			t.Fatalf("POST %s: %s", path, resp.Status)
		}
	}
	post("/api/file/comments?path=feature.txt", `{"body":"Call it z.","start_line":1,"end_line":1,"quote":"y","side":"new"}`)
	post("/api/finish", "")

	second, diff := d.card(task, 2)
	if second.ID == card.ID || !strings.Contains(diff, "+z") {
		t.Errorf("round 2 card %s diff:\n%s", second.ID, diff)
	}
	prompts := d.coderPrompts(task)
	sent := prompts[len(prompts)-1]
	if !strings.HasPrefix(sent, "Ben reviewed your work (round 1)") || !strings.Contains(sent, "on feature.txt, line 1 of the new file:\n> y\nCall it z.") {
		t.Errorf("the coder was sent:\n%s", sent)
	}
	var detail struct {
		Threads []thread `json:"threads"`
	}
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	if len(detail.Threads) != 1 || detail.Threads[0].DocID != card.Payload.Items[0].DocID ||
		len(detail.Threads[0].Comments) != 2 || detail.Threads[0].Comments[1].Body != "Renamed it to z." {
		t.Errorf("threads = %+v, want Ben's crit comment on the card's diff, answered", detail.Threads)
	}

	l.page("POST", "/api/tasks/"+task+"/crit", nil, &review)
	if review.Card != second.ID || !strings.Contains(fetch(t, review.URL), "round 2") {
		t.Fatalf("round 2 crit review = %+v", review)
	}
	post("/api/finish", "")
	d.waitFor("the coder to be sent to open the PR", func() bool {
		prompts := d.coderPrompts(task)
		return strings.Contains(prompts[len(prompts)-1], "Ben approved the diff for")
	})

	argv, err := os.ReadFile(filepath.Join(critState, "argv.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argv), "--base-branch "+origin.Head(origin.Clone, "origin/HEAD")+" --host 127.0.0.1 --no-open") ||
		!strings.Contains(string(argv), "comment --reply-to c_1 --resolve ") || strings.Contains(string(argv), "unauthenticated") {
		t.Errorf("crit was run as:\n%s", argv)
	}
}
