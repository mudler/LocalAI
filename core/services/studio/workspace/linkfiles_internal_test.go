package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func someFiles(n int) []FileLink {
	out := make([]FileLink, n)
	for i := range out {
		out[i] = FileLink{Blob: fmt.Sprint(i), Path: fmt.Sprint(i)}
	}
	return out
}

var _ = Describe("LinkFiles", func() {
	It("writes every file once, never more than the limit at once", func() {
		var mu sync.Mutex
		seen := map[string]int{}
		var now, peak int
		err := LinkFiles(context.Background(), func(_ context.Context, blob string, _ *os.Root, path string) error {
			mu.Lock()
			seen[path+"="+blob]++
			now++
			peak = max(peak, now)
			mu.Unlock()
			time.Sleep(time.Millisecond)
			mu.Lock()
			now--
			mu.Unlock()
			return nil
		}, nil, someFiles(200))
		Expect(err).ToNot(HaveOccurred())
		Expect(seen).To(HaveLen(200))
		for _, n := range seen {
			Expect(n).To(Equal(1))
		}
		Expect(peak).To(BeNumerically(">", 1))
		Expect(peak).To(BeNumerically("<=", materializeWorkers))
	})

	It("returns the first error, starts no more files and waits for the running ones", func() {
		boom := errors.New("boom")
		var started, running atomic.Int32
		err := LinkFiles(context.Background(), func(ctx context.Context, blob string, _ *os.Root, _ string) error {
			started.Add(1)
			running.Add(1)
			defer running.Add(-1)
			if blob == "3" {
				return boom
			}
			<-ctx.Done()
			time.Sleep(5 * time.Millisecond) // a read that ignores cancellation
			return ctx.Err()
		}, nil, someFiles(1000))
		Expect(err).To(MatchError(boom))
		Expect(running.Load()).To(BeZero())
		Expect(started.Load()).To(BeNumerically("<=", materializeWorkers))
	})

	It("stops when the context ends", func() {
		ctx, cancel := context.WithCancel(context.Background())
		var started atomic.Int32
		err := LinkFiles(ctx, func(context.Context, string, *os.Root, string) error {
			if started.Add(1) == 5 {
				cancel()
			}
			time.Sleep(time.Millisecond)
			return nil
		}, nil, someFiles(1000))
		Expect(err).To(MatchError(context.Canceled))
		Expect(started.Load()).To(BeNumerically("<", 100))
	})

	It("writes nothing for a context that already ended", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := LinkFiles(ctx, func(context.Context, string, *os.Root, string) error {
			Fail("a file was written")
			return nil
		}, nil, someFiles(3))
		Expect(err).To(MatchError(context.Canceled))
	})
})

// BenchmarkLinkFiles models a network filesystem: a cold read takes 16 ms and
// the server answers at most 5 at once, which gives about 16 ms per file for
// one reader and 3 to 4 ms per file for many.
func BenchmarkLinkFiles(b *testing.B) {
	for _, workers := range []int{1, 4, 8, 16, 32} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			server := make(chan struct{}, 5)
			slow := func(context.Context, string, *os.Root, string) error {
				server <- struct{}{}
				time.Sleep(16 * time.Millisecond)
				<-server
				return nil
			}
			files := someFiles(400)
			for b.Loop() {
				if err := linkFiles(context.Background(), workers, slow, nil, files); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Microseconds())/float64(b.N*len(files))/1000, "ms/file")
		})
	}
}
