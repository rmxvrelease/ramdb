package db

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"
)

// Comparação rápida entre as implementações de DBEngine.
// go test ./db -run '^$' -bench 'BenchmarkCompare' -benchtime 2s

const (
	cmpPreload  = 20_000 // > MemTableLimit, para o InMemEngine ter SSTables
	cmpValueLen = 100
)

type engineFactory struct {
	name string
	make func(b *testing.B) DBEngine
}

func cmpEngines() []engineFactory {
	return []engineFactory{
		{"PureMem", func(b *testing.B) DBEngine { return NewPureMemEngine() }},
		{"InMem-LSM", func(b *testing.B) DBEngine {
			limparSSTables()
			b.Cleanup(func() { time.Sleep(200 * time.Millisecond); limparSSTables() })
			return NewInMemEngine()
		}},
		{"InDisk-SQLite", func(b *testing.B) DBEngine {
			e, err := NewInDiskEngine(filepath.Join(b.TempDir(), "bench.db"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { e.Close() })
			return e
		}},
	}
}

func cmpKey(i int) []byte { return fmt.Appendf(nil, "key_%08d", i) }

var cmpValue = make([]byte, cmpValueLen)

func preload(b *testing.B, e DBEngine) {
	for i := range cmpPreload {
		if err := e.Put(cmpKey(i), cmpValue); err != nil {
			b.Fatal(err)
		}
	}
	time.Sleep(300 * time.Millisecond) // deixa os flushes do LSM assentarem
}

func BenchmarkCompare_Put(b *testing.B) {
	for _, f := range cmpEngines() {
		b.Run(f.name, func(b *testing.B) {
			e := f.make(b)
			i := 0
			for b.Loop() {
				if err := e.Put(cmpKey(i), cmpValue); err != nil {
					b.Fatal(err)
				}
				i++
			}
		})
	}
}

func BenchmarkCompare_GetHit(b *testing.B) {
	for _, f := range cmpEngines() {
		b.Run(f.name, func(b *testing.B) {
			e := f.make(b)
			preload(b, e)
			r := rand.New(rand.NewPCG(1, 2))
			for b.Loop() {
				if _, err := e.Get(cmpKey(r.IntN(cmpPreload))); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCompare_GetMiss(b *testing.B) {
	for _, f := range cmpEngines() {
		b.Run(f.name, func(b *testing.B) {
			e := f.make(b)
			preload(b, e)
			i := 0
			for b.Loop() {
				if _, err := e.Get(cmpKey(cmpPreload + i)); err != ErrKeyNotFound {
					b.Fatal(err)
				}
				i++
			}
		})
	}
}

func BenchmarkCompare_Delete(b *testing.B) {
	for _, f := range cmpEngines() {
		b.Run(f.name, func(b *testing.B) {
			e := f.make(b)
			preload(b, e)
			i := 0
			for b.Loop() {
				if err := e.Delete(cmpKey(i % cmpPreload)); err != nil {
					b.Fatal(err)
				}
				i++
			}
		})
	}
}

// 90% leituras / 10% escritas, com todas as CPUs.
func BenchmarkCompare_ParallelMixed(b *testing.B) {
	for _, f := range cmpEngines() {
		b.Run(f.name, func(b *testing.B) {
			e := f.make(b)
			preload(b, e)
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				r := rand.New(rand.NewPCG(rand.Uint64(), 0))
				for pb.Next() {
					k := cmpKey(r.IntN(cmpPreload))
					if r.IntN(10) == 0 {
						if err := e.Put(k, cmpValue); err != nil {
							b.Fatal(err)
						}
					} else if _, err := e.Get(k); err != nil && err != ErrKeyNotFound {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
