package group

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing-box/adapter"
	ob "github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/urltest"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/service"
	"github.com/sagernet/sing/service/pause"
)

type batchManager struct {
	adapter.OutboundManager
	entries map[string]adapter.Outbound
}

func (m *batchManager) Outbound(tag string) (adapter.Outbound, bool) {
	p, ok := m.entries[tag]
	return p, ok
}

type batchLeaf struct {
	ob.Adapter
	addr  string
	count atomic.Int32
}

func (f *batchLeaf) DialContext(ctx context.Context, network string, dst M.Socksaddr) (net.Conn, error) {
	f.count.Add(1)
	return (&net.Dialer{}).DialContext(ctx, "tcp", f.addr)
}
func (f *batchLeaf) ListenPacket(context.Context, M.Socksaddr) (net.PacketConn, error) {
	panic("unexpected UDP")
}

type batchFixture struct {
	ctx     context.Context
	m       *batchManager
	history *urltest.HistoryStorage
	server  *httptest.Server
	mu      sync.Mutex
	paths   map[string]int
	active  atomic.Int32
	max     atomic.Int32
}

func newBatchFixture(t *testing.T) *batchFixture {
	f := &batchFixture{m: &batchManager{entries: map[string]adapter.Outbound{}}, paths: map[string]int{}}
	f.ctx = pause.WithDefaultManager(context.Background())
	f.history = urltest.NewHistoryStorage()
	f.ctx = service.ContextWithPtr(f.ctx, f.history)
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active := f.active.Add(1)
		defer f.active.Add(-1)
		for old := f.max.Load(); active > old && !f.max.CompareAndSwap(old, active); old = f.max.Load() {
		}
		f.mu.Lock()
		f.paths[r.URL.Path]++
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(f.server.Close)
	return f
}
func (f *batchFixture) leaf(tag string) *batchLeaf {
	x := &batchLeaf{Adapter: ob.NewAdapter(C.TypeSOCKS, tag, []string{N.NetworkTCP}, nil), addr: f.server.Listener.Addr().String()}
	f.m.entries[tag] = x
	return x
}
func (f *batchFixture) selector(tag string, members ...adapter.Outbound) *Selector {
	tags := make([]string, len(members))
	for i, p := range members {
		tags[i] = p.Tag()
	}
	x := &Selector{Adapter: ob.NewAdapter(C.TypeSelector, tag, nil, tags), tags: tags}
	if len(members) > 0 {
		x.selected.Store(members[0])
	}
	f.m.entries[tag] = x
	return x
}
func (f *batchFixture) urlGroup(t *testing.T, tag, path string, members ...adapter.Outbound) *URLTest {
	t.Helper()
	g, err := NewURLTestGroup(f.ctx, f.m, log.NewNOPFactory().Logger(), members, f.server.URL+path, time.Minute, 0, time.Hour, false, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	tags := make([]string, len(members))
	for i, p := range members {
		tags[i] = p.Tag()
	}
	x := &URLTest{Adapter: ob.NewAdapter(C.TypeURLTest, tag, []string{N.NetworkTCP}, tags), group: g}
	f.m.entries[tag] = x
	return x
}
func TestBatchNestedSelectorAndURLTest(t *testing.T) {
	f := newBatchFixture(t)
	a := f.leaf("a")
	b := f.leaf("b")
	c := f.leaf("c")
	innerSelector := f.selector("inner-selector", a, b)
	nested := f.urlGroup(t, "nested", "/inner", innerSelector)
	outerSelector := f.selector("outer-selector", nested, c)
	callbacks := 0
	got := URLTestOutbounds(f.ctx, f.m, f.history, log.NewNOPFactory().Logger(), []adapter.Outbound{outerSelector}, f.server.URL+"/outer", time.Minute, true, func(bool) { callbacks++ })
	for _, tag := range []string{"a", "b", "c", "nested", "inner-selector", "outer-selector"} {
		if _, ok := got[tag]; !ok {
			t.Errorf("missing %s: %v", tag, got)
		}
	}
	for _, p := range []*batchLeaf{a, b, c} {
		if n := p.count.Load(); n != 1 {
			t.Errorf("%s: %d dials", p.Tag(), n)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.paths["/inner"] != 4 || f.paths["/outer"] != 2 {
		t.Errorf("paths: %v", f.paths)
	}
	if callbacks != 1 {
		t.Errorf("callback count = %d", callbacks)
	}
	if nested.group.selectedOutboundTCP.Load() == nil {
		t.Error("nested selection not updated")
	}
}
func TestBatchDedupAndFreshHistory(t *testing.T) {
	f := newBatchFixture(t)
	a := f.leaf("a")
	sel := f.selector("sel", a)
	members := []adapter.Outbound{sel, a, sel}
	run := func(force bool) map[string]adapter.URLTestResult {
		return URLTestOutbounds(f.ctx, f.m, f.history, log.NewNOPFactory().Logger(), members, f.server.URL, time.Hour, force, nil)
	}
	run(true)
	if n := a.count.Load(); n != 1 {
		t.Fatalf("initial count %d", n)
	}
	run(false)
	if n := a.count.Load(); n != 1 {
		t.Fatalf("fresh history count %d", n)
	}
	run(true)
	if n := a.count.Load(); n != 2 {
		t.Fatalf("forced count %d", n)
	}
}
func TestBatchSelectorCycleTraversal(t *testing.T) {
	f := newBatchFixture(t)
	a := f.leaf("a")
	x := f.selector("x", a)
	f.selector("y", x)
	x.tags = []string{"y", "a"}
	got := URLTestOutbounds(f.ctx, f.m, f.history, log.NewNOPFactory().Logger(), []adapter.Outbound{x}, f.server.URL, time.Minute, true, nil)
	if a.count.Load() != 1 || len(got) != 3 {
		t.Fatalf("dials=%d results=%v", a.count.Load(), got)
	}
}
func TestBatchConcurrencyAndFinalCallback(t *testing.T) {
	f := newBatchFixture(t)
	var members []adapter.Outbound
	for i := 0; i < 23; i++ {
		members = append(members, f.leaf(fmt.Sprint(i)))
	}
	callbacks := 0
	got := URLTestOutbounds(f.ctx, f.m, f.history, log.NewNOPFactory().Logger(), members, f.server.URL, time.Minute, true, func(bool) { callbacks++ })
	if len(got) != 23 || callbacks != 3 {
		t.Errorf("results=%d callbacks=%d", len(got), callbacks)
	}
	if n := f.max.Load(); n > 10 || n < 2 {
		t.Errorf("concurrent probes=%d", n)
	}
}

// A nested URLTest owns a separate batch and may have a different URL. Forced
// probes are therefore intentionally not deduplicated across those scopes.
func TestBatchNestedScopesForce(t *testing.T) {
	f := newBatchFixture(t)
	a := f.leaf("a")
	inner := f.urlGroup(t, "inner", "/inner", a)
	URLTestOutbounds(f.ctx, f.m, f.history, log.NewNOPFactory().Logger(), []adapter.Outbound{inner, a}, f.server.URL+"/outer", time.Minute, true, nil)
	if n := a.count.Load(); n != 2 {
		t.Fatalf("forced independent scopes: got %d dials", n)
	}
}

func TestBatchFailureHistory(t *testing.T) {
	f := newBatchFixture(t)
	a := f.leaf("bad")
	a.addr = "127.0.0.1:0"
	sel := f.selector("sel", a)
	got := URLTestOutbounds(f.ctx, f.m, f.history, log.NewNOPFactory().Logger(), []adapter.Outbound{sel}, f.server.URL, time.Minute, true, nil)
	if got["bad"].Err == "" || f.history.LoadURLTestHistory("bad") == nil || f.history.LoadURLTestHistory("bad").Err == "" {
		t.Fatalf("missing failure history: %v", got)
	}
}

func TestBatchCancelInflightPreservesHistory(t *testing.T) {
	f := newBatchFixture(t)
	f.server.Close()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	defer f.server.Close()
	a := f.leaf("a")
	f.history.StoreURLTestHistory("a", &adapter.URLTestHistory{Time: time.Now(), Delay: 42})
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan map[string]adapter.URLTestResult, 1)
	go func() {
		done <- URLTestOutbounds(ctx, f.m, f.history, log.NewNOPFactory().Logger(), []adapter.Outbound{a}, f.server.URL, time.Minute, true, nil)
	}()
	<-entered
	cancel()
	select {
	case result := <-done:
		if _, ok := result["a"]; ok {
			t.Errorf("cancelled result published: %v", result)
		}
	case <-time.After(time.Second):
		t.Error("cancelled batch did not return")
	}
	close(release)
	if h := f.history.LoadURLTestHistory("a"); h == nil || h.Err != "" || h.Delay != 42 {
		t.Errorf("history changed: %#v", h)
	}
}
