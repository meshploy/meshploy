package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	appk8s "github.com/meshploy/packages/server/k8s"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// IntentPrefix is where the API asks for the pods that reach the host. The
// paths under it, and their bodies, are what appk8s.AgentDriver sends.
const IntentPrefix = appk8s.IntentPrefix

// pruneTimeout bounds one image cleanup.
const pruneTimeout = 90 * time.Second

// shellName is the only name a node terminal's pod may take.
var shellName = regexp.MustCompile(`^meshploy-shell-[a-z0-9]{1,40}$`)

// errRefused is a request the agent will not carry out; its text is the
// reason.
type errRefused struct{ reason string }

func (e errRefused) Error() string { return e.reason }

func (a *Agent) serveIntent(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), IntentPrefix)
	if host, ok := strings.CutPrefix(rest, "host/"); ok {
		a.serveHost(w, r, host)
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, IntentPrefix), "/"), "/")
	ctx := r.Context()
	var (
		out  any
		what string
		err  error
	)
	switch {
	case r.Method == http.MethodPost && len(parts) == 1 && parts[0] == "builds":
		what, err = a.build(ctx, r.Body)
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "nodes" && parts[2] == "prune":
		var n int
		n, err = a.prune(ctx, parts[1])
		out, what = appk8s.PruneResult{Removed: n}, "the image cleanup on "+parts[1]
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "nodes" && parts[2] == "builder":
		var started bool
		started, err = a.keepBuilder(ctx, parts[1])
		out, what = appk8s.KeepBuilderResult{Started: started}, "keeping the builder on "+parts[1]
	case r.Method == http.MethodPost && len(parts) == 4 && parts[0] == "nodes" && parts[2] == "shells":
		out, err = a.openShell(ctx, parts[1], parts[3])
		what = "the node terminal on " + parts[1]
	case r.Method == http.MethodPost && len(parts) == 2 && parts[0] == "k3s" && parts[1] == "join-tokens":
		out, what, err = a.mintJoinToken(ctx, r.Body)
	case r.Method == http.MethodDelete && len(parts) == 2 && parts[0] == "shells":
		what, err = a.closeShell(ctx, parts[1])
	case r.Method == http.MethodDelete && len(parts) == 2 && parts[0] == "nodes":
		what, err = a.removeNode(ctx, parts[1])
	default:
		a.refuseIntent(w, r, http.StatusNotFound, "no such request")
		return
	}
	var refused errRefused
	switch {
	case errors.As(err, &refused):
		a.refuseIntent(w, r, http.StatusForbidden, refused.reason)
		return
	case err != nil:
		a.logf("FAIL  %s %s: %v", r.Method, r.URL.Path, err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	a.logf("DO    %s %s: %s", r.Method, r.URL.Path, what)
	w.Header().Set("Content-Type", "application/json")
	if out == nil {
		out = map[string]string{"done": what}
	}
	json.NewEncoder(w).Encode(out)
}

func (a *Agent) refuseIntent(w http.ResponseWriter, r *http.Request, status int, reason string) {
	a.logf("DENY  %s %s: %s", r.Method, r.URL.Path, reason)
	http.Error(w, "the cluster agent refused this: "+reason, status)
}

// build starts a build from the API's inputs. The builder is the agent's:
// whatever image the API names is replaced, so the API chooses what is
// built, never what builds it.
func (a *Agent) build(ctx context.Context, body io.Reader) (string, error) {
	var p appk8s.BuildJobParams
	dec := json.NewDecoder(io.LimitReader(body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return "", errRefused{"a build whose inputs cannot be read: " + err.Error()}
	}
	if a.builds.Image == "" {
		return "", errRefused{"builds, which this cluster agent is not set up to run"}
	}
	if p.JobName == "" || p.Namespace == "" {
		return "", errRefused{"a build without a name or namespace"}
	}
	if !a.facts.Managed(p.Namespace) {
		return "", errRefused{fmt.Sprintf("a build in namespace %q, which Meshploy did not create", p.Namespace)}
	}
	asked := p.Image
	p.Image = a.builds.Image
	if err := appk8s.CreateBuildJob(ctx, a.cs, p); err != nil {
		return "", err
	}
	if asked != "" && asked != p.Image {
		return fmt.Sprintf("build %s/%s, with the agent's builder (%s named)", p.Namespace, p.JobName, asked), nil
	}
	return fmt.Sprintf("build %s/%s", p.Namespace, p.JobName), nil
}

func (a *Agent) prune(ctx context.Context, node string) (int, error) {
	if _, err := a.cs.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{}); err != nil {
		if k8serrors.IsNotFound(err) {
			return 0, errRefused{"a cleanup on " + node + ", which is not in this cluster"}
		}
		return 0, err
	}
	return appk8s.PruneNodeImages(ctx, a.cs, node, pruneTimeout)
}

// keepBuilder keeps the agent's own builder on a node of this cluster: the
// API says where, never what.
func (a *Agent) keepBuilder(ctx context.Context, node string) (bool, error) {
	if a.builds.Image == "" {
		return false, errRefused{"keeping a builder, which this cluster agent is not set up to run"}
	}
	if _, err := a.cs.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{}); err != nil {
		if k8serrors.IsNotFound(err) {
			return false, errRefused{"keeping the builder on " + node + ", which is not in this cluster"}
		}
		return false, err
	}
	return appk8s.KeepBuilder(ctx, a.cs, node, a.builds.Image)
}

// removeNode takes a worker out of the cluster, which the API asks for once
// the machine has left the mesh. Never the server: that is the machine the
// agent runs on, and the cluster itself.
func (a *Agent) removeNode(ctx context.Context, name string) (string, error) {
	n, err := a.cs.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return "removing node " + name + ", which was already gone", nil
	}
	if err != nil {
		return "", err
	}
	if isServer(n) {
		return "", errRefused{"removing " + name + ", the cluster's server"}
	}
	if err := a.cs.CoreV1().Nodes().Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !k8serrors.IsNotFound(err) {
		return "", err
	}
	return "removing node " + name, nil
}

// isServer is whether a node runs the cluster's control plane, as k3s labels
// its servers.
func isServer(n *corev1.Node) bool {
	for _, l := range []string{"node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/master"} {
		if v, ok := n.Labels[l]; ok && v != "false" {
			return true
		}
	}
	return false
}

func (a *Agent) openShell(ctx context.Context, node, name string) (*corev1.Pod, error) {
	if !shellName.MatchString(name) {
		return nil, errRefused{"a node terminal named " + name}
	}
	if !a.timeNow().Before(a.facts.TerminalApprovedUntil()) {
		return nil, errRefused{"the node terminal, which the machine's owner has not approved"}
	}
	if _, err := a.cs.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{}); err != nil {
		if k8serrors.IsNotFound(err) {
			return nil, errRefused{"a node terminal on " + node + ", which is not in this cluster"}
		}
		return nil, err
	}
	return appk8s.CreateShellPod(ctx, a.cs, node, name)
}

// closeShell removes a node terminal's pod. One already gone is closed.
func (a *Agent) closeShell(ctx context.Context, name string) (string, error) {
	if !shellName.MatchString(name) {
		return "", errRefused{"closing a pod named " + name}
	}
	if _, err := a.cs.CoreV1().Pods("kube-system").Get(ctx, name, metav1.GetOptions{}); k8serrors.IsNotFound(err) {
		return "the node terminal " + name + ", already closed", nil
	}
	if !a.facts.Shell(name) {
		return "", errRefused{"pod " + name + " is not a node terminal"}
	}
	appk8s.DeleteShellPod(ctx, a.cs, name)
	return "closing the node terminal " + name, nil
}
