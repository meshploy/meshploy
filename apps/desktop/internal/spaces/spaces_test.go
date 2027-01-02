package spaces

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreKeepsSpacesAndTokensApart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	office, err := s.Add(Space{Name: "Office box", Kind: KindFound, APIURL: "https://192.168.1.20/", ConsoleURL: "https://192.168.1.20"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(Space{Name: "Acme", Kind: KindAddress, APIURL: "https://api.acme.example"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SignedIn(office.ID, "mcli-secret", "org-1"); err != nil {
		t.Fatal(err)
	}

	// Read back from disk, as the next start does.
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	list := again.List()
	if len(list) != 2 || list[0].Name != "Office box" {
		t.Fatalf("found installs come first: %+v", list)
	}
	if list[0].APIURL != "https://192.168.1.20" || list[0].OrgID != "org-1" {
		t.Errorf("saved: %+v", list[0])
	}
	if again.Token(office.ID) != "mcli-secret" {
		t.Error("the token was not kept")
	}

	// The list never carries a credential; the tokens are the user's alone.
	b, _ := os.ReadFile(filepath.Join(dir, listFile))
	if strings.Contains(string(b), "mcli-secret") {
		t.Error("the list holds a token")
	}
	if fi, _ := os.Stat(filepath.Join(dir, tokensFile)); fi.Mode().Perm() != 0o600 {
		t.Errorf("tokens file mode %v", fi.Mode().Perm())
	}

	// Finding the same install again updates it, keeping its sign-in.
	same, err := again.Add(Space{Name: "Office box (renamed)", Kind: KindFound, APIURL: "https://192.168.1.20"})
	if err != nil || same.ID != office.ID || again.Token(office.ID) == "" || len(again.List()) != 2 {
		t.Errorf("re-adding: %+v %v", same, err)
	}

	if err := again.Remove(office.ID); err != nil || again.Token(office.ID) != "" || len(again.List()) != 1 {
		t.Errorf("removing: %v", err)
	}
}

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"meshbox.local":                    "https://meshbox.local",
		" https://console.acme.dev/login ": "https://console.acme.dev",
		"192.168.1.20:8443":                "https://192.168.1.20:8443",
		"http://10.0.0.5/":                 "http://10.0.0.5",
	}
	for in, want := range cases {
		if got, err := Normalize(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://x", "://"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTransportRefusesAnUnreadableCA(t *testing.T) {
	if rt, err := Transport(""); rt != nil || err != nil {
		t.Errorf("no CA: %v %v", rt, err)
	}
	if _, err := Transport("not a certificate"); err == nil {
		t.Error("garbage accepted as a CA")
	}
}

// Accounts on one account plane are told apart by who signed in: the same
// account signed in again merges into its entry, another stays its own.
func TestAdoptAccounts(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cloud := Space{Name: "Meshploy Cloud", Kind: KindAccount, APIURL: "https://app.meshploy.com", ConsoleURL: "https://app.meshploy.com"}
	a, _ := s.Add(cloud)
	_ = s.SignedInAccount(a.ID, "a1", "r1", "c1", "http://127.0.0.1:1/callback")
	if id, err := s.Add(cloud); err != nil || id.ID == a.ID {
		t.Fatalf("a second account entry was not its own: %v", err)
	}
	if got, _ := s.Adopt(a.ID, "acc-1", "one@example.com"); got != a.ID {
		t.Fatalf("adopted into %s", got)
	}

	// Another account: its own entry.
	list := s.List()
	b := list[len(list)-1]
	if b.ID == a.ID {
		b = list[0]
	}
	_ = s.SignedInAccount(b.ID, "b1", "rb", "c1", "")
	if got, _ := s.Adopt(b.ID, "acc-2", "two@example.com"); got != b.ID || len(s.List()) != 2 {
		t.Fatalf("a different account merged: %s, %d entries", got, len(s.List()))
	}

	// The first account signed in again from a new entry: the sign-in moves
	// to its entry, and the new one goes.
	c, _ := s.Add(cloud)
	_ = s.SignedInAccount(c.ID, "a2", "r2", "c1", "")
	if got, _ := s.Adopt(c.ID, "acc-1", "one@example.com"); got != a.ID {
		t.Fatalf("the same account was not merged: %s", got)
	}
	if len(s.List()) != 2 || s.Token(a.ID) != "a2" || s.RefreshToken(a.ID) != "r2" || s.Token(c.ID) != "" {
		t.Fatalf("entries %d, tokens %q %q %q", len(s.List()), s.Token(a.ID), s.RefreshToken(a.ID), s.Token(c.ID))
	}
	got, _ := s.Get(a.ID)
	if got.Email != "one@example.com" {
		t.Fatalf("email %q", got.Email)
	}
}

// A domain typed alone leads to its console; what is not a domain does not.
func TestConsoleOf(t *testing.T) {
	for base, want := range map[string]string{
		"https://example.com":         "https://console.example.com",
		"https://console.example.com": "",
		"https://api.example.com":     "",
		"https://192.168.1.5":         "",
		"https://example.com:8443":    "",
		"https://meshbox":             "",
	} {
		if got := ConsoleOf(base); got != want {
			t.Errorf("ConsoleOf(%q) = %q, want %q", base, got, want)
		}
	}
}
