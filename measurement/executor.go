package measurement

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/engine"
	"github.com/takomitkm/PhlogoGnosis/security"
)

// Request asks Core to execute a set of matrices for one node or one path.
// PathID is required for end-to-end path measurements; NodeID remains supported
// for node-level measurement.
type Request struct {
	NodeID       string
	PathID       string
	PathRevision string
	CatalogID    string
	Generation   uint64
	Matrices     []string
	Params       map[string]any

	// Measurement context. Scope defaults to node_connectivity for node requests
	// and path_end_to_end for path requests; callers that only dial the node must
	// set ScopeNodeEntry/ScopeNodeExit explicitly.
	Target           domain.TargetScope
	Scope            domain.MeasurementScope
	Protocol         string
	ProbeMethod      string
	Source           domain.MeasurementSource
	Observer         string
	NetworkInterface string
	Confidence       float64
	ValidFor         time.Duration
	Capabilities     map[string]bool

	Guard  *security.Guard
	Budget *Budget

	DialStream     func(context.Context) (netConn, error)
	DialPacket     func(context.Context) (packetConn, error)
	DialNetwork    func(context.Context, string) (netConn, error)
	DialStreamAddr func(context.Context, string, string) (netConn, error)
	DialPacketAddr func(context.Context, string, string) (packetConn, error)
	DialQUIC       func(context.Context, engine.QUICProbeRequest) (engine.QUICHandshakeResult, error)
	DialPMTU       func(context.Context, engine.PMTUProbeRequest) (engine.PMTUProbeResult, error)
}

// RunResult is a full node/path measurement pass.
type RunResult struct {
	NodeID     string
	PathID     string
	Generation uint64
	StartedAt  time.Time
	Results    []MatrixResult
}

// Executor runs Matrix sets with shared Macro executions.
type Executor struct {
	registry *Registry
	mu       sync.Mutex
	locks    map[string]*sync.Mutex
}

// NewExecutor creates an Executor.
func NewExecutor(registry *Registry) *Executor {
	return &Executor{registry: registry, locks: map[string]*sync.Mutex{}}
}

// Registry returns the matrix/macro registry used by the executor.
func (e *Executor) Registry() *Registry { return e.registry }

func (e *Executor) lockFor(key string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	lock := e.locks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		e.locks[key] = lock
	}
	return lock
}

// Run executes requested matrices. One Macro execution is shared by all matrices
// that reference it (same macro/node/params/generation).
func (e *Executor) Run(ctx context.Context, req Request) (RunResult, error) {
	if req.NodeID == "" && req.PathID == "" {
		return RunResult{}, errors.New("measurement: node id or path id is required")
	}
	if len(req.Matrices) == 0 {
		return RunResult{}, errors.New("measurement: no matrices requested")
	}
	// Fail closed on an unusable request confidence before resolving any matrix:
	// a non-finite or out-of-range value cannot be turned into the default 1,
	// because that would hand full confidence to measurements the caller said
	// nothing trustworthy about. Zero stays legal and still means "unspecified".
	if !legalConfidence(req.Confidence) {
		return RunResult{}, fmt.Errorf("measurement: request confidence %v must be finite and within [0,1]", req.Confidence)
	}
	matrices := make([]Matrix, len(req.Matrices))
	for i, id := range req.Matrices {
		m, ok := e.registry.Matrix(id)
		if !ok {
			return RunResult{}, fmt.Errorf("measurement: matrix %s not registered", id)
		}
		matrices[i] = m
	}
	prov := requestProvenance(req)
	out := RunResult{NodeID: req.NodeID, PathID: req.PathID, Generation: req.Generation, StartedAt: time.Now().UTC()}
	type cachedMacroResult struct {
		out MacroOutput
		err error
	}
	cache := map[string]cachedMacroResult{}
	var cacheMu sync.Mutex
	errorsCh := make(chan error, len(req.Matrices))
	var wg sync.WaitGroup
	var resultMu sync.Mutex
	now := time.Now().UTC()

	for _, matrix := range matrices {
		wg.Add(1)
		go func(matrix Matrix) {
			defer wg.Done()
			if matrix.RequiredCapability != "" && !req.Capabilities[matrix.RequiredCapability] {
				resultMu.Lock()
				out.Results = append(out.Results, MatrixResult{
					MatrixID: matrix.ID, NodeID: req.NodeID, PathID: req.PathID,
					MacroID: matrix.MacroID, Timestamp: now.UnixNano(),
					State: domain.MetricUnsupported, Unit: matrix.Unit,
					Reasons:    []string{"required capability missing: " + matrix.RequiredCapability},
					Provenance: prov,
				})
				resultMu.Unlock()
				return
			}
			key, err := cacheKey(matrix.MacroID, req)
			if err != nil {
				errorsCh <- err
				return
			}
			lock := e.lockFor(key)
			lock.Lock()
			defer lock.Unlock()
			cacheMu.Lock()
			cached, hit := cache[key]
			cacheMu.Unlock()
			var macroOut MacroOutput
			var macroErr error
			if hit {
				macroOut = cached.out
				macroErr = cached.err
			} else {
				macro, ok := e.registry.Macro(matrix.MacroID)
				if !ok {
					errorsCh <- fmt.Errorf("measurement: macro %s not registered", matrix.MacroID)
					return
				}
				input := requestInput(req, prov)
				macroOut, macroErr = macro.Execute(ctx, input)
				// Cache the raw (output, error) pair so cache hits classify
				// identically; a macro failure stays isolated to its matrices.
				cacheMu.Lock()
				cache[key] = cachedMacroResult{out: macroOut, err: macroErr}
				cacheMu.Unlock()
			}
			result := classifyResult(matrix, macroOut, macroErr, req, prov, now)
			resultMu.Lock()
			out.Results = append(out.Results, result)
			resultMu.Unlock()
		}(matrix)
	}
	wg.Wait()
	close(errorsCh)
	for err := range errorsCh {
		if err != nil {
			return RunResult{}, err
		}
	}
	if ctx.Err() != nil {
		return RunResult{}, ctx.Err()
	}
	sort.Slice(out.Results, func(i, j int) bool { return out.Results[i].MatrixID < out.Results[j].MatrixID })
	usable := 0
	allFailed := len(out.Results) > 0
	for _, res := range out.Results {
		if res.State.HasValue() {
			usable++
		}
		if res.State != domain.MetricFailed && res.State != domain.MetricUnknown {
			allFailed = false
		}
	}
	if allFailed && usable == 0 {
		return out, errors.New("measurement: no metric produced a value")
	}
	return out, nil
}

// classifyResult turns a macro output into a four-state matrix result. A missing
// value is Unknown (not zero), an error field is Failed, and an explicit
// unsupported error is Unsupported. A value-carrying result whose per-key macro
// confidence is illegal is discarded to Unknown without a value: it is neither
// decision evidence (confidence 0 would otherwise be legal) nor an explicit
// failure (which would fabricate runtime-health failure evidence).
func classifyResult(matrix Matrix, macroOut MacroOutput, macroErr error, req Request, prov domain.Provenance, now time.Time) MatrixResult {
	key := matrix.OutputKey
	if key == "" {
		key = matrix.ID
	}
	result := MatrixResult{
		MatrixID: matrix.ID, NodeID: req.NodeID, PathID: req.PathID,
		MacroID: matrix.MacroID, Timestamp: now.UnixNano(), Unit: matrix.Unit,
		Provenance: prov,
	}
	conf, confInvalid, confReason := confidenceFor(req, macroOut, key)
	result.Confidence = conf
	if confReason != "" {
		result.Reasons = append(result.Reasons, confReason)
	}
	if req.ValidFor > 0 {
		result.ValidUntil = now.Add(req.ValidFor)
	}
	if macroErr != nil {
		result.State = domain.MetricFailed
		if errors.Is(macroErr, ErrMetricUnsupported) {
			result.State = domain.MetricUnsupported
		}
		result.Err = macroErr.Error()
		result.Reasons = append(result.Reasons, macroErr.Error())
		return result
	}
	raw, exists := macroOut.Values[key]
	if !exists && matrix.OutputKey != "" {
		raw, exists = macroOut.Values[matrix.ID]
	}
	errText := macroOut.Errors[matrix.ID]
	if errText == "" {
		errText = macroOut.Errors[key]
	}
	if errText == "" && !exists {
		errText = macroOut.Errors["macro"]
	}
	state := domain.MetricMeasured
	if explicit, ok := macroOut.States[key]; ok && explicit.Valid() {
		state = explicit
	}
	switch {
	case errText != "":
		state = domain.MetricFailed
		result.Err = errText
		result.Reasons = append(result.Reasons, errText)
		exists = false
	case !exists:
		if state == domain.MetricMeasured {
			state = domain.MetricUnknown
		}
		result.Reasons = append(result.Reasons, "metric not produced by macro")
	}
	if exists && state == domain.MetricMeasured {
		state = deriveState(raw)
	}
	if confInvalid && state.HasValue() {
		// Malformed macro confidence must not keep the sample: confidence 0 is a
		// legal value downstream, so a retained value would re-enter selection
		// aggregation and health as valid evidence. Unknown without a value keeps
		// it out of both, and stays distinct from Failed so no runtime-health
		// failure is fabricated for it.
		state = domain.MetricUnknown
		result.Reasons = append(result.Reasons, "value discarded: illegal macro confidence")
	}
	if !state.HasValue() {
		result.State = state
		result.Value = nil
		return result
	}
	result.State = state
	result.Value = raw
	return result
}

// deriveState treats a numeric zero as MetricZero (a real measurement), while
// non-numeric values (bool false, empty string, slices) stay Measured.
func deriveState(raw any) domain.MetricState {
	switch v := raw.(type) {
	case float64:
		if v == 0 {
			return domain.MetricZero
		}
	case float32:
		if v == 0 {
			return domain.MetricZero
		}
	case int:
		if v == 0 {
			return domain.MetricZero
		}
	case int32:
		if v == 0 {
			return domain.MetricZero
		}
	case int64:
		if v == 0 {
			return domain.MetricZero
		}
	case uint64:
		if v == 0 {
			return domain.MetricZero
		}
	}
	return domain.MetricMeasured
}

// confidenceFor resolves the confidence for one matrix and reports whether the
// per-key macro override was illegal. Both confidence inputs are untrusted. A
// legal per-key override is taken literally, including an explicit 0 (it is not
// rewritten to the request default or 1). An illegal override is not a distrust
// signal but malformed producer output: it is reported with invalid=true so
// classifyResult discards any value-carrying result rather than keeping the
// sample under a legalized confidence.
func confidenceFor(req Request, out MacroOutput, key string) (conf float64, invalid bool, reason string) {
	if out.Confidence != nil {
		if c, ok := out.Confidence[key]; ok {
			if legalConfidence(c) {
				return c, false, ""
			}
			return 0, true, fmt.Sprintf("confidence for %s is %v: must be finite and within [0,1]", key, c)
		}
	}
	return confidenceFallback(req), false, ""
}

// confidenceFallback resolves confidence when no per-key override applies. The
// request confidence was validated in Run, so only the unspecified 0 (meaning
// "caller said nothing", i.e. the default 1) and legal fractions reach here.
func confidenceFallback(req Request) float64 {
	if req.Confidence > 0 {
		return req.Confidence
	}
	return 1
}

// legalConfidence reports whether conf is a usable confidence fraction: finite
// and within [0,1]. It is the same criterion domain.Observation.Validate and
// selection apply, so a MatrixResult never carries a confidence the downstream
// contract would reject or that `> 0` style comparisons silently misread.
func legalConfidence(conf float64) bool {
	return !math.IsNaN(conf) && !math.IsInf(conf, 0) && conf >= 0 && conf <= 1
}

func requestProvenance(req Request) domain.Provenance {
	prov := domain.Provenance{
		PathID: domain.PathID(req.PathID), PathRevision: req.PathRevision,
		Target: req.Target, Protocol: req.Protocol, ProbeMethod: req.ProbeMethod,
		Source: req.Source, Observer: req.Observer, NetworkInterface: req.NetworkInterface,
		Scope: req.Scope,
	}
	if prov.Source == "" {
		prov.Source = domain.SourceActiveProbe
	}
	if prov.Observer == "" {
		prov.Observer = "local"
	}
	if prov.ProbeMethod == "" {
		prov.ProbeMethod = "active_probe"
	}
	if prov.Scope == "" {
		if req.PathID != "" {
			prov.Scope = domain.ScopePathEndToEnd
		} else {
			prov.Scope = domain.ScopeNodeConnectivity
		}
	}
	return prov
}

func requestInput(req Request, prov domain.Provenance) MacroInput {
	return MacroInput{
		NodeID: req.NodeID, PathID: req.PathID,
		Endpoint: fmt.Sprint(req.Params["endpoint"]), Params: req.Params,
		DialStream: req.DialStream, DialPacket: req.DialPacket, DialNetwork: req.DialNetwork,
		DialStreamAddr: req.DialStreamAddr, DialPacketAddr: req.DialPacketAddr,
		DialQUIC: req.DialQUIC, DialPMTU: req.DialPMTU,
		Guard: req.Guard, Budget: req.Budget, Provenance: prov,
	}
}

func cacheKey(macroID string, req Request) (string, error) {
	raw, err := json.Marshal(struct {
		MacroID    string
		NodeID     string
		PathID     string
		Generation uint64
		Params     map[string]any
	}{macroID, req.NodeID, req.PathID, req.Generation, req.Params})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
