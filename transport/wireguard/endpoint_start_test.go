//go:build with_gvisor

package wireguard

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func newStartTestEndpoint(t *testing.T) *Endpoint {
	t.Helper()
	privateKey := make([]byte, 32)
	privateKey[0] = 1
	publicKey := make([]byte, 32)
	publicKey[0] = 9
	endpoint, err := NewEndpoint(EndpointOptions{
		Context:    context.Background(),
		Logger:     logger.NOP(),
		Dialer:     N.SystemDialer,
		Address:    []netip.Prefix{netip.MustParsePrefix("10.0.0.2/32")},
		PrivateKey: base64.StdEncoding.EncodeToString(privateKey),
		Peers: []PeerOptions{{
			Endpoint:   M.ParseSocksaddr("127.0.0.1:9"),
			PublicKey:  base64.StdEncoding.EncodeToString(publicKey),
			AllowedIPs: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return endpoint
}

func runningDevices() int {
	buffer := make([]byte, 8<<20)
	stacks := string(buffer[:runtime.Stack(buffer, true)])
	return strings.Count(stacks, "(*Device).RoutineTUNEventReader(")
}

func TestConcurrentFirstUseCreatesOneDevice(t *testing.T) {
	endpoint := newStartTestEndpoint(t)
	defer endpoint.Close()

	const callers = 32
	before := runningDevices()
	begin := make(chan struct{})
	var group sync.WaitGroup
	for range callers {
		group.Add(1)
		go func() {
			defer group.Done()
			<-begin
			packetConn, err := endpoint.ListenPacket(context.Background(), M.ParseSocksaddr("10.0.0.1:53"))
			if err != nil {
				t.Error(err)
				return
			}
			packetConn.Close()
		}()
	}
	close(begin)
	group.Wait()
	runtime.Gosched()

	if created := runningDevices() - before; created != 1 {
		t.Fatalf("expected 1 WireGuard device, got %d", created)
	}
}

func TestUseAfterCloseDoesNotStartDevice(t *testing.T) {
	endpoint := newStartTestEndpoint(t)
	if err := endpoint.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := endpoint.ListenPacket(context.Background(), M.ParseSocksaddr("10.0.0.1:53"))
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected net.ErrClosed, got %v", err)
	}
	if endpoint.device != nil {
		t.Fatal("device was started after Close")
	}
}
