package cmd

import (
	"bytes"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func resetOutput(t *testing.T, stdout, stderr, answer string) (string, []string, error) {
	t.Helper()
	orig := runtimeOutput
	t.Cleanup(func() { runtimeOutput = orig })
	var ran []string
	runtimeOutput = func(_, _ string, args ...string) ([]byte, error) {
		if args[1] == "ps" {
			return []byte("c1\n"), nil
		}
		ran = args
		if stderr != "" {
			return nil, &exec.ExitError{Stderr: []byte(stderr)}
		}
		return []byte(stdout), nil
	}
	var out bytes.Buffer
	err := resetTwoFactor(strings.NewReader(answer), &out, "docker", "Ada@example.com", false)
	return out.String(), ran, err
}

func TestResetTwoFactorAsksFirst(t *testing.T) {
	for _, answer := range []string{"", "n\n"} {
		if _, ran, err := resetOutput(t, "ada\n", "", answer); err != nil || ran != nil {
			t.Fatalf("answered %q: ran %v, %v", answer, ran, err)
		}
	}
	out, ran, err := resetOutput(t, "ada\n", "", "y\n")
	if err != nil || !strings.Contains(out, "ada") {
		t.Fatalf("%v: %s", err, out)
	}
	// The address is an argument of its own, never part of the script.
	if i := slices.Index(ran, "Ada@example.com"); i != len(ran)-1 {
		t.Fatalf("ran %q", ran)
	}
}

func TestResetTwoFactorSaysWhyNot(t *testing.T) {
	_, _, err := resetOutput(t, "", "2026/12/16 edition: community\nreset-2fa: no one here signs in with that address\n", "y\n")
	if err == nil || err.Error() != "no one here signs in with that address" {
		t.Fatalf("got %v", err)
	}
	// An API from before the command stops on the missing DATABASE_URL instead
	// of starting a second API in the container.
	_, _, err = resetOutput(t, "", "2026/12/16 config: missing required environment variables: [DATABASE_URL]\n", "y\n")
	if err == nil || !strings.Contains(err.Error(), "server-upgrade") {
		t.Fatalf("got %v", err)
	}
}

// An API whose database logger writes to stdout puts its lines before the name.
func TestResetTwoFactorNamesOnlyThePerson(t *testing.T) {
	stdout := "\n2026/12/16 22:01:07 /app/service/domain.go:88 record not found\n[0.412ms] [rows:0] SELECT * FROM \"domains\" WHERE is_primary = true LIMIT 1\n\"Ada\"\n"
	out, _, err := resetOutput(t, stdout, "", "y\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "record not found") || !strings.Contains(out, "off for \"Ada\".") {
		t.Fatalf("got %q", out)
	}
}
