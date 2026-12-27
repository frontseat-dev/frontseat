package lifecycle

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"runtime"
	"sync"
)

// programID identifies the entire executable independently of its linker
// metadata. The format is SHA-256 of a domain prefix followed by the raw
// SHA-256 digests of consecutive 1 MiB blocks in file order. Only the final
// block can be short. Worker count and read boundaries never enter the ID.
func programID(r io.Reader) (string, error) {
	const size = 1 << 20
	// Bound the read-ahead even when the host has many cores. The caller
	// also reads plugins concurrently with this stream.
	workers := min(6, runtime.GOMAXPROCS(0))
	free := make(chan []byte, workers+1)
	for range cap(free) {
		free <- make([]byte, size)
	}
	type block struct {
		data []byte
		sum  [sha256.Size]byte
	}
	jobs := make(chan *block)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for b := range jobs {
				b.sum = sha256.Sum256(b.data)
				free <- b.data[:size]
				b.data = nil
			}
		})
	}
	var blocks []*block
	var err error
	for err == nil {
		buf := <-free
		n := 0
		// Only EOF terminates a valid input. ReadFull also reports a short
		// final block as ErrUnexpectedEOF, masking a reader's own error.
		for n < len(buf) && err == nil {
			var got int
			got, err = r.Read(buf[n:])
			n += got
		}
		if n > 0 {
			b := &block{data: buf[:n]}
			blocks = append(blocks, b)
			jobs <- b
		}
	}
	close(jobs)
	wg.Wait()
	if err != io.EOF {
		return "", err
	}
	sum := sha256.New()
	io.WriteString(sum, "frontseat-program-sha256-1MiB\x00")
	for _, b := range blocks {
		sum.Write(b.sum[:])
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
