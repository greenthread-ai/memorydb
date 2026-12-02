package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
)

// generatorVersion changes whenever generated data would change.
const generatorVersion = "splitmix64-uniform-v1"

// dataset is one synthetic corpus: N single-chunk events with dim-sized
// vectors spread round-robin over L namespaces ("ns0".."ns{L-1}").
type dataset struct {
	N, Dim, Layout int
	Seed           uint64
	Dir            string
	Manifest       manifest
}

type manifest struct {
	Generator        string  `json:"generator"`
	N                int     `json:"n"`
	Dim              int     `json:"dim"`
	Layout           int     `json:"namespaces"`
	Seed             uint64  `json:"seed"`
	VectorSHA256     string  `json:"vector_sha256"`
	BuildSeconds     float64 `json:"build_seconds"`
	IngestVectorsSec float64 `json:"ingest_vectors_per_sec"`
	IngestBatch      int     `json:"ingest_batch_events"`
	DBBytes          uint64  `json:"db_bytes"`
	BuiltUTC         string  `json:"built_utc"`
}

func (d *dataset) name() string { return fmt.Sprintf("n%d-d%d-ns%d", d.N, d.Dim, d.Layout) }
func (d *dataset) path() string { return filepath.Join(d.Dir, "memory.db") }

func profileFor(dim int) *memory.Profile {
	return &memory.Profile{ID: fmt.Sprintf("synthetic-d%d", dim), Dim: uint32(dim), Provider: "synthetic",
		Model: generatorVersion, Revision: "1", Tokenizer: "none", Normalization: "l2-fp32"}
}

// splitmix64 stream; vector i of a dataset uses its own stream so any
// event can be regenerated independently.
type rng struct{ s uint64 }

func (r *rng) next() uint64 {
	r.s += 0x9E3779B97F4A7C15
	z := r.s
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func (r *rng) float() float32 {
	return float32(float64(r.next()>>11)/9007199254740992.0*2 - 1)
}

func vectorFor(seed uint64, i int, dim int, out []float32) {
	r := rng{s: seed ^ (uint64(i)+1)*0xD1B54A32D192ED03}
	for j := range out[:dim] {
		out[j] = r.float()
	}
}

// queryVectors returns n deterministic query vectors (a separate stream).
func queryVectors(seed uint64, n, dim int) [][]float32 {
	qs := make([][]float32, n)
	for i := range qs {
		qs[i] = make([]float32, dim)
		vectorFor(seed^0xA5A5A5A5A5A5A5A5, i, dim, qs[i])
	}
	return qs
}

// vectorHash regenerates the corpus and hashes the raw FP32 LE bytes.
func vectorHash(seed uint64, n, dim int) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s n=%d dim=%d seed=%d\n", generatorVersion, n, dim, seed)
	v := make([]float32, dim)
	buf := make([]byte, 4*dim)
	for i := 0; i < n; i++ {
		vectorFor(seed, i, dim, v)
		for j, x := range v {
			binary.LittleEndian.PutUint32(buf[4*j:], math.Float32bits(x))
		}
		h.Write(buf)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// snapshotEstimate mirrors the engine's snapshot sizing (matrix + scores
// rounded to 16 KiB pages, ids, small group tables).
func snapshotEstimate(n, dim int) uint64 {
	page := uint64(16384)
	round := func(b uint64) uint64 { return (b + page - 1) / page * page }
	return round(uint64(n)*uint64(dim)*4) + round(uint64(n)*4) + uint64(n)*8 + 1<<20
}

// ensure builds the dataset if it does not exist (or its manifest does not
// match), and verifies the generator reproduces the recorded hash.
func (d *dataset) ensure(budget uint64, logf func(string, ...any)) (reused bool, err error) {
	mpath := filepath.Join(d.Dir, "manifest.json")
	hash := vectorHash(d.Seed, d.N, d.Dim)
	if b, err := os.ReadFile(mpath); err == nil {
		var m manifest
		if json.Unmarshal(b, &m) == nil && m.Generator == generatorVersion && m.N == d.N && m.Dim == d.Dim &&
			m.Layout == d.Layout && m.Seed == d.Seed {
			if _, err := os.Stat(d.path()); err == nil {
				if m.VectorSHA256 != hash {
					return false, fmt.Errorf("%s: generator hash %s does not match manifest %s", d.name(), hash, m.VectorSHA256)
				}
				d.Manifest = m
				return true, nil
			}
		}
	}
	if err := os.RemoveAll(d.Dir); err != nil {
		return false, err
	}
	if err := os.MkdirAll(d.Dir, 0o755); err != nil {
		return false, err
	}
	logf("building %s", d.name())
	start := time.Now()
	db, err := memory.Open(memory.Options{Path: d.path(), Backend: memory.BackendCPU, Profile: profileFor(d.Dim),
		MaxNativeBytes: budget})
	if err != nil {
		return false, err
	}
	defer db.Close()
	const batch = 25000
	vec := make([]float32, d.Dim)
	for base := 0; base < d.N; base += batch {
		n := min(batch, d.N-base)
		evs := make([]memory.Event, n)
		for k := 0; k < n; k++ {
			i := base + k
			vectorFor(d.Seed, i, d.Dim, vec)
			text := []byte(fmt.Sprintf("synthetic event %d", i))
			evs[k] = memory.Event{
				Namespace: fmt.Sprintf("ns%d", i%d.Layout), EventID: fmt.Sprintf("e%d", i), ConversationID: "c0",
				Ordinal: int64(i), Role: "user", Text: text, CreatedAtMs: 1767225600000 + int64(i), Tokenizer: "none",
				ProfileID: profileFor(d.Dim).ID,
				Chunks:    []memory.Chunk{{ByteStart: 0, ByteEnd: uint32(len(text)), TokenCount: 1, Vector: append([]float32(nil), vec...)}},
			}
		}
		if _, err := db.Append(evs); err != nil {
			return false, fmt.Errorf("%s append at %d: %w", d.name(), base, err)
		}
	}
	st, err := db.Stats()
	if err != nil {
		return false, err
	}
	el := time.Since(start).Seconds()
	d.Manifest = manifest{Generator: generatorVersion, N: d.N, Dim: d.Dim, Layout: d.Layout, Seed: d.Seed,
		VectorSHA256: hash, BuildSeconds: el, IngestVectorsSec: float64(d.N) / el, IngestBatch: batch,
		DBBytes: st.DBBytes, BuiltUTC: time.Now().UTC().Format(time.RFC3339)}
	b, _ := json.MarshalIndent(d.Manifest, "", "  ")
	return false, os.WriteFile(mpath, b, 0o644)
}
