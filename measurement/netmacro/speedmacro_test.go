package netmacro_test

import (
	"context"
	"fmt"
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

// speedErrorKeysFor returns every registered http_speed OutputKey attributed to
// a failed direction, plus the opposite direction's keys so tests can assert
// their absence. Direction: "download" or "upload".
func speedErrorKeysFor(r *measurement.Registry, direction string) (failed, opposite []string) {
	var downloadKeys, uploadKeys []string
	for _, id := range r.Matrices() {
		m, ok := r.Matrix(id)
		if !ok || m.MacroID != "http_speed" || m.OutputKey == "" {
			continue
		}
		switch {
		case strings.Contains(m.OutputKey, "download"):
			downloadKeys = append(downloadKeys, m.OutputKey)
		case strings.Contains(m.OutputKey, "upload"):
			uploadKeys = append(uploadKeys, m.OutputKey)
		}
	}
	if direction == "download" {
		return downloadKeys, uploadKeys
	}
	return uploadKeys, downloadKeys
}

// speedMatrixIDs splits every registered http_speed matrix (aliases included)
// by direction, returning the failing direction's matrix IDs and the opposite
// direction's matrix IDs.
func speedMatrixIDs(r *measurement.Registry, direction string) (failed, opposite []string) {
	var downloadIDs, uploadIDs []string
	for _, id := range r.Matrices() {
		m, ok := r.Matrix(id)
		if !ok || m.MacroID != "http_speed" || m.OutputKey == "" {
			continue
		}
		switch {
		case strings.Contains(m.OutputKey, "download"):
			downloadIDs = append(downloadIDs, id)
		case strings.Contains(m.OutputKey, "upload"):
			uploadIDs = append(uploadIDs, id)
		}
	}
	if direction == "download" {
		return downloadIDs, uploadIDs
	}
	return uploadIDs, downloadIDs
}

func assertSpeedErrorKeys(t *testing.T, out measurement.MacroOutput, direction string) {
	t.Helper()
	r, err := defaults.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	failed, opposite := speedErrorKeysFor(r, direction)
	if len(failed) == 0 || len(opposite) == 0 {
		t.Fatalf("registry has no speed keys: failed=%v opposite=%v", failed, opposite)
	}
	for _, key := range failed {
		if out.Errors[key] == "" {
			t.Fatalf("expected error on %s key %q, got %#v", direction, key, out.Errors)
		}
	}
	for _, key := range opposite {
		if msg, ok := out.Errors[key]; ok {
			t.Fatalf("opposite direction key %q must be absent, got %q (errors=%#v)", key, msg, out.Errors)
		}
	}
	for key := range out.Errors {
		known := false
		for _, k := range append(append([]string{}, failed...), opposite...) {
			if key == k {
				known = true
				break
			}
		}
		if !known {
			t.Fatalf("unexpected error key %q: %#v", key, out.Errors)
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
				assertSpeedErrorKeys(t, out, "download")
			} else {
				assertUploadValuesAbsent(t, out.Values)
				assertSpeedErrorKeys(t, out, "upload")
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
				assertSpeedErrorKeys(t, out, "download")
			} else {
				assertUploadValuesAbsent(t, out.Values)
				assertSpeedErrorKeys(t, out, "upload")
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
	assertSpeedErrorKeys(t, out, "download")
}

// F3: errors must be keyed by every registered http_speed OutputKey of the real
// failing direction, so classifyResult marks all same-direction matrices Failed
// instead of Unknown, while never polluting the other direction.
func TestSpeedMacroMatrixKeysOnDirectionalFailure(t *testing.T) {
	// Guard denies the first configured endpoint before any traffic is sent,
	// making the macro output deterministic (no HTTP response races).
	guard, err := security.NewGuard(security.Policy{DeniedHosts: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := defaults.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		params    map[string]any
		direction string
	}{
		{
			name:      "download-guard-denied",
			params:    map[string]any{"download_url": "http://127.0.0.1:1/download"},
			direction: "download",
		},
		{
			name:      "upload-guard-denied",
			params:    map[string]any{"upload_url": "http://127.0.0.1:1/upload"},
			direction: "upload",
		},
		{
			name:      "both-configured-download-denied",
			params:    map[string]any{"download_url": "http://127.0.0.1:1/download", "upload_url": "http://192.0.2.1:9/upload"},
			direction: "download",
		},
		{
			name:      "both-configured-upload-denied",
			params:    map[string]any{"download_url": "http://192.0.2.1:9/download", "upload_url": "http://127.0.0.1:1/upload"},
			direction: "upload",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := speedTestInput(tc.params, "http://127.0.0.1:1")
			in.Guard = guard
			out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			assertSpeedErrorKeys(t, out, tc.direction)
			failedIDs, oppositeIDs := speedMatrixIDs(r, tc.direction)
			matrices := append(append([]string{}, failedIDs...), oppositeIDs...)
			byMatrix := speedMatrixState(t, context.Background(), in, matrices)
			for _, id := range failedIDs {
				if res := byMatrix[id]; res.State != domain.MetricFailed || res.Value != nil || res.Err == "" {
					t.Fatalf("%s must be Failed with error, got %+v", id, res)
				}
			}
			for _, id := range oppositeIDs {
				if res := byMatrix[id]; res.State != domain.MetricUnknown || res.Value != nil || res.Err != "" {
					t.Fatalf("%s must remain Unknown without pollution, got %+v", id, res)
				}
			}
			// Alias matrices share an OutputKey with the primary speed matrices.
			for _, alias := range []string{"SPEED_AVERAGE", "SPEED_MAX", "SPEED_PER_SECOND"} {
				res := byMatrix[alias]
				if tc.direction == "download" {
					if res.State != domain.MetricFailed || res.Err == "" {
						t.Fatalf("download alias %s must be Failed, got %+v", alias, res)
					}
				} else if res.State != domain.MetricUnknown || res.Err != "" {
					t.Fatalf("upload alias %s must remain Unknown, got %+v", alias, res)
				}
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
		assertSpeedErrorKeys(t, out, "download")
		assertDownloadValuesAbsent(t, out.Values)
		if out.Values["transfer.upload_bytes"] != 4096.0 {
			t.Fatalf("upload must be unaffected: values=%#v", out.Values)
		}
		byMatrix := speedMatrixState(t, context.Background(), in, []string{
			"SPEED_DOWNLOAD_AVG", "SPEED_DOWNLOAD_BYTES", "SPEED_DOWNLOAD_DURATION",
			"SPEED_DOWNLOAD_MAX", "SPEED_DOWNLOAD_PER_SECOND", "SPEED_DOWNLOAD_TRUNCATED",
			"SPEED_AVERAGE", "SPEED_MAX", "SPEED_PER_SECOND",
			"SPEED_UPLOAD_AVG", "SPEED_UPLOAD_BYTES", "SPEED_UPLOAD_MAX", "SPEED_UPLOAD_PER_SECOND",
		})
		for _, id := range []string{
			"SPEED_DOWNLOAD_AVG", "SPEED_DOWNLOAD_BYTES", "SPEED_DOWNLOAD_DURATION",
			"SPEED_DOWNLOAD_MAX", "SPEED_DOWNLOAD_PER_SECOND", "SPEED_DOWNLOAD_TRUNCATED",
			"SPEED_AVERAGE", "SPEED_MAX", "SPEED_PER_SECOND",
		} {
			if byMatrix[id].State != domain.MetricFailed {
				t.Fatalf("%s must be Failed, got %+v", id, byMatrix[id])
			}
		}
		for _, id := range []string{"SPEED_UPLOAD_AVG", "SPEED_UPLOAD_BYTES", "SPEED_UPLOAD_MAX", "SPEED_UPLOAD_PER_SECOND"} {
			if !byMatrix[id].State.HasValue() {
				t.Fatalf("%s must stay intact, got %+v", id, byMatrix[id])
			}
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
		assertSpeedErrorKeys(t, out, "upload")
		assertUploadValuesAbsent(t, out.Values)
		if out.Values["transfer.download_bytes"].(float64) != 4096 {
			t.Fatalf("download must be unaffected: values=%#v", out.Values)
		}
		byMatrix := speedMatrixState(t, context.Background(), in, []string{
			"SPEED_DOWNLOAD_AVG", "SPEED_DOWNLOAD_BYTES", "SPEED_DOWNLOAD_DURATION",
			"SPEED_DOWNLOAD_MAX", "SPEED_DOWNLOAD_PER_SECOND", "SPEED_DOWNLOAD_TRUNCATED",
			"SPEED_AVERAGE", "SPEED_MAX", "SPEED_PER_SECOND",
			"SPEED_UPLOAD_AVG", "SPEED_UPLOAD_BYTES", "SPEED_UPLOAD_MAX", "SPEED_UPLOAD_PER_SECOND",
		})
		for _, id := range []string{"SPEED_UPLOAD_AVG", "SPEED_UPLOAD_BYTES", "SPEED_UPLOAD_MAX", "SPEED_UPLOAD_PER_SECOND"} {
			if byMatrix[id].State != domain.MetricFailed {
				t.Fatalf("%s must be Failed, got %+v", id, byMatrix[id])
			}
		}
		for _, id := range []string{
			"SPEED_DOWNLOAD_AVG", "SPEED_DOWNLOAD_BYTES", "SPEED_DOWNLOAD_DURATION",
			"SPEED_DOWNLOAD_MAX", "SPEED_DOWNLOAD_PER_SECOND", "SPEED_DOWNLOAD_TRUNCATED",
			"SPEED_AVERAGE", "SPEED_MAX", "SPEED_PER_SECOND",
		} {
			if !byMatrix[id].State.HasValue() {
				t.Fatalf("%s must stay intact, got %+v", id, byMatrix[id])
			}
		}
	})
}

// F3+guard: a guard rejection on either configured endpoint must surface under
// that endpoint's registry keys, not the other direction's.
func TestSpeedMacroGuardFailureUsesRegistryKey(t *testing.T) {
	guard, err := security.NewGuard(security.Policy{DeniedHosts: []string{"127.0.0.1"}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := defaults.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		params    map[string]any
		direction string
	}{
		{"download-only", map[string]any{"download_url": "http://127.0.0.1:1/download"}, "download"},
		{"upload-only", map[string]any{"upload_url": "http://127.0.0.1:1/upload"}, "upload"},
		{"both-configured-download-denied", map[string]any{
			"download_url": "http://127.0.0.1:1/download", "upload_url": "http://192.0.2.1:9/upload",
		}, "download"},
		{"both-configured-upload-denied", map[string]any{
			"download_url": "http://192.0.2.1:9/download", "upload_url": "http://127.0.0.1:1/upload",
		}, "upload"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := speedTestInput(tc.params, "http://127.0.0.1:1")
			in.Guard = guard
			out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			assertSpeedErrorKeys(t, out, tc.direction)
			failedIDs, oppositeIDs := speedMatrixIDs(r, tc.direction)
			matrixIDs := append(append([]string{}, failedIDs...), oppositeIDs...)
			byMatrix := speedMatrixState(t, context.Background(), in, matrixIDs)
			for _, id := range failedIDs {
				if res := byMatrix[id]; res.State != domain.MetricFailed || res.Err == "" {
					t.Fatalf("%s must be Failed on guard denial, got %+v", id, res)
				}
			}
			for _, id := range oppositeIDs {
				if res := byMatrix[id]; res.State != domain.MetricUnknown || res.Err != "" {
					t.Fatalf("%s must remain Unknown without pollution, got %+v", id, res)
				}
			}
			for _, alias := range []string{"SPEED_AVERAGE", "SPEED_MAX", "SPEED_PER_SECOND"} {
				res := byMatrix[alias]
				if tc.direction == "download" {
					if res.State != domain.MetricFailed || res.Err == "" {
						t.Fatalf("download alias %s must be Failed, got %+v", alias, res)
					}
				} else if res.State != domain.MetricUnknown || res.Err != "" {
					t.Fatalf("upload alias %s must remain Unknown, got %+v", alias, res)
				}
			}
		})
	}
}

func speedResponseReader(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read the request body to completion before answering. The upload subtest
		// sends a body; answering early lets the connection close while the client
		// is still writing, so how much of the error page has arrived by the time it
		// drains would depend on timing.
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func speedTestDialerWithCounter(serverURL string, readBytes *atomic.Int64) func(context.Context) (net.Conn, error) {
	addr := strings.TrimPrefix(serverURL, "http://")
	return func(ctx context.Context) (net.Conn, error) {
		conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		return &countingConn{Conn: conn, read: readBytes}, nil
	}
}

type countingConn struct {
	net.Conn
	read *atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

// F2 guard: non-2xx error pages must be closed without draining to EOF, keeping
// the read outside the transfer byte budget.
func TestSpeedMacroErrorPageNotDrained(t *testing.T) {
	t.Run("download", func(t *testing.T) {
		body := strings.Repeat("E", 64*1024)
		var readBytes atomic.Int64
		url := speedResponseReader(t, body)
		budget := measurement.NewBudget(0, 1024, time.Hour)
		in := speedTestInput(map[string]any{"download_url": url}, url)
		in.DialStream = speedTestDialerWithCounter(url, &readBytes)
		in.Budget = budget
		out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		assertSpeedErrorKeys(t, out, "download")
		assertDownloadValuesAbsent(t, out.Values)
		if got := readBytes.Load(); got > 4096 {
			t.Fatalf("download error page must not be drained past headers, read=%d", got)
		}
		if got := budget.UsedByPath(in.PathID); got != 0 {
			t.Fatalf("download error page must not consume budget, used=%d", got)
		}
	})

	t.Run("upload", func(t *testing.T) {
		body := strings.Repeat("E", 64*1024)
		var readBytes atomic.Int64
		url := speedResponseReader(t, body)
		budget := measurement.NewBudget(0, 4096, time.Hour)
		in := speedTestInput(map[string]any{"upload_url": url, "upload_bytes": 4096}, url)
		in.DialStream = speedTestDialerWithCounter(url, &readBytes)
		in.Budget = budget
		out, err := netmacro.SpeedMacro{}.Execute(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		assertSpeedErrorKeys(t, out, "upload")
		assertUploadValuesAbsent(t, out.Values)
		if got := readBytes.Load(); got > 4096 {
			t.Fatalf("upload error page must not be drained past headers, read=%d", got)
		}
		if got := budget.UsedByPath(in.PathID); got != 4096 {
			t.Fatalf("sent upload bytes must remain charged, used=%d", got)
		}
	})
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
