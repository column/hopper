package brief

import "github.com/column/hopper/internal/validate"

const (
	GoalLimit    = 200
	StatusLimit  = 600
	MaxDone      = 7
	DoneLimit    = 120
	MaxNext      = 3
	NextLimit    = 120
	MaxDecided   = 7
	DecidedLimit = 160
)

type Fields struct {
	Goal    string   `json:"goal"`
	Status  string   `json:"status"`
	Done    []string `json:"done"`
	Next    []string `json:"next"`
	Decided []string `json:"decided"`
}

func (f Fields) Validate() error {
	checks := []error{
		validate.Text("goal", f.Goal, GoalLimit),
		validate.Text("status", f.Status, StatusLimit),
		validate.List("done item", f.Done, 0, MaxDone, DoneLimit),
		validate.List("next step", f.Next, 0, MaxNext, NextLimit),
		validate.List("decision", f.Decided, 0, MaxDecided, DecidedLimit),
	}
	for _, err := range checks {
		if err != nil {
			return err
		}
	}
	return nil
}
