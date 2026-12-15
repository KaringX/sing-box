package group

import (
	"context"
	"io"
	"maps"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alitto/pond"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/gofree" //karing
	"github.com/sagernet/sing-box/common/interrupt"
	"github.com/sagernet/sing-box/common/urltest"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/batch"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/x/list"
	"github.com/sagernet/sing/service"
	"github.com/sagernet/sing/service/pause"
)

func RegisterURLTest(registry *outbound.Registry) {
	outbound.Register[option.URLTestOutboundOptions](registry, C.TypeURLTest, NewURLTest)
}

var (
	_ adapter.OutboundGroup           = (*URLTest)(nil)
	_ adapter.InterfaceUpdateListener = (*URLTest)(nil)
	_ adapter.Referrer                = (*URLTest)(nil)
)

type URLTest struct {
	outbound.Adapter
	ctx                          context.Context
	outbound                     adapter.OutboundManager
	logger                       log.ContextLogger
	tags                         []string
	link                         string
	interval                     time.Duration
	tolerance                    uint16
	idleTimeout                  time.Duration
	group                        *URLTestGroup
	checkAccess                  sync.Mutex
	interruptExternalConnections bool
	defaultTag                   string        //karing
	selectedHealthCheckInterval  time.Duration //karing
	reTestIfNetworkUpdate        bool          //karing
	skipTest                     bool          //karing
}

func NewURLTest(ctx context.Context, router adapter.Router, logger log.ContextLogger, tag string, options option.URLTestOutboundOptions) (adapter.Outbound, error) {
	outbound := &URLTest{
		Adapter:                      outbound.NewAdapter(C.TypeURLTest, tag, []string{N.NetworkTCP, N.NetworkUDP}, options.Outbounds),
		ctx:                          ctx,
		outbound:                     service.FromContext[adapter.OutboundManager](ctx),
		logger:                       logger,
		tags:                         options.Outbounds,
		link:                         options.URL,
		interval:                     time.Duration(options.Interval),
		tolerance:                    options.Tolerance,
		idleTimeout:                  time.Duration(options.IdleTimeout),
		interruptExternalConnections: options.InterruptExistConnections,
		defaultTag:                   options.Default,                                    //karing
		selectedHealthCheckInterval:  time.Duration(options.SelectedHealthCheckInterval), //karing
		reTestIfNetworkUpdate:        options.ReTestIfNetworkUpdate,                      //karing
		skipTest:                     options.SkipTest,                                   //karing
	}
	if len(outbound.tags) == 0 {
		return nil, E.New("missing tags")
	}
	if len(options.Default) > 0 && !slices.Contains(outbound.tags, options.Default) { //karing
		return nil, E.New("default tag not found")
	}
	tagSet := make(map[string]struct{}, len(outbound.tags))
	for _, tag := range outbound.tags {
		_, loaded := tagSet[tag]
		if loaded {
			return nil, E.New("duplicate tag: ", tag)
		}
		tagSet[tag] = struct{}{}
	}
	return outbound, nil
}

func (s *URLTest) Start(stage adapter.StartStage, scope *adapter.Scope) error {
	switch stage {
	case adapter.StartStateStart:
		outbounds := make([]adapter.Outbound, 0, len(s.tags))
		for i, tag := range s.tags {
			detour, loaded := s.outbound.Outbound(tag)
			if !loaded {
				return E.New("outbound ", i, " not found: ", tag)
			}
			outbounds = append(outbounds, detour)
		}
		group, err := NewURLTestGroup(s.ctx, s.outbound, s.logger, outbounds, s.link, s.interval, s.tolerance, s.idleTimeout, s.interruptExternalConnections, s.defaultTag, s.selectedHealthCheckInterval, true)
		if err != nil {
			return err
		}
		s.group = group
	case adapter.StartStateStarted:
		s.group.PostStart()
		scope.Add(s.group.Close)
	}
	return nil
}

func (s *URLTest) All() []string {
	return s.tags
}

func (s *URLTest) Selected(network string) adapter.Outbound {
	var outbound adapter.Outbound
	if network == N.NetworkUDP {
		outbound = s.group.selectedOutboundUDP.Load()
	} else {
		outbound = s.group.selectedOutboundTCP.Load()
	}
	if outbound == nil {
		outbound, _ = s.group.Select(network)
	}
	return outbound
}

func (s *URLTest) AttachConnection(closer io.Closer) func() {
	s.group.Touch()
	return s.group.interruptGroup.Add(closer, true)
}

func (s *URLTest) References() ([]string, []string) {
	group := s.group
	if group == nil {
		return nil, nil
	}
	var references []string
	selectedOutboundTCP := group.selectedOutboundTCP.Load()
	selectedOutboundUDP := group.selectedOutboundUDP.Load()
	if selectedOutboundTCP != nil {
		references = append(references, selectedOutboundTCP.Tag())
	}
	if selectedOutboundUDP != nil && selectedOutboundUDP != selectedOutboundTCP {
		references = append(references, selectedOutboundUDP.Tag())
	}
	return references, nil
}

func (s *URLTest) URLTest(ctx context.Context, force bool) (map[string]adapter.URLTestResult, error) { //karing
	return s.group.URLTest(ctx, force) //karing
}

func (s *URLTest) CheckOutbounds() {
	s.group.CheckOutbounds(s.ctx, true)
}

func (s *URLTest) PerformUpdateCheck() {
	if s.group.performUpdateCheck(false) { //karing
		s.group.history.NotifyUpdated()
	}
}

func (s *URLTest) InterfaceUpdated(ctx context.Context) {
	group := s.group
	if group == nil {
		return
	}
	if group.pause.IsDevicePaused() || group.pause.IsNetworkPaused() {
		return
	}
	if !s.reTestIfNetworkUpdate { //karing
		return
	}
	go func() {
		s.checkAccess.Lock()
		defer s.checkAccess.Unlock()
		if ctx.Err() != nil {
			return
		}
		group.CheckOutbounds(ctx, true)
	}()
}

func (s *URLTest) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	s.group.Touch()
	var outbound adapter.Outbound
	switch N.NetworkName(network) {
	case N.NetworkTCP:
		outbound = s.group.selectedOutboundTCP.Load()
	case N.NetworkUDP:
		outbound = s.group.selectedOutboundUDP.Load()
	default:
		return nil, E.Extend(N.ErrUnknownNetwork, network)
	}
	if outbound == nil {
		outbound, _ = s.group.Select(network)
	}
	if outbound == nil {
		return nil, E.New("missing supported outbound")
	}
	conn, err := outbound.DialContext(ctx, network, destination)
	realTag := RealTag(outbound, N.NetworkName(network)) //karing
	if err == nil {
		s.updateHistory(outbound.Type(), realTag) //karing
		return s.group.interruptGroup.NewConn(conn, interrupt.IsExternalConnectionFromContext(ctx)), nil
	}
	s.logger.ErrorContext(ctx, "DialContext ["+outbound.Tag()+"] :", err) //karing
	s.group.history.StoreURLTestHistory(realTag, &adapter.URLTestHistory{ //karing
		Time:  time.Now(),
		Delay: 0,
		Err:   err.Error(),
	})
	s.recheckSelectedOutboundUDP(outbound, "DialContext") //karing
	s.recheckSelectedOutboundTCP(outbound)                //karing

	/* //karing
	s.logger.ErrorContext(ctx, err)
	if !E.IsClosedOrCanceled(err) {
		s.group.history.DeleteURLTestHistory(RealTag(outbound, N.NetworkName(network)))
		s.PerformUpdateCheck()
	}
	*/
	return nil, err
}

func (s *URLTest) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	if s.GetParseErr() != nil { //karing
		return nil, s.GetParseErr()
	}
	s.group.Touch()
	outbound := s.group.selectedOutboundUDP.Load()
	if outbound == nil {
		outbound, _ = s.group.Select(N.NetworkUDP)
	}
	if outbound == nil {
		return nil, E.New("missing supported outbound")
	}
	conn, err := outbound.ListenPacket(ctx, destination)
	realTag := RealTag(outbound, N.NetworkUDP) //karing
	if err == nil {
		s.updateHistory(outbound.Type(), realTag) //karing
		return s.group.interruptGroup.NewPacketConn(conn, interrupt.IsExternalConnectionFromContext(ctx)), nil
	}
	s.logger.ErrorContext(ctx, "ListenPacket ["+outbound.Tag()+"] :", err) //karing
	s.group.history.StoreURLTestHistory(realTag, &adapter.URLTestHistory{  //karing
		Time:  time.Now(),
		Delay: 0,
		Err:   err.Error(),
	})
	s.recheckSelectedOutboundUDP(outbound, "ListenPacket") //karing

	/* //karing
	s.logger.ErrorContext(ctx, err)
	if !E.IsClosedOrCanceled(err) {
		s.group.history.DeleteURLTestHistory(RealTag(outbound, N.NetworkUDP))
		s.PerformUpdateCheck()
	}
	*/
	return nil, err
}

type URLTestGroup struct {
	ctx                          context.Context
	outbound                     adapter.OutboundManager
	pause                        pause.Manager
	pauseCallback                *list.Element[pause.Callback]
	logger                       log.ContextLogger //karing
	outbounds                    []adapter.Outbound
	link                         string
	interval                     time.Duration
	tolerance                    uint16
	idleTimeout                  time.Duration
	history                      *urltest.HistoryStorage
	checking                     atomic.Bool
	selectedOutboundTCP          common.TypedValue[adapter.Outbound]
	selectedOutboundUDP          common.TypedValue[adapter.Outbound]
	interruptGroup               *interrupt.Group
	interruptExternalConnections bool
	access                       sync.Mutex
	updateAccess                 sync.Mutex
	ticker                       *time.Ticker
	close                        chan struct{}
	started                      atomic.Bool
	closed                       atomic.Bool
	lastActive                   common.TypedValue[time.Time]
	defaultTag                   string          //karing
	selectedHealthCheckInterval  time.Duration   //karing
	healthChecking               map[string]bool //karing
	selectedHealthCheckTicker    *time.Ticker    //karing
	skipTest                     bool            //karing
	testTimes                    int             //karing
}

func NewURLTestGroup(ctx context.Context, outboundManager adapter.OutboundManager, logger log.ContextLogger, outbounds []adapter.Outbound, link string, interval time.Duration, tolerance uint16, idleTimeout time.Duration, interruptExternalConnections bool, defaultTag string, selectedHealthCheckInterval time.Duration, skipTest bool) (*URLTestGroup, error) { //karing
	if interval == 0 {
		interval = C.DefaultURLTestInterval
	}
	/* karing
	if tolerance == 0 {
		tolerance = 50
	}
	*/
	if idleTimeout == 0 {
		idleTimeout = C.DefaultURLTestIdleTimeout
	}
	if interval > idleTimeout {
		return nil, E.New("interval must be less or equal than idle_timeout")
	}
	history := service.PtrFromContext[urltest.HistoryStorage](ctx)
	if history == nil {
		return nil, E.New("missing URL test history storage")
	}
	return &URLTestGroup{
		ctx:                          ctx,
		outbound:                     outboundManager,
		logger:                       logger,
		outbounds:                    outbounds,
		link:                         link,
		interval:                     interval,
		tolerance:                    tolerance,
		idleTimeout:                  idleTimeout,
		history:                      history,
		close:                        make(chan struct{}),
		pause:                        service.FromContext[pause.Manager](ctx),
		interruptGroup:               interrupt.NewGroup(),
		interruptExternalConnections: interruptExternalConnections,
		defaultTag:                   defaultTag,                  //karing
		selectedHealthCheckInterval:  selectedHealthCheckInterval, //karing
		healthChecking:               make(map[string]bool),       //karing
		skipTest:                     skipTest,                    //karing
	}, nil
}

func (g *URLTestGroup) PostStart() {
	g.access.Lock()
	//defer g.access.Unlock()//karing
	g.started.Store(true)
	g.lastActive.Store(time.Now())
	g.access.Unlock()           //karing
	g.performUpdateCheck(false) //karing
	go g.CheckOutbounds(g.ctx, false)
}

func (g *URLTestGroup) Touch() {
	if !g.started.Load() {
		return
	}
	g.access.Lock()
	defer g.access.Unlock()
	if g.interval < 0 { //karing
		return
	}
	if g.closed.Load() {
		return
	}
	if g.ticker != nil {
		g.lastActive.Store(time.Now())
		return
	}
	ticker := time.NewTicker(g.interval)
	g.ticker = ticker
	g.pauseCallback = pause.RegisterTicker(g.pause, ticker, g.interval, nil)
	go g.loopCheck(ticker, g.close)
}

func (g *URLTestGroup) Close() error {
	g.access.Lock()
	defer g.access.Unlock()
	if g.closed.Swap(true) {
		return nil
	}
	if g.selectedHealthCheckTicker != nil { //karing
		g.selectedHealthCheckTicker.Stop()
	}
	if g.ticker != nil {
		g.ticker.Stop()
		g.ticker = nil
		g.pause.UnregisterCallback(g.pauseCallback)
		g.pauseCallback = nil
	}
	close(g.close)
	g.outbounds = make([]adapter.Outbound, 0) //karing
	g.selectedOutboundTCP.Store(nil)          //karing
	g.selectedOutboundUDP.Store(nil)          //karing
	return nil
}

func (g *URLTestGroup) Select(network string) (adapter.Outbound, bool) {
	var minDelay uint16
	var minOutbound adapter.Outbound
	var selectedOutbound adapter.Outbound
	switch network {
	case N.NetworkTCP:
		selectedOutbound = g.selectedOutboundTCP.Load()
	case N.NetworkUDP:
		selectedOutbound = g.selectedOutboundUDP.Load()
	}
	if selectedOutbound != nil {
		if history := g.history.LoadURLTestHistory(RealTag(selectedOutbound, network)); history != nil {
			minOutbound = selectedOutbound
			minDelay = history.Delay
		}
	}
	if len(g.outbounds) == 0 { //karing
		return nil, false
	}
	for _, detour := range g.outbounds {
		if !common.Contains(detour.Network(), network) {
			continue
		}
		history := g.history.LoadURLTestHistory(RealTag(detour, network))
		if history == nil {
			continue
		}
		if len(history.Err) != 0 { //karing
			continue
		}
		if minDelay == 0 || minDelay > history.Delay+g.tolerance {
			minDelay = history.Delay
			minOutbound = detour
		}
	}
	if minOutbound == nil {
		if g.defaultTag != "" { //karing
			for _, detour := range g.outbounds {
				if !common.Contains(detour.Network(), network) {
					continue
				}
				if detour.Tag() == g.defaultTag {
					return detour, false
				}
			}
		}
		for _, detour := range g.outbounds {
			if !common.Contains(detour.Network(), network) {
				continue
			}
			return detour, false
		}
		return nil, false
	}
	return minOutbound, true
}

func (g *URLTestGroup) loopCheck(ticker *time.Ticker, closeChan <-chan struct{}) {
	if time.Since(g.lastActive.Load()) > g.interval {
		g.lastActive.Store(time.Now())
		g.CheckOutbounds(g.ctx, false)
	}
	for {
		select {
		case <-closeChan:
			return
		case <-ticker.C:
		}
		if time.Since(g.lastActive.Load()) > g.idleTimeout {
			g.access.Lock()
			if g.ticker == ticker {
				g.ticker.Stop()
				g.ticker = nil
				g.pause.UnregisterCallback(g.pauseCallback)
				g.pauseCallback = nil
			}
			g.access.Unlock()
			return
		}
		g.CheckOutbounds(g.ctx, false)
	}
}

func (g *URLTestGroup) CheckOutbounds(ctx context.Context, force bool) {
	_, _ = g.urlTest(ctx, force)
}

func (g *URLTestGroup) URLTest(ctx context.Context, force bool) (map[string]adapter.URLTestResult, error) { //karing
	return g.urlTest(ctx, force)
}

func (g *URLTestGroup) urlTest(ctx context.Context, force bool) (map[string]adapter.URLTestResult, error) { //karing
	if g.checking.Swap(true) {
		return make(map[string]adapter.URLTestResult), nil //karing
	}
	if g.skipTest && !force { //karing
		if g.testTimes != 0 {
			g.checking.Store(false)
			g.performUpdateCheck(false)
			return make(map[string]adapter.URLTestResult), nil
		}
	}
	g.testTimes++
	defer g.checking.Store(false)
	result := urlTestOutbounds(ctx, g.outbound, g.history, g.logger, g.outbounds, g.link, g.interval, force, func(bool) {
		g.performUpdateCheck(false)
	}) //karing
	gofree.FreeIdleThread() //karing
	g.performUpdateCheck(false)
	g.history.NotifyUpdated()
	return result, nil
}

type urlTestResult struct {
	delay uint16
	err   error
}

type urlTestBatch struct {
	ctx       context.Context
	outbound  adapter.OutboundManager
	history   *urltest.HistoryStorage
	logger    log.Logger
	batch     *batch.Batch[any]
	batchPool *pond.WorkerPool //karing
	checked   map[string]bool
	groups    []adapter.OutboundGroup
	access    sync.Mutex
	result    map[string]adapter.URLTestResult //karing
	stored    map[string]*adapter.URLTestHistory
	deleted   []string
}

func URLTestOutbounds(ctx context.Context, outboundManager adapter.OutboundManager, history *urltest.HistoryStorage, logger log.Logger, outbounds []adapter.Outbound, link string, interval time.Duration, force bool, callback func(bool)) map[string]adapter.URLTestResult { //karing
	result := urlTestOutbounds(ctx, outboundManager, history, logger, outbounds, link, interval, force, callback)
	history.NotifyUpdated()
	return result
}

func urlTestOutbounds(ctx context.Context, outboundManager adapter.OutboundManager, history *urltest.HistoryStorage, logger log.Logger, outbounds []adapter.Outbound, link string, interval time.Duration, force bool, callback func(bool)) map[string]adapter.URLTestResult { //karing
	//b, _ := batch.New(ctx, batch.WithConcurrencyNum[any](10))//karing
	batchPool := pond.New(10, 20) //karing
	testBatch := &urlTestBatch{
		ctx:       ctx,
		outbound:  outboundManager,
		history:   history,
		logger:    logger,
		batch:     nil,       //karing
		batchPool: batchPool, //karing
		checked:   make(map[string]bool),
		result:    make(map[string]adapter.URLTestResult), //karing
		stored:    make(map[string]*adapter.URLTestHistory),
	}
	testBatch.batchTest(outbounds, link, interval, force, callback) //karing
	//testBatch.test(outbounds, link, interval, force)  //karing
	//b.Wait() //karing
	history.UpdateURLTestHistory(testBatch.stored, testBatch.deleted)
	for _, outboundGroup := range testBatch.groups {
		groupHistory := history.LoadURLTestHistory(RealTag(outboundGroup, N.NetworkTCP))
		if groupHistory != nil {
			testBatch.result[outboundGroup.Tag()] = adapter.URLTestResult{ //karing
				Delay: groupHistory.Delay,
				Err:   groupHistory.Err,
			}
		}
	}
	return testBatch.result
}

func (b *urlTestBatch) test(outbounds []adapter.Outbound, link string, interval time.Duration, force bool) {
	for _, detour := range outbounds {
		tag := detour.Tag()
		if b.checked[tag] {
			continue
		}
		switch nested := detour.(type) {
		case *URLTest:
			b.checked[tag] = true
			b.groups = append(b.groups, nested)
			b.batch.Go(tag, func() (any, error) {
				nestedResult, _ := nested.group.urlTest(b.ctx, force)
				b.access.Lock()
				maps.Copy(b.result, nestedResult)
				b.access.Unlock()
				return nil, nil
			})
		case adapter.OutboundGroup:
			b.checked[tag] = true
			b.groups = append(b.groups, nested)
			b.test(common.FilterNotNil(common.Map(nested.All(), func(it string) adapter.Outbound {
				member, _ := b.outbound.Outbound(it)
				return member
			})), link, interval, force)
		default:
			history := b.history.LoadURLTestHistory(tag)
			if !force && history != nil && time.Since(history.Time) < interval {
				continue
			}
			b.checked[tag] = true
			b.batch.Go(tag, func() (any, error) {
				testCtx, cancel := context.WithTimeout(b.ctx, C.TCPTimeout)
				defer cancel()
				testChan := make(chan urlTestResult, 1)
				go func() {
					delay, _, testErr := urltest.URLTest(testCtx, link, detour) //karing
					testChan <- urlTestResult{delay, testErr}
				}()
				var testResult urlTestResult
				select {
				case testResult = <-testChan:
				case <-testCtx.Done():
					testResult.err = testCtx.Err()
				}
				if testResult.err != nil {
					if b.ctx.Err() != nil {
						return nil, nil
					}
					b.logger.Debug("outbound ", tag, " unavailable: ", testResult.err)
					b.access.Lock()
					b.deleted = append(b.deleted, tag)
					b.access.Unlock()
				} else {
					b.logger.Debug("outbound ", tag, " available: ", testResult.delay, "ms")
					b.access.Lock()
					b.stored[tag] = &adapter.URLTestHistory{
						Time:  time.Now(),
						Delay: testResult.delay,
					}
					b.result[tag] = adapter.URLTestResult{ //karing
						Delay: testResult.delay,
					}
					b.access.Unlock()
				}
				return nil, nil
			})
		}
	}
}

func (g *URLTestGroup) performUpdateCheck(retestGroupIfAllFailed bool) bool { //karing
	g.updateAccess.Lock()
	defer g.updateAccess.Unlock()
	var (
		updated  bool
		selected bool
		retest   bool //karing
	)
	selectedOutboundTCP := g.selectedOutboundTCP.Load()
	if outbound, exists := g.Select(N.NetworkTCP); outbound != nil && outbound != selectedOutboundTCP { //karing
		if selectedOutboundTCP != nil {
			updated = true
		}
		g.selectedOutboundTCP.Store(outbound)
		selected = true
		retest = !exists //karing
	}
	selectedOutboundUDP := g.selectedOutboundUDP.Load()
	if outbound, exists := g.Select(N.NetworkUDP); outbound != nil && outbound != selectedOutboundUDP { //karing
		if selectedOutboundUDP != nil {
			updated = true
		}
		g.selectedOutboundUDP.Store(outbound)
		selected = true
		if !retest { //karing
			retest = !exists
		}
	}
	if updated {
		g.interruptGroup.Interrupt(g.interruptExternalConnections)
	}
	//karing begin
	if (selectedOutboundTCP != nil || selectedOutboundUDP != nil) && g.selectedHealthCheckTicker == nil && g.selectedHealthCheckInterval != 0 {
		g.selectedHealthCheckTicker = time.NewTicker(g.selectedHealthCheckInterval)
		go g.loopHealthCheckSelected()
	}
	if retestGroupIfAllFailed && retest {
		pauseManager := service.FromContext[pause.Manager](g.ctx)
		if pauseManager != nil && !pauseManager.IsNetworkPaused() && !pauseManager.IsDevicePaused() {
			g.logger.WarnContext(g.ctx, "URLTest performUpdateCheck need retest")
			go g.CheckOutbounds(g.ctx, true)
		}
	}
	//karing end
	return selected
}
