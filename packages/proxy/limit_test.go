package proxy

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/proxy/cache"
)

// slowApp answers when it is let go, and counts how many it holds at once.
type slowApp struct {
	*httptest.Server
	now, most atomic.Int32
	letGo     chan struct{}
}

func newSlowApp(t *testing.T) *slowApp {
	a := &slowApp{letGo: make(chan struct{})}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := a.now.Add(1)
		defer a.now.Add(-1)
		for m := a.most.Load(); n > m && !a.most.CompareAndSwap(m, n); m = a.most.Load() {
		}
		<-a.letGo
		io.Copy(w, r.Body)
	}))
	t.Cleanup(a.Close)
	return a
}

func entryTo(srv *httptest.Server, service uuid.UUID, l *cache.Limit) cache.TargetEntry {
	addr := srv.Listener.Addr().(*net.TCPAddr)
	return cache.TargetEntry{TargetIP: "127.0.0.1", TargetPort: addr.Port, Path: "/", ServiceID: service, Limit: l}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

func (l *limiter) inLine(service uuid.UUID) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if q := l.services[service]; q != nil {
		return len(q.waiting)
	}
	return 0
}

// A service that takes two at once and lets three wait is never sent a third,
// answers the five in the end and turns the rest away, over both its
// hostnames together.
func TestAServiceTakesOnlySoManyRequests(t *testing.T) {
	app, id := newSlowApp(t), uuid.New()
	c := cache.New(nil, 0)
	limit := &cache.Limit{AtOnce: 2, Waiting: 3, WaitSecs: 20}
	c.Set("a.example.com", []cache.TargetEntry{entryTo(app.Server, id, limit)})
	c.Set("b.example.com", []cache.TargetEntry{entryTo(app.Server, id, limit)})
	h := NewHandler(c)
	front := httptest.NewServer(h)
	defer front.Close()

	send := func(host, accept string) *http.Response {
		req, _ := http.NewRequest("POST", front.URL, strings.NewReader("hello"))
		req.Host = host
		req.Header.Set("Accept", accept)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return &http.Response{Body: http.NoBody}
		}
		return res
	}
	var wg sync.WaitGroup
	var fine atomic.Int32
	for i := range 5 {
		wg.Go(func() {
			res := send([]string{"a.example.com", "b.example.com"}[i%2], "*/*")
			defer res.Body.Close()
			if b, _ := io.ReadAll(res.Body); res.StatusCode == 200 && string(b) == "hello" {
				fine.Add(1)
			}
		})
	}
	waitFor(t, "two running and three in line", func() bool { return app.now.Load() == 2 && h.limits.inLine(id) == 3 })

	res := send("a.example.com", "application/json")
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" || !strings.Contains(string(b), `"busy"`) {
		t.Errorf("one too many: %d %q %s", res.StatusCode, res.Header.Get("Retry-After"), b)
	}
	res = send("a.example.com", "text/html")
	b, _ = io.ReadAll(res.Body)
	if res.StatusCode != 503 || !strings.Contains(string(b), "<h1>Busy</h1>") || strings.Contains(string(b), "%!") {
		t.Errorf("one too many, a browser: %d %s", res.StatusCode, b)
	}
	close(app.letGo)
	wg.Wait()
	if fine.Load() != 5 || app.most.Load() != 2 {
		t.Errorf("%d answered of 5, at most %d at once", fine.Load(), app.most.Load())
	}
	h.limits.mu.Lock()
	defer h.limits.mu.Unlock()
	if len(h.limits.services) != 0 {
		t.Error("places are still held")
	}
}

// A wait ends when its time is up or its caller goes, and gives up its place
// in line; a raised limit lets those in line in.
func TestAWaitEnds(t *testing.T) {
	var l limiter
	id := uuid.New()
	one := cache.Limit{AtOnce: 1, Waiting: 1, WaitSecs: 1}
	leave, ok := l.enter(t.Context(), id, one)
	if !ok {
		t.Fatal("the first is not let in")
	}
	start := time.Now()
	if _, ok := l.enter(t.Context(), id, one); ok || time.Since(start) < 900*time.Millisecond {
		t.Error("it did not wait its second")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := l.enter(ctx, id, cache.Limit{AtOnce: 1, Waiting: 1, WaitSecs: 60}); ok || l.inLine(id) != 0 {
		t.Error("a caller that has gone keeps its place")
	}

	in := make(chan func(), 1)
	go func() {
		if leave, ok := l.enter(t.Context(), id, cache.Limit{AtOnce: 1, Waiting: 1, WaitSecs: 20}); ok {
			in <- leave
		}
	}()
	waitFor(t, "one in line", func() bool { return l.inLine(id) == 1 })
	third, ok := l.enter(t.Context(), id, cache.Limit{AtOnce: 3, Waiting: 0})
	if !ok {
		t.Fatal("the raised limit does not hold")
	}
	(<-in)()
	third()
	leave()
	if len(l.services) != 0 {
		t.Error("places are still held")
	}
}

// A place is given back when the app dies halfway or its caller hangs up.
func TestAPlaceIsGivenBackAfterABrokenAnswer(t *testing.T) {
	var mode atomic.Int32
	hanging := make(chan struct{}, 1)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 0: // promises more than it sends, then drops the connection
			w.Header().Set("Content-Length", "100")
			w.Write([]byte("half"))
			http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		case 1:
			hanging <- struct{}{}
			<-r.Context().Done()
		}
	}))
	defer app.Close()
	id := uuid.New()
	c := cache.New(nil, 0)
	c.Set("a.example.com", []cache.TargetEntry{entryTo(app, id, &cache.Limit{AtOnce: 1})})
	h := NewHandler(c)
	front := httptest.NewServer(h)
	defer front.Close()
	send := func(ctx context.Context) (int, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", front.URL, nil)
		req.Host = "a.example.com"
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		_, err = io.ReadAll(res.Body)
		return res.StatusCode, err
	}
	free := func() bool {
		h.limits.mu.Lock()
		defer h.limits.mu.Unlock()
		return len(h.limits.services) == 0
	}
	if _, err := send(t.Context()); err == nil {
		t.Error("half an answer passed as a whole one")
	}
	waitFor(t, "the place free after half an answer", free)

	mode.Store(1)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-hanging; cancel() }()
	send(ctx)
	waitFor(t, "the place free after the caller hung up", free)

	mode.Store(2)
	if code, err := send(t.Context()); code != 200 || err != nil {
		t.Errorf("after both: %d %v", code, err)
	}
}

// A caller still sending a large body when it is turned away reads the 503,
// through the edge in front of the proxy too.
func TestALargeUploadIsToldItIsBusy(t *testing.T) {
	app, id := newSlowApp(t), uuid.New()
	c := cache.New(nil, 0)
	c.Set("a.example.com", []cache.TargetEntry{entryTo(app.Server, id, &cache.Limit{AtOnce: 1})})
	back := httptest.NewServer(NewHandler(c))
	defer back.Close()
	u, _ := url.Parse(back.URL)
	edge := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) { pr.SetURL(u); pr.Out.Host = pr.In.Host }})
	defer edge.Close()
	defer close(app.letGo) // first, or the servers wait for the request it holds

	go func() {
		req, _ := http.NewRequest("GET", back.URL, nil)
		req.Host = "a.example.com"
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	waitFor(t, "one running", func() bool { return app.now.Load() == 1 })
	for range 20 {
		req, _ := http.NewRequest("POST", edge.URL, bytes.NewReader(make([]byte, 20<<20)))
		req.Host = "a.example.com"
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Body.Close(); res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
			t.Fatalf("%d", res.StatusCode)
		}
	}
}

// What people send an app and what it answers is never logged, whatever
// happens to the request.
func TestTheProxyLogsNothingOfARequest(t *testing.T) {
	const marker = "PRIVATE-7f3a91"
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(log.Default().Writer())

	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/broken" {
			w.Header().Set("Content-Length", "100000")
			w.Write(b)
			http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}
		w.Write(b)
	}))
	defer echo.Close()
	echo.Config.ErrorLog = log.New(io.Discard, "", 0)
	gone := httptest.NewServer(nil)
	c := cache.New(nil, 0)
	c.Set("up.example.com", []cache.TargetEntry{entryTo(echo, uuid.New(), nil)})
	c.Set("gone.example.com", []cache.TargetEntry{entryTo(gone, uuid.New(), nil)})
	c.Set("full.example.com", []cache.TargetEntry{entryTo(echo, uuid.New(), &cache.Limit{AtOnce: 0})})
	gone.Close()
	front := httptest.NewServer(NewHandler(c))
	defer front.Close()

	for _, to := range []string{"up/", "up/broken", "gone/", "full/", "nobody/"} {
		host, path, _ := strings.Cut(to, "/")
		req, _ := http.NewRequest("POST", front.URL+"/"+path+"?q="+marker, strings.NewReader("photo "+marker))
		req.Host = host + ".example.com"
		req.Header.Set("Authorization", "Bearer "+marker)
		req.Header.Set("Cookie", "s="+marker)
		if res, err := http.DefaultClient.Do(req); err == nil {
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if to == "up/" && string(b) != "photo "+marker {
				t.Errorf("the app was not reached: %s", b)
			}
		}
	}
	if !strings.Contains(logged.String(), "gone.example.com") {
		t.Fatalf("nothing was caught of the log: %q", logged.String())
	}
	if strings.Contains(logged.String(), marker) {
		t.Errorf("the log holds what was sent:\n%s", logged.String())
	}
}
