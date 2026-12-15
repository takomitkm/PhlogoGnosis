// Package main builds the PhlogoGnosis C ABI bridge as a c-shared library.
//
// The bridge exposes small, deliberately stateless helpers. It does not start
// measurement sessions, carry traffic, or store credentials. Strings returned
// by this API are allocated by the Go runtime and must be released with
// phlogo_free_string.
package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/json"
	"strings"
	"unsafe"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/scoring"
)

//export phlogo_version
func phlogo_version() *C.char {
	return C.CString("v0.1.0-reconstructed")
}

//export phlogo_free_string
func phlogo_free_string(p *C.char) {
	C.free(unsafe.Pointer(p))
}

func copyCString(p *C.char) string {
	if p == nil {
		return ""
	}
	return C.GoString(p)
}

func resultJSON(v any, err error) *C.char {
	payload := map[string]any{}
	if err != nil {
		payload["ok"] = false
		payload["error"] = err.Error()
	} else {
		payload["ok"] = true
		payload["result"] = v
	}
	raw, _ := json.Marshal(payload)
	return C.CString(string(raw))
}

//export phlogo_node_identity_json
func phlogo_node_identity_json(protocol, host *C.char, port C.int, identityKey *C.char, attributesJSON *C.char) *C.char {
	attrs := map[string]string{}
	if s := strings.TrimSpace(copyCString(attributesJSON)); s != "" && s != "null" {
		if err := json.Unmarshal([]byte(s), &attrs); err != nil {
			return resultJSON(nil, err)
		}
	}
	identity, err := domain.ComputeIdentity(domain.NodeDescriptor{
		Protocol:    domain.Protocol(copyCString(protocol)),
		Endpoint:    domain.Endpoint{Host: copyCString(host), Port: uint16(port)},
		IdentityKey: copyCString(identityKey),
		Attributes:  attrs,
	})
	if err != nil {
		return resultJSON(nil, err)
	}
	return resultJSON(identity, nil)
}

//export phlogo_score_components_json
func phlogo_score_components_json(valuesJSON, weightsJSON *C.char) *C.char {
	var values []float64
	var weights map[string]float64
	if err := json.Unmarshal([]byte(copyCString(valuesJSON)), &values); err != nil {
		return resultJSON(nil, err)
	}
	if err := json.Unmarshal([]byte(copyCString(weightsJSON)), &weights); err != nil {
		return resultJSON(nil, err)
	}
	out := map[string]any{
		"mean":    scoring.Mean(values),
		"median":  scoring.Median(values),
		"p50":     scoring.Percentile(values, 0.50),
		"p95":     scoring.Percentile(values, 0.95),
		"p99":     scoring.Percentile(values, 0.99),
		"weights": weights,
	}
	return resultJSON(out, nil)
}

func main() {}
