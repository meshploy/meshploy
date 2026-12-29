package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

var wsUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true }, // ticket auth is enforced below
}

// TerminalTicketOutput carries a single-use ticket for a WebSocket upgrade.
type TerminalTicketOutput struct {
	Body struct {
		Ticket    string    `json:"ticket"`
		ExpiresAt time.Time `json:"expires_at"`
	}
}

// TerminalTicketInput names what the ticket opens a terminal on: a service of
// a project, or a machine.
type TerminalTicketInput struct {
	Body struct {
		ProjectID string `json:"project_id,omitempty" doc:"The project, or level, of the service"`
		NodeID    string `json:"node_id,omitempty" doc:"The machine, instead of a project"`
	}
}

// registerTerminalRoutes mounts the ticket exchange. The WebSocket endpoints
// themselves are raw routes (see RegisterRaw) because they hijack the
// connection; this one is an ordinary authenticated request, so it goes through
// the normal Huma pipeline and inherits bearer auth.
func (h *Handler) registerTerminalRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "create-terminal-ticket",
		Method:      http.MethodPost,
		Path:        "/api/v1/terminal/ticket",
		Summary:     "Mint a single-use ticket for a terminal WebSocket",
		Description: "Browsers cannot set headers on a WebSocket handshake, so the " +
			"terminal endpoints authenticate with a short-lived single-use ticket " +
			"passed in the query string instead of the session token. It opens a " +
			"terminal in the project, or on the machine, it was made for.",
		Tags:     []string{"Terminal"},
		Security: []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *TerminalTicketInput) (*TerminalTicketOutput, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		// Asked here, not at the handshake: a WebSocket cannot ask to confirm.
		rule, id := openServiceTerminal, in.Body.ProjectID
		if in.Body.NodeID != "" {
			rule, id = openNodeTerminal, in.Body.NodeID
		}
		target, err := parseUUID(id)
		if err != nil {
			return nil, err
		}
		if err := h.allow(ctx, rule, target); err != nil {
			return nil, err
		}
		tok, exp, err := h.svc.Tickets.Mint(userID, target)
		if err != nil {
			return nil, huma.Error500InternalServerError("mint ticket: " + err.Error())
		}
		out := &TerminalTicketOutput{}
		out.Body.Ticket = tok
		out.Body.ExpiresAt = exp
		return out, nil
	})
}

// wsUserFromTicket redeems the single-use ticket in the query string and
// returns the user it identifies. param is the one of the URL's ids the ticket
// was made for.
//
// A browser's WebSocket handshake cannot carry headers, so the credential sits
// in the URL, and URLs are logged. Never put the session JWT there: a ticket
// is single-use and lives for TicketTTL, so the logged copy is inert.
//
// Redeeming only establishes identity. Every caller must still authorize the
// specific org and resource afterwards.
func (h *Handler) wsUserFromTicket(w http.ResponseWriter, r *http.Request, param string) (uuid.UUID, bool) {
	userID, target, ok := h.svc.Tickets.Redeem(r.URL.Query().Get("ticket"))
	if id, err := uuid.Parse(chi.URLParam(r, param)); !ok || err != nil || id != target {
		http.Error(w, "invalid or expired ticket", http.StatusUnauthorized)
		return uuid.Nil, false
	}
	// Membership first: to someone of another organization, a 404 for an id
	// that is not there would tell which ids are.
	orgID, err := uuid.Parse(chi.URLParam(r, "orgId"))
	if err == nil {
		_, err = h.svc.Orgs.MemberRole(r.Context(), orgID, userID)
	}
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return uuid.Nil, false
	}
	if h.refusePath(w, r) {
		return uuid.Nil, false
	}
	return userID, true
}

// resizeQueue feeds terminal resize events into the K8s SPDY executor.
type resizeQueue struct {
	ch chan remotecommand.TerminalSize
}

func (q *resizeQueue) Next() *remotecommand.TerminalSize {
	size, ok := <-q.ch
	if !ok {
		return nil
	}
	return &size
}

// NodeTerminal upgrades the HTTP connection to WebSocket and streams an
// interactive root shell on the target worker node via a K8s privileged pod.
// Authenticated by a single-use ticket passed as the `ticket` query parameter,
// obtained from POST /api/v1/terminal/ticket.
//
// Protocol:
//   - Client → Server text message: JSON {"type":"resize","cols":N,"rows":N}
//   - Client → Server binary message: raw stdin bytes
//   - Server → Client binary message: raw stdout/stderr bytes
func (h *Handler) NodeTerminal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	userID, ok := h.wsUserFromTicket(w, r, "nodeId")
	if !ok {
		return
	}

	// ── Load node ────────────────────────────────────────────────────────────
	orgIDStr := chi.URLParam(r, "orgId")
	nodeIDStr := chi.URLParam(r, "nodeId")

	orgID, err := uuid.Parse(orgIDStr)
	if err != nil {
		http.Error(w, "invalid orgId", http.StatusBadRequest)
		return
	}
	nodeID, err := uuid.Parse(nodeIDStr)
	if err != nil {
		http.Error(w, "invalid nodeId", http.StatusBadRequest)
		return
	}

	// A shell on a node is administrative by nature: it is root on the host, so
	// it reaches every container that node runs and every secret projected into
	// them, around whatever the project permissions say. Membership alone used
	// to be enough, which made every member an administrator of the machines.
	if err := h.enforceAdminRole(ctx, orgID, userID); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	node, err := h.svc.Nodes.Get(ctx, nodeID)
	if err != nil || node.OrganizationID != orgID {
		http.Error(w, "node not found", http.StatusNotFound)
		return
	}

	// ── Block gateway node ────────────────────────────────────────────────────
	if node.K3sRole == "server" {
		http.Error(w, "terminal not available on gateway nodes", http.StatusForbidden)
		return
	}

	// ── K8s availability check ────────────────────────────────────────────────
	if h.svc.K8s == nil {
		http.Error(w, "kubernetes not available", http.StatusServiceUnavailable)
		return
	}

	// ── Resolve K8s node name ─────────────────────────────────────────────────
	k8sNodeName, err := appk8s.ResolveK8sNodeName(ctx, h.svc.K8s, node.TailscaleIP, node.Name)
	if err != nil {
		http.Error(w, fmt.Sprintf("node not in k8s cluster: %v", err), http.StatusUnprocessableEntity)
		return
	}

	// ── Create shell pod ──────────────────────────────────────────────────────
	podName := fmt.Sprintf("meshploy-shell-%s", strings.ReplaceAll(nodeID.String()[:8], "-", ""))
	// Best-effort delete any leftover pod from a previous session.
	h.svc.Cluster.CloseNodeShell(context.Background(), podName)

	startCtx, cancel := context.WithTimeout(ctx, 30_000_000_000) // 30s
	defer cancel()

	if _, err := h.svc.Cluster.OpenNodeShell(startCtx, k8sNodeName, podName); err != nil {
		http.Error(w, fmt.Sprintf("create shell pod: %v", err), http.StatusInternalServerError)
		return
	}
	defer h.svc.Cluster.CloseNodeShell(context.Background(), podName)

	if err := appk8s.WaitForPodRunning(startCtx, h.svc.K8s, podName); err != nil {
		http.Error(w, fmt.Sprintf("pod not ready: %v", err), http.StatusInternalServerError)
		return
	}

	// ── Upgrade WebSocket ─────────────────────────────────────────────────────
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("terminal: ws upgrade: %v", err)
		return
	}
	defer conn.Close()

	// ── Build K8s exec request ────────────────────────────────────────────────
	sizeQ := &resizeQueue{ch: make(chan remotecommand.TerminalSize, 4)}
	defer close(sizeQ.ch)

	req := h.svc.K8s.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(podName).
		Namespace("kube-system").
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: "shell",
			// chroot into host filesystem → real root shell on the node, starting at /root
			Command: []string{"chroot", "/host", "bash", "-c", "cd /root && exec bash -l"},
			Stdin:   true,
			Stdout:  true,
			Stderr:  true,
			TTY:     true,
		}, scheme.ParameterCodec)

	restCfg := h.svc.Cluster.RestConfig()
	executor, err := remotecommand.NewSPDYExecutor(restCfg, "POST", req.URL())
	if err != nil {
		conn.WriteMessage(websocket.TextMessage, []byte("error: "+err.Error()))
		return
	}

	// ── Bridge WebSocket ↔ exec ───────────────────────────────────────────────
	// execCtx is cancelled the moment the WebSocket reader exits (client closed
	// tab / browser). This unblocks StreamWithContext so the deferred CloseNodeShell
	// fires even though gorilla hijacks the connection and r.Context() is never
	// cancelled by the HTTP server.
	execCtx, execCancel := context.WithCancel(ctx)
	defer execCancel()

	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()

	var wsMu sync.Mutex
	writeWS := func(data []byte) {
		wsMu.Lock()
		defer wsMu.Unlock()
		conn.WriteMessage(websocket.BinaryMessage, data)
	}

	// WebSocket → stdin (+ resize handling)
	go func() {
		defer stdinW.Close()
		defer execCancel() // unblock StreamWithContext when WS closes
		for {
			msgType, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if msgType == websocket.TextMessage {
				var ev struct {
					Type string `json:"type"`
					Cols uint16 `json:"cols"`
					Rows uint16 `json:"rows"`
				}
				if json.Unmarshal(msg, &ev) == nil && ev.Type == "resize" {
					select {
					case sizeQ.ch <- remotecommand.TerminalSize{Width: ev.Cols, Height: ev.Rows}:
					default:
					}
				}
			} else {
				stdinW.Write(msg)
			}
		}
	}()

	// stdout/stderr → WebSocket
	stdoutR, stdoutW := io.Pipe()
	go func() {
		defer stdoutR.Close()
		buf := make([]byte, 4096)
		for {
			n, err := stdoutR.Read(buf)
			if n > 0 {
				writeWS(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	err = executor.StreamWithContext(execCtx, remotecommand.StreamOptions{
		Stdin:             stdinR,
		Stdout:            stdoutW,
		Stderr:            stdoutW, // merge stderr into stdout for the terminal
		Tty:               true,
		TerminalSizeQueue: sizeQ,
	})
	if err != nil {
		log.Printf("terminal: stream ended: %v", err)
	}
}

// podShell opens bash where the image has it, sh otherwise. An exec that fails
// ends sh there and then, so bash is looked for first.
const podShell = "export TERM=xterm-256color; command -v bash >/dev/null && exec bash -l; exec sh -l"

// ServiceTerminal upgrades the HTTP connection to WebSocket and streams an
// interactive shell inside an existing service pod via K8s exec.
// Authenticated by a single-use ticket passed as the `ticket` query parameter,
// obtained from POST /api/v1/terminal/ticket.
//
// Protocol is identical to NodeTerminal (resize JSON + binary stdin/stdout).
func (h *Handler) ServiceTerminal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	userID, ok := h.wsUserFromTicket(w, r, "projectId")
	if !ok {
		return
	}

	orgIDStr := chi.URLParam(r, "orgId")
	projectIDStr := chi.URLParam(r, "projectId")
	serviceIDStr := chi.URLParam(r, "serviceId")
	podName := chi.URLParam(r, "podName")

	orgID, err := uuid.Parse(orgIDStr)
	if err != nil {
		http.Error(w, "invalid orgId", http.StatusBadRequest)
		return
	}
	projectID, err := uuid.Parse(projectIDStr)
	if err != nil {
		http.Error(w, "invalid projectId", http.StatusBadRequest)
		return
	}
	serviceID, err := uuid.Parse(serviceIDStr)
	if err != nil {
		http.Error(w, "invalid serviceId", http.StatusBadRequest)
		return
	}

	// Authorize the service itself, not merely membership of the org named in
	// the URL. Checking only MemberRole(orgID, userID) let any member of any org
	// exec into any other org's container: the service was then loaded by ID
	// alone and the namespace taken from ITS project, so the orgId path segment
	// never had to match the target. ActionUpdate rather than ActionView because
	// a shell inside the container is not a read-only capability.
	if err := h.svc.Permissions.CheckAccess(ctx, orgID, userID, serviceID,
		db.ResourceService, db.ActionUpdate, &projectID); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if h.svc.K8s == nil {
		http.Error(w, "kubernetes not available", http.StatusServiceUnavailable)
		return
	}

	namespace, containerName, err := h.svc.Workloads.GetK8sInfo(ctx, serviceID)
	if err != nil {
		http.Error(w, "service not found", http.StatusNotFound)
		return
	}

	// podName arrives from the URL and is passed straight to K8s exec, so it
	// must be confirmed to belong to this service rather than merely to exist
	// in the namespace.
	pods, err := appk8s.ListServicePods(ctx, h.svc.K8s, namespace, containerName)
	if err != nil {
		http.Error(w, "list pods: "+err.Error(), http.StatusInternalServerError)
		return
	}
	podOK := false
	for _, p := range pods {
		if p.Name == podName {
			podOK = true
			break
		}
	}
	if !podOK {
		http.Error(w, "pod not found for this service", http.StatusNotFound)
		return
	}

	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("service-terminal: ws upgrade: %v", err)
		return
	}
	defer conn.Close()

	sizeQ := &resizeQueue{ch: make(chan remotecommand.TerminalSize, 4)}
	defer close(sizeQ.ch)

	req := h.svc.K8s.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(podName).
		Namespace(namespace).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: containerName,
			Command:   []string{"sh", "-c", podShell},
			Stdin:     true,
			Stdout:    true,
			Stderr:    true,
			TTY:       true,
		}, scheme.ParameterCodec)

	restCfg := h.svc.Cluster.RestConfig()
	executor, err := remotecommand.NewSPDYExecutor(restCfg, "POST", req.URL())
	if err != nil {
		conn.WriteMessage(websocket.TextMessage, []byte("error: "+err.Error()))
		return
	}

	execCtx, execCancel := context.WithCancel(ctx)
	defer execCancel()

	stdinR, stdinW := io.Pipe()
	defer stdinW.Close()

	var wsMu sync.Mutex
	writeWS := func(data []byte) {
		wsMu.Lock()
		defer wsMu.Unlock()
		conn.WriteMessage(websocket.BinaryMessage, data)
	}

	go func() {
		defer stdinW.Close()
		defer execCancel()
		for {
			msgType, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if msgType == websocket.TextMessage {
				var ev struct {
					Type string `json:"type"`
					Cols uint16 `json:"cols"`
					Rows uint16 `json:"rows"`
				}
				if json.Unmarshal(msg, &ev) == nil && ev.Type == "resize" {
					select {
					case sizeQ.ch <- remotecommand.TerminalSize{Width: ev.Cols, Height: ev.Rows}:
					default:
					}
				}
			} else {
				stdinW.Write(msg)
			}
		}
	}()

	stdoutR, stdoutW := io.Pipe()
	go func() {
		defer stdoutR.Close()
		buf := make([]byte, 4096)
		for {
			n, err := stdoutR.Read(buf)
			if n > 0 {
				writeWS(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()

	err = executor.StreamWithContext(execCtx, remotecommand.StreamOptions{
		Stdin:             stdinR,
		Stdout:            stdoutW,
		Stderr:            stdoutW,
		Tty:               true,
		TerminalSizeQueue: sizeQ,
	})
	if err != nil {
		log.Printf("service-terminal: stream ended: %v", err)
	}
}
