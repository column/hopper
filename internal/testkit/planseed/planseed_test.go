package planseed

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestSeedFillsAFreshStore(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	st, err := store.Open(ctx, filepath.Join(dir, "hopper.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := Seed(ctx, st, "scratch"); err != nil {
		t.Fatal(err)
	}
	tasks, err := st.ListTasks(ctx, store.TaskFilter{IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[store.TaskKind]int{}
	for _, tk := range tasks {
		kinds[tk.Kind]++
	}
	if kinds[store.TaskKindPlan] != 3 || kinds[store.TaskKindTask] != 6 {
		t.Errorf("seeded %v, want 3 plans (one a sub-plan) and 6 tickets with tasks", kinds)
	}
}
