package fakelinear

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"sort"
	"time"
)

// snapshot is what the state file holds: everything a restart must keep. The
// records of what clients did (ops, moves, posts) are for tests and are not
// kept.
type snapshot struct {
	Issues   []*Issue  `json:"issues"`
	Projects []Project `json:"projects"`
	Labels   []string  `json:"labels"`
	// Comments counts the comments made, for the next comment's ID.
	Comments int `json:"comments"`
}

// Open serves the state in the JSON file at path, which need not exist yet,
// and saves it there after every request.
func Open(path string) (*Server, error) {
	s := &Server{path: path, fatalf: func(string, ...any) {}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, s.save()
	}
	if err != nil {
		return nil, fmt.Errorf("read fakelinear state: %w", err)
	}
	if err := s.load(b); err != nil {
		return nil, fmt.Errorf("fakelinear state %s: %w", path, err)
	}
	s.saved = b
	return s, nil
}

// load replaces the state with a saved snapshot.
func (s *Server) load(b []byte) error {
	var snap snapshot
	if err := json.Unmarshal(b, &snap); err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	s.issues, s.projects, s.labels, s.comments = snap.Issues, snap.Projects, snap.Labels, snap.Comments
	s.lastComment = time.Time{}
	for _, i := range s.issues {
		if stateTypes[i.State] == "" {
			return fmt.Errorf("%s has unknown state %q", i.Identifier, i.State)
		}
		for _, c := range i.Comments {
			if c.CreatedAt.After(s.lastComment) {
				s.lastComment = c.CreatedAt
			}
		}
	}
	return nil
}

// commit ends a change: when it failed, or its state cannot be saved, the
// state goes back to the last one saved, so a retry does not repeat it. The
// caller holds s.mu.
func (s *Server) commit(err error) error {
	if s.path == "" {
		return err
	}
	if err == nil {
		err = s.save()
	}
	if err != nil {
		if lerr := s.load(s.saved); lerr != nil {
			return errors.Join(err, fmt.Errorf("restore fakelinear state: %w", lerr))
		}
	}
	return err
}

// save writes the state file, when there is one. The caller holds s.mu.
func (s *Server) save() error {
	if s.path == "" {
		return nil
	}
	snap := snapshot{Issues: nonNilSlice(s.issues), Projects: nonNilSlice(s.projects), Labels: nonNilSlice(s.labels), Comments: s.comments}
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("encode fakelinear state: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write fakelinear state: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return fmt.Errorf("write fakelinear state: %w", err)
	}
	s.saved = b
	return nil
}

func nonNilSlice[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// States is the team's workflow states, by name.
func States() []string {
	names := make([]string, 0, len(stateTypes))
	for name := range stateTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Info says which fake answers: its state file and process.
type Info struct {
	State string `json:"state"`
	PID   int    `json:"pid"`
}

// IssueEdit is a change to an issue through the control API. Empty fields are
// left alone; BlockedBy adds blockers.
type IssueEdit struct {
	State     string   `json:"state,omitempty"`
	Parent    string   `json:"parent,omitempty"`
	Project   string   `json:"project,omitempty"`
	BlockedBy []string `json:"blocked_by,omitempty"`
	Labels    []string `json:"labels,omitempty"`
}

// control is the API the fakelinear command drives, standing in for someone
// working in Linear:
//
//	GET  /fake/info                     the state file and PID: which fake this is
//	GET  /fake/issues                   every issue
//	POST /fake/issues                   add an Issue; the next identifier when it has none
//	POST /fake/issues/{id}              apply an IssueEdit
//	POST /fake/issues/{id}/comments     add a Comment
//	GET  /fake/projects                 every project
//	POST /fake/projects                 add a Project
//	POST /fake/labels                   add a label: {"name": "repo:x"}
func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fake/info", func(w http.ResponseWriter, _ *http.Request) {
		s.read(w, func() any { return Info{State: s.path, PID: os.Getpid()} })
	})
	mux.HandleFunc("GET /fake/issues", func(w http.ResponseWriter, _ *http.Request) {
		s.read(w, func() any {
			out := make([]Issue, 0, len(s.issues))
			for _, i := range s.issues {
				out = append(out, *i)
			}
			return out
		})
	})
	mux.HandleFunc("POST /fake/issues", func(w http.ResponseWriter, r *http.Request) {
		var in Issue
		s.replyWith(w, r, &in, func() (any, error) {
			if in.Parent != "" {
				p := s.issue(in.Parent)
				if p == nil {
					return nil, fmt.Errorf("fakelinear: no issue %s", in.Parent)
				}
				in.Parent = p.Identifier
			}
			for n, ref := range in.BlockedBy {
				b := s.issue(ref)
				if b == nil {
					return nil, fmt.Errorf("fakelinear: no issue %s", ref)
				}
				in.BlockedBy[n] = b.Identifier
			}
			if in.Project != "" {
				p := s.project(in.Project)
				if p == nil {
					return nil, fmt.Errorf("fakelinear: no project %s", in.Project)
				}
				in.Project = p.ID
			}
			i, err := s.addIssue(in)
			if err != nil {
				return nil, err
			}
			return *i, nil
		})
	})
	mux.HandleFunc("POST /fake/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in IssueEdit
		s.replyWith(w, r, &in, func() (any, error) { return s.edit(r.PathValue("id"), in) })
	})
	mux.HandleFunc("POST /fake/issues/{id}/comments", func(w http.ResponseWriter, r *http.Request) {
		var in Comment
		s.replyWith(w, r, &in, func() (any, error) {
			i := s.issue(r.PathValue("id"))
			if i == nil {
				return nil, fmt.Errorf("fakelinear: no issue %s", r.PathValue("id"))
			}
			if in.Body == "" {
				return nil, errors.New("fakelinear: a comment needs a body")
			}
			if in.Author == "" && !in.Mine && !in.Bot {
				in.Author = "Linear User"
			}
			return s.addComment(i, in), nil
		})
	})
	mux.HandleFunc("GET /fake/projects", func(w http.ResponseWriter, _ *http.Request) {
		s.read(w, func() any { return nonNilSlice(slices.Clone(s.projects)) })
	})
	mux.HandleFunc("POST /fake/projects", func(w http.ResponseWriter, r *http.Request) {
		var in Project
		s.replyWith(w, r, &in, func() (any, error) {
			if in.ID == "" || in.SlugID == "" || in.Name == "" {
				return nil, errors.New("fakelinear: a project needs an id, a slug_id and a name")
			}
			if s.project(in.ID) != nil || s.project(in.SlugID) != nil {
				return nil, fmt.Errorf("fakelinear: project %s already exists", in.SlugID)
			}
			s.projects = append(s.projects, in)
			return in, nil
		})
	})
	mux.HandleFunc("POST /fake/labels", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
		}
		s.replyWith(w, r, &in, func() (any, error) {
			if in.Name == "" {
				return nil, errors.New("fakelinear: a label needs a name")
			}
			s.addLabel(in.Name)
			return nonNilSlice(slices.Clone(s.labels)), nil
		})
	})
	mux.ServeHTTP(w, r)
}

func (s *Server) edit(id string, in IssueEdit) (any, error) {
	i := s.issue(id)
	if i == nil {
		return nil, fmt.Errorf("fakelinear: no issue %s", id)
	}
	if in.State != "" {
		if stateTypes[in.State] == "" {
			return nil, fmt.Errorf("fakelinear: unknown state %q; the team has %v", in.State, States())
		}
		i.State = in.State
	}
	if in.Parent != "" {
		p := s.issue(in.Parent)
		if p == nil {
			return nil, fmt.Errorf("fakelinear: no issue %s", in.Parent)
		}
		i.Parent = p.Identifier
	}
	if in.Project != "" {
		p := s.project(in.Project)
		if p == nil {
			return nil, fmt.Errorf("fakelinear: no project %s", in.Project)
		}
		i.Project = p.ID
	}
	for _, b := range in.BlockedBy {
		blocker := s.issue(b)
		if blocker == nil {
			return nil, fmt.Errorf("fakelinear: no issue %s", b)
		}
		if !slices.Contains(i.BlockedBy, blocker.Identifier) {
			i.BlockedBy = append(i.BlockedBy, blocker.Identifier)
		}
	}
	if in.Labels != nil {
		i.Labels = in.Labels
	}
	return *i, nil
}

// replyWith decodes the request's JSON body into in, then replies as reply does.
func (s *Server) replyWith(w http.ResponseWriter, r *http.Request, in any, f func() (any, error)) {
	if err := json.NewDecoder(r.Body).Decode(in); err != nil {
		http.Error(w, "fakelinear: "+err.Error(), http.StatusBadRequest)
		return
	}
	s.reply(w, f)
}

// reply runs the change f under the lock and commits it, then writes f's
// result as JSON or its error as a 400.
func (s *Server) reply(w http.ResponseWriter, f func() (any, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out, err := f()
	if err = s.commit(err); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, out)
}

// read writes what f reads under the lock as JSON.
func (s *Server) read(w http.ResponseWriter, f func() any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	writeJSON(w, f())
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
