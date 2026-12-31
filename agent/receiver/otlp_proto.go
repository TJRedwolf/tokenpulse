package receiver

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Minimal zero-dependency protobuf wire decoder for OTLP ExportMetricsServiceRequest.
// Matches opentelemetry/proto/collector/metrics/v1/metrics_service.proto.

const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

type protoCursor struct {
	b   []byte
	pos int
}

func (c *protoCursor) eof() bool {
	return c.pos >= len(c.b)
}

func (c *protoCursor) readVarint() (uint64, error) {
	if c.pos < 0 || c.pos > len(c.b) {
		return 0, errors.New("invalid protobuf cursor position")
	}
	v, n := binary.Uvarint(c.b[c.pos:])
	if n <= 0 {
		return 0, errors.New("invalid protobuf varint")
	}
	c.pos += n
	return v, nil
}

func (c *protoCursor) readFixed64() (uint64, error) {
	if c.pos < 0 || c.pos > len(c.b) || len(c.b)-c.pos < 8 {
		return 0, errors.New("truncated protobuf fixed64")
	}
	v := binary.LittleEndian.Uint64(c.b[c.pos : c.pos+8])
	c.pos += 8
	return v, nil
}

func (c *protoCursor) readBytes() ([]byte, error) {
	length, err := c.readVarint()
	if err != nil {
		return nil, err
	}
	if length > uint64(len(c.b)-c.pos) {
		return nil, errors.New("truncated protobuf bytes field")
	}
	out := c.b[c.pos : c.pos+int(length)]
	c.pos += int(length)
	return out, nil
}

func (c *protoCursor) readTag() (fieldNum uint32, wireType uint8, err error) {
	tag, err := c.readVarint()
	if err != nil {
		return 0, 0, err
	}
	field := tag >> 3
	if field == 0 || field > (1<<29)-1 {
		return 0, 0, errors.New("invalid protobuf field number")
	}
	return uint32(field), uint8(tag & 0x7), nil
}

func (c *protoCursor) skip(wireType uint8) error {
	switch wireType {
	case wireVarint:
		_, err := c.readVarint()
		return err
	case wireFixed64:
		_, err := c.readFixed64()
		return err
	case wireBytes:
		_, err := c.readBytes()
		return err
	case wireFixed32:
		if c.pos < 0 || c.pos > len(c.b) || len(c.b)-c.pos < 4 {
			return errors.New("truncated protobuf fixed32")
		}
		c.pos += 4
		return nil
	default:
		return fmt.Errorf("unsupported protobuf wire type %d", wireType)
	}
}

type protoDecodeLimits struct {
	elements   int
	containers int
}

func (l *protoDecodeLimits) addElement() error {
	l.elements++
	if l.elements > maxOTLPElementsPerRequest {
		return errOTLPLimitExceeded
	}
	return nil
}

func (l *protoDecodeLimits) addContainer() error {
	l.containers++
	if l.containers > maxOTLPElementsPerRequest {
		return errOTLPLimitExceeded
	}
	return nil
}

func decodeOTLPMetricsProto(data []byte) (otlpExportRequest, error) {
	var out otlpExportRequest
	lim := &protoDecodeLimits{}
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return out, err
		}
		if field == 1 && wt == wireBytes {
			if err := lim.addContainer(); err != nil {
				return out, err
			}
			raw, err := c.readBytes()
			if err != nil {
				return out, err
			}
			rm, err := decodeOTLPResourceMetrics(raw, lim)
			if err != nil {
				return out, err
			}
			out.ResourceMetrics = append(out.ResourceMetrics, rm)
			continue
		}
		if err := c.skip(wt); err != nil {
			return out, err
		}
	}
	return out, nil
}

func decodeOTLPResourceMetrics(data []byte, lim *protoDecodeLimits) (otlpResourceMetrics, error) {
	var rm otlpResourceMetrics
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return rm, err
		}
		switch {
		case field == 1 && wt == wireBytes: // Resource
			raw, err := c.readBytes()
			if err != nil {
				return rm, err
			}
			attrs, err := decodeOTLPResource(raw, len(rm.Resource.Attributes))
			if err != nil {
				return rm, err
			}
			rm.Resource.Attributes = append(rm.Resource.Attributes, attrs...)
		case field == 2 && wt == wireBytes: // ScopeMetrics
			if err := lim.addContainer(); err != nil {
				return rm, err
			}
			raw, err := c.readBytes()
			if err != nil {
				return rm, err
			}
			sm, err := decodeOTLPScopeMetrics(raw, lim)
			if err != nil {
				return rm, err
			}
			rm.ScopeMetrics = append(rm.ScopeMetrics, sm)
		default:
			if err := c.skip(wt); err != nil {
				return rm, err
			}
		}
	}
	return rm, nil
}

func decodeOTLPResource(data []byte, existingAttrs int) ([]otlpAttribute, error) {
	var attrs []otlpAttribute
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return nil, err
		}
		if field == 1 && wt == wireBytes { // repeated KeyValue attributes
			if existingAttrs+len(attrs) >= maxOTLPAttrsPerEntity {
				return nil, errOTLPLimitExceeded
			}
			raw, err := c.readBytes()
			if err != nil {
				return nil, err
			}
			kv, err := decodeOTLPKeyValue(raw)
			if err != nil {
				return nil, err
			}
			attrs = append(attrs, kv)
			continue
		}
		if err := c.skip(wt); err != nil {
			return nil, err
		}
	}
	return attrs, nil
}

func decodeOTLPKeyValue(data []byte) (otlpAttribute, error) {
	var attr otlpAttribute
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return attr, err
		}
		switch {
		case field == 1 && wt == wireBytes: // key
			raw, err := c.readBytes()
			if err != nil {
				return attr, err
			}
			attr.Key = string(raw)
		case field == 2 && wt == wireBytes: // AnyValue
			raw, err := c.readBytes()
			if err != nil {
				return attr, err
			}
			if err := decodeOTLPAnyValue(raw, &attr); err != nil {
				return attr, err
			}
		default:
			if err := c.skip(wt); err != nil {
				return attr, err
			}
		}
	}
	return attr, nil
}

func decodeOTLPAnyValue(data []byte, dst *otlpAttribute) error {
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return err
		}
		switch {
		case field == 1 && wt == wireBytes: // string_value
			raw, err := c.readBytes()
			if err != nil {
				return err
			}
			dst.Value.StringValue = string(raw)
		case field == 3 && wt == wireVarint: // int_value
			v, err := c.readVarint()
			if err != nil {
				return err
			}
			dst.Value.IntValue = int64(v)
		case field == 4 && wt == wireFixed64: // double_value
			v, err := c.readFixed64()
			if err != nil {
				return err
			}
			f := math.Float64frombits(v)
			dst.Value.DoubleValue = &f
		default:
			if err := c.skip(wt); err != nil {
				return err
			}
		}
	}
	return nil
}

func decodeOTLPInstrumentationScope(data []byte, sm *otlpScopeMetrics) error {
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return err
		}
		if wt != wireBytes || field > 3 {
			if err := c.skip(wt); err != nil {
				return err
			}
			continue
		}
		raw, err := c.readBytes()
		if err != nil {
			return err
		}
		switch field {
		case 1:
			sm.Scope.Name = string(raw)
		case 2:
			sm.Scope.Version = string(raw)
		case 3: // Count repeated attributes across merged scope messages without decoding their values.
			if len(sm.Scope.Attributes) >= maxOTLPAttrsPerEntity {
				return errOTLPLimitExceeded
			}
			sm.Scope.Attributes = append(sm.Scope.Attributes, struct{}{})
		}
	}
	return nil
}

func decodeOTLPScopeMetrics(data []byte, lim *protoDecodeLimits) (otlpScopeMetrics, error) {
	var sm otlpScopeMetrics
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return sm, err
		}
		if field == 1 && wt == wireBytes { // InstrumentationScope scope
			raw, err := c.readBytes()
			if err != nil {
				return sm, err
			}
			if err := decodeOTLPInstrumentationScope(raw, &sm); err != nil {
				return sm, err
			}
			continue
		}
		if field == 2 && wt == wireBytes { // repeated Metric metrics
			if err := lim.addContainer(); err != nil {
				return sm, err
			}
			raw, err := c.readBytes()
			if err != nil {
				return sm, err
			}
			m, err := decodeOTLPMetric(raw, lim)
			if err != nil {
				return sm, err
			}
			sm.Metrics = append(sm.Metrics, m)
			continue
		}
		if err := c.skip(wt); err != nil {
			return sm, err
		}
	}
	return sm, nil
}

func decodeOTLPMetric(data []byte, lim *protoDecodeLimits) (otlpMetric, error) {
	var m otlpMetric
	var rawGauge, rawSum []byte
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return m, err
		}
		switch {
		case field == 1 && wt == wireBytes: // name
			raw, err := c.readBytes()
			if err != nil {
				return m, err
			}
			m.Name = string(raw)
		case field == 5 && wt == wireBytes: // Gauge
			raw, err := c.readBytes()
			if err != nil {
				return m, err
			}
			rawGauge = raw
		case field == 7 && wt == wireBytes: // Sum
			raw, err := c.readBytes()
			if err != nil {
				return m, err
			}
			rawSum = raw
		default:
			if err := c.skip(wt); err != nil {
				return m, err
			}
		}
	}
	// Skip decoding data points and attributes for non-token metrics that are discarded downstream.
	if !strings.Contains(strings.ToLower(m.Name), "token") {
		return m, nil
	}
	if rawGauge != nil {
		md, err := decodeOTLPMetricData(rawGauge, lim)
		if err != nil {
			return m, err
		}
		m.Gauge = md
	}
	if rawSum != nil {
		md, err := decodeOTLPMetricData(rawSum, lim)
		if err != nil {
			return m, err
		}
		m.Sum = md
	}
	return m, nil
}

func decodeOTLPMetricData(data []byte, lim *protoDecodeLimits) (*otlpMetricData, error) {
	md := &otlpMetricData{}
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return nil, err
		}
		switch {
		case field == 1 && wt == wireBytes: // repeated NumberDataPoint data_points
			if err := lim.addElement(); err != nil {
				return nil, err
			}
			raw, err := c.readBytes()
			if err != nil {
				return nil, err
			}
			dp, err := decodeOTLPNumberDataPoint(raw)
			if err != nil {
				return nil, err
			}
			md.DataPoints = append(md.DataPoints, dp)
		case field == 2 && wt == wireVarint: // aggregation_temporality
			v, err := c.readVarint()
			if err != nil {
				return nil, err
			}
			md.AggregationTemporality = otlpTemporality(v)
		case field == 3 && wt == wireVarint: // Sum.is_monotonic
			v, err := c.readVarint()
			if err != nil {
				return nil, err
			}
			// Older token exporters omit field 3. Only an explicit zero
			// on the wire opts out of the historical counter behavior.
			monotonic := v != 0
			md.IsMonotonic = &monotonic
		default:
			if err := c.skip(wt); err != nil {
				return nil, err
			}
		}
	}
	return md, nil
}

func decodeOTLPNumberDataPoint(data []byte) (otlpDataPoint, error) {
	var dp otlpDataPoint
	c := protoCursor{b: data}
	for !c.eof() {
		field, wt, err := c.readTag()
		if err != nil {
			return dp, err
		}
		switch {
		case field == 2 && wt == wireFixed64: // start_time_unix_nano
			v, err := c.readFixed64()
			if err != nil {
				return dp, err
			}
			dp.StartTimeUnixNano = int64(v)
		case field == 3 && wt == wireFixed64: // time_unix_nano
			v, err := c.readFixed64()
			if err != nil {
				return dp, err
			}
			dp.TimeUnixNano = int64(v)
		case field == 4 && wt == wireFixed64: // as_double
			v, err := c.readFixed64()
			if err != nil {
				return dp, err
			}
			f := math.Float64frombits(v)
			dp.AsDouble = &f
		case field == 6 && wt == wireFixed64: // OTLP as_int (sfixed64)
			v, err := c.readFixed64()
			if err != nil {
				return dp, err
			}
			dp.AsInt = int64(v)
		case field == 6 && wt == wireVarint: // Also accept exporters using int64.
			v, err := c.readVarint()
			if err != nil {
				return dp, err
			}
			dp.AsInt = int64(v)
		case field == 7 && wt == wireBytes: // repeated KeyValue attributes
			if len(dp.Attributes) >= maxOTLPAttrsPerEntity {
				return dp, errOTLPLimitExceeded
			}
			raw, err := c.readBytes()
			if err != nil {
				return dp, err
			}
			kv, err := decodeOTLPKeyValue(raw)
			if err != nil {
				return dp, err
			}
			dp.Attributes = append(dp.Attributes, kv)
		default:
			if err := c.skip(wt); err != nil {
				return dp, err
			}
		}
	}
	return dp, nil
}
