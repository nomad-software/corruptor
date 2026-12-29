package mem

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ValueType identifies a primitive numeric type in target process memory.
type ValueType int

const (
	TypeAuto ValueType = iota
	TypeInt8
	TypeUInt8
	TypeInt16
	TypeUInt16
	TypeInt32
	TypeUInt32
	TypeInt64
	TypeUInt64
	TypeFloat32
	TypeFloat64
)

// AllTypes lists the selectable scan types in UI display order.
var AllTypes = []ValueType{
	TypeAuto,
	TypeInt32,
	TypeInt64,
	TypeInt16,
	TypeInt8,
	TypeUInt32,
	TypeUInt64,
	TypeUInt16,
	TypeUInt8,
	TypeFloat32,
	TypeFloat64,
}

// ConcreteTypes lists every concrete primitive type (excluding TypeAuto).
var ConcreteTypes = []ValueType{
	TypeInt8,
	TypeUInt8,
	TypeInt16,
	TypeUInt16,
	TypeInt32,
	TypeUInt32,
	TypeInt64,
	TypeUInt64,
	TypeFloat32,
	TypeFloat64,
}

func (t ValueType) String() string {
	switch t {
	case TypeAuto:
		return "Auto"
	case TypeInt8:
		return "Int8"
	case TypeUInt8:
		return "UInt8"
	case TypeInt16:
		return "Int16"
	case TypeUInt16:
		return "UInt16"
	case TypeInt32:
		return "Int32"
	case TypeUInt32:
		return "UInt32"
	case TypeInt64:
		return "Int64"
	case TypeUInt64:
		return "UInt64"
	case TypeFloat32:
		return "Float32"
	case TypeFloat64:
		return "Float64"
	default:
		return "Unknown"
	}
}

// ParseValueType parses a ValueType from its string name.
func ParseValueType(s string) (ValueType, error) {
	for _, vt := range AllTypes {
		if strings.EqualFold(vt.String(), strings.TrimSpace(s)) {
			return vt, nil
		}
	}
	return TypeAuto, fmt.Errorf("unknown value type %q", s)
}

// Size returns the byte width of a concrete primitive type.
func (t ValueType) Size() int {
	switch t {
	case TypeInt8, TypeUInt8:
		return 1
	case TypeInt16, TypeUInt16:
		return 2
	case TypeInt32, TypeUInt32, TypeFloat32:
		return 4
	case TypeInt64, TypeUInt64, TypeFloat64:
		return 8
	default:
		return 0
	}
}

// Alignment returns the natural memory alignment in bytes.
func (t ValueType) Alignment() int {
	return t.Size()
}

// IsFloat reports whether the type is an IEEE-754 floating-point type.
func (t ValueType) IsFloat() bool {
	return t == TypeFloat32 || t == TypeFloat64
}

// ScanMode controls how NextScan compares current RAM against previous or target values.
type ScanMode int

const (
	ModeExact ScanMode = iota
	ModeChanged
	ModeUnchanged
	ModeIncreased
	ModeDecreased
)

// AllScanModes lists the supported next-scan modes in UI display order.
var AllScanModes = []ScanMode{
	ModeExact,
	ModeIncreased,
	ModeDecreased,
	ModeChanged,
	ModeUnchanged,
}

func (m ScanMode) String() string {
	switch m {
	case ModeExact:
		return "Exact Value"
	case ModeIncreased:
		return "Increased"
	case ModeDecreased:
		return "Decreased"
	case ModeChanged:
		return "Changed"
	case ModeUnchanged:
		return "Unchanged"
	default:
		return "Unknown"
	}
}

// NeedsInput reports whether the scan mode requires a value in the search box.
func (m ScanMode) NeedsInput() bool {
	return m == ModeExact
}

// Value stores a concrete typed value in little-endian raw bytes.
type Value struct {
	Type ValueType
	Raw  [8]byte
}

// DecodeValue decodes a slice of bytes into a Value of the given concrete type.
func DecodeValue(data []byte, vt ValueType) (Value, error) {
	sz := vt.Size()
	if sz == 0 || len(data) < sz {
		return Value{}, fmt.Errorf("insufficient bytes for %s", vt)
	}
	var v Value
	v.Type = vt
	copy(v.Raw[:sz], data[:sz])
	return v, nil
}

// Bytes returns the active little-endian byte slice for this value.
func (v Value) Bytes() []byte {
	return v.Raw[:v.Type.Size()]
}

// String formats the value for human-readable display.
func (v Value) String() string {
	switch v.Type {
	case TypeInt8:
		return strconv.FormatInt(int64(int8(v.Raw[0])), 10)
	case TypeUInt8:
		return strconv.FormatUint(uint64(v.Raw[0]), 10)
	case TypeInt16:
		return strconv.FormatInt(int64(int16(binary.LittleEndian.Uint16(v.Raw[:2]))), 10)
	case TypeUInt16:
		return strconv.FormatUint(uint64(binary.LittleEndian.Uint16(v.Raw[:2])), 10)
	case TypeInt32:
		return strconv.FormatInt(int64(int32(binary.LittleEndian.Uint32(v.Raw[:4]))), 10)
	case TypeUInt32:
		return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(v.Raw[:4])), 10)
	case TypeInt64:
		return strconv.FormatInt(int64(binary.LittleEndian.Uint64(v.Raw[:8])), 10)
	case TypeUInt64:
		return strconv.FormatUint(binary.LittleEndian.Uint64(v.Raw[:8]), 10)
	case TypeFloat32:
		f := math.Float32frombits(binary.LittleEndian.Uint32(v.Raw[:4]))
		return strconv.FormatFloat(float64(f), 'g', 7, 32)
	case TypeFloat64:
		f := math.Float64frombits(binary.LittleEndian.Uint64(v.Raw[:8]))
		return strconv.FormatFloat(f, 'g', 12, 64)
	default:
		return "?"
	}
}

// Equal reports whether two values of the same concrete type have identical bytes.
func (v Value) Equal(other Value) bool {
	if v.Type != other.Type {
		return false
	}
	sz := v.Type.Size()
	if sz == 0 {
		return false
	}
	for i := 0; i < sz; i++ {
		if v.Raw[i] != other.Raw[i] {
			return false
		}
	}
	return true
}

// Compare returns -1 if v < other, 0 if equal, +1 if v > other, and false if incomparable (e.g. NaN).
func (v Value) Compare(other Value) (int, bool) {
	if v.Type != other.Type {
		return 0, false
	}
	switch v.Type {
	case TypeInt8:
		a, b := int8(v.Raw[0]), int8(other.Raw[0])
		return cmpOrdered(a, b), true
	case TypeUInt8:
		a, b := v.Raw[0], other.Raw[0]
		return cmpOrdered(a, b), true
	case TypeInt16:
		a, b := int16(binary.LittleEndian.Uint16(v.Raw[:2])), int16(binary.LittleEndian.Uint16(other.Raw[:2]))
		return cmpOrdered(a, b), true
	case TypeUInt16:
		a, b := binary.LittleEndian.Uint16(v.Raw[:2]), binary.LittleEndian.Uint16(other.Raw[:2])
		return cmpOrdered(a, b), true
	case TypeInt32:
		a, b := int32(binary.LittleEndian.Uint32(v.Raw[:4])), int32(binary.LittleEndian.Uint32(other.Raw[:4]))
		return cmpOrdered(a, b), true
	case TypeUInt32:
		a, b := binary.LittleEndian.Uint32(v.Raw[:4]), binary.LittleEndian.Uint32(other.Raw[:4])
		return cmpOrdered(a, b), true
	case TypeInt64:
		a, b := int64(binary.LittleEndian.Uint64(v.Raw[:8])), int64(binary.LittleEndian.Uint64(other.Raw[:8]))
		return cmpOrdered(a, b), true
	case TypeUInt64:
		a, b := binary.LittleEndian.Uint64(v.Raw[:8]), binary.LittleEndian.Uint64(other.Raw[:8])
		return cmpOrdered(a, b), true
	case TypeFloat32:
		a := math.Float32frombits(binary.LittleEndian.Uint32(v.Raw[:4]))
		b := math.Float32frombits(binary.LittleEndian.Uint32(other.Raw[:4]))
		if math.IsNaN(float64(a)) || math.IsNaN(float64(b)) {
			return 0, false
		}
		return cmpOrdered(a, b), true
	case TypeFloat64:
		a := math.Float64frombits(binary.LittleEndian.Uint64(v.Raw[:8]))
		b := math.Float64frombits(binary.LittleEndian.Uint64(other.Raw[:8]))
		if math.IsNaN(a) || math.IsNaN(b) {
			return 0, false
		}
		return cmpOrdered(a, b), true
	default:
		return 0, false
	}
}

func cmpOrdered[T ~int8 | ~uint8 | ~int16 | ~uint16 | ~int32 | ~uint32 | ~int64 | ~uint64 | ~float32 | ~float64](a, b T) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// TargetSpec describes a single concrete primitive match condition during a scan.
type TargetSpec struct {
	Type        ValueType
	Bytes       [8]byte
	Float       float64
	Epsilon     float64
	MatchesZero bool
}

// Matches checks whether raw little-endian bytes satisfy this target specification.
func (s TargetSpec) Matches(buf []byte) bool {
	sz := s.Type.Size()
	if sz == 0 || len(buf) < sz {
		return false
	}
	switch s.Type {
	case TypeInt8, TypeUInt8:
		return buf[0] == s.Bytes[0]
	case TypeInt16, TypeUInt16:
		return buf[0] == s.Bytes[0] && buf[1] == s.Bytes[1]
	case TypeInt32, TypeUInt32:
		return buf[0] == s.Bytes[0] && buf[1] == s.Bytes[1] && buf[2] == s.Bytes[2] && buf[3] == s.Bytes[3]
	case TypeInt64, TypeUInt64:
		return buf[0] == s.Bytes[0] && buf[1] == s.Bytes[1] && buf[2] == s.Bytes[2] && buf[3] == s.Bytes[3] &&
			buf[4] == s.Bytes[4] && buf[5] == s.Bytes[5] && buf[6] == s.Bytes[6] && buf[7] == s.Bytes[7]
	case TypeFloat32:
		f := float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[:4])))
		diff := f - s.Float
		return diff >= -s.Epsilon && diff <= s.Epsilon
	case TypeFloat64:
		f := math.Float64frombits(binary.LittleEndian.Uint64(buf[:8]))
		diff := f - s.Float
		return diff >= -s.Epsilon && diff <= s.Epsilon
	default:
		return false
	}
}

// EncodeValue encodes user input into little-endian bytes for a concrete type.
func EncodeValue(input string, vt ValueType) (Value, error) {
	spec, err := parseSingleTarget(input, vt)
	if err != nil {
		return Value{}, err
	}
	return Value{Type: vt, Raw: spec.Bytes}, nil
}

// ParseTarget converts user input and a selected type (including TypeAuto) into concrete target specs.
func ParseTarget(input string, vt ValueType) ([]TargetSpec, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return nil, fmt.Errorf("enter a value to scan for")
	}
	if vt != TypeAuto {
		spec, err := parseSingleTarget(trimmed, vt)
		if err != nil {
			return nil, err
		}
		return []TargetSpec{spec}, nil
	}
	return parseAutoTargets(trimmed)
}

func parseAutoTargets(s string) ([]TargetSpec, error) {
	unsigned := strings.TrimPrefix(strings.TrimPrefix(s, "+"), "-")
	isHex := strings.HasPrefix(unsigned, "0x") || strings.HasPrefix(unsigned, "0X")
	looksFloat := !isHex && strings.ContainsAny(s, ".eE")

	var specs []TargetSpec
	if looksFloat {
		for _, ft := range []ValueType{TypeFloat32, TypeFloat64} {
			if spec, err := parseSingleTarget(s, ft); err == nil {
				specs = append(specs, spec)
			}
		}
		if len(specs) == 0 {
			return nil, fmt.Errorf("invalid number %q", s)
		}
		return specs, nil
	}

	// Integer input in Auto mode: check non-redundant multi-byte integer widths
	// plus Float32/Float64 (since many games store whole HUD numbers as floats).
	// For values that fit in signed types, signed and unsigned have identical bytes,
	// so we pick signed when in range and unsigned only above signed max.
	if iv, err := strconv.ParseInt(s, 0, 64); err == nil {
		if iv >= math.MinInt16 && iv <= math.MaxInt16 {
			if sp, err := parseSingleTarget(s, TypeInt16); err == nil {
				specs = append(specs, sp)
			}
		} else if iv >= 0 && iv <= math.MaxUint16 {
			if sp, err := parseSingleTarget(s, TypeUInt16); err == nil {
				specs = append(specs, sp)
			}
		}

		if iv >= math.MinInt32 && iv <= math.MaxInt32 {
			if sp, err := parseSingleTarget(s, TypeInt32); err == nil {
				specs = append(specs, sp)
			}
		} else if iv >= 0 && iv <= math.MaxUint32 {
			if sp, err := parseSingleTarget(s, TypeUInt32); err == nil {
				specs = append(specs, sp)
			}
		}

		if sp, err := parseSingleTarget(s, TypeInt64); err == nil {
			specs = append(specs, sp)
		}

		if !isHex {
			if sp, err := parseSingleTarget(s, TypeFloat32); err == nil {
				specs = append(specs, sp)
			}
			if sp, err := parseSingleTarget(s, TypeFloat64); err == nil {
				specs = append(specs, sp)
			}
		}
		return specs, nil
	}

	// Might exceed int64 max (fits uint64).
	if _, err := strconv.ParseUint(s, 0, 64); err == nil {
		if sp, err := parseSingleTarget(s, TypeUInt64); err == nil {
			specs = append(specs, sp)
		}
		if !isHex {
			if sp, err := parseSingleTarget(s, TypeFloat64); err == nil {
				specs = append(specs, sp)
			}
		}
		return specs, nil
	}

	return nil, fmt.Errorf("invalid numeric value %q", s)
}

func parseSingleTarget(s string, vt ValueType) (TargetSpec, error) {
	s = strings.TrimSpace(s)
	var spec TargetSpec
	spec.Type = vt

	switch vt {
	case TypeInt8:
		v, err := strconv.ParseInt(s, 0, 8)
		if err != nil {
			return spec, fmt.Errorf("invalid Int8 %q: %w", s, err)
		}
		spec.Bytes[0] = byte(int8(v))
	case TypeUInt8:
		v, err := strconv.ParseUint(s, 0, 8)
		if err != nil {
			return spec, fmt.Errorf("invalid UInt8 %q: %w", s, err)
		}
		spec.Bytes[0] = byte(v)
	case TypeInt16:
		v, err := strconv.ParseInt(s, 0, 16)
		if err != nil {
			return spec, fmt.Errorf("invalid Int16 %q: %w", s, err)
		}
		binary.LittleEndian.PutUint16(spec.Bytes[:2], uint16(int16(v)))
	case TypeUInt16:
		v, err := strconv.ParseUint(s, 0, 16)
		if err != nil {
			return spec, fmt.Errorf("invalid UInt16 %q: %w", s, err)
		}
		binary.LittleEndian.PutUint16(spec.Bytes[:2], uint16(v))
	case TypeInt32:
		v, err := strconv.ParseInt(s, 0, 32)
		if err != nil {
			return spec, fmt.Errorf("invalid Int32 %q: %w", s, err)
		}
		binary.LittleEndian.PutUint32(spec.Bytes[:4], uint32(int32(v)))
	case TypeUInt32:
		v, err := strconv.ParseUint(s, 0, 32)
		if err != nil {
			return spec, fmt.Errorf("invalid UInt32 %q: %w", s, err)
		}
		binary.LittleEndian.PutUint32(spec.Bytes[:4], uint32(v))
	case TypeInt64:
		v, err := strconv.ParseInt(s, 0, 64)
		if err != nil {
			return spec, fmt.Errorf("invalid Int64 %q: %w", s, err)
		}
		binary.LittleEndian.PutUint64(spec.Bytes[:8], uint64(v))
	case TypeUInt64:
		v, err := strconv.ParseUint(s, 0, 64)
		if err != nil {
			return spec, fmt.Errorf("invalid UInt64 %q: %w", s, err)
		}
		binary.LittleEndian.PutUint64(spec.Bytes[:8], v)
	case TypeFloat32:
		f, err := strconv.ParseFloat(s, 32)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return spec, fmt.Errorf("invalid Float32 %q", s)
		}
		binary.LittleEndian.PutUint32(spec.Bytes[:4], math.Float32bits(float32(f)))
		spec.Float = float64(float32(f))
		spec.Epsilon = floatEpsilon(s, true)
	case TypeFloat64:
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return spec, fmt.Errorf("invalid Float64 %q", s)
		}
		binary.LittleEndian.PutUint64(spec.Bytes[:8], math.Float64bits(f))
		spec.Float = f
		spec.Epsilon = floatEpsilon(s, false)
	default:
		return spec, fmt.Errorf("unsupported concrete type %s", vt)
	}
	var zero8 [8]byte
	spec.MatchesZero = spec.Matches(zero8[:vt.Size()])
	return spec, nil
}

// floatEpsilon picks a practical matching tolerance based on how many decimal
// places the user entered, so values like 75.5 match 75.49998 in game memory.
func floatEpsilon(s string, is32 bool) float64 {
	defaultEps := 1e-6
	if is32 {
		defaultEps = 1e-4
	}
	if strings.ContainsAny(s, "eE") {
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			if mag := math.Abs(v); mag > 0 {
				return mag * defaultEps
			}
		}
		return defaultEps
	}
	if idx := strings.IndexByte(s, '.'); idx >= 0 {
		frac := s[idx+1:]
		if len(frac) > 0 {
			maxDigits := 9
			if is32 {
				maxDigits = 6
			}
			digits := min(len(frac), maxDigits)
			return 0.5 * math.Pow10(-digits)
		}
	}
	return defaultEps
}
