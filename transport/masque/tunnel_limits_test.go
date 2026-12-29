package masque

import (
	"context"
	"fmt"
	"testing"

	"github.com/sagernet/sing/common/logger"
)

func TestTunnelRejectsExcessiveMTU(t *testing.T) {
	for _, mtu := range []uint32{maxTunnelMTU + 1, ^uint32(0)} {
		_, err := NewTunnel(context.Background(), logger.NOP(), TunnelOptions{MTU: mtu})
		want := fmt.Sprintf("MASQUE MTU %d exceeds maximum supported value %d", mtu, maxTunnelMTU)
		if err == nil || err.Error() != want {
			t.Errorf("MTU %d: got %v, want %q", mtu, err, want)
		}
	}
}
