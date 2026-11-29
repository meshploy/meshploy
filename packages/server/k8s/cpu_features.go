package k8s

import (
	"context"
	"fmt"
	"io"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

// Some images are built for newer processors than the machine they land on:
// MySQL 8.4 and other images based on Enterprise Linux 9 need x86-64-v2,
// MongoDB 5 and later needs AVX, ClickHouse checks for SSE4.2. On a machine
// without the feature the process stops the moment it starts, which reads as
// an ordinary crash loop. A virtual machine given a generic CPU model (QEMU's
// default "kvm64", or a provider's "Common KVM processor") is the usual case,
// since the physical processor underneath has the feature.

// MissingCPUFeature reads a container's exit code and the last lines it wrote,
// and names the CPU feature its image needed that the machine lacks; empty when
// the stop was something else.
func MissingCPUFeature(exitCode int32, output string) string {
	out := strings.ToLower(output)
	switch {
	case strings.Contains(out, "x86-64-v4") && strings.Contains(out, "support"):
		return "x86-64-v4"
	case strings.Contains(out, "x86-64-v3") && strings.Contains(out, "support"):
		return "x86-64-v3"
	case strings.Contains(out, "x86-64-v2") && strings.Contains(out, "support"):
		return "x86-64-v2"
	case strings.Contains(out, "with avx") || strings.Contains(out, "avx support"):
		return "AVX"
	case strings.Contains(out, "sse4.2") && (strings.Contains(out, "does not support") || strings.Contains(out, "instruction check")):
		return "SSE4.2"
	case strings.Contains(out, "illegal instruction") || exitCode == 132:
		// 132 is 128 + SIGILL: the processor refused an instruction.
		return "an instruction set newer than this processor's"
	}
	return ""
}

// CPUFeatureMessage says what happened and what to do about it, for a
// workload on node (empty when not known).
func CPUFeatureMessage(feature, node string) string {
	machine := "This machine's"
	if node != "" {
		machine = node + "'s"
	}
	return fmt.Sprintf("%s CPU lacks %s, which this image needs. Use a newer machine, an older image version, or on a VM set the CPU type to host.", machine, feature)
}

// LastOutput is the last lines a pod's container wrote: before its last
// restart when previous is set. Empty when they cannot be read.
func LastOutput(ctx context.Context, client kubernetes.Interface, namespace, pod string, previous bool, lines int64) string {
	if client == nil {
		return ""
	}
	limit := int64(16 << 10)
	rc, err := client.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
		Previous: previous, TailLines: &lines, LimitBytes: &limit,
	}).Stream(ctx)
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, _ := io.ReadAll(io.LimitReader(rc, limit))
	return string(b)
}
