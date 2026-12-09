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
