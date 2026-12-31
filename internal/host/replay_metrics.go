package host

import (
	goruntime "runtime"
	"runtime/metrics"
	"slices"
	"time"

	"github.com/eslzzyl/krkrgo/internal/runtime"
)

// ReplayMetrics describes a measured headless replay. Duration fields are
// nanoseconds. The initial frame is reported separately from subsequent ticks.
// Memory counters cover replay execution and the retained replay result.
type ReplayMetrics struct {
	WallNS               time.Duration `json:"wall_ns"`
	FirstFrameNS         time.Duration `json:"first_frame_ns"`
	Tick                 replayLatency `json:"tick"`
	Capture              replayLatency `json:"capture"`
	Frame                replayLatency `json:"frame"`
	AllocatedBytes       uint64        `json:"allocated_bytes"`
	Allocations          uint64        `json:"allocations"`
	PeakSampledHeapBytes uint64        `json:"peak_sampled_heap_bytes"`
	GCCycles             uint32        `json:"gc_cycles"`
	GCPauseNS            uint64        `json:"gc_pause_ns"`
}

type replayLatency struct {
	Samples int           `json:"samples"`
	P50     time.Duration `json:"p50_ns"`
	P95     time.Duration `json:"p95_ns"`
	P99     time.Duration `json:"p99_ns"`
	Max     time.Duration `json:"max_ns"`
}

func summarizeReplayLatency(samples []time.Duration) replayLatency {
	if len(samples) == 0 {
		return replayLatency{}
	}
	slices.Sort(samples)
	nearestRank := func(percent int) time.Duration {
		return samples[(len(samples)*percent-1)/100]
	}
	return replayLatency{len(samples), nearestRank(50), nearestRank(95), nearestRank(99), samples[len(samples)-1]}
}

type replayMeter struct {
	heap           [1]metrics.Sample
	peakHeap       uint64
	firstFrame     time.Duration
	seenFirstFrame bool
	tick           []time.Duration
	capture        []time.Duration
	frame          []time.Duration
}

func (m *replayMeter) sampleHeap() {
	metrics.Read(m.heap[:])
	m.peakHeap = max(m.peakHeap, m.heap[0].Value.Uint64())
}

func (m *replayMeter) record(tick, capture, frame time.Duration) {
	m.sampleHeap()
	if !m.seenFirstFrame {
		m.firstFrame = frame
		m.seenFirstFrame = true
		return
	}
	m.tick = append(m.tick, tick)
	m.capture = append(m.capture, capture)
	m.frame = append(m.frame, frame)
}

// RunMeasured measures the same execution and produces the same deterministic
// output as Run. Frame measurements include replay frame/audio hashing; they
// measure no GPU submission, native presentation or device audio output.
func (r *Replay) RunMeasured(session *runtime.Session, stepMS uint64) (ReplayResult, ReplayMetrics, error) {
	meter := replayMeter{heap: [1]metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}}
	var before, after goruntime.MemStats
	goruntime.ReadMemStats(&before)
	start := time.Now()
	meter.sampleHeap()
	result, err := r.run(session, stepMS, &meter)
	wall := time.Since(start)
	meter.sampleHeap()
	goruntime.ReadMemStats(&after)
	return result, ReplayMetrics{
		WallNS:               wall,
		FirstFrameNS:         meter.firstFrame,
		Tick:                 summarizeReplayLatency(meter.tick),
		Capture:              summarizeReplayLatency(meter.capture),
		Frame:                summarizeReplayLatency(meter.frame),
		AllocatedBytes:       after.TotalAlloc - before.TotalAlloc,
		Allocations:          after.Mallocs - before.Mallocs,
		PeakSampledHeapBytes: meter.peakHeap,
		GCCycles:             after.NumGC - before.NumGC,
		GCPauseNS:            after.PauseTotalNs - before.PauseTotalNs,
	}, err
}
