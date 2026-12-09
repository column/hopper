package main

import "testing"

func TestHTTPListenAddr(t *testing.T) {
	tests := []struct {
		name          string
		listen, owner string
		dev           bool
		want          string
		wantErr       bool
	}{
		{name: "no HTTP without --listen or --dev", want: ""},
		{name: "--listen with an owner", listen: "100.64.0.5:7467", owner: "ben@example.com", want: "100.64.0.5:7467"},
		{name: "--listen without an owner", listen: "100.64.0.5:7467", wantErr: true},
		{name: "--dev defaults to localhost", dev: true, want: devListenAddr},
		{name: "--dev on a loopback port", dev: true, listen: "127.0.0.1:9000", want: "127.0.0.1:9000"},
		{name: "--dev on localhost", dev: true, listen: "localhost:9000", want: "localhost:9000"},
		{name: "--dev refuses a tailnet address", dev: true, listen: "100.64.0.5:7467", wantErr: true},
		{name: "--dev refuses all interfaces", dev: true, listen: ":7467", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := httpListenAddr(tt.listen, tt.dev, tt.owner)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("got %q, want an error", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}
