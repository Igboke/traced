package httpapi

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"traced/internal/domain"
)

const maxOTLPSpans = 10000

func (h *Handler) readLimitedBody(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, h.maxBodyBytes+1))
	if err != nil {
		return nil, domain.NewValidationError("could not read request body: " + err.Error())
	}
	if int64(len(body)) > h.maxBodyBytes {
		return nil, domain.NewValidationError("request body is too large")
	}
	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	switch encoding {
	case "", "identity":
		return body, nil
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, domain.NewValidationError("malformed gzip request body: " + err.Error())
		}
		defer reader.Close()
		decoded, err := io.ReadAll(io.LimitReader(reader, h.maxBodyBytes+1))
		if err != nil {
			return nil, domain.NewValidationError("could not decompress request body: " + err.Error())
		}
		if int64(len(decoded)) > h.maxBodyBytes {
			return nil, domain.NewValidationError("request body is too large")
		}
		return decoded, nil
	default:
		return nil, domain.NewValidationError(fmt.Sprintf("unsupported content encoding %q", encoding))
	}
}

func (h *Handler) handleOTLP(w http.ResponseWriter, r *http.Request) {
	project, ok := h.requireIngestProject(w, r)
	if !ok {
		return
	}

	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	if mediaType == "" {
		mediaType = "application/x-protobuf"
	}
	if mediaType != "application/x-protobuf" && mediaType != "application/protobuf" && mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported content type: use application/x-protobuf or application/json")
		return
	}

	body, err := h.readLimitedBody(r)
	if err != nil {
		h.writeDomainError(w, err)
		return
	}

	var request collectortrace.ExportTraceServiceRequest
	if mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		normalized, err := normalizeOTLPJSON(body)
		if err != nil {
			h.writeDomainError(w, domain.NewValidationError("malformed OTLP JSON: "+err.Error()))
			return
		}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(normalized, &request); err != nil {
			h.writeDomainError(w, domain.NewValidationError("malformed OTLP JSON: "+err.Error()))
			return
		}
	} else {
		if err := proto.Unmarshal(body, &request); err != nil {
			h.writeDomainError(w, domain.NewValidationError("malformed OTLP protobuf: "+err.Error()))
			return
		}
	}

	spans, err := otlpToDomainSpans(&request)
	if err != nil {
		h.writeDomainError(w, err)
		return
	}

	result, err := h.service.Ingest(r.Context(), project, spans)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	h.metrics.ObserveIngest(result.Accepted, result.Dropped, true)

	if mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") {
		writeJSON(w, http.StatusOK, struct{}{})
		return
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(nil)
}

func otlpToDomainSpans(request *collectortrace.ExportTraceServiceRequest) ([]domain.Span, error) {
	var spans []domain.Span
	count := 0
	for _, resourceSpans := range request.GetResourceSpans() {
		service := "unknown_service"
		if resource := resourceSpans.GetResource(); resource != nil {
			if name, ok := attributeMap(resource.GetAttributes())["service.name"]; ok && strings.TrimSpace(name) != "" {
				service = truncateRunes(name, domain.MaxStringLength)
			}
		}
		for _, scopeSpans := range resourceSpans.GetScopeSpans() {
			for _, pbSpan := range scopeSpans.GetSpans() {
				count++
				if count > maxOTLPSpans {
					return nil, domain.NewValidationError(fmt.Sprintf("OTLP request may contain at most %d spans", maxOTLPSpans))
				}
				if len(pbSpan.GetTraceId()) != 16 {
					return nil, domain.NewValidationError(fmt.Sprintf("OTLP span %d: trace_id must be 16 bytes", count-1))
				}
				if len(pbSpan.GetSpanId()) != 8 {
					return nil, domain.NewValidationError(fmt.Sprintf("OTLP span %d: span_id must be 8 bytes", count-1))
				}
				if pbSpan.GetStartTimeUnixNano() > math.MaxInt64 || pbSpan.GetEndTimeUnixNano() > math.MaxInt64 {
					return nil, domain.NewValidationError(fmt.Sprintf("OTLP span %d: timestamp out of range", count-1))
				}
				parentID := ""
				if len(pbSpan.GetParentSpanId()) == 8 && !allZero(pbSpan.GetParentSpanId()) {
					parentID = hex.EncodeToString(pbSpan.GetParentSpanId())
				} else if len(pbSpan.GetParentSpanId()) != 0 && len(pbSpan.GetParentSpanId()) != 8 {
					return nil, domain.NewValidationError(fmt.Sprintf("OTLP span %d: parent_span_id must be empty or 8 bytes", count-1))
				}
				status := domain.StatusOK
				if pbSpan.GetStatus() != nil && pbSpan.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR {
					status = domain.StatusError
				}
				encodedAttrs := encodeAttributes(pbSpan.GetAttributes())
				span := domain.Span{
					TraceID:      hex.EncodeToString(pbSpan.GetTraceId()),
					SpanID:       hex.EncodeToString(pbSpan.GetSpanId()),
					ParentSpanID: parentID,
					Service:      service,
					Operation:    truncateRunes(pbSpan.GetName(), domain.MaxStringLength),
					StartTime:    int64(pbSpan.GetStartTimeUnixNano()),
					EndTime:      int64(pbSpan.GetEndTimeUnixNano()),
					Status:       status,
					Tags:         encodedAttrs,
				}
				normalized, err := domain.NormalizeAndValidateSpan(span)
				if err != nil {
					return nil, domain.NewValidationError(fmt.Sprintf("OTLP span %d: %s", count-1, err.Error()))
				}
				spans = append(spans, normalized)
			}
		}
	}
	return spans, nil
}

// OTLP JSON encodes traceId/spanId/parentSpanId as hexadecimal strings, while protobuf
// JSON mapping (used by protojson) expects base64 for bytes fields. Rewrite only the ID
// fields so other bytes attributes keep standard base64 handling.
var otlpHexIDLengths = map[string]int{
	"traceId": 32, "spanId": 16, "parentSpanId": 16,
	"trace_id": 32, "span_id": 16, "parent_span_id": 16,
}

func normalizeOTLPJSON(body []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var root any
	if err := decoder.Decode(&root); err != nil {
		return nil, err
	}
	converted, err := rewriteOTLPIDs(root)
	if err != nil {
		return nil, err
	}
	return json.Marshal(converted)
}

func rewriteOTLPIDs(value any) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		for key, field := range typed {
			if wantLen, isID := otlpHexIDLengths[key]; isID {
				if text, ok := field.(string); ok && len(text) == wantLen && isHexString(text) {
					raw, err := hex.DecodeString(text)
					if err != nil {
						return nil, err
					}
					typed[key] = base64.StdEncoding.EncodeToString(raw)
					continue
				}
			}
			rewritten, err := rewriteOTLPIDs(field)
			if err != nil {
				return nil, err
			}
			typed[key] = rewritten
		}
		return typed, nil
	case []any:
		for i, item := range typed {
			rewritten, err := rewriteOTLPIDs(item)
			if err != nil {
				return nil, err
			}
			typed[i] = rewritten
		}
		return typed, nil
	default:
		return value, nil
	}
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func truncateRunes(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max])
}

func attributeMap(attrs []*commonpb.KeyValue) map[string]string {
	out := make(map[string]string, len(attrs))
	for _, kv := range attrs {
		if kv == nil || kv.GetKey() == "" {
			continue
		}
		out[truncateRunes(kv.GetKey(), 128)] = anyValueToString(kv.GetValue())
	}
	return out
}

// encodeAttributes maps OTel attributes into Traced's string tag map, enforcing the native
// schema limits deterministically (sorted keys, first 50, values truncated to 1024 runes).
func encodeAttributes(attrs []*commonpb.KeyValue) map[string]string {
	if len(attrs) == 0 {
		return nil
	}
	type pair struct{ key, value string }
	pairs := make([]pair, 0, len(attrs))
	for _, kv := range attrs {
		if kv == nil || kv.GetKey() == "" {
			continue
		}
		pairs = append(pairs, pair{key: truncateRunes(kv.GetKey(), 128), value: anyValueToString(kv.GetValue())})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })
	if len(pairs) > domain.MaxTags {
		pairs = pairs[:domain.MaxTags]
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		out[p.key] = truncateRunes(p.value, domain.MaxTagValueLen)
	}
	return out
}

func anyValueToString(v *commonpb.AnyValue) string {
	if v == nil {
		return ""
	}
	switch value := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return value.StringValue
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(value.BoolValue)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(value.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(value.DoubleValue, 'g', -1, 64)
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(value.BytesValue)
	case *commonpb.AnyValue_ArrayValue:
		items := make([]string, 0, len(value.ArrayValue.GetValues()))
		for _, item := range value.ArrayValue.GetValues() {
			items = append(items, anyValueToString(item))
		}
		raw, err := json.Marshal(items)
		if err != nil {
			return ""
		}
		return string(raw)
	case *commonpb.AnyValue_KvlistValue:
		m := make(map[string]string, len(value.KvlistValue.GetValues()))
		for _, kv := range value.KvlistValue.GetValues() {
			if kv != nil {
				m[kv.GetKey()] = anyValueToString(kv.GetValue())
			}
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return ""
		}
		return string(raw)
	default:
		return ""
	}
}
