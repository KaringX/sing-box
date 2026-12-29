//go:build with_gvisor

package masque

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/sagernet/sing-box/log"
	M "github.com/sagernet/sing/common/metadata"
)

// captureIPConn records outbound packets without opening a network connection.
type captureIPConn struct {
	packets chan []byte
	done    chan struct{}
	once    sync.Once
}

func (c *captureIPConn) WritePacket(packet []byte) ([]byte, error) {
	select {
	case c.packets <- bytes.Clone(packet):
		return nil, nil
	case <-c.done:
		return nil, net.ErrClosed
	}
}

func (c *captureIPConn) ReadPacket() ([]byte, error) {
	<-c.done
	return nil, net.ErrClosed
}

func (c *captureIPConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

func TestTunnelForwardsFullPacketForConfiguredMTU(t *testing.T) {
	cases := []struct {
		name        string
		mtu         uint32
		local       string
		destination string
		headerSize  int
		payloadSize int
	}{
		{"IPv4/smaller", 1000, "192.0.2.1/32", "198.51.100.2", 28, 972},
		{"IPv4/default", 1280, "192.0.2.1/32", "198.51.100.2", 28, 1252},
		{"IPv4/1500", 1500, "192.0.2.1/32", "198.51.100.2", 28, 1400},
		{"IPv4/exact-MTU", 1500, "192.0.2.1/32", "198.51.100.2", 28, 1472},
		{"IPv4/jumbo", 9000, "192.0.2.1/32", "198.51.100.2", 28, 8972},
		{"IPv4/max", 65535, "192.0.2.1/32", "198.51.100.2", 28, 65507},
		{"IPv6/1500", 1500, "2001:db8::1/128", "2001:db8::2", 48, 1452},
		{"IPv6/max", 65575, "2001:db8::1/128", "2001:db8::2", 48, 65527},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			logger := log.NewNOPFactory().Logger()
			tunnel, err := NewTunnel(ctx, logger, TunnelOptions{
				MTU:     tc.mtu,
				Address: []netip.Prefix{netip.MustParsePrefix(tc.local)},
			})
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			capture := &captureIPConn{packets: make(chan []byte, 1), done: make(chan struct{})}
			tunnel.ipConn = capture
			t.Cleanup(func() {
				cancel()
				if err := tunnel.Close(); err != nil {
					t.Errorf("close tunnel: %v", err)
				}
			})
			if err := tunnel.Start(true); err != nil {
				t.Fatal(err)
			}
			conn, err := tunnel.DialContext(ctx, "udp", M.SocksaddrFrom(netip.MustParseAddr(tc.destination), 12345))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			payload := make([]byte, tc.payloadSize)
			for i := range payload {
				payload[i] = byte(i*31 + i/251)
			}
			if n, err := conn.Write(payload); err != nil || n != len(payload) {
				t.Fatalf("write payload: n=%d, err=%v", n, err)
			}
			select {
			case packet := <-capture.packets:
				if want := tc.payloadSize + tc.headerSize; len(packet) != want {
					t.Fatalf("forwarded packet length = %d, want %d", len(packet), want)
				}
				if !bytes.Equal(packet[tc.headerSize:], payload) {
					t.Fatal("forwarded payload differs")
				}
				switch packet[0] >> 4 {
				case 4:
					if got := int(binary.BigEndian.Uint16(packet[2:4])); got != len(packet) {
						t.Fatalf("IPv4 header length = %d, packet length = %d", got, len(packet))
					}
				case 6:
					if got := int(binary.BigEndian.Uint16(packet[4:6])) + 40; got != len(packet) {
						t.Fatalf("IPv6 header length = %d, packet length = %d", got, len(packet))
					}
				default:
					t.Fatalf("unexpected IP version: %d", packet[0]>>4)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for outgoing packet")
			}
		})
	}
}
