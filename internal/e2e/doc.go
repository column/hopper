// Package e2e drives a real hopper daemon end to end: the built binary, a
// scratch home, port and tmux server, and the fake agent in place of a
// harness. Tests talk to it only through the CLI and the HTTP API, and assert
// on `hopper events`. They need tmux; `make proof` runs them and fails if any
// is skipped.
package e2e
