package agent

import (
	"bytes"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

// Each operation delivers 256 one-way datagrams over one established, metered
// UDP association. The driver owns both endpoints and returns one send credit
// only after verifying a datagram at its destination.
func BenchmarkPlainRelayUDPBulk(b *testing.B) {
	for _, direction := range []string{"upload", "download"} {
		b.Run(direction, func(b *testing.B) {
			target, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { target.Close() })
			rule := plainRelayExit(b, "udp", target.LocalAddr().String())
			client := dialPlainRelay(b, "udp", plainRelayEntry(b, rule))
			setDeadlines := func() {
				deadline := time.Now().Add(5 * time.Second)
				if err := client.SetDeadline(deadline); err != nil {
					b.Fatal(err)
				}
				if err := target.SetDeadline(deadline); err != nil {
					b.Fatal(err)
				}
			}
			setDeadlines()
			// Open the association and discover the exit's ephemeral UDP address.
			hello := []byte("open")
			if n, err := client.Write(hello); n != len(hello) || err != nil {
				b.Fatalf("open association: sent %d bytes, err=%v", n, err)
			}
			const size, batch, window = 1200, 256, 8
			var received [size + 1]byte // Detect oversized datagrams too.
			n, peer, err := target.ReadFromUDPAddrPort(received[:])
			if err != nil || !bytes.Equal(received[:n], hello) {
				b.Fatalf("open association: received %d bytes, err=%v", n, err)
			}
			send, receive := client.Write, target.Read
			if direction == "download" {
				send = func(p []byte) (int, error) { return target.WriteToUDPAddrPort(p, peer) }
				receive = client.Read
			}
			var packets [window][size]byte
			for i := range packets {
				for j := range packets[i] {
					packets[i][j] = byte(i*31 + j)
				}
			}
			write := func(seq int64) {
				p := packets[seq%window][:]
				binary.BigEndian.PutUint64(p, uint64(seq))
				if n, err := send(p); n != size || err != nil {
					b.Fatalf("send datagram %d: %d bytes, err=%v", seq, n, err)
				}
			}
			transfer := func(first, count int64) {
				setDeadlines()
				end := first + count
				for seq := first; seq < min(first+window, end); seq++ {
					write(seq)
				}
				for seq := first; seq < end; seq++ {
					if (seq-first)%batch == 0 && seq != first {
						setDeadlines()
					}
					n, err := receive(received[:])
					if n != size || err != nil {
						b.Fatalf("receive datagram %d: %d bytes, err=%v", seq, n, err)
					}
					if !bytes.Equal(received[:n], packets[seq%window][:]) {
						b.Fatalf("datagram %d failed verification, received sequence %d", seq, binary.BigEndian.Uint64(received[:8]))
					}
					if next := seq + window; next < end {
						write(next)
					}
				}
			}
			transfer(0, batch)
			b.SetBytes(batch * size)
			b.ReportAllocs()
			count := int64(b.N) * batch
			b.ResetTimer()
			transfer(batch, count)
			b.StopTimer()
			b.ReportMetric(float64(count)/b.Elapsed().Seconds(), "datagrams/s")
		})
	}
}
