package netmacro_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/measurement"
	"github.com/takomitkm/PhlogoGnosis/measurement/defaults"
	"github.com/takomitkm/PhlogoGnosis/measurement/netmacro"
	"github.com/takomitkm/PhlogoGnosis/security"
)

func speedTestDialer(serverURL string) func(context.Context) (net.Conn, error) {
	addr := strings.TrimPrefix(serverURL, "http://")
	return func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr)
	}
}

// speedTestInput wires a local httptest server as the macro's stream dialer.
// Guard is deliberately nil: these pure-local tests use loopback endpoints that
// production policy rejects, and no external host is ever contacted.
func speedTestInput(params map[string]any, serverURL string) measurement.MacroInput {
	return measurement.MacroInput{
		PathID:     "speed-test-path",
		Params:     params,
		DialStream: speedTestDialer(serverURL),
	}
}

// speedMatrixState runs the requested speed matrices through the real Executor
// and default registry, returning each matrix's four-state result.
func speedMatrixState(t *testing.T, ctx context.Context, in measurement.MacroInput, matrices []string) map[string]measurement.MatrixResult {
	t.Helper()
	r, err := defaults.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	req := measurement.Request{
		PathID: in.PathID, Matrices: matrices, Params: in.Params,
		Capabilities: map[string]bool{"stream": true},
		Guard:        in.Guard, Budget: in.Budget,
		DialStream:     in.DialStream,
		DialStreamAddr: in.DialStreamAddr,
	}
	run, _ := measurement.NewExecutor(r).Run(ctx, req)
	byID := map[string]measurement.MatrixResult{}
	for _, res := range run.Results {
		byID[res.MatrixID] = res
	}
	return byID
}

func assertDirectionError(t *testing.T, out measurement.MacroOutput, key, wantSubstring string) {
	t.Helper()
	msg := out.Errors[key]
	if msg == "" {
		t.Fatalf("expected error under %q, got errors=%#v", key, out.Errors)
	}
	if wantSubstring != "" && !strings.Contains(msg, wantSubstring) {
		t.Fatalf("error under %q = %q, want substring %q", key, msg, wantSubstring)
	}
}

func assertDownloadValuesAbsent(t *testing.T, values map[string]any) {
	t.Helper()
	for _, k := range []string{
		"speed.download_avg_bps", "speed.download_max_bps", "speed.download_per_second",
		"transfer.download_bytes", "duration.download_ms",
		"transfer.download_truncated", "transfer.download_byte_limit",
	} {
		if _, ok := values[k]; ok {
			t.Fatalf("download value %q must be absent on failed download: %#v", k, values)
		}
	}
}

func assertUploadValuesAbsent(t *testing.T, values map[string]any) {
	t.Helper()
	for _, k := range []string{
		"speed.upload_avg_bps", "speed.upload_max_bps", "speed.upload_per_second",
		"transfer.upload_bytes", "duration.upload_ms",
	} {
		if _, ok := values[k]; ok {
			t.Fatalf("upload value %q must be absent on failed upload: %#v", k, values)
		}
	}
}

// F1: a malformed URL must be reported, never passed as a nil *http.Request to
// client.Do (which panics with a nil pointer dereference).
func TestSpeedMacroMalformedURLDoesNotPanic(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
		key    string
	}{
		{"download", map[string]any{"download_url": "ht!tp://%%bad"}, "speed.download_avg_bps"},
		{"upload", map[string]any{"upload_url": "ht!tp://%%bad"}, "speed.upload_avg_bps"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := netmacro.SpeedMacro{}.Execute(context.Background(), speedTestInput(tc.params, "http://127.0.0.1:1"))
			if err != nil {
				t.Fatalf("malformed URL must be reported as a macro error, not returned: %v", err)
			}
			assertDirectionError(t, out, tc.key, "")
			if tc.key == "speed.download_avg_bps" {
				assertDownloadValuesAbsent(t, out.Values)
			} else {
				assertUploadValuesAbsent(t, out.Values)
			}
		})
	}
}

// F2: non-2xx responses (including unfollowed redirects and error pages) and
// response-body read failures must not be reported as throughput.
func TestSpeedMacroNonSuccessStatusReportsNoThroughput(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		param  string
		key    string
	}{
		{"download-404", http.StatusNotFound, strings.Repeat("x", 4096), "download_url", "speed.download_avg_bps"},
		{"download-302", http.StatusFound, "", "download_url", "speed.download_avg_bps"},
		{"download-500", http.StatusInternalServerError, "error page", "download_url", "speed.download_avg_bps"},
		{"upload-403", http.StatusForbidden, "forbidden", "upload_url", "speed.upload_avg_bps"},
		{"upload-302", http.StatusFound, "", "upload_url", "speed.upload_avg_bps"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == http.StatusFound {
					http.Redirect(w, r, "http://127.0.0.1:1/", tc.status)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			params := map[string]any{tc.param: srv.URL}
			if tc.param == "upload_url" {
				params["upload_bytes"] = 4096
			}
			out, err := netmacro.SpeedMacro{}.Execute(context.Background(), speedTestInput(params, srv.URL))
			if err != nil {
				t.Fatal(err)
			}
			assertDirectionError(t, out, tc.key, "status")
			if tc.param == "download_url" {
				assertDownloadValuesAbsent(t, out.Values)
			} else {
				assertUploadValuesAbsent(t, out.Values)
			}
		})
	}
}

func TestSpeedMacroDownloadBodyReadFailureReportsNoThroughput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "65536")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
	}))
	defer srv.Close()
	out, err := netmacro.SpeedMacro{}.Execute(context.Background(), speedTestInput(map[string]any{
		"download_url": srv.URL, "max_bytes": 65536, "max_duration_ms": 1000,
	}, srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	assertDirectionError(t, out, "speed.download_avg_bps", "")
	assertDownloadValuesAbsent(t, out.Values)
}

// F3: errors must be keyed by the real registry OutputKey per direction, so
// classifyResult marks the corresponding matrix Failed instead of Unknown.
func TestSpeedMacroMatrixKeysOnDirectionalFailure(t *testing.T) {
	// Guard denies the first configured endpoint before any traffic is sent,
	// making the macro output deterministic (no HTTP response races).
	guard, err := security.NewGuard(security.Policy{DeniedHosts: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		params   map[string]any
		key      string
		otherKey string
	}{
		{
			name:     "download-guard-denied",
			params:   map[string]any{"download_url": "http://127.0.0.1:1/download"},
			key:      "speed.download_avg_bps",
			otherKey: "speed.upload_avg_bps",
		},
		{
			name:     "upload-guard-denied",
			params:   map[string]any{"upload_url": "http://127.0.0.1:1/upload"},
			key:      "speed.upload_avg_bps",
			otherKey: "speed.download_avg_bps",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := speedTestInput(tc.params, "http://127.0.0.1:1")
			in.Guard = guard
			byMatrix := speedMatrixState(t, context.Background(), in, []string{"SPEED_DOWNLOAD_AVG", "SPEED_UPLOAD_AVG"})
			wantFailed := "SPEED_DOWNLOAD_AVG"
			wantUnknown := "SPEED_UPLOAD_AVG"
			if tc.key == "speed.upload_avg_bps" {
				wantFailed, wantUnknown = "SPEED_UPLOAD_AVG", "SPEED_DOWNLOAD_AVG"
			}
			if res := byMatrix[wantFailed]; res.State != domain.MetricFailed || res.Value != nil || res.Err == "" {
				t.Fatalf("%s must be Failed with error, got %+v", wantFailed, res)
			}
			if res := byMatrix[wantUnknown]; res.State != domain.MetricUnknown || res.Value != nil || res.Err != "" {
				t.Fatalf("%s must remain Unknown without pollution, got %+v", wantUnknown, res)
			}
		})
	}
}

// F2+F3 combined: a download body failure leaves upload intact and vice versa.
func TestSpeedMacroMixedDirectionCombinations(t *testing.T) {
	t.Run("download-read-error-upload-ok", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				w.Header().Set("Content-Length", "65536")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("partial"))
				return
			}
			_, _ = w.Write([]byte("ok"))
		}))
		defer srv.Close()
		in := speedTestInput(map[string]any{
			"download_url": srv.URL, "upload_url": srv.URL, "upload_bytes": 4096, "max_bytes": 65536,
		}, srv.URL)
		out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Errors) != 1 || out.Errors["speed.download_avg_bps"] == "" {
			t.Fatalf("expected only download error under real key, got %#v", out.Errors)
		}
		assertDownloadValuesAbsent(t, out.Values)
		if out.Values["transfer.upload_bytes"] != 4096.0 {
			t.Fatalf("upload must be unaffected: values=%#v", out.Values)
		}
		byMatrix := speedMatrixState(t, context.Background(), in, []string{"SPEED_DOWNLOAD_AVG", "SPEED_UPLOAD_AVG"})
		if byMatrix["SPEED_DOWNLOAD_AVG"].State != domain.MetricFailed || !byMatrix["SPEED_UPLOAD_AVG"].State.HasValue() {
			t.Fatalf("matrix states = %+v", byMatrix)
		}
	})

	t.Run("download-ok-upload-500", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("error"))
				return
			}
			_, _ = w.Write([]byte(strings.Repeat("x", 4096)))
		}))
		defer srv.Close()
		in := speedTestInput(map[string]any{
			"download_url": srv.URL, "upload_url": srv.URL, "upload_bytes": 4096,
		}, srv.URL)
		out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Errors) != 1 || out.Errors["speed.upload_avg_bps"] == "" {
			t.Fatalf("expected only upload error under real key, got %#v", out.Errors)
		}
		assertUploadValuesAbsent(t, out.Values)
		if out.Values["transfer.download_bytes"].(float64) != 4096 {
			t.Fatalf("download must be unaffected: values=%#v", out.Values)
		}
		byMatrix := speedMatrixState(t, context.Background(), in, []string{"SPEED_DOWNLOAD_AVG", "SPEED_UPLOAD_AVG"})
		if !byMatrix["SPEED_DOWNLOAD_AVG"].State.HasValue() || byMatrix["SPEED_UPLOAD_AVG"].State != domain.MetricFailed {
			t.Fatalf("matrix states = %+v", byMatrix)
		}
	})
}

// F3+guard: a guard rejection must also surface under a registry key so
// classifyResult reports Failed rather than Unknown.
func TestSpeedMacroGuardFailureUsesRegistryKey(t *testing.T) {
	guard, err := security.NewGuard(security.Policy{DeniedHosts: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	in := speedTestInput(map[string]any{
		"download_url": "http://127.0.0.1:1/download", "upload_url": "http://127.0.0.1:1/upload",
	}, "http://127.0.0.1:1")
	in.Guard = guard
	// The guard rejects the first configured endpoint before any request is sent,
	// so the error is reported under that endpoint's primary OutputKey.
	key := "SPEED_DOWNLOAD_AVG"
	in.Params["upload_url"] = ""
	byMatrix := speedMatrixState(t, context.Background(), in, []string{key})
	if byMatrix[key].State != domain.MetricFailed || byMatrix[key].Err == "" {
		t.Fatalf("%s must be Failed on guard denial, got %+v", key, byMatrix[key])
	}
	in.Params["download_url"] = ""
	in.Params["upload_url"] = "http://127.0.0.1:1/upload"
	key = "SPEED_UPLOAD_AVG"
	byMatrix = speedMatrixState(t, context.Background(), in, []string{key})
	if byMatrix[key].State != domain.MetricFailed || byMatrix[key].Err == "" {
		t.Fatalf("%s must be Failed on guard denial, got %+v", key, byMatrix[key])
	}
}

// Budget preservation: bytes already sent are never refunded, while a request
// that fails before being sent (malformed URL) consumes no budget.
func TestSpeedMacroBudgetPreservation(t *testing.T) {
	t.Run("sent-upload-is-not-refunded", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		budget := measurement.NewBudget(0, 4096, time.Hour)
		in := speedTestInput(map[string]any{
			"upload_url": srv.URL, "upload_bytes": 4096,
		}, srv.URL)
		in.Budget = budget
		out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Errors["speed.upload_avg_bps"] == "" {
			t.Fatalf("expected upload error, got %#v", out)
		}
		if got := budget.UsedByPath(in.PathID); got != 4096 {
			t.Fatalf("sent upload bytes must remain charged, used=%d", got)
		}
	})

	t.Run("unsent-download-consumes-no-budget", func(t *testing.T) {
		budget := measurement.NewBudget(0, 4096, time.Hour)
		in := speedTestInput(map[string]any{"download_url": "ht!tp://%%bad"}, "http://127.0.0.1:1")
		in.Budget = budget
		out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Errors["speed.download_avg_bps"] == "" {
			t.Fatalf("expected download error, got %#v", out)
		}
		if got := budget.UsedByPath(in.PathID); got != 0 {
			t.Fatalf("unsent request must not consume budget, used=%d", got)
		}
	})

	t.Run("budget-rejection-is-directional", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", 64)))
		}))
		defer srv.Close()
		budget := measurement.NewBudget(0, 100, time.Hour)
		if err := budget.Acquire("speed-test-path", 100); err != nil {
			t.Fatal(err)
		}
		in := speedTestInput(map[string]any{
			"download_url": srv.URL, "upload_url": srv.URL, "upload_bytes": 64, "max_bytes": 64,
		}, srv.URL)
		in.Budget = budget
		out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Errors["speed.download_avg_bps"] == "" || out.Errors["speed.upload_avg_bps"] == "" {
			t.Fatalf("both directions must report budget rejection: %#v", out)
		}
		assertDownloadValuesAbsent(t, out.Values)
		assertUploadValuesAbsent(t, out.Values)
	})
}

// Existing normal behavior must stay green: successful bidirectional transfer
// produces values in both directions and no errors.
func TestSpeedMacroBothDirectionsSucceedWithRegistryKeys(t *testing.T) {
	var uploads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			uploads.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = w.Write([]byte("ok"))
			return
		}
		_, _ = w.Write([]byte(strings.Repeat("x", 8192)))
	}))
	defer srv.Close()
	budget := measurement.NewBudget(0, 16384, time.Hour)
	in := speedTestInput(map[string]any{
		"download_url": srv.URL, "upload_url": srv.URL, "upload_bytes": 4096, "max_bytes": 16384,
	}, srv.URL)
	in.Budget = budget
	out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Errors) != 0 {
		t.Fatalf("unexpected errors: %#v", out.Errors)
	}
	if out.Values["transfer.download_bytes"] != 8192.0 || out.Values["transfer.upload_bytes"] != 4096.0 {
		t.Fatalf("values = %#v", out.Values)
	}
	if uploads.Load() != 1 {
		t.Fatalf("uploads = %d", uploads.Load())
	}
	// Download reserved 16384 and refunded 8192; upload reserved and spent 4096.
	if got := budget.UsedByPath(in.PathID); got != 12288 {
		t.Fatalf("budget used = %d, want 12288", got)
	}
	in.Budget = nil
	byMatrix := speedMatrixState(t, context.Background(), in, []string{"SPEED_DOWNLOAD_AVG", "SPEED_UPLOAD_AVG"})
	for _, id := range []string{"SPEED_DOWNLOAD_AVG", "SPEED_UPLOAD_AVG"} {
		if !byMatrix[id].State.HasValue() || byMatrix[id].Err != "" {
			t.Fatalf("%s = %+v", id, byMatrix[id])
		}
	}
}
