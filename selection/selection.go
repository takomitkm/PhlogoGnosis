// Package selection implements hard filtering, soft scoring and a path decision
// policy with hysteresis, minimum samples, confirmation and cooldown.
package selection

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/engine"
	"github.com/takomitkm/PhlogoGnosis/scoring"
)

// Candidate is one scored node.
type Candidate struct {
	Node        domain.Node
	Score       scoring.MultiScore
	Healthy     bool
	SampleCount int
	UpdatedAt   time.Time
}

// Policy defines selection behavior.
type Policy struct {
	MinScore             float64
	MinSamples           int
	SwitchMargin         float64
	Confirmations        int
	Cooldown             time.Duration
	KeepCurrentIfHealthy bool
	AllowedProtocols     []domain.Protocol
}

// Decision is a selection result bound to a catalog generation.
type Decision struct {
	TargetID          string
	NodeID            domain.NodeID
	Previous          domain.NodeID
	Score             float64
	Reason            string
	CatalogGeneration uint64
	DecidedAt         time.Time
	Confirmed         bool
}

// Selector holds per-target hysteresis state. Safe for concurrent use.
type Selector struct {
	mu      sync.Mutex
	policy  Policy
	initErr error
	states  map[string]*state
}

type state struct {
	current     domain.NodeID
	lastSwitch  time.Time
	pendingID   domain.NodeID
	pendingWins int
}

// Validate checks the legacy selector policy's numeric thresholds. MinScore and
// SwitchMargin are compared directly against scoring.MultiScore values, which
// clamp01 normalizes into [0,1]; SwitchMargin here is an absolute score
// difference (best must beat current by at least this), NOT the relative gain
// used by DecisionConfig.SwitchMargin, so no fixed [0,1] range is imposed on it.
// A NaN threshold silently defeats the comparison: `best < current + NaN` is
// always false so a NaN SwitchMargin disables the switch-margin gate, and
// `score < NaN` is always false so a NaN MinScore disables the eligibility
// floor; ±Inf admit or drop every candidate. All non-finite values are rejected;
// finite behavior is unchanged.
func (p Policy) Validate() error {
	if !isFiniteMetric(p.MinScore) {
		return fmt.Errorf("selection: selector policy: min score %v must be finite", p.MinScore)
	}
	if !isFiniteMetric(p.SwitchMargin) {
		return fmt.Errorf("selection: selector policy: switch margin %v must be finite", p.SwitchMargin)
	}
	return nil
}

// NewSelector creates a Selector. It preserves the original single-return
// signature for source compatibility. An invalid policy is retained as an
// initialization error reported by Decide (never silently ignored). New code
// should prefer NewSelectorChecked, which returns the error immediately.
func NewSelector(policy Policy) *Selector {
	s, _ := newSelector(policy)
	return s
}

// NewSelectorChecked creates a Selector and reports an invalid policy directly.
// Both constructors share identical initialization and error semantics.
func NewSelectorChecked(policy Policy) (*Selector, error) {
	s, err := newSelector(policy)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func newSelector(policy Policy) (*Selector, error) {
	var initErr error
	if err := policy.Validate(); err != nil {
		initErr = fmt.Errorf("selection: invalid selector policy: %w", err)
	}
	if policy.Confirmations < 1 {
		policy.Confirmations = 1
	}
	// Clone the caller-owned slice so later mutations cannot change which
	// protocols this selector accepts.
	policy.AllowedProtocols = append([]domain.Protocol(nil), policy.AllowedProtocols...)
	return &Selector{policy: policy, initErr: initErr, states: map[string]*state{}}, initErr
}

// Decide chooses a node for a target. It never modifies the engine; applying the
// decision is a separate validated step.
func (s *Selector) Decide(targetID string, candidates []Candidate, generation uint64, now time.Time) (Decision, error) {
	if s.initErr != nil {
		return Decision{}, s.initErr
	}
	if targetID == "" {
		return Decision{}, errors.New("selection: target id is required")
	}
	if generation == 0 {
		return Decision{}, errors.New("selection: generation is required")
	}
	eligible := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		// Reject non-finite scores before the MinScore comparison: NaN and +Inf
		// are never below a finite floor, so they would otherwise reach the sort.
		if !c.Healthy || c.SampleCount < s.policy.MinSamples || !isFiniteMetric(c.Score.Value) || c.Score.Value < s.policy.MinScore {
			continue
		}
		if len(s.policy.AllowedProtocols) > 0 && !protocolAllowed(c.Node.Protocol, s.policy.AllowedProtocols) {
			continue
		}
		eligible = append(eligible, c)
	}
	sort.Slice(eligible, func(i, j int) bool {
		if eligible[i].Score.Value == eligible[j].Score.Value {
			return eligible[i].Node.ID < eligible[j].Node.ID
		}
		return eligible[i].Score.Value > eligible[j].Score.Value
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[targetID]
	if st == nil {
		st = &state{}
		s.states[targetID] = st
	}
	if len(eligible) == 0 {
		// Drop the invalid current path and any pending confirmation so the next
		// eligible candidate starts as an initial selection instead of reviving
		// stale state, and return the no-eligible error rather than a decision
		// for the ineligible node.
		*st = state{}
		return Decision{}, errors.New("selection: no eligible candidate")
	}
	best := eligible[0]
	current := findCandidate(eligible, st.current)
	if current == nil && st.current != "" {
		// Current is unhealthy/missing: fail over immediately.
		previous := st.current
		st.current = best.Node.ID
		st.lastSwitch = now
		st.pendingID, st.pendingWins = "", 0
		return Decision{TargetID: targetID, NodeID: best.Node.ID, Previous: previous, Score: best.Score.Value,
			Reason: "failover: current path not eligible", CatalogGeneration: generation, DecidedAt: now, Confirmed: true}, nil
	}
	if current == nil {
		st.current = best.Node.ID
		st.lastSwitch = now
		return Decision{TargetID: targetID, NodeID: best.Node.ID, Score: best.Score.Value,
			Reason: "initial selection", CatalogGeneration: generation, DecidedAt: now, Confirmed: true}, nil
	}
	if s.policy.KeepCurrentIfHealthy {
		if now.Sub(st.lastSwitch) < s.policy.Cooldown {
			return Decision{TargetID: targetID, NodeID: current.Node.ID, Previous: current.Node.ID, Score: current.Score.Value,
				Reason: "cooldown active; current path retained", CatalogGeneration: generation, DecidedAt: now}, nil
		}
		if best.Node.ID != current.Node.ID && best.Score.Value < current.Score.Value+s.policy.SwitchMargin {
			st.pendingID, st.pendingWins = "", 0
			return Decision{TargetID: targetID, NodeID: current.Node.ID, Previous: current.Node.ID, Score: current.Score.Value,
				Reason:            fmt.Sprintf("switch margin not met (best %.4f < current %.4f + %.4f)", best.Score.Value, current.Score.Value, s.policy.SwitchMargin),
				CatalogGeneration: generation, DecidedAt: now}, nil
		}
		if best.Node.ID == current.Node.ID {
			st.pendingID, st.pendingWins = "", 0
			return Decision{TargetID: targetID, NodeID: current.Node.ID, Previous: current.Node.ID, Score: current.Score.Value,
				Reason: "current path remains best", CatalogGeneration: generation, DecidedAt: now}, nil
		}
		if st.pendingID != best.Node.ID {
			st.pendingID = best.Node.ID
			st.pendingWins = 1
		} else {
			st.pendingWins++
		}
		if st.pendingWins < s.policy.Confirmations {
			return Decision{TargetID: targetID, NodeID: current.Node.ID, Previous: current.Node.ID, Score: current.Score.Value,
				Reason: "candidate confirmation pending", CatalogGeneration: generation, DecidedAt: now}, nil
		}
	}
	previous := st.current
	st.current = best.Node.ID
	st.lastSwitch = now
	st.pendingID, st.pendingWins = "", 0
	return Decision{TargetID: targetID, NodeID: best.Node.ID, Previous: previous, Score: best.Score.Value,
		Reason: "selected best eligible candidate", CatalogGeneration: generation, DecidedAt: now, Confirmed: true}, nil
}

func protocolAllowed(p domain.Protocol, allowed []domain.Protocol) bool {
	for _, a := range allowed {
		if a == p {
			return true
		}
	}
	return false
}

func findCandidate(candidates []Candidate, id domain.NodeID) *Candidate {
	for i := range candidates {
		if candidates[i].Node.ID == id {
			return &candidates[i]
		}
	}
	return nil
}

// Validate checks a decision against the target and catalog snapshot before it is
// applied. This is the stale-decision guard.
func (s *Selector) Validate(decision Decision, target domain.OptimizationTarget, snapshot domain.CatalogSnapshot) error {
	if decision.TargetID != target.ID {
		return errors.New("selection: decision target mismatch")
	}
	if target.Generation != snapshot.Generation {
		return fmt.Errorf("selection: target generation %d != snapshot %d", target.Generation, snapshot.Generation)
	}
	if decision.CatalogGeneration != snapshot.Generation {
		return fmt.Errorf("selection: stale decision generation %d (snapshot %d)", decision.CatalogGeneration, snapshot.Generation)
	}
	if _, ok := snapshot.GetNode(decision.NodeID); !ok {
		return errors.New("selection: decided node not in snapshot")
	}
	found := false
	for _, id := range target.Candidates {
		if id == decision.NodeID {
			found = true
			break
		}
	}
	if !found {
		return errors.New("selection: decided node not a target candidate")
	}
	return nil
}

// Apply validates a decision against the active target/snapshot, then submits it
// through the engine OptimizationSink. This is the only Core path that mutates an
// engine selection.
func (s *Selector) Apply(ctx context.Context, sink engine.OptimizationSink, decision Decision, target domain.OptimizationTarget, snapshot domain.CatalogSnapshot) error {
	if err := s.Validate(decision, target, snapshot); err != nil {
		return err
	}
	return sink.Apply(ctx, engine.SelectionDecision{
		TargetID:          decision.TargetID,
		NodeID:            decision.NodeID,
		CatalogGeneration: decision.CatalogGeneration,
		Explanation:       decision.Reason,
		DecidedAt:         decision.DecidedAt.UnixNano(),
	})
}
