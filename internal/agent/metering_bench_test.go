package agent

import (
	"context"
	"testing"

	pb "github.com/nekopass/nekopass/internal/protocol"
)

// Measure reservation and settlement on a hot, finite account. Its credit
// models already-persisted allowance so the benchmark excludes disk and I/O.
func BenchmarkForwardMetering(b *testing.B) {
	const budget = 1 << 60
	for _, tc := range []struct {
		name string
		size int
		udp  bool
	}{
		{"TCP32KiB", BufferSize, false},
		{"UDP1200B", 1200, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			a := newAccount(1, DiskUser{Issued: budget, Spent: budget}, nil)
			if err := a.configure(&pb.UserPolicy{Enabled: true, Issued: budget, MeteringConfigured: true}); err != nil {
				b.Fatal(err)
			}
			a.credit = budget
			b.ReportAllocs()
			for b.Loop() {
				if tc.udp {
					r, err := a.reserveUDP(tc.size, 15000, new(trafficReservation))
					if err != nil {
						b.Fatal(err)
					}
					r.finish(tc.size)
				} else {
					r, err := a.takeTraffic(context.Background(), tc.size, 15000, new(trafficReservation))
					if err != nil {
						b.Fatal(err)
					}
					r.finish(tc.size)
				}
			}
		})
	}
}
