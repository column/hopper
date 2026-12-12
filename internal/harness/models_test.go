package harness

import (
	"slices"
	"testing"
)

func TestParseCodexModelsListsThePickersModelsInOrder(t *testing.T) {
	catalog := []byte(`{"models":[
		{"slug":"gpt-6.3-astra","visibility":"list","priority":2},
		{"slug":"gpt-6.2-sol","visibility":"list","priority":1},
		{"slug":"codex-auto-review","visibility":"hide","priority":13},
		{"slug":"gpt-6-luna","visibility":"list","priority":9}
	]}`)
	got, err := ParseCodexModels(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"gpt-6.2-sol", "gpt-6.3-astra", "gpt-6-luna"}; !slices.Equal(got, want) {
		t.Errorf("models = %v, want %v", got, want)
	}
}

func TestParseCodexModelsRefusesWhatIsNotACatalog(t *testing.T) {
	if _, err := ParseCodexModels([]byte("Usage: codex debug")); err == nil {
		t.Error("parsed text that is not JSON")
	}
}
