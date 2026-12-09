package tailscale

import (
	"slices"
	"testing"
)

func TestParseWhoIs(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		want    Identity
		wantErr bool
	}{
		{
			name: "a user's own node",
			out:  `{"Node":{"ID":1,"Name":"laptop.tail.ts.net.","User":7},"UserProfile":{"ID":7,"LoginName":"ben@example.com","DisplayName":"Ben"}}`,
			want: Identity{LoginName: "ben@example.com"},
		},
		{
			name: "a tagged node",
			out:  `{"Node":{"ID":2,"Tags":["tag:devbox"]},"UserProfile":{"LoginName":"tagged-devices"}}`,
			want: Identity{LoginName: "tagged-devices", Tags: []string{"tag:devbox"}},
		},
		{name: "no user profile", out: `{"Node":{"ID":3}}`, wantErr: true},
		{name: "not JSON", out: `peer not found`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWhoIs([]byte(tt.out))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("got %+v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if got.LoginName != tt.want.LoginName || !slices.Equal(got.Tags, tt.want.Tags) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			if got.Tagged() != (len(tt.want.Tags) > 0) {
				t.Errorf("Tagged() = %t", got.Tagged())
			}
		})
	}
}

func TestParseIPv4(t *testing.T) {
	tests := []struct {
		out     string
		want    string
		wantErr bool
	}{
		{out: "100.101.162.48\n", want: "100.101.162.48"},
		{out: "", wantErr: true},
		{out: "fd7a:115c:a1e0::df4d:a231\n", wantErr: true},
		{out: "no current Tailscale IPs; state: Stopped\n", wantErr: true},
	}
	for _, tt := range tests {
		got, err := parseIPv4([]byte(tt.out))
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("parseIPv4(%q) = %q, %v; want %q, error %v", tt.out, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestParseSelf(t *testing.T) {
	got, err := parseSelf([]byte(`{"BackendState":"Running","Self":{"HostName":"devbox","DNSName":"devbox.tail.ts.net.","Tags":["tag:ben-devbox"]}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.BackendState != "Running" || got.DNSName != "devbox.tail.ts.net" || !slices.Equal(got.Tags, []string{"tag:ben-devbox"}) {
		t.Errorf("got %+v", got)
	}
}
