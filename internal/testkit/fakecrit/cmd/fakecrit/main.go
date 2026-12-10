// Command fakecrit is the crit stand-in fakecrit.Build compiles.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type comment struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Path      string `json:"path,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Side      string `json:"side,omitempty"`
	Quote     string `json:"quote,omitempty"`
	Body      string `json:"body"`
	Round     int    `json:"review_round"`
	Resolved  bool   `json:"resolved,omitempty"`
}

type state struct {
	Round    int       `json:"round"`
	Comments []comment `json:"comments"`
	// Stopped is crit stop: the running client ends without Ben finishing.
	Stopped bool `json:"stopped"`
}

var mu sync.Mutex

func main() {
	dir := os.Getenv("FAKECRIT_DIR")
	if dir == "" {
		fail("FAKECRIT_DIR is not set")
	}
	cwd, _ := os.Getwd()
	sum := sha256.Sum256([]byte(cwd))
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+".json")
	logArgs(dir, cwd)

	args := os.Args[1:]
	switch {
	case len(args) > 0 && args[0] == "status":
		st := load(path)
		print(map[string]any{"round": st.Round})
	case len(args) > 0 && args[0] == "comments":
		var open []comment
		for _, c := range load(path).Comments {
			if !c.Resolved {
				open = append(open, c)
			}
		}
		if open == nil {
			open = []comment{}
		}
		print(open)
	case len(args) > 0 && args[0] == "stop":
		mu.Lock()
		st := load(path)
		st.Stopped = true
		save(path, st)
		mu.Unlock()
	case len(args) > 0 && args[0] == "comment":
		resolve(path, args[1:])
	default:
		serve(path, args)
	}
}

func serve(path string, args []string) {
	for _, a := range args {
		if a == "--allow-unauthenticated-network" {
			fail("fakecrit refuses --allow-unauthenticated-network")
		}
	}
	if os.Getenv("CRIT_ALLOW_UNAUTHENTICATED_NETWORK") != "" || (os.Getenv("CRIT_HOST") != "" && os.Getenv("CRIT_HOST") != "127.0.0.1") {
		fail("fakecrit refuses an environment that puts it on the network")
	}
	st := load(path)
	st.Round++
	st.Stopped = false
	save(path, st)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fail(err.Error())
	}
	done := make(chan struct{})
	var once sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<!doctype html><title>Crit</title><h1>fake crit</h1><p>round %d</p>", load(path).Round)
	})
	mux.HandleFunc("POST /api/file/comments", func(w http.ResponseWriter, r *http.Request) {
		var c comment
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		st := load(path)
		c.ID = fmt.Sprintf("c_%d", len(st.Comments)+1)
		c.Path = r.URL.Query().Get("path")
		c.Round = st.Round
		if c.Scope == "" {
			c.Scope = "line"
		}
		st.Comments = append(st.Comments, c)
		save(path, st)
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(c)
	})
	mux.HandleFunc("POST /api/finish", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "finished"})
		once.Do(func() { close(done) })
	})
	go func() { _ = http.Serve(ln, mux) }()
	fmt.Fprintf(os.Stderr, "Started crit daemon at http://localhost:%d (session fake%d, PID %d)\n", ln.Addr().(*net.TCPAddr).Port, st.Round, os.Getpid())
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			time.Sleep(50 * time.Millisecond)
			open := 0
			for _, c := range load(path).Comments {
				if !c.Resolved {
					open++
				}
			}
			fmt.Fprintf(os.Stderr, "approved: %t\n", open == 0)
			fmt.Println("Review finished.")
			return
		case <-tick.C:
			if load(path).Stopped {
				fmt.Fprintln(os.Stderr, "approved: false")
				return
			}
		}
	}
}

// resolve answers "comment --reply-to <id> --resolve <body>".
func resolve(path string, args []string) {
	if len(args) != 4 || args[0] != "--reply-to" || args[2] != "--resolve" {
		fail("fakecrit comment takes --reply-to <id> --resolve <body>")
	}
	mu.Lock()
	defer mu.Unlock()
	st := load(path)
	for i := range st.Comments {
		if st.Comments[i].ID == args[1] {
			st.Comments[i].Resolved = true
			save(path, st)
			return
		}
	}
	fail("no comment " + args[1])
}

func logArgs(dir, cwd string) {
	f, err := os.OpenFile(filepath.Join(dir, "argv.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fail(err.Error())
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s\n", cwd, strings.Join(os.Args[1:], " "))
}

func load(path string) state {
	var st state
	data, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func save(path string, st state) {
	data, _ := json.Marshal(st)
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		fail(err.Error())
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		fail(err.Error())
	}
}

func print(v any) {
	_ = json.NewEncoder(os.Stdout).Encode(v)
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "fakecrit: "+msg)
	os.Exit(2)
}
