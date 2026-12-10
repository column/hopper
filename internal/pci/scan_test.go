package pci

import (
	"strings"
	"testing"
)

func TestScan(t *testing.T) {
	for _, c := range []struct {
		name, text, want string
	}{
		{"visa", "pan=4111111111111111 ok", "a card number"},
		{"amex 15", "x 378282246310005\n", "a card number"},
		{"19 digits", "6011000990139424000 ", ""},
		{"19 digit luhn", "4111111111111111110", "a card number"},
		{"13 digit luhn", "4222222222222", "a card number"},
		{"spaced groups", "card 4111 1111 1111 1111 seen", "a card number"},
		{"dashed groups", "4111-1111-1111-1111", "a card number"},
		{"start of text", "5555555555554444", "a card number"},
		{"luhn fails", "4111111111111112", ""},
		{"12 digits", "411111111111", ""},
		{"20 digit id", "41111111111111111110", ""},
		{"mixed separators", "4111 1111-1111 1111", "a card number"},
		{"grouped luhn fails", "4111 1111 1111 1112", ""},
		{"after a grouped miss", "4111 1111 1111 1112,4111 1111 1111 1111", "a card number"},
		{"inside a longer chain", "1234 4111 1111 1111 1111", "a card number"},
		{"amex groups", "3782 822463 10005", "a card number"},
		{"date and time", "2026-12-09 19 42 16 512", ""},
		{"timestamp", "2026-12-09T18:26:56.123456789Z", ""},
		{"unix nanos", "1765329416123456789", ""},
		{"aws account id", "767828725818", ""},
		{"access key", `"AccessKeyId": "AKIAIOSFODNN7EXAMPLE"`, "an AWS access key ID"},
		{"session key", "ASIAY34FZKBOKMUTVV7A", "an AWS access key ID"},
		{"role id is not a key", `"RoleId": "AROAY34FZKBOKMUTVV7AA"`, ""},
		{"longer word", "XAKIAIOSFODNN7EXAMPLEX", ""},
		{"pem", "-----BEGIN RSA PRIVATE KEY-----\nMIIE", "a PEM block"},
		{"pem cert", "-----BEGIN CERTIFICATE-----", "a PEM block"},
		{"pem end", "Zm9v\n-----END RSA PRIVATE KEY-----\n", "a PEM block"},
		{"bearer", "Authorization: Bearer abcdefghijklmnopqrstuvwx", "a bearer token"},
		{"bearer lower", "bearer abcdefghijklmnop1234", "a bearer token"},
		{"jwt", "token: eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJzeXN0ZW0ifQ.c2lnbmF0dXJlLXNpZ25hdHVyZQ", "a bearer token"},
		{"kubectl get pods", "NAME READY STATUS RESTARTS AGE\napi-5d8f9c7b4-x2k9q 1/1 Running 0 5d\n", ""},
		{"kubectl top", "ip-10-0-1-23.ec2.internal 250m 12% 1024Mi 15%\n", ""},
		{"word bearer", "the bearer of bad news", ""},
		{"empty", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, hit := Scan(c.text)
			if got != c.want || hit != (c.want != "") {
				t.Errorf("Scan(%q) = %q, %v; want %q", c.text, got, hit, c.want)
			}
		})
	}
}

func TestTheScannerSeesTheWholeStream(t *testing.T) {
	long := strings.Repeat("TUlJRXBBSUJBQUtDQVFFQXlz", 400) + "\n"
	for _, c := range []struct {
		name   string
		writes []string
		want   string
	}{
		{"a key longer than any summary", []string{"-----BEGIN RSA PRIVATE KEY-----\n", long, long, long}, "a PEM block"},
		{"a card split across writes", []string{"pan=4111 1111", " 1111 1111\n"}, "a card number"},
		{"a token split across writes", []string{strings.Repeat("ok\n", 2000) + "Authorization: Bea", "rer abcdefghijklmnopqrstuvwx"}, "a bearer token"},
		{"a card started at the end of a long write", []string{strings.Repeat("x", 5000) + "4111 1111", " 1111 1111\n"}, "a card number"},
		{"a long number cut by the window", []string{"x12345678901234" + "4111111111111111" + strings.Repeat("y", 4080), "\nok\n"}, ""},
		{"a timestamp split where its start passes Luhn", []string{"17653294161234", "56789\n"}, ""},
		{"a card at the very end", []string{"pan=4111111111111111"}, "a card number"},
		{"a key ID split where its start is a key", []string{"AKIAIOSFODNN7EXAMPLE", "X\n"}, ""},
		{"a long clean stream", []string{strings.Repeat("node-1 Ready 5d 12345678901234567890\n", 500)}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var s Scanner
			for _, w := range c.writes {
				if n, err := s.Write([]byte(w)); n != len(w) || err != nil {
					t.Fatalf("Write = %d, %v", n, err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			got, hit := s.Found()
			if got != c.want || hit != (c.want != "") {
				t.Errorf("Found = %q, %v; want %q", got, hit, c.want)
			}
		})
	}
}
