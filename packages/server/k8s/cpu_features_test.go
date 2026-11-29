package k8s

import (
	"strings"
	"testing"
)

// The messages images print when the processor lacks what they were built
// for, as they print them.
func TestMissingCPUFeature(t *testing.T) {
	cases := []struct {
		exit   int32
		output string
		want   string
	}{
		{1, "Fatal glibc error: CPU does not support x86-64-v2\n", "x86-64-v2"},
		{1, "WARNING: MongoDB 5.0+ requires a CPU with AVX support, and your current system does not appear to have that!\n", "AVX"},
		{1, "Instruction check fail. The CPU does not support SSE4.2 instruction set.\n", "SSE4.2"},
		{132, "", "an instruction set newer than this processor's"},
		{139, "/docker-entrypoint.sh: line 9: 7 Illegal instruction (core dumped)\n", "an instruction set newer than this processor's"},
		{1, "Error: connect ECONNREFUSED 10.43.0.12:5432\n", ""},
		{137, "", ""},
	}
	for _, c := range cases {
		if got := MissingCPUFeature(c.exit, c.output); got != c.want {
			t.Errorf("exit %d %q: got %q, want %q", c.exit, c.output, got, c.want)
		}
	}
	msg := CPUFeatureMessage("x86-64-v2", "node-1")
	for _, want := range []string{"x86-64-v2", "node-1", "older image version", "CPU type to host"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q: %s", want, msg)
		}
	}
	if strings.ContainsAny(msg, "—–;") {
		t.Errorf("message has a dash or semicolon: %s", msg)
	}
}
