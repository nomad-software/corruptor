package mem

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestValueTypeMetadataAndParsing(t *testing.T) {
	cases := []struct {
		vt      ValueType
		name    string
		size    int
		isFloat bool
	}{
		{TypeAuto, "Auto", 0, false},
		{TypeInt8, "Int8", 1, false},
		{TypeUInt8, "UInt8", 1, false},
		{TypeInt16, "Int16", 2, false},
		{TypeUInt16, "UInt16", 2, false},
		{TypeInt32, "Int32", 4, false},
		{TypeUInt32, "UInt32", 4, false},
		{TypeInt64, "Int64", 8, false},
		{TypeUInt64, "UInt64", 8, false},
		{TypeFloat32, "Float32", 4, true},
		{TypeFloat64, "Float64", 8, true},
	}

	for _, tc := range cases {
		if got := tc.vt.String(); got != tc.name {
			t.Errorf("%v.String() = %q, want %q", tc.vt, got, tc.name)
		}
		if got := tc.vt.Size(); got != tc.size {
			t.Errorf("%s.Size() = %d, want %d", tc.name, got, tc.size)
		}
		if got := tc.vt.Alignment(); got != tc.size {
			t.Errorf("%s.Alignment() = %d, want %d", tc.name, got, tc.size)
		}
		if got := tc.vt.IsFloat(); got != tc.isFloat {
			t.Errorf("%s.IsFloat() = %v, want %v", tc.name, got, tc.isFloat)
		}
		parsed, err := ParseValueType(tc.name)
		if err != nil || parsed != tc.vt {
			t.Errorf("ParseValueType(%q) = (%v, %v), want %v", tc.name, parsed, err, tc.vt)
		}
	}
	if got := ValueType(99).String(); got != "Unknown" {
		t.Errorf("invalid ValueType String() = %q", got)
	}
	if _, err := ParseValueType("NoSuchType"); err == nil {
		t.Errorf("expected error for unknown ValueType")
	}
}

func TestScanModeMetadata(t *testing.T) {
	for _, m := range AllScanModes {
		if m.String() == "Unknown" {
			t.Errorf("ScanMode %d returned Unknown", m)
		}
		if m.NeedsInput() != (m == ModeExact) {
			t.Errorf("ScanMode %s NeedsInput() = %v", m, m.NeedsInput())
		}
	}
	if ScanMode(99).String() != "Unknown" {
		t.Errorf("invalid ScanMode String() != Unknown")
	}
}

func TestEncodeDecodeCompareAndMatchAllTypes(t *testing.T) {
	cases := []struct {
		vt ValueType
		lo string
		hi string
	}{
		{TypeInt8, "-10", "42"},
		{TypeUInt8, "5", "200"},
		{TypeInt16, "-1000", "25000"},
		{TypeUInt16, "100", "60000"},
		{TypeInt32, "-500000", "123456"},
		{TypeUInt32, "10", "4000000000"},
		{TypeInt64, "-9000000000", "9000000000"},
		{TypeUInt64, "10", "18000000000000000000"},
		{TypeFloat32, "-12.5", "75.25"},
		{TypeFloat64, "-123.456", "9876.543"},
	}

	for _, tc := range cases {
		vLo, err := EncodeValue(tc.lo, tc.vt)
		if err != nil {
			t.Fatalf("EncodeValue(%s, %s): %v", tc.lo, tc.vt, err)
		}
		vHi, err := EncodeValue(tc.hi, tc.vt)
		if err != nil {
			t.Fatalf("EncodeValue(%s, %s): %v", tc.hi, tc.vt, err)
		}

		decLo, err := DecodeValue(vLo.Bytes(), tc.vt)
		if err != nil || !decLo.Equal(vLo) {
			t.Fatalf("DecodeValue round-trip failed for %s: %v", tc.vt, err)
		}
		if decLo.String() == "?" {
			t.Fatalf("unexpected '?' for %s", tc.vt)
		}
		if vLo.Equal(vHi) {
			t.Fatalf("expected %s != %s for %s", tc.lo, tc.hi, tc.vt)
		}
		if cmp, ok := vLo.Compare(vHi); !ok || cmp != -1 {
			t.Fatalf("Compare(%s, %s) = (%d, %v), want (-1, true)", tc.lo, tc.hi, cmp, ok)
		}
		if cmp, ok := vHi.Compare(vLo); !ok || cmp != 1 {
			t.Fatalf("Compare(%s, %s) = (%d, %v), want (1, true)", tc.hi, tc.lo, cmp, ok)
		}
		if cmp, ok := vLo.Compare(vLo); !ok || cmp != 0 {
			t.Fatalf("Compare equal = (%d, %v), want (0, true)", cmp, ok)
		}

		specs, err := ParseTarget(tc.hi, tc.vt)
		if err != nil || len(specs) != 1 || !specs[0].Matches(vHi.Bytes()) {
			t.Fatalf("ParseTarget/Matches failed for %s: specs=%+v err=%v", tc.vt, specs, err)
		}
		if specs[0].Matches(vLo.Bytes()) {
			t.Fatalf("unexpected match for %s lo against hi", tc.vt)
		}

		// Verify matchNext across all modes.
		specMap := map[ValueType]TargetSpec{tc.vt: specs[0]}
		if !matchNext(vHi, vLo, ModeExact, specMap) {
			t.Errorf("%s: ModeExact should match", tc.vt)
		}
		if !matchNext(vHi, vLo, ModeChanged, nil) {
			t.Errorf("%s: ModeChanged should match", tc.vt)
		}
		if !matchNext(vHi, vHi, ModeUnchanged, nil) {
			t.Errorf("%s: ModeUnchanged should match", tc.vt)
		}
		if !matchNext(vHi, vLo, ModeIncreased, nil) {
			t.Errorf("%s: ModeIncreased should match", tc.vt)
		}
		if !matchNext(vLo, vHi, ModeDecreased, nil) {
			t.Errorf("%s: ModeDecreased should match", tc.vt)
		}
	}
}

func TestParseTargetAutoAndEdgeCases(t *testing.T) {
	// Empty & invalid input
	if _, err := ParseTarget("   ", TypeAuto); err == nil {
		t.Errorf("expected error for blank input")
	}
	if _, err := ParseTarget("notanumber", TypeAuto); err == nil {
		t.Errorf("expected error for non-numeric input")
	}
	if _, err := ParseTarget("NaN", TypeFloat32); err == nil {
		t.Errorf("expected error for NaN Float32")
	}
	if _, err := ParseTarget("Inf", TypeFloat64); err == nil {
		t.Errorf("expected error for Inf Float64")
	}
	if _, err := ParseTarget("999", TypeInt8); err == nil {
		t.Errorf("expected overflow error for Int8")
	}
	if _, err := DecodeValue([]byte{1}, TypeInt32); err == nil {
		t.Errorf("expected error decoding short buffer")
	}

	// Type mismatch Equal/Compare
	v32, _ := EncodeValue("10", TypeInt32)
	v64, _ := EncodeValue("10", TypeInt64)
	if v32.Equal(v64) {
		t.Errorf("mismatched types should not be equal")
	}
	if _, ok := v32.Compare(v64); ok {
		t.Errorf("mismatched types should not be comparable")
	}

	// NaN float Compare & Matches must return false.
	var nan32Buf [4]byte
	binary.LittleEndian.PutUint32(nan32Buf[:], math.Float32bits(float32(math.NaN())))
	nan32, _ := DecodeValue(nan32Buf[:], TypeFloat32)
	f32, _ := EncodeValue("1.5", TypeFloat32)
	if _, ok := nan32.Compare(f32); ok {
		t.Errorf("NaN Float32 should not be comparable")
	}
	f32Spec, _ := ParseTarget("1.5", TypeFloat32)
	if f32Spec[0].Matches(nan32Buf[:]) {
		t.Errorf("NaN Float32 should not match")
	}

	var nan64Buf [8]byte
	binary.LittleEndian.PutUint64(nan64Buf[:], math.Float64bits(math.NaN()))
	nan64, _ := DecodeValue(nan64Buf[:], TypeFloat64)
	f64, _ := EncodeValue("1.5", TypeFloat64)
	if _, ok := nan64.Compare(f64); ok {
		t.Errorf("NaN Float64 should not be comparable")
	}
	f64Spec, _ := ParseTarget("1.5", TypeFloat64)
	if f64Spec[0].Matches(nan64Buf[:]) {
		t.Errorf("NaN Float64 should not match")
	}

	// Auto mode: uint16-only range (50000), uint32-only range (3000000000),
	// uint64-only range (10000000000000000000), hex (0x64), float (75.5).
	for _, tc := range []struct {
		input string
		want  ValueType
	}{
		{"50000", TypeUInt16},
		{"3000000000", TypeUInt32},
		{"10000000000000000000", TypeUInt64},
		{"0x64", TypeInt32},
		{"75.5", TypeFloat32},
	} {
		specs, err := ParseTarget(tc.input, TypeAuto)
		if err != nil {
			t.Fatalf("ParseTarget(%q, Auto): %v", tc.input, err)
		}
		found := false
		for _, sp := range specs {
			if sp.Type == tc.want {
				found = true
			}
		}
		if !found {
			t.Errorf("ParseTarget(%q, Auto) did not include %s: %+v", tc.input, tc.want, specs)
		}
	}

	// Float tolerance: "75.5" (1 decimal place -> ±0.05) should match 75.49998.
	approxSpecs, err := ParseTarget("75.5", TypeFloat32)
	if err != nil {
		t.Fatal(err)
	}
	var nearBuf [4]byte
	binary.LittleEndian.PutUint32(nearBuf[:], math.Float32bits(75.49998))
	if !approxSpecs[0].Matches(nearBuf[:]) {
		t.Errorf("expected 75.5 to match 75.49998 within tolerance")
	}

	// Regression: scientific notation 1.5e-5 must NOT get a huge 0.05 epsilon that matches zero.
	sciSpecs, err := ParseTarget("1.5e-5", TypeFloat32)
	if err != nil {
		t.Fatalf("ParseTarget 1.5e-5: %v", err)
	}
	if sciSpecs[0].MatchesZero {
		t.Errorf("1.5e-5 should NOT match zero (eps=%g)", sciSpecs[0].Epsilon)
	}
	sciZero, err := ParseTarget("0e0", TypeFloat64)
	if err != nil || !sciZero[0].MatchesZero {
		t.Fatalf("ParseTarget 0e0: specs=%+v err=%v", sciZero, err)
	}

	// Regression: high-precision decimals (>6 digits) must tighten epsilon, not jump back to 1e-4.
	hiPrec32, err := ParseTarget("75.1234567", TypeFloat32)
	if err != nil {
		t.Fatal(err)
	}
	if hiPrec32[0].Epsilon >= 1e-5 {
		t.Errorf("Float32 high-precision epsilon = %g, want < 1e-5", hiPrec32[0].Epsilon)
	}
	hiPrec64, err := ParseTarget("75.123456789", TypeFloat64)
	if err != nil {
		t.Fatal(err)
	}
	if hiPrec64[0].Epsilon >= 1e-8 {
		t.Errorf("Float64 high-precision epsilon = %g, want < 1e-8", hiPrec64[0].Epsilon)
	}

	// Regression: +0x1e must be parsed as hex integer (30), not as invalid scientific float.
	plusHex, err := ParseTarget("+0x1e", TypeAuto)
	if err != nil || len(plusHex) == 0 {
		t.Fatalf("ParseTarget(+0x1e, Auto) = (%+v, %v)", plusHex, err)
	}
	if plusHex[0].Type != TypeInt16 {
		t.Errorf("expected Int16 in +0x1e specs, got %s", plusHex[0].Type)
	}

	// Invalid scientific/float in Auto mode.
	if _, err := ParseTarget("1.2.3", TypeAuto); err == nil {
		t.Errorf("expected error for malformed float in Auto mode")
	}

	// Invalid Value / TargetSpec edge cases.
	var zeroVal Value // TypeAuto (size 0)
	if zeroVal.String() != "?" {
		t.Errorf("TypeAuto Value.String() = %q, want ?", zeroVal.String())
	}
	if zeroVal.Equal(zeroVal) {
		t.Errorf("TypeAuto Value.Equal should return false")
	}
	if _, ok := zeroVal.Compare(zeroVal); ok {
		t.Errorf("TypeAuto Value.Compare should return false")
	}
	if (TargetSpec{Type: TypeAuto}).Matches([]byte{0}) {
		t.Errorf("TypeAuto TargetSpec.Matches should return false")
	}
	if (TargetSpec{Type: TypeInt32}).Matches([]byte{1, 2}) {
		t.Errorf("short buffer TargetSpec.Matches should return false without panicking")
	}
	if _, err := EncodeValue("bad", TypeInt32); err == nil {
		t.Errorf("expected EncodeValue error for invalid Int32")
	}

	// Invalid inputs for every concrete type + TypeAuto in parseSingleTarget.
	for _, vt := range []ValueType{
		TypeAuto, TypeInt8, TypeUInt8, TypeInt16, TypeUInt16,
		TypeInt32, TypeUInt32, TypeInt64, TypeUInt64, TypeFloat32, TypeFloat64,
	} {
		if _, err := parseSingleTarget("not-valid", vt); err == nil {
			t.Errorf("expected parseSingleTarget error for %s", vt)
		}
	}

	// matchNext edge cases: missing type in spec map and unknown ScanMode.
	if matchNext(v32, v32, ModeExact, map[ValueType]TargetSpec{}) {
		t.Errorf("ModeExact with missing type should return false")
	}
	if matchNext(v32, v32, ScanMode(99), nil) {
		t.Errorf("unknown ScanMode should return false")
	}
}
