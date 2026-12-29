package masque

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/sagernet/sing-tun"
)

type recordingTUN struct {
	tun.Tun
	readFrame  []byte
	readErr    error
	writes     [][]byte
	writeErr   error
	failAfter  int
	shortWrite bool
}

func (d *recordingTUN) Read(p []byte) (int, error) {
	if d.readErr != nil {
		return 0, d.readErr
	}
	return copy(p, d.readFrame), nil
}

func (d *recordingTUN) Write(p []byte) (int, error) {
	if d.writeErr != nil && len(d.writes) >= d.failAfter {
		return 0, d.writeErr
	}
	d.writes = append(d.writes, bytes.Clone(p))
	if d.shortWrite && len(p) > 0 {
		return len(p) - 1, nil
	}
	return len(p), nil
}

func testPacket(version byte) []byte {
	if version == 4 {
		p := make([]byte, 20)
		p[0] = 0x45
		p[8] = 64
		copy(p[16:20], []byte{192, 0, 2, 1})
		return p
	}
	p := make([]byte, 40)
	p[0] = 0x60
	p[7] = 64
	copy(p[24:40], []byte{0x20, 1, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})
	return p
}

func testFrame(packet []byte) []byte {
	frame := make([]byte, tun.PacketOffset+len(packet))
	copy(frame[tun.PacketOffset:], packet)
	if tun.PacketOffset == 4 {
		switch packet[0] >> 4 {
		case 4:
			frame[3] = 2 // Darwin AF_INET
		case 6:
			frame[3] = 30 // Darwin AF_INET6
		}
	}
	return frame
}

func TestSystemDeviceReadPacketOffset(t *testing.T) {
	for _, offset := range []int{0, 2, 4, 8} {
		for _, version := range []byte{4, 6} {
			t.Run(string(rune('0'+offset))+"/IPv"+string(rune('0'+version)), func(t *testing.T) {
				packet := testPacket(version)
				dev := &recordingTUN{readFrame: testFrame(packet)}
				sys := &systemDevice{device: dev}
				dst := bytes.Repeat([]byte{0xcc}, offset+len(packet))
				sizes := make([]int, 1)
				count, err := sys.Read([][]byte{dst}, sizes, offset)
				if err != nil || count != 1 || sizes[0] != len(packet) {
					t.Fatalf("read count=%d size=%d err=%v, want 1/%d/nil", count, sizes[0], err, len(packet))
				}
				if !bytes.Equal(dst[offset:], packet) {
					t.Fatalf("packet mismatch: got %x want %x", dst[offset:], packet)
				}
			})
		}
	}
}

func TestSystemDeviceReadShortPlatformHeader(t *testing.T) {
	headerSize := tun.PacketOffset
	if headerSize == 0 {
		t.Skip("platform has no packet header")
	}
	sys := &systemDevice{device: &recordingTUN{readFrame: make([]byte, headerSize-1)}}
	count, err := sys.Read([][]byte{make([]byte, 20)}, make([]int, 1), 0)
	if count != 0 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("read count=%d err=%v, want 0/ErrUnexpectedEOF", count, err)
	}
}

func TestSystemDeviceWritePacketOffset(t *testing.T) {
	for _, offset := range []int{0, 2, 4, 8} {
		for _, version := range []byte{4, 6} {
			t.Run(string(rune('0'+offset))+"/IPv"+string(rune('0'+version)), func(t *testing.T) {
				packet := testPacket(version)
				input := append(make([]byte, offset), packet...)
				dev := &recordingTUN{}
				sys := &systemDevice{device: dev}
				count, err := sys.Write([][]byte{input}, offset)
				if err != nil || count != 1 || len(dev.writes) != 1 {
					t.Fatalf("write count=%d err=%v writes=%d", count, err, len(dev.writes))
				}
				want := testFrame(packet)
				if !bytes.Equal(dev.writes[0], want) {
					t.Fatalf("frame mismatch: got %x want %x", dev.writes[0], want)
				}
			})
		}
	}
}

func TestSystemDeviceWriteShortWrite(t *testing.T) {
	dev := &recordingTUN{shortWrite: true}
	sys := &systemDevice{device: dev}
	count, err := sys.Write([][]byte{testPacket(4)}, 0)
	if count != 0 || !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("write count=%d err=%v, want 0/ErrShortWrite", count, err)
	}
}

func TestSystemDeviceWritePartialErrorCount(t *testing.T) {
	wantErr := errors.New("write failed")
	dev := &recordingTUN{writeErr: wantErr, failAfter: 1}
	sys := &systemDevice{device: dev}
	count, err := sys.Write([][]byte{testPacket(4), testPacket(6)}, 0)
	if count != 1 || !errors.Is(err, wantErr) {
		t.Fatalf("write count=%d err=%v, want 1/%v", count, err, wantErr)
	}
}
