//karing

package box

import (
	"github.com/sagernet/sing-box/dns/transport/fakeip"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/protocol/tun"
)

func (s *Box) Logger() log.ContextLogger {
	return s.logger
}

func (s *Box) InboundTunSuspend() (*tun.Inbound, *option.TunInboundOptions) {
	//tun reuse
	if s.inbound == nil || s.tunInboundOptions == nil || s.tunTag == "" {
		return nil, nil
	}
	inbound, _ := s.inbound.Get(s.tunTag)
	if inbound == nil {
		return nil, nil
	}
	tunInbound, _ := inbound.(*tun.Inbound)
	if tunInbound == nil {
		return nil, nil
	}
	tunInbound.Suspend()
	if s.dnsTransport != nil {
		fakeIP := s.dnsTransport.FakeIP()
		if fakeIP != nil && fakeIP.Store() != nil {
			if store, isStore := fakeIP.Store().(*fakeip.Store); isStore {
				store.Suspend()
			}
		}
	}
	return tunInbound, s.tunInboundOptions
}

func (s *Box) close() error {
	s.logger.Info("box close") //karing
	select {
	case <-s.done: //karing
		return nil
	default:
		break
	}
	err := s.scope.Close() //karing
	//karing begin
	s.logger.Info("box closed")
	s.network = nil
	s.endpoint = nil
	s.inbound = nil
	s.outbound = nil
	s.service = nil
	s.certificateProvider = nil
	s.dnsTransport = nil
	s.dnsRouter = nil
	s.connection = nil
	s.router = nil
	s.referenceManager = nil
	s.httpClientService = nil
	s.ntpService = nil
	s.internalService = nil
	s.logger.Info("box closed")
	//karing end
	return err //karing
}
