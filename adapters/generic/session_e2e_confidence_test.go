package generic

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/measurement"
	"github.com/takomitkm/PhlogoGnosis/selection"
)

// End-to-end negative control for 85f434a (measurement: discard values with
// illegal macro confidence). The existing evidence is layered: executor_confidence_test.go
// stops at measurement.Executor.Run, and selection/confidence_evidence_test.go starts from
// hand-built PathCandidate series and never exercises the producer side. These tests run
// one fixture from the malformed macro output through the production route
// Session.Measure -> Executor.Run -> Session.Observe -> Session.Recommend ->
// DecisionEngine.Decide. The macro is the only producer and dials nothing, so no
// network is involved.
//
// Every policy here runs with no confidence gate (MinConfidence 0, the legal
// "no gate" configuration). That is deliberate: a value retained under the
// legalized confidence 0 is legal evidence for selection, and with the default
// gate (0.3) it would merely be demoted to exploration, hiding the defect
// behind an unrelated stage. Without a gate the executor's discard is the only
// barrier between the malformed sample and the final selection.

// e2eConfidenceCases are the three illegal per-key confidence shapes.
var e2eConfidenceCases = []struct {
	name string
	conf float64
}{
	{name: "NaN", conf: math.NaN()},
	{name: "+Inf", conf: math.Inf(1)},
	{name: "2.0", conf: 2.0},
}

// e2eConfidencePaths returns three host paths: two legal (slow, fast) and the
// polluted one (dirty). The entries differ so the structural fingerprints, and
// therefore the path IDs, differ.
func e2eConfidencePaths(t *testing.T) (slow, fast, dirty domain.PathInstance) {
	t.Helper()
	slow = makeGenericPath(t, "e2e-slow", "target.example", 1, domain.EntryInterface{Kind: domain.EntryKindDirect})
	fast = makeGenericPath(t, "e2e-fast", "target.example", 1, domain.EntryInterface{Kind: domain.EntryKindInterface, Name: "eth1"})
	dirty = makeGenericPath(t, "e2e-dirty", "target.example", 1, domain.EntryInterface{Kind: domain.EntryKindHost, Name: "host-dirty"})
	return slow, fast, dirty
}

// e2eConfidenceSession wires a real Session (adapter -> executor -> decision
// engine) over the host paths with the given macro, matrices and policy.
func e2eConfidenceSession(t *testing.T, paths []domain.PathInstance, macro measurement.MacroExecutor, matrices []measurement.Matrix, policy selection.WorkloadPolicy) (*Session, domain.Workload) {
	t.Helper()
	host := &testHost{gen: 1, paths: paths, addrs: map[domain.PathID]string{}}
	adapter, err := New(host)
	if err != nil {
		t.Fatal(err)
	}
	registry := measurement.NewRegistry()
	if err := registry.RegisterMacro(macro); err != nil {
		t.Fatal(err)
	}
	for _, matrix := range matrices {
		if err := registry.RegisterMatrix(matrix); err != nil {
			t.Fatal(err)
		}
	}
	policies := selection.NewPolicyRegistry()
	if err := policies.Register(policy); err != nil {
		t.Fatal(err)
	}
	cfg := selection.DefaultDecisionConfig()
	cfg.MinConfidence = 0
	decisions, err := selection.NewDecisionEngineChecked(policies, cfg)
	if err != nil {
		t.Fatal(err)
	}
	session, err := NewSession(adapter, measurement.NewExecutor(registry), decisions, SessionOptions{TargetID: "e2e-confidence"})
	if err != nil {
		t.Fatal(err)
	}
	return session, policy.Workload
}

// e2eMeasureAll runs every path through Session.Measure and returns the run of
// each path, keyed by path ID.
func e2eMeasureAll(t *testing.T, session *Session, paths []domain.PathInstance, matrices []string) map[domain.PathID]measurement.RunResult {
	t.Helper()
	runs := map[domain.PathID]measurement.RunResult{}
	params := map[string]any{"url": "http://target.example/"}
	for _, path := range paths {
		run, err := session.Measure(context.Background(), path.ID, matrices, params)
		if err != nil {
			t.Fatalf("Measure(%s): %v", path.DisplayName, err)
		}
		if len(run.Results) != len(matrices) {
			t.Fatalf("Measure(%s) returned %d results, want %d", path.DisplayName, len(run.Results), len(matrices))
		}
		runs[path.ID] = run
	}
	return runs
}

// e2eResultFor returns the matrix result with the given matrix ID.
func e2eResultFor(run measurement.RunResult, matrixID string) measurement.MatrixResult {
	for _, res := range run.Results {
		if res.MatrixID == matrixID {
			return res
		}
	}
	return measurement.MatrixResult{}
}

// e2eRequireDiscardReasons asserts the exact two reasons a discarded result
// carries: the per-key confidence defect from confidenceFor, then the discard.
// A substring test would pass on the discard reason alone, which itself reads
// "value discarded: illegal macro confidence".
func e2eRequireDiscardReasons(t *testing.T, reasons []string, key, what string) {
	t.Helper()
	defect, discard := "confidence for "+key+" is ", "value discarded: illegal macro confidence"
	if len(reasons) != 2 || !strings.HasPrefix(reasons[0], defect) ||
		!strings.HasSuffix(reasons[0], ": must be finite and within [0,1]") || reasons[1] != discard {
		t.Fatalf("%s reasons = %q, want exactly [%s<value>: must be finite and within [0,1] %s]", what, reasons, defect, discard)
	}
}

// e2eRequireDiscarded asserts the producer side for the polluted path: the
// matrix result is already discarded when Measure returns it, and the sibling
// key from the same shared macro execution is untouched.
func e2eRequireDiscarded(t *testing.T, run measurement.RunResult, matrixID, key string) {
	t.Helper()
	discard := e2eResultFor(run, matrixID)
	if discard.State != domain.MetricUnknown || discard.State.HasValue() || discard.Value != nil || discard.Confidence != 0 {
		t.Fatalf("polluted matrix result = %+v, want unknown without a value and confidence 0", discard)
	}
	e2eRequireDiscardReasons(t, discard.Reasons, key, "polluted matrix result")
	if sibling := e2eResultFor(run, e2eMatrixJitter); sibling.State != domain.MetricMeasured || sibling.Value != 3.0 || sibling.Confidence != 0.5 {
		t.Fatalf("sibling matrix result = %+v, want measured 3 with confidence 0.5", sibling)
	}
}

func e2eRankedIDs(paths []selection.RankedPath) string {
	ids := make([]string, 0, len(paths))
	for _, p := range paths {
		ids = append(ids, string(p.Path.ID))
	}
	return "[" + strings.Join(ids, " ") + "]"
}

func e2eSelectedID(rec selection.Recommendation) string {
	if rec.Selected == nil {
		return "<nil>"
	}
	return string(rec.Selected.Path.ID)
}

// e2eLatencyMacro publishes an rtt.p50 sample plus a legal jitter sibling. For
// the dirty path only, the rtt.p50 value is the most attractive one under test
// and its per-key confidence is unusable.
type e2eLatencyMacro struct {
	dirtyPath domain.PathID
	fastPath  domain.PathID
	badConf   float64
	calls     atomic.Int32
}

const (
	e2eKeyRTT    = "e2e.rtt_p50"
	e2eKeyJitter = "e2e.jitter"

	e2eMatrixRTT    = "TEST_PING_P50_RTT"
	e2eMatrixJitter = "TEST_PING_JITTER"
)

func (m *e2eLatencyMacro) ID() string { return "e2e_confidence_probe" }

func (m *e2eLatencyMacro) Execute(_ context.Context, in measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	out := measurement.MacroOutput{
		Values: map[string]any{
			e2eKeyRTT:    80.0, // the slow legal path
			e2eKeyJitter: 3.0,
		},
		Confidence: map[string]float64{
			e2eKeyRTT:    0.9,
			e2eKeyJitter: 0.5,
		},
	}
	switch domain.PathID(in.PathID) {
	case m.fastPath:
		out.Values[e2eKeyRTT] = 60.0
	case m.dirtyPath:
		// Exactly the shape 85f434a discards: a value a producer could not
		// describe the reliability of, offered with the best latency.
		out.Values[e2eKeyRTT] = 1.0
		out.Confidence[e2eKeyRTT] = m.badConf
	}
	return out, nil
}

func e2eLatencyPolicy() selection.WorkloadPolicy {
	return selection.WorkloadPolicy{
		ID: "e2e-confidence-v1", Workload: domain.Workload("e2e_confidence"), TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0, DecisionTTL: 30 * time.Second,
		Constraints: []selection.Constraint{{Kind: selection.ConstraintPresent, Metric: selection.MetricRTTp50}},
		RankKeys: []selection.RankKey{
			{Metric: selection.MetricRTTp50, Direction: selection.LowerIsBetter, Aggregation: selection.AggP50},
			{Metric: selection.MetricJitter, Direction: selection.LowerIsBetter, Aggregation: selection.AggMean},
		},
	}
}

// TestE2EIllegalMacroConfidenceNeverReachesSelection runs one fixture per illegal
// confidence shape from the macro output to Decide. The polluted path offers the
// lowest latency, so a sample retained under the legalized confidence 0 would
// win the selection outright; after the discard it has no rtt.p50 at all, fails
// the present constraint and never enters the ranking.
func TestE2EIllegalMacroConfidenceNeverReachesSelection(t *testing.T) {
	for _, tc := range e2eConfidenceCases {
		t.Run(tc.name, func(t *testing.T) {
			slow, fast, dirty := e2eConfidencePaths(t)
			paths := []domain.PathInstance{slow, fast, dirty}
			macro := &e2eLatencyMacro{dirtyPath: dirty.ID, fastPath: fast.ID, badConf: tc.conf}
			matrices := []measurement.Matrix{
				{ID: e2eMatrixRTT, Version: "1", Kind: measurement.ValueKindFloat, Unit: "ms", MacroID: macro.ID(), OutputKey: e2eKeyRTT},
				{ID: e2eMatrixJitter, Version: "1", Kind: measurement.ValueKindFloat, Unit: "ms", MacroID: macro.ID(), OutputKey: e2eKeyJitter},
			}
			session, workload := e2eConfidenceSession(t, paths, macro, matrices, e2eLatencyPolicy())
			runs := e2eMeasureAll(t, session, paths, []string{e2eMatrixRTT, e2eMatrixJitter})

			rec, err := session.Recommend(context.Background(), workload)
			if err != nil {
				t.Fatalf("Recommend: %v", err)
			}
			// Target assertion, deliberately the first check: the decision must
			// not pick the polluted path even though it offered the best value
			// and there is no confidence gate to stop a confidence-0 sample.
			if selected := e2eSelectedID(rec); selected != string(fast.ID) {
				t.Fatalf("selected = %s, want the legal fast path %s: the rtt.p50 value kept under the illegal confidence %v re-entered ranking (ranked %s, exploration %s, excluded %+v)", selected, fast.ID, tc.conf, e2eRankedIDs(rec.Ranked), e2eRankedIDs(rec.Exploration), rec.Excluded)
			}
			// Decision layer: the legal order is unchanged, the polluted path is
			// excluded by the present constraint (not demoted to exploration,
			// where a legalized confidence-0 sample lands under a non-zero gate).
			if got := e2eRankedIDs(rec.Ranked); got != "["+string(fast.ID)+" "+string(slow.ID)+"]" {
				t.Fatalf("ranked = %s, want [fast slow]: the legal order must be unchanged", got)
			}
			if len(rec.Exploration) != 0 {
				t.Fatalf("exploration = %s, want none", e2eRankedIDs(rec.Exploration))
			}
			if len(rec.Excluded) != 1 || rec.Excluded[0].PathID != dirty.ID {
				t.Fatalf("excluded = %+v, want exactly the polluted path %s", rec.Excluded, dirty.ID)
			}
			if got := strings.Join(rec.Excluded[0].Reasons, "; "); got != "missing metric "+selection.MetricRTTp50 {
				t.Fatalf("excluded reasons = %q, want the discarded metric reported as missing", got)
			}
			if got := strings.Join(rec.MissingMetrics, ","); got != selection.MetricRTTp50 {
				t.Fatalf("missing metrics = %q, want %q", got, selection.MetricRTTp50)
			}
			if rec.Confidence != 0.5 {
				t.Fatalf("recommendation confidence = %v, want the fast path's 0.5", rec.Confidence)
			}
			// Session assembly: the polluted sample is Unknown without a value,
			// carries confidence 0 and keeps both reasons on the observation.
			bad := session.Series(dirty.ID)[selection.MetricRTTp50]
			if len(bad) != 1 {
				t.Fatalf("polluted %s series = %+v, want exactly one observation", selection.MetricRTTp50, bad)
			}
			if bad[0].State != domain.MetricUnknown || bad[0].Value != nil {
				t.Fatalf("polluted %s = state %q value %v, want unknown without a value", selection.MetricRTTp50, bad[0].State, bad[0].Value)
			}
			if bad[0].Confidence != 0 {
				t.Fatalf("polluted %s confidence = %v, want 0", selection.MetricRTTp50, bad[0].Confidence)
			}
			e2eRequireDiscardReasons(t, bad[0].Reasons, e2eKeyRTT, "polluted "+selection.MetricRTTp50+" observation")
			if err := bad[0].Validate(); err != nil {
				t.Fatalf("polluted observation is invalid: %v", err)
			}
			// Legal keys are untouched: the sibling's explicit 0.5 is taken
			// literally on every path, and the legal rtt.p50 samples keep 0.9.
			for _, path := range paths {
				jitter := session.Series(path.ID)[selection.MetricJitter]
				if len(jitter) != 1 || jitter[0].State != domain.MetricMeasured || jitter[0].Value == nil || *jitter[0].Value != 3 || jitter[0].Confidence != 0.5 {
					t.Fatalf("%s %s = %s, want measured 3 with confidence 0.5", path.DisplayName, selection.MetricJitter, e2eDescribeSeries(jitter))
				}
			}
			for _, legal := range []struct {
				path domain.PathInstance
				rtt  float64
			}{{slow, 80}, {fast, 60}} {
				rtt := session.Series(legal.path.ID)[selection.MetricRTTp50]
				if len(rtt) != 1 || rtt[0].State != domain.MetricMeasured || rtt[0].Value == nil || *rtt[0].Value != legal.rtt || rtt[0].Confidence != 0.9 {
					t.Fatalf("legal %s %s = %s, want measured %v with confidence 0.9", legal.path.DisplayName, selection.MetricRTTp50, e2eDescribeSeries(rtt), legal.rtt)
				}
			}
			// Producer side: one shared execution per path, and the polluted
			// matrix result is already discarded when Measure returns it.
			if got := macro.calls.Load(); got != 3 {
				t.Fatalf("macro calls = %d, want 3 (one per path, shared by both matrices)", got)
			}
			e2eRequireDiscarded(t, runs[dirty.ID], e2eMatrixRTT, e2eKeyRTT)
		})
	}
}

// e2eLossSequenceMacro publishes a loss sequence plus a legal jitter sibling,
// so the series-shaped key is the single illegal confidence in the fixture (the
// legal sibling also keeps the polluted path's run from ending as "no metric
// produced a value", which would short-circuit before Decide). The dirty path
// reports the calmest sequence (one single-packet burst); the legal paths
// report [F,T,T,F] (one burst of 2) and [T,T,F,T] (bursts 2 and 1).
type e2eLossSequenceMacro struct {
	dirtyPath domain.PathID
	slowPath  domain.PathID
	badConf   float64
	calls     atomic.Int32
}

const (
	e2eKeySequence    = "e2e.loss_sequence"
	e2eMatrixSequence = "TEST_PING_LOSS_SEQUENCE"
)

func (m *e2eLossSequenceMacro) ID() string { return "e2e_loss_sequence_probe" }

func (m *e2eLossSequenceMacro) Execute(_ context.Context, in measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	loss, conf := []bool{false, true, true, false}, 0.8 // fast: one burst of 2
	switch domain.PathID(in.PathID) {
	case m.slowPath:
		loss = []bool{true, true, false, true} // bursts 2 and 1
	case m.dirtyPath:
		loss, conf = []bool{false, false, true, false}, m.badConf // one burst of 1
	}
	return measurement.MacroOutput{
		Values:     map[string]any{e2eKeySequence: loss, e2eKeyJitter: 3.0},
		Confidence: map[string]float64{e2eKeySequence: conf, e2eKeyJitter: 0.5},
	}, nil
}

// e2eDescribeObservation renders a value-carrying observation for failure
// messages (the Value pointer itself is not informative).
func e2eDescribeObservation(o domain.Observation) string {
	value := "nil"
	if o.Value != nil {
		value = fmt.Sprintf("%v", *o.Value)
	}
	return fmt.Sprintf("state %q value %s confidence %v", o.State, value, o.Confidence)
}

func e2eDescribeSeries(obs []domain.Observation) string {
	switch len(obs) {
	case 0:
		return "no observations"
	case 1:
		return e2eDescribeObservation(obs[0])
	}
	return fmt.Sprintf("%d observations, first %s", len(obs), e2eDescribeObservation(obs[0]))
}

// TestE2EIllegalMacroConfidenceSeriesKeyAlone is the series-valued counterpart
// of the test above and the e2e record for the "M_SERIES alone" question: the
// only illegal per-key confidence sits on a ValueKindSeries output, which
// Session.Observe turns into RFC 3611-style burst metrics. With the discard,
// no burst observation is synthesized for the polluted path and it is excluded;
// without it, a retained sequence yields burst metrics under confidence 0 that
// rank first because the reported burst is the shortest.
func TestE2EIllegalMacroConfidenceSeriesKeyAlone(t *testing.T) {
	burstMetrics := []string{selection.MetricLossBurstCount, selection.MetricLossBurstMax, selection.MetricLossBurstMean}
	policy := selection.WorkloadPolicy{
		ID: "e2e-series-confidence-v1", Workload: domain.Workload("e2e_series_confidence"), TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0, DecisionTTL: 30 * time.Second,
		Constraints: []selection.Constraint{{Kind: selection.ConstraintPresent, Metric: selection.MetricLossBurstMax}},
		RankKeys: []selection.RankKey{
			{Metric: selection.MetricLossBurstMax, Direction: selection.LowerIsBetter, Aggregation: selection.AggMax},
			{Metric: selection.MetricLossBurstMean, Direction: selection.LowerIsBetter, Aggregation: selection.AggMean},
		},
	}
	for _, tc := range e2eConfidenceCases {
		t.Run(tc.name, func(t *testing.T) {
			slow, fast, dirty := e2eConfidencePaths(t)
			paths := []domain.PathInstance{slow, fast, dirty}
			macro := &e2eLossSequenceMacro{dirtyPath: dirty.ID, slowPath: slow.ID, badConf: tc.conf}
			matrices := []measurement.Matrix{
				{ID: e2eMatrixSequence, Version: "1", Kind: measurement.ValueKindSeries, Unit: "packets", MacroID: macro.ID(), OutputKey: e2eKeySequence},
				{ID: e2eMatrixJitter, Version: "1", Kind: measurement.ValueKindFloat, Unit: "ms", MacroID: macro.ID(), OutputKey: e2eKeyJitter},
			}
			session, workload := e2eConfidenceSession(t, paths, macro, matrices, policy)
			runs := e2eMeasureAll(t, session, paths, []string{e2eMatrixSequence, e2eMatrixJitter})

			rec, err := session.Recommend(context.Background(), workload)
			if err != nil {
				t.Fatalf("Recommend: %v", err)
			}
			// Target assertion, deliberately the first check: slow wins on the
			// legal paths (burst max 2, mean 1.5) over fast (burst max 2, mean 2).
			if selected := e2eSelectedID(rec); selected != string(slow.ID) {
				t.Fatalf("selected = %s, want the legal slow path %s: the loss sequence kept under the illegal confidence %v re-entered ranking (ranked %s, exploration %s, excluded %+v)", selected, slow.ID, tc.conf, e2eRankedIDs(rec.Ranked), e2eRankedIDs(rec.Exploration), rec.Excluded)
			}
			if got := e2eRankedIDs(rec.Ranked); got != "["+string(slow.ID)+" "+string(fast.ID)+"]" {
				t.Fatalf("ranked = %s, want [slow fast]: the legal order must be unchanged", got)
			}
			if len(rec.Exploration) != 0 {
				t.Fatalf("exploration = %s, want none", e2eRankedIDs(rec.Exploration))
			}
			if len(rec.Excluded) != 1 || rec.Excluded[0].PathID != dirty.ID {
				t.Fatalf("excluded = %+v, want exactly the polluted path %s", rec.Excluded, dirty.ID)
			}
			if got := strings.Join(rec.Excluded[0].Reasons, "; "); got != "missing metric "+selection.MetricLossBurstMax {
				t.Fatalf("excluded reasons = %q, want the discarded sequence reported as a missing burst metric", got)
			}
			if got := strings.Join(rec.MissingMetrics, ","); got != selection.MetricLossBurstMax {
				t.Fatalf("missing metrics = %q, want %q", got, selection.MetricLossBurstMax)
			}
			if rec.Confidence != 0.8 {
				t.Fatalf("recommendation confidence = %v, want the slow path's 0.8", rec.Confidence)
			}
			// Session assembly: no synthetic burst observation for the polluted
			// path; the legal paths keep theirs under the explicit 0.8.
			dirtySeries := session.Series(dirty.ID)
			for _, metric := range burstMetrics {
				if len(dirtySeries[metric]) != 0 {
					t.Fatalf("polluted %s series = %+v, want no observation synthesized from a discarded sequence", metric, dirtySeries[metric])
				}
			}
			for _, legal := range []struct {
				path             domain.PathInstance
				count, max, mean float64
			}{{fast, 1, 2, 2}, {slow, 2, 2, 1.5}} {
				series := session.Series(legal.path.ID)
				for metric, want := range map[string]float64{selection.MetricLossBurstCount: legal.count, selection.MetricLossBurstMax: legal.max, selection.MetricLossBurstMean: legal.mean} {
					obs := series[metric]
					if len(obs) != 1 || obs[0].State != domain.MetricMeasured || obs[0].Value == nil || *obs[0].Value != want || obs[0].Confidence != 0.8 {
						t.Fatalf("%s %s = %s, want measured %v with confidence 0.8", legal.path.DisplayName, metric, e2eDescribeSeries(obs), want)
					}
				}
			}
			// Producer side: the sequence result is discarded before Observe.
			if got := macro.calls.Load(); got != 3 {
				t.Fatalf("macro calls = %d, want 3", got)
			}
			e2eRequireDiscarded(t, runs[dirty.ID], e2eMatrixSequence, e2eKeySequence)
		})
	}
}
