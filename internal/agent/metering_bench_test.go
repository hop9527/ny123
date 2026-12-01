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
		name  string
		size  int
		batch int // UDP datagrams reserved together; 0 for TCP
	}{
		{"TCP32KiB", BufferSize, 0},
		{"UDP1200B", 1200, 1},
		{"UDP1200Bx16", 1200, 16},
	} {
		b.Run(tc.name, func(b *testing.B) {
			a := newAccount(1, DiskUser{Issued: budget, Spent: budget}, nil)
			if err := a.configure(&pb.UserPolicy{Enabled: true, Issued: budget, MeteringConfigured: true}); err != nil {
				b.Fatal(err)
			}
			a.credit = budget
			sizes := make([]int, tc.batch)
			written := make([]int, tc.batch)
			for i := range sizes {
				sizes[i], written[i] = tc.size, tc.size
			}
			out := make([]trafficReservation, tc.batch)
			ok := make([]bool, tc.batch)
			b.ReportAllocs()
			for b.Loop() {
				if tc.batch > 0 {
					if err := a.reserveUDPBatch(sizes, 15000, nil, out, ok); err != nil || !ok[len(ok)-1] {
						b.Fatal("datagram refused", err)
					}
					a.finishUDPBatch(out, ok, written)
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
