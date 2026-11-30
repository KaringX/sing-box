// karing
package group

import (
	"context"
	"sync"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/adapter/outbound"
	"github.com/sagernet/sing-box/common/urltest"
	C "github.com/sagernet/sing-box/constant"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/service"
	"github.com/sagernet/sing/service/pause"
)

func (s *URLTest) UpdateCheck() {
	s.group.performUpdateCheck(false)
}

func (s *URLTest) Checking() bool {
	return s.group.Checking()
}

func (s *URLTest) recheckSelectedOutboundTCP(selectedOutbound adapter.Outbound) {
	if selectedOutbound == s.group.selectedOutboundTCP.Load() {
		s.logger.Warn("URLTest TCP failed: ", s.Tag(), " (", s.outboundToString(selectedOutbound), "), will performUpdateCheck")
		s.group.selectedOutboundTCP.Store(nil)
		s.group.performUpdateCheck(!s.Checking())
	}
}
func (s *URLTest) recheckSelectedOutboundUDP(selectedOutbound adapter.Outbound, from string) {
	if selectedOutbound == s.group.selectedOutboundUDP.Load() {
		s.logger.Warn("URLTest UDP ", from, " failed: ", s.Tag(), " (", s.outboundToString(selectedOutbound), "), will performUpdateCheck")
		s.group.selectedOutboundUDP.Store(nil)
		s.group.performUpdateCheck(!s.Checking())
	}
}

func (s *URLTest) updateHistory(outboundType string, realTag string) {
	if !s.group.isProxyOutbound(outboundType) {
		return
	}

	history := s.group.history.LoadURLTestHistory(realTag)
	if (history == nil) || len(history.Err) != 0 {
		s.group.history.DeleteURLTestHistory(realTag)
		s.group.HealthCheck(realTag, true)
	}
}

func (g *URLTestGroup) Checking() bool {
	return g.checking.Load()
}

func (s *URLTest) outboundToString(selectedOutbound adapter.Outbound) string {
	if selectedOutbound == nil {
		return "<nil>"
	}
	return selectedOutbound.Tag()
}

func (g *URLTestGroup) UpdateCheck() {
	g.performUpdateCheck(false)
}

func (g *URLTestGroup) IsHealthChecking(realTag string) bool {
	g.access.Lock()
	defer g.access.Unlock()
	_, ok := g.healthChecking[realTag]
	return ok
}

func (g *URLTestGroup) HealthCheck(realTag string, skipActiveConnectionCheck bool) {
	if g.Checking() {
		return
	}
	if g.IsHealthChecking(realTag) {
		return
	}
	pauseManager := service.FromContext[pause.Manager](g.ctx)
	if pauseManager == nil {
		return
	}
	if pauseManager.IsNetworkPaused() || pauseManager.IsDevicePaused() {
		return
	}
	if outbound.GetLatestDownloadTime != nil && !skipActiveConnectionCheck {
		has, downloadLatest := outbound.GetLatestDownloadTime(realTag)
		if !has {
			return
		}
		interval := time.Since(downloadLatest).Seconds()
		if interval <= 5 {
			return
		}
	}

	g.access.Lock()
	defer g.access.Unlock()
	if _, ok := g.healthChecking[realTag]; !ok {
		g.healthChecking[realTag] = true
		go func() {
			ctx, cancel := context.WithTimeout(g.ctx, C.TCPTimeout)
			defer cancel()
			p, loaded := g.outbound.Outbound(realTag)
			if !loaded {
				g.access.Lock()
				delete(g.healthChecking, realTag)
				g.access.Unlock()
				return
			}
			t, _, err := urltest.URLTest(ctx, g.link, p)
			if err == nil {
				history := g.history.LoadURLTestHistory(realTag)
				if (history == nil) || len(history.Err) != 0 {
					g.history.StoreURLTestHistory(realTag, &adapter.URLTestHistory{
						Time:  time.Now(),
						Delay: t,
						Err:   "",
					})
				}
			} else {
				g.history.StoreURLTestHistory(realTag, &adapter.URLTestHistory{
					Time:  time.Now(),
					Delay: 0,
					Err:   err.Error(),
				})
				g.performUpdateCheck(true)
			}

			g.access.Lock()
			delete(g.healthChecking, realTag)
			g.access.Unlock()
		}()
	}
}

func (g *URLTestGroup) HealthCheckSelected() {
	tags := make(map[string]bool)
	selectedOutboundTCP := g.selectedOutboundTCP.Load()
	selectedOutboundUDP := g.selectedOutboundUDP.Load()
	if selectedOutboundTCP != nil && g.isProxyOutbound(selectedOutboundTCP.Type()) {
		tags[RealTag(selectedOutboundTCP, N.NetworkTCP)] = true
	}
	if selectedOutboundUDP != nil && g.isProxyOutbound(selectedOutboundUDP.Type()) {
		tags[RealTag(selectedOutboundUDP, N.NetworkUDP)] = true
	}
	for tag := range tags {
		g.HealthCheck(tag, false)
	}
}

func (g *URLTestGroup) isProxyOutbound(outboundType string) bool {
	switch outboundType {
	case C.TypeSOCKS:
		return true
	case C.TypeHTTP:
		return true
	case C.TypeShadowsocks:
		return true
	case C.TypeSnell:
		return true
	case C.TypeVMess:
		return true
	case C.TypeTrojan:
		return true
	case C.TypeTrustTunnel:
		return true
	case C.TypeNaive:
		return true
	case C.TypeWireGuard:
		return true
	case C.TypeMASQUE:
		return true
	case C.TypeHysteria:
		return true
	case C.TypeTor:
		return true
	case C.TypeSSH:
		return true
	case C.TypeShadowTLS:
		return true
	case C.TypeMieru:
		return true
	case C.TypeAnyTLS:
		return true
	case C.TypeSudoku:
		return true
	case C.TypeShadowsocksR:
		return true
	case C.TypeVLESS:
		return true
	case C.TypeTUIC:
		return true
	case C.TypeHysteria2:
		return true
	case C.TypeOpenConnect:
		return true
	case C.TypeOpenVPNClient:
		return true
	case C.TypeVPNServer:
		return true
	case C.TypeVPNClient:
		return true
	case C.TypeTailscale:
		return true
	default:
		return false
	}
}

func (g *URLTestGroup) loopHealthCheckSelected() {
	for {
		select {
		case <-g.close:
			return
		case <-g.selectedHealthCheckTicker.C:
		}
		g.HealthCheckSelected()
	}
}

func (b *urlTestBatch) batchTest(outbounds []adapter.Outbound, link string, interval time.Duration, force bool, callback func(bool)) { //karing
	pool := b.batchPool
	group := pool.Group()
	count := 0

	var resultAccess sync.Mutex
	for _, detour := range outbounds {
		tag := detour.Tag()
		realTag := detour.Tag()
		if b.checked[realTag] {
			continue
		}
		detourType := detour.Type()
		if detourType == C.TypeURLTest {
			continue
		}
		if detourType == C.TypeSelector {
			continue
		}
		history := b.history.LoadURLTestHistory(realTag)
		if !force && history != nil && time.Since(history.Time) < interval {
			continue
		}
		b.checked[realTag] = true
		p, loaded := b.outbound.Outbound(realTag)
		if !loaded {
			continue
		}
		pauseManager := service.FromContext[pause.Manager](b.ctx)
		if pauseManager == nil {
			return
		}
		if pauseManager.IsNetworkPaused() {
			pauseManager.WaitActive()
		}
		group.Submit(func() {
			testCtx, cancel := context.WithTimeout(b.ctx, C.TCPTimeout)
			defer cancel()
			t, _, err := urltest.URLTest(testCtx, link, p)
			pauseManager := service.FromContext[pause.Manager](b.ctx)
			if pauseManager == nil {
				return
			}
			if err != nil {
				b.logger.Debug("outbound ", tag, " unavailable: ", err)
				b.history.StoreURLTestHistory(realTag, &adapter.URLTestHistory{
					Time:  time.Now(),
					Delay: 0,
					Err:   err.Error(),
				})
			} else {
				b.logger.Debug("outbound ", tag, " available: ", t, "ms")
				b.history.StoreURLTestHistory(realTag, &adapter.URLTestHistory{
					Time:  time.Now(),
					Delay: t,
					Err:   "",
				})
			}
			resultAccess.Lock()
			if err == nil {
				b.result[tag] = adapter.URLTestResult{Delay: t, Err: ""}
			} else {
				b.result[tag] = adapter.URLTestResult{Delay: 0, Err: err.Error()}
			}
			resultAccess.Unlock()
		})
		count++
		pauseManager = service.FromContext[pause.Manager](b.ctx)
		if pauseManager == nil {
			return
		}
		if count%10 == 0 || count == len(outbounds) {
			group.Wait()

			if callback != nil {
				callback(true)
			}
		}
	}
	pool.StopAndWait()
}
