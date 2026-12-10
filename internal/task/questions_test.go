package task

import (
	"testing"
	"time"
)

func TestFoldQuestions(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 9, 12, m, 0, 0, time.UTC) }
	got := FoldQuestions([]QuestionChange{
		{Kind: QuestionAsked, ID: "q-1", Text: "Why?", MessageID: "m-1", At: at(0)},
		{Kind: QuestionAnswered, ID: "q-9", Text: "never asked", At: at(1)},
		{Kind: QuestionAsked, ID: "q-2", Text: "How?", MessageID: "m-2", At: at(2)},
		{Kind: QuestionReminded, ID: "q-1", At: at(3)},
		{Kind: QuestionAnswered, ID: "q-1", Text: "Because.", At: at(4)},
		{Kind: QuestionAnswered, ID: "q-1", Text: "Because, in full.", At: at(5)},
		{Kind: QuestionAsked, ID: "q-2", Text: "asked twice", At: at(6)},
	})
	want := []Question{
		{ID: "q-1", Text: "Why?", AskedAt: at(0), Answer: "Because, in full.", AnsweredAt: at(5), MessageID: "m-1", Reminded: true},
		{ID: "q-2", Text: "How?", AskedAt: at(2), MessageID: "m-2"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("question %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if !got[0].Answered() || got[1].Answered() {
		t.Errorf("answered = %t, %t; want true, false", got[0].Answered(), got[1].Answered())
	}
}
