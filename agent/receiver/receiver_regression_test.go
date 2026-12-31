package receiver

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// A zero temporality selects Gauge. For Sum, nil omits is_monotonic on the wire.
func sendRegressionPoint(t *testing.T, h http.Handler, media string, s metricScopeSample, temporality int, monotonic *bool) {
	t.Helper()
	var body []byte
	if media == "application/json" {
		kind, fields := "gauge", ""
		if temporality != 0 {
			kind = "sum"
			fields = fmt.Sprintf(`"aggregationTemporality":%d,`, temporality)
			if monotonic != nil {
				fields += fmt.Sprintf(`"isMonotonic":%t,`, *monotonic)
			}
		}
		body = fmt.Appendf(nil, `{"resourceMetrics":[{"scopeMetrics":[{
			"scope":{"name":%q,"version":%q},
			"metrics":[{"name":"fixture.tokens",%q:{%s"dataPoints":[{
				"startTimeUnixNano":"%d","timeUnixNano":"%d","asInt":"%d",
				"attributes":[{"key":"model","value":{"stringValue":"m"}}]
			}]}}]}]}]}`, s.name, s.version, kind, fields, s.start, s.ts, s.total)
	} else {
		scope := appendProtoBytes(nil, 1, []byte(s.name))
		scope = appendProtoBytes(scope, 2, []byte(s.version))
		point := appendProtoFixed64(nil, 2, uint64(s.start))
		point = appendProtoFixed64(point, 3, uint64(s.ts))
		point = appendProtoFixed64(point, 6, uint64(s.total))
		point = appendProtoBytes(point, 7, encodeProtoKV("model", "m"))
		data := appendProtoBytes(nil, 1, point)
		field := uint32(5)
		if temporality != 0 {
			field = 7
			data = appendProtoVarint(appendProtoVarint(data, 2<<3|wireVarint), uint64(temporality))
			if monotonic != nil {
				var flag uint64
				if *monotonic {
					flag = 1
				}
				data = appendProtoVarint(appendProtoVarint(data, 3<<3|wireVarint), flag)
			}
		}
		metric := appendProtoBytes(appendProtoBytes(nil, 1, []byte("fixture.tokens")), field, data)
		sm := appendProtoBytes(appendProtoBytes(nil, 1, scope), 2, metric)
		body = appendProtoBytes(nil, 1, appendProtoBytes(nil, 2, sm))
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(body))
	req.Header.Set("Content-Type", media)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("metric status %d", w.Code)
	}
}

var regressionLegacyKey = "otlp:" + protocol.HashOneWay(`["","fixture.tokens","otlp","m","","","input","1"]`)

func TestOTLPDeltaGaugeLegacyDedupBoundary(t *testing.T) {
	for _, media := range []string{"application/json", "application/x-protobuf"} {
		for _, temp := range []int{otlpTempDelta, 0} {
			t.Run(fmt.Sprintf("%s/gauge=%t", media, temp == 0), func(t *testing.T) {
				var keys []string
				r := New("", "fixture", func(records []protocol.UsageRecordDTO) {
					for _, record := range records {
						keys = append(keys, record.DedupKey)
					}
				})
				r.cumState[regressionLegacyKey] = store.TokenWatermark{Total: 100, SampleUnixNano: 10}
				h := r.Handler()
				for _, sample := range []metricScopeSample{
					{"a", "", 1, 9, 5}, {"", "v1", 1, 10, 5},
					{"a", "", 1, 11, 5}, {"", "v1", 1, 11, 5},
					{"a", "", 2, 9, 5}, {"", "v1", 2, 9, 5},
				} {
					sendRegressionPoint(t, h, media, sample, temp, nil)
				}
				old := func(ts int) string {
					id := fmt.Sprintf("%s|%t|%d|%d", regressionLegacyKey, temp == 0, temp, ts)
					return protocol.MakeDedupKey("fixture", "otlp", "", id)
				}
				if len(keys) != 6 || keys[0] != old(9) || keys[1] != old(10) {
					t.Fatal("legacy replay changed its Hub identity")
				}
				if keys[2] == keys[3] || keys[2] == old(11) || keys[3] == old(11) || keys[4] == keys[5] {
					t.Fatal("a new sample or unrelated stream lost scope isolation")
				}
			})
		}
	}
}

func TestOTLPDeltaGaugeNamedScopesWithoutLegacyWatermark(t *testing.T) {
	for _, media := range []string{"application/json", "application/x-protobuf"} {
		for _, temp := range []int{otlpTempDelta, 0} {
			t.Run(fmt.Sprintf("%s/gauge=%t", media, temp == 0), func(t *testing.T) {
				var got []protocol.UsageRecordDTO
				h := New("", "fixture", func(records []protocol.UsageRecordDTO) {
					got = append(got, records...)
				}).Handler()
				for _, name := range []string{"alpha", "beta"} {
					sendRegressionPoint(t, h, media, metricScopeSample{name, "v1", 1, 10, 5}, temp, nil)
				}
				if len(got) != 2 {
					t.Fatalf("collected %d records, want one per scope", len(got))
				}
				for _, record := range got {
					if protocol.ValidateUsageRecord(record) != nil || record.InputTokens != 5 || record.RecordedAt.UnixNano() != 10 {
						t.Fatal("scope sample was invalid or changed during collection")
					}
				}
				if got[0].DedupKey == got[1].DedupKey {
					t.Fatal("different scope names shared a dedup key without a legacy watermark")
				}
			})
		}
	}
}

func TestOTLPLegacyUntimedScopeBaseline(t *testing.T) {
	var got []int64
	r := New("", "fixture", func(records []protocol.UsageRecordDTO) {
		for _, record := range records {
			got = append(got, record.InputTokens)
		}
	})
	r.cumState[legacyMetricKey] = store.TokenWatermark{Total: 100, SampleUnixNano: 10}
	h := r.Handler()
	sendScopedMetrics(t, h, "application/json", metricScopeSample{"a", "", 1, 0, 40})
	sendScopedMetrics(t, h, "application/x-protobuf",
		metricScopeSample{"a", "", 1, 0, 45},
		metricScopeSample{"a", "", 1, 10, 100},
		metricScopeSample{"a", "", 1, 0, 47})
	sendScopedMetrics(t, h, "application/json",
		metricScopeSample{"a", "", 1, 20, 130},
		metricScopeSample{"a", "", 1, 30, 140})
	if !slices.Equal(got, []int64{5, 2, 10}) {
		t.Fatalf("untimed growth and fresh timed growth = %v", got)
	}
}

func TestOTLPLegacyUntimedScopeRebound(t *testing.T) {
	scopedKey := regressionLegacyKey + otlpScopeSeparator + protocol.HashOneWay(`["a",""]`)
	for _, media := range []string{"application/json", "application/x-protobuf"} {
		for _, tc := range []struct {
			monotonic bool
			baseline  int64
			want      []int64
		}{
			{false, 50, []int64{10}},
			{true, 45, []int64{10, 5}},
		} {
			t.Run(fmt.Sprintf("%s/monotonic=%t", media, tc.monotonic), func(t *testing.T) {
				var got []int64
				r := New("", "fixture", func(records []protocol.UsageRecordDTO) {
					for _, record := range records {
						got = append(got, record.InputTokens)
					}
				})
				r.cumState[regressionLegacyKey] = store.TokenWatermark{Total: 100, SampleUnixNano: 10}
				h := r.Handler()
				for _, sample := range []metricScopeSample{
					{"a", "", 1, 0, 40}, {"a", "", 1, 0, 50},
					{"a", "", 1, 20, 45}, {"a", "", 1, 30, 50},
				} {
					sendRegressionPoint(t, h, media, sample, otlpTempCumulative, &tc.monotonic)
					if sample.ts == 20 {
						wm := r.cumState[scopedKey]
						if wm.Total != tc.baseline || wm.SampleUnixNano != 20 || wm.UntimedBaseline {
							t.Errorf("first timed watermark = %+v, want total %d at 20 with untimed baseline cleared", wm, tc.baseline)
						}
					}
				}
				if !slices.Equal(got, tc.want) {
					t.Fatalf("tokens = %v, want %v", got, tc.want)
				}
			})
		}
	}
}

func TestOTLPLegacyUntimedScopeGrowth(t *testing.T) {
	scopedKey := regressionLegacyKey + otlpScopeSeparator + protocol.HashOneWay(`["a",""]`)
	for _, media := range []string{"application/json", "application/x-protobuf"} {
		t.Run(media, func(t *testing.T) {
			var got []int64
			r := New("", "fixture", func(records []protocol.UsageRecordDTO) {
				for _, record := range records {
					got = append(got, record.InputTokens)
				}
			})
			r.cumState[regressionLegacyKey] = store.TokenWatermark{Total: 100, SampleUnixNano: 10}
			h := r.Handler()
			send := func(ts, total int64) {
				t.Helper()
				sendRegressionPoint(t, h, media, metricScopeSample{"a", "", 1, ts, total}, otlpTempCumulative, new(false))
			}
			send(0, 40)
			send(0, 50)
			if wm := r.cumState[scopedKey]; !wm.UntimedBaseline || wm.Total != 50 || wm.SampleUnixNano != 10 {
				t.Fatalf("unexpected untimed watermark: %+v", wm)
			}
			send(20, 57)
			if !slices.Equal(got, []int64{10, 7}) {
				t.Fatalf("tokens = %v, want [10 7]", got)
			}
			if wm := r.cumState[scopedKey]; wm.UntimedBaseline || wm.Total != 57 || wm.SampleUnixNano != 20 {
				t.Fatalf("unexpected first timed watermark: %+v", wm)
			}
		})
	}
}

func TestOTLPSumMonotonicPresence(t *testing.T) {
	for _, media := range []string{"application/json", "application/x-protobuf"} {
		for _, tc := range []struct {
			name string
			flag *bool
			want []int64
		}{
			{"omitted", nil, []int64{100, 60, 45}},
			{"true", new(true), []int64{100, 60, 45}},
			{"false", new(false), []int64{100, 5}},
		} {
			t.Run(media+"/"+tc.name, func(t *testing.T) {
				var got []int64
				h := New("", "fixture", func(records []protocol.UsageRecordDTO) {
					for _, record := range records {
						got = append(got, record.InputTokens)
					}
				}).Handler()
				for i, total := range []int64{100, 60, 105} {
					sendRegressionPoint(t, h, media, metricScopeSample{"a", "", 1, int64(i + 1), total}, otlpTempCumulative, tc.flag)
				}
				if !slices.Equal(got, tc.want) {
					t.Fatalf("tokens = %v, want %v", got, tc.want)
				}
			})
		}
	}
}
