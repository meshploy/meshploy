package join

import "testing"

// A machine is looked for by the name its join script registered.
func TestNodeName(t *testing.T) {
	for _, c := range []struct{ goos, host, want string }{
		{"windows", "DESKTOP-AB12CD", "desktop-ab12cd"},
		{"windows", "JOHN_PC", "john-pc"},
		{"windows", "W-", "w"},
		{"windows", "Büro", "b-ro"},
		{"windows", "__", "windows"},
		{"darwin", "Johns-MacBook-Pro.local", "johns-macbook-pro"},
		{"darwin", "", "mac"},
		{"linux", "Dev_Box.example.com", "dev-box"},
		{"linux", "fedora", "fedora"},
	} {
		if got := NodeName(c.goos, c.host); got != c.want {
			t.Errorf("NodeName(%q, %q) = %q, want %q", c.goos, c.host, got, c.want)
		}
	}
}
