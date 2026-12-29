//go:build with_gvisor

package masque

import (
	"bytes"
	"net/netip"
	"testing"

	"github.com/sagernet/gvisor/pkg/buffer"
	"github.com/sagernet/gvisor/pkg/tcpip/stack"
)

func TestSystemStackEndpointWritePackets(t *testing.T) {
	packet := testPacket(4)
	dev := &recordingTUN{}
	system := &systemDevice{
		device: dev,
		options: DeviceOptions{Address: []netip.Prefix{
			netip.MustParsePrefix("192.0.2.1/32"),
		}},
	}
	device := &systemStackDevice{systemDevice: system}
	endpoint := &systemStackEndpoint{device: device}
	var packets stack.PacketBufferList
	packets.PushBack(stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithData(packet),
	}))
	defer packets.Reset()
	count, err := endpoint.WritePackets(packets)
	if err != nil || count != 1 || len(dev.writes) != 1 {
		t.Fatalf("write count=%d err=%v writes=%d", count, err, len(dev.writes))
	}
	if want := testFrame(packet); !bytes.Equal(dev.writes[0], want) {
		t.Fatalf("frame mismatch: got %x want %x", dev.writes[0], want)
	}
}

func TestSystemStackDeviceWritePacketOffset(t *testing.T) {
	for _, offset := range []int{0, 2, 4, 8} {
		for _, version := range []byte{4, 6} {
			t.Run(string(rune('0'+offset))+"/IPv"+string(rune('0'+version)), func(t *testing.T) {
				packet := testPacket(version)
				input := append(make([]byte, offset), packet...)
				dev := &recordingTUN{}
				system := &systemDevice{
					device: dev,
					options: DeviceOptions{Address: []netip.Prefix{
						netip.MustParsePrefix("192.0.2.1/32"),
						netip.MustParsePrefix("2001:db8::1/128"),
					}},
				}
				stack := &systemStackDevice{systemDevice: system}
				count, err := stack.Write([][]byte{input}, offset)
				if err != nil || count != 1 || len(dev.writes) != 1 {
					t.Fatalf("write count=%d err=%v writes=%d", count, err, len(dev.writes))
				}
				if want := testFrame(packet); !bytes.Equal(dev.writes[0], want) {
					t.Fatalf("frame mismatch: got %x want %x", dev.writes[0], want)
				}
			})
		}
	}
}
