package k8s

import (
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// QuotaRefusal explains a Deployment whose pods the namespace's resource
// quota refuses to create, empty when it is not refused. No pod exists to
// carry an event, so the refusal is only on the Deployment, as its
// ReplicaFailure condition: without reading it a deploy waits out its whole
// deadline and then says nothing of why.
func QuotaRefusal(dep *appsv1.Deployment) string {
	for _, c := range dep.Status.Conditions {
		if c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue &&
			strings.Contains(c.Message, "exceeded quota") {
			return quotaMessage(c.Message)
		}
	}
	return ""
}

// quotaMessage turns Kubernetes' refusal, "... exceeded quota: q, requested:
// limits.memory=512Mi, used: limits.memory=3840Mi, limited:
// limits.memory=4Gi", into what ran out and by how much.
func quotaMessage(raw string) string {
	field := func(name string) map[string]string {
		out := map[string]string{}
		i := strings.Index(raw, name+": ")
		if i < 0 {
			return out
		}
		rest := raw[i+len(name)+2:]
		// The next field starts ", <word>: "; values hold no spaces.
		for _, part := range strings.Split(rest, ",") {
			part = strings.TrimSpace(part)
			k, v, ok := strings.Cut(part, "=")
			if !ok || strings.Contains(k, " ") {
				break
			}
			out[k] = v
		}
		return out
	}
	requested, used, limited := field("requested"), field("used"), field("limited")
	var parts []string
	for _, k := range sortedKeys(requested) {
		p := fmt.Sprintf("%s: needs %s", resourceName(k), requested[k])
		if l, ok := limited[k]; ok {
			p += fmt.Sprintf(", %s of %s already in use", orZero(used[k]), l)
		}
		parts = append(parts, p)
	}
	msg := "the project's resource quota has no room for this app's pods"
	if len(parts) > 0 {
		msg += " (" + strings.Join(parts, "; ") + ")"
	}
	return msg + ". A running version keeps its share until the new one is up. Stop or shrink another app, give this one less, or raise the quota"
}

func orZero(v string) string {
	if v == "" {
		return "0"
	}
	return v
}

func resourceName(k string) string {
	switch k {
	case "limits.memory", "requests.memory", "memory":
		return "memory"
	case "limits.cpu", "requests.cpu", "cpu":
		return "CPU"
	case "requests.storage":
		return "storage"
	case "persistentvolumeclaims":
		return "volumes"
	case "pods", "count/pods":
		return "pods"
	}
	return k
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
