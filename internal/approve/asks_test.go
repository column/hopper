package approve

import (
	"testing"

	"github.com/column/hopper/internal/site"
)

func TestBastionAskSaysWhatBenMustDo(t *testing.T) {
	tests := []struct {
		name            string
		status          site.BastionStatus
		queued, running int
		key, reason     string
	}{
		{"down with steps waiting", site.BastionStatus{State: site.BastionDown}, 4, 0, "start", "Start a bastion: 4 approved steps are waiting on it"},
		{"lost with a step still running", site.BastionStatus{State: site.BastionLost}, 0, 1, "reconnect", "Reconnect the bastion: 1 approved step is waiting on it"},
		{"starting, asking for the PIN", site.BastionStatus{State: site.BastionStarting, PINPrompt: "Enter PIN for key:"}, 4, 0, "pin",
			"Enter your YubiKey PIN: the bastion for 4 approved steps is waiting on it"},
		{"starting, asking for a touch", site.BastionStatus{State: site.BastionStarting, Message: "Confirm user presence for key ED25519-SK"}, 2, 0, "touch",
			"Touch your YubiKey: the bastion for 2 approved steps is waiting on it"},
		{"reconnecting a running step, asking for the PIN", site.BastionStatus{State: site.BastionStarting, PINPrompt: "Enter PIN for key:"}, 0, 1, "pin",
			"Enter your YubiKey PIN: the bastion for 1 approved step is waiting on it"},
		{"starting, waiting for ssh", site.BastionStatus{State: site.BastionStarting}, 2, 0, "", ""},
		{"up", site.BastionStatus{State: site.BastionUp}, 2, 0, "", ""},
		{"down with nothing waiting", site.BastionStatus{State: site.BastionDown}, 0, 0, "", ""},
		{"down with only a running step", site.BastionStatus{State: site.BastionDown}, 0, 1, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, reason := bastionAsk(tt.status, tt.queued, tt.running)
			if key != tt.key || reason != tt.reason {
				t.Errorf("got %q %q; want %q %q", key, reason, tt.key, tt.reason)
			}
		})
	}
}
