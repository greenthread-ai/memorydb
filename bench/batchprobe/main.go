// Command batchprobe measures closed-loop native search throughput and the
// batch sizes the engine forms, with batching off (batch_max=1) and on, at
// 1/4/8 concurrent clients on one database. Diagnostic for Phase 5.
//
//	go run ./bench/batchprobe -db bench/data/n65536-d384-ns1-s20261130/memory.db
package main

import (
	"flag"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
)

func main() {
	path := flag.String("db", "", "database (a bench/data dataset)")
	backend := flag.String("backend", "cpu", "cpu|metal|auto")
	dur := flag.Duration("duration", 3*time.Second, "time per level")
	levels := flag.String("clients", "1,4,8", "client counts")
	flag.Parse()
	be, err := memory.ParseBackend(*backend)
	if err != nil {
		panic(err)
	}
	for _, bm := range []uint32{1, 16} {
		for _, lv := range strings.Split(*levels, ",") {
			var clients int
			fmt.Sscan(lv, &clients)
			db, err := memory.Open(memory.Options{Path: *path, Backend: be, BatchMax: bm})
			if err != nil {
				panic(err)
			}
			_, dim := db.Profile()
			r := rand.New(rand.NewSource(1))
			qs := make([][]float32, 256)
			for i := range qs {
				qs[i] = make([]float32, dim)
				for j := range qs[i] {
					qs[i][j] = float32(r.NormFloat64())
				}
			}
			for i := 0; i < 10; i++ {
				db.Search(memory.SearchRequest{Namespace: "ns0", Query: qs[i], TopK: 10})
			}
			var n int
			var mu sync.Mutex
			var wg sync.WaitGroup
			sizes := map[uint32]int{}
			deadline := time.Now().Add(*dur)
			start := time.Now()
			for c := 0; c < clients; c++ {
				wg.Add(1)
				go func(c int) {
					defer wg.Done()
					for i := 0; time.Now().Before(deadline); i++ {
						res, err := db.Search(memory.SearchRequest{Namespace: "ns0", Query: qs[(c*31+i)%len(qs)], TopK: 10})
						if err == nil {
							mu.Lock()
							n++
							sizes[res.Timings.BatchSize]++
							mu.Unlock()
						}
					}
				}(c)
			}
			wg.Wait()
			el := time.Since(start).Seconds()
			var keys []int
			for k := range sizes {
				keys = append(keys, int(k))
			}
			sort.Ints(keys)
			var parts []string
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%d:%d", k, sizes[uint32(k)]))
			}
			fmt.Printf("%-5s batch_max=%2d clients=%d qps=%6.0f batch sizes {%s}\n", *backend, bm, clients,
				float64(n)/el, strings.Join(parts, " "))
			db.Close()
		}
	}
}
