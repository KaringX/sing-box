package masque

import (
	"bytes"
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/logger"
)

type channelTUN struct {
	tun.Tun
	reads  chan []byte
	writes chan []byte
	done   chan struct{}
	once   sync.Once
}

func (d *channelTUN) Read(p []byte) (int, error) {
	select {
	case packet := <-d.reads:
		return copy(p, packet), nil
	case <-d.done:
		return 0, net.ErrClosed
	}
}

func (d *channelTUN) Write(p []byte) (int, error) {
	select {
	case d.writes <- bytes.Clone(p):
		return len(p), nil
	case <-d.done:
		return 0, net.ErrClosed
	}
}

func (d *channelTUN) Close() error {
	d.once.Do(func() { close(d.done) })
	return nil
}

type channelIPConn struct {
	reads  chan []byte
	writes chan []byte
	icmp   []byte
	done   chan struct{}
	once   sync.Once
}

func (c *channelIPConn) ReadPacket() ([]byte, error) {
	select {
	case packet := <-c.reads:
		return packet, nil
	case <-c.done:
		return nil, net.ErrClosed
	}
}

func (c *channelIPConn) WritePacket(packet []byte) ([]byte, error) {
	select {
	case c.writes <- bytes.Clone(packet):
		return c.icmp, nil
	case <-c.done:
		return nil, net.ErrClosed
	}
}

func (c *channelIPConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

func TestSystemTunnelPacketDirections(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	device := &channelTUN{reads: make(chan []byte, 1), writes: make(chan []byte, 2), done: make(chan struct{})}
	outgoing := testPacket(4)
	incoming := testPacket(6)
	icmp := testPacket(4)
	icmp[1] = 7 // distinguish it from the outgoing packet
	connection := &channelIPConn{reads: make(chan []byte, 1), writes: make(chan []byte, 1), icmp: icmp, done: make(chan struct{})}
	tunnel := &Tunnel{ctx: ctx, logger: logger.NOP(), device: &systemDevice{device: device}, ipConn: connection}
	t.Cleanup(func() {
		cancel()
		device.Close()
		connection.Close()
	})
	go tunnel.maintainTunnel()
	device.reads <- testFrame(outgoing)
	select {
	case packet := <-connection.writes:
		if !bytes.Equal(packet, outgoing) {
			t.Fatalf("outgoing packet got %x, want %x", packet, outgoing)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for outgoing packet")
	}
	connection.reads <- incoming
	want := [][]byte{testFrame(icmp), testFrame(incoming)}
	for range 2 {
		select {
		case frame := <-device.writes:
			matched := false
			for i, expected := range want {
				if expected != nil && bytes.Equal(frame, expected) {
					want[i] = nil
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("unexpected or duplicate incoming frame: %x", frame)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for incoming or ICMP frame")
		}
	}
}
