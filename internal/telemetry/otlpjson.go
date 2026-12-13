package telemetry

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/strictjson"
)

// OTLP/JSON is read in two steps: strictjson.Parse into a Value, with invalid
// ids emptied, then decodeStruct into the proto message. The decoder takes
// field names in camelCase only, integers as JSON numbers (u64 and i64 fields
// also as decimal strings), no enum names, structs also as arrays of their
// fields, and reports the first error in sorted key order.

// Messages where a missing field is an error, unless optionalInJSON allows
// it.
var jsonRequired = map[protoreflect.Name]bool{
	"AnyValue": true, "ArrayValue": true, "KeyValueList": true, "KeyValue": true, "EntityRef": true,
}

// Messages whose oneof is read from their own object keys: they read only
// from a JSON object, and their oneof is chosen by the first variant key in
// sorted order. A variant that does not decode leaves the oneof empty
// without an error.
var jsonFlattened = map[protoreflect.Name]bool{
	"AnyValue": true, "Metric": true, "NumberDataPoint": true, "Exemplar": true,
}

func decodeOTLPJSON(body []byte, message proto.Message) error {
	if countJSONElements(body) > maxOTLPElements {
		return errTooManyElements
	}
	root, err := strictjson.Parse(body)
	if err != nil {
		return err
	}
	if countJSONItems(message.ProtoReflect().Descriptor(), root) > maxOTLPItems {
		return errTooManyItems
	}
	clearInvalidIDs(&root)
	return decodeStruct(message.ProtoReflect(), root, false)
}

// countJSONElements counts the object members and array items in body, at
// most one more than maxOTLPElements, without building the tree. An empty
// array counts one item. It does not check the syntax.
func countJSONElements(body []byte) int {
	count := 0
	var inArray []bool // the open containers
	for i := 0; i < len(body) && count <= maxOTLPElements; i++ {
		switch body[i] {
		case '"':
			for i++; i < len(body) && body[i] != '"'; i++ {
				if body[i] == '\\' {
					i++
				}
			}
		case '{':
			inArray = append(inArray, false)
		case '[':
			inArray = append(inArray, true)
			count++
		case '}', ']':
			if len(inArray) > 0 {
				inArray = inArray[:len(inArray)-1]
			}
		case ':':
			count++
		case ',':
			if len(inArray) > 0 && inArray[len(inArray)-1] {
				count++
			}
		}
	}
	return count
}

// countJSONItems counts the log records and spans in value, a message md as
// an object or as an array of its fields. It reads the message fields only,
// and stops at a flattened message, which holds no items.
func countJSONItems(md protoreflect.MessageDescriptor, value strictjson.Value) int {
	if jsonFlattened[md.Name()] {
		return 0
	}
	fields := regularFields(md)
	count := 0
	visit := func(fd protoreflect.FieldDescriptor, value strictjson.Value) {
		if fd.Kind() != protoreflect.MessageKind {
			return
		}
		items := []strictjson.Value{value}
		if fd.IsList() {
			items = value.Items
		}
		if otlpItem(fd.Message()) {
			count += len(items)
			return
		}
		for _, item := range items {
			count += countJSONItems(fd.Message(), item)
		}
	}
	switch value.Kind {
	case strictjson.Object:
		for _, member := range value.Members {
			for _, fd := range fields {
				if fd.JSONName() == member.Key {
					visit(fd, member.Value)
				}
			}
		}
	case strictjson.Array:
		for i, item := range value.Items {
			if i < len(fields) {
				visit(fields[i], item)
			}
		}
	}
	return count
}

// clearInvalidIDs empties a trace or span id that is not even-length hex, as
// the OTLP specification says an invalid id means "no id".
func clearInvalidIDs(value *strictjson.Value) {
	switch value.Kind {
	case strictjson.Object:
		for i := range value.Members {
			member := &value.Members[i]
			switch member.Key {
			case "traceId", "spanId", "parentSpanId":
				if member.Value.Kind != strictjson.String || !validHexID(member.Value.Str) {
					member.Value = strictjson.Value{Kind: strictjson.String}
				}
			default:
				clearInvalidIDs(&member.Value)
			}
		}
	case strictjson.Array:
		for i := range value.Items {
			clearInvalidIDs(&value.Items[i])
		}
	}
}

func validHexID(text string) bool {
	_, err := hex.DecodeString(text)
	return err == nil
}

// regularFields are the fields of md in declaration order: all but the
// members of a real oneof, which counts as one flattened field. A message
// given as an array lists them in this order.
func regularFields(md protoreflect.MessageDescriptor) []protoreflect.FieldDescriptor {
	var out []protoreflect.FieldDescriptor
	fields := md.Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if oneof := fd.ContainingOneof(); oneof == nil || oneof.IsSynthetic() {
			out = append(out, fd)
		}
	}
	return out
}

func jsonError(format string, args ...any) error { return fmt.Errorf(format, args...) }

func invalidType(value strictjson.Value, expected string) error {
	return jsonError("invalid type: %s, expected %s", unexpected(value), expected)
}

func invalidValue(value strictjson.Value, expected string) error {
	return jsonError("invalid value: %s, expected %s", unexpected(value), expected)
}

// unexpected names the JSON value in an invalid type or value error.
func unexpected(value strictjson.Value) string {
	switch value.Kind {
	case strictjson.Null:
		return "null"
	case strictjson.Bool:
		return fmt.Sprintf("boolean `%t`", value.Bool)
	case strictjson.U64:
		return fmt.Sprintf("integer `%d`", value.U64)
	case strictjson.I64:
		return fmt.Sprintf("integer `%d`", value.I64)
	case strictjson.F64:
		return "floating point `" + platform.FormatF64(value.F64) + "`"
	case strictjson.String:
		return "string " + debugQuote(value.Str)
	case strictjson.Array:
		return "sequence"
	}
	return "map"
}

// debugQuote quotes a string. It escapes NUL, tab, CR, LF, `\`, and `"`, and
// writes any other rune that is not printable as \u{hex}.
func debugQuote(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
		switch r {
		case 0:
			out.WriteString(`\0`)
		case '\t':
			out.WriteString(`\t`)
		case '\r':
			out.WriteString(`\r`)
		case '\n':
			out.WriteString(`\n`)
		case '\\':
			out.WriteString(`\\`)
		case '"':
			out.WriteString(`\"`)
		default:
			if unicode.IsPrint(r) || r == ' ' {
				out.WriteRune(r)
			} else {
				fmt.Fprintf(&out, `\u{%x}`, r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

func structName(md protoreflect.MessageDescriptor) string { return "struct " + string(md.Name()) }

// decodeStruct fills m from value. content is true below a flattened field,
// where a too-long array gets a different error text.
func decodeStruct(m protoreflect.Message, value strictjson.Value, content bool) error {
	md := m.Descriptor()
	switch {
	case value.Kind == strictjson.Object:
		return decodeObject(m, value.Members, content)
	case value.Kind == strictjson.Array && !jsonFlattened[md.Name()]:
		return decodeSeq(m, value.Items, content)
	}
	return invalidType(value, structName(md))
}

func decodeObject(m protoreflect.Message, members []strictjson.Member, content bool) error {
	md := m.Descriptor()
	if md.Name() == "AnyValue" {
		return decodeAnyValue(m, members)
	}
	fields := regularFields(md)
	byName := make(map[string]protoreflect.FieldDescriptor, len(fields))
	for _, fd := range fields {
		byName[fd.JSONName()] = fd
	}
	seen := map[protoreflect.FieldDescriptor]bool{}
	var rest []strictjson.Member
	for _, member := range members {
		fd, ok := byName[member.Key]
		if !ok {
			rest = append(rest, member)
			continue
		}
		seen[fd] = true
		if err := decodeField(m, fd, member.Value, content); err != nil {
			return err
		}
	}
	if jsonFlattened[md.Name()] {
		decodeFlattenedOneof(m, rest)
	}
	if jsonRequired[md.Name()] {
		for _, fd := range fields {
			if !seen[fd] && !optionalInJSON(fd) {
				return jsonError("missing field `%s`", fd.JSONName())
			}
		}
	}
	return nil
}

// optionalInJSON is a field that may be missing in a jsonRequired message:
// a singular message field, an explicitly optional field, or key_strindex.
func optionalInJSON(fd protoreflect.FieldDescriptor) bool {
	return (fd.Message() != nil && !fd.IsList()) || fd.HasOptionalKeyword() || fd.Name() == "key_strindex"
}

func decodeSeq(m protoreflect.Message, items []strictjson.Value, content bool) error {
	md := m.Descriptor()
	fields := regularFields(md)
	for i, fd := range fields {
		if i >= len(items) {
			if jsonRequired[md.Name()] && fd.Name() != "key_strindex" {
				plural := "s"
				if len(fields) == 1 {
					plural = ""
				}
				return jsonError("invalid length %d, expected %s with %d element%s", i, structName(md), len(fields), plural)
			}
			continue
		}
		if err := decodeField(m, fd, items[i], content); err != nil {
			return err
		}
	}
	if len(items) > len(fields) {
		if content {
			plural := "s"
			if len(fields) == 1 {
				plural = ""
			}
			return jsonError("invalid length %d, expected %d element%s in sequence", len(items), len(fields), plural)
		}
		return jsonError("invalid length %d, expected fewer elements in array", len(items))
	}
	return nil
}

// decodeFlattenedOneof sets the oneof of a Metric, NumberDataPoint, or
// Exemplar from the first key that names a variant. A variant that does not
// decode leaves the oneof empty.
func decodeFlattenedOneof(m protoreflect.Message, rest []strictjson.Member) {
	oneofs := m.Descriptor().Oneofs()
	for i := 0; i < oneofs.Len(); i++ {
		oneof := oneofs.Get(i)
		if oneof.IsSynthetic() {
			continue
		}
		for _, member := range rest {
			fd := oneof.Fields().ByJSONName(member.Key)
			if fd == nil {
				continue
			}
			if value, err := decodeSingle(m, fd, member.Value, true); err == nil {
				m.Set(fd, value)
			}
			break
		}
	}
}

func decodeField(m protoreflect.Message, fd protoreflect.FieldDescriptor, value strictjson.Value, content bool) error {
	if fd.IsList() {
		expected := "a sequence"
		if fd.Kind() == protoreflect.Fixed64Kind || fd.Kind() == protoreflect.Uint64Kind {
			expected = "a sequence of u64 integers or strings containing u64 integers"
		}
		if value.Kind != strictjson.Array {
			return invalidType(value, expected)
		}
		list := m.Mutable(fd).List()
		for _, item := range value.Items {
			element, err := decodeSingle(m, fd, item, content)
			if err != nil {
				return err
			}
			list.Append(element)
		}
		return nil
	}
	if value.Kind == strictjson.Null && optionalInJSON(fd) && fd.Name() != "key_strindex" {
		return nil
	}
	element, err := decodeSingle(m, fd, value, content)
	if err != nil {
		return err
	}
	m.Set(fd, element)
	return nil
}

// decodeSingle reads one value of fd, an element when fd is a list.
func decodeSingle(m protoreflect.Message, fd protoreflect.FieldDescriptor, value strictjson.Value, content bool) (protoreflect.Value, error) {
	switch fd.Kind() {
	case protoreflect.MessageKind:
		var sub protoreflect.Value
		if fd.IsList() {
			sub = m.Mutable(fd).List().NewElement()
		} else {
			sub = m.NewField(fd)
		}
		return sub, decodeStruct(sub.Message(), value, content)
	case protoreflect.Int32Kind, protoreflect.Sint32Kind:
		n, err := jsonI32(value)
		return protoreflect.ValueOfInt32(n), err
	case protoreflect.EnumKind:
		n, err := jsonI32(value)
		return protoreflect.ValueOfEnum(protoreflect.EnumNumber(n)), err
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		n, err := jsonU32(value)
		return protoreflect.ValueOfUint32(n), err
	case protoreflect.BoolKind:
		if value.Kind != strictjson.Bool {
			return protoreflect.Value{}, invalidType(value, "a boolean")
		}
		return protoreflect.ValueOfBool(value.Bool), nil
	case protoreflect.StringKind:
		if value.Kind != strictjson.String {
			return protoreflect.Value{}, invalidType(value, "a string")
		}
		return protoreflect.ValueOfString(value.Str), nil
	case protoreflect.DoubleKind:
		if fd.ContainingMessage().Name() == "ValueAtQuantile" {
			f, err := jsonF64Special(value)
			return protoreflect.ValueOfFloat64(f), err
		}
		f, err := jsonF64(value)
		return protoreflect.ValueOfFloat64(f), err
	case protoreflect.Fixed64Kind, protoreflect.Uint64Kind:
		n, err := jsonU64OrString(value)
		return protoreflect.ValueOfUint64(n), err
	case protoreflect.Sfixed64Kind:
		n, err := jsonI64OrString(value)
		return protoreflect.ValueOfInt64(n), err
	case protoreflect.BytesKind:
		if value.Kind != strictjson.String {
			return protoreflect.Value{}, invalidType(value, "a string representing hex-encoded bytes")
		}
		id, err := decodeHexID(value.Str)
		return protoreflect.ValueOfBytes(id), err
	}
	panic("telemetry: no JSON rule for " + string(fd.FullName()))
}

func jsonI32(value strictjson.Value) (int32, error) {
	switch value.Kind {
	case strictjson.U64:
		if value.U64 <= math.MaxInt32 {
			return int32(value.U64), nil
		}
		return 0, invalidValue(value, "i32")
	case strictjson.I64:
		if value.I64 >= math.MinInt32 {
			return int32(value.I64), nil
		}
		return 0, invalidValue(value, "i32")
	}
	return 0, invalidType(value, "i32")
}

func jsonU32(value strictjson.Value) (uint32, error) {
	switch value.Kind {
	case strictjson.U64:
		if value.U64 <= math.MaxUint32 {
			return uint32(value.U64), nil
		}
		return 0, invalidValue(value, "u32")
	case strictjson.I64:
		return 0, invalidValue(value, "u32")
	}
	return 0, invalidType(value, "u32")
}

func jsonF64(value strictjson.Value) (float64, error) {
	switch value.Kind {
	case strictjson.U64:
		return float64(value.U64), nil
	case strictjson.I64:
		return float64(value.I64), nil
	case strictjson.F64:
		return value.F64, nil
	}
	return 0, invalidType(value, "f64")
}

// jsonF64Special reads a number, or a string with a number, "NaN", "Infinity" or "-Infinity".
func jsonF64Special(value strictjson.Value) (float64, error) {
	if value.Kind != strictjson.String {
		if value.Kind == strictjson.U64 || value.Kind == strictjson.I64 || value.Kind == strictjson.F64 {
			return jsonF64(value)
		}
		return 0, invalidType(value, "a float or a string representing NaN, Infinity, or -Infinity")
	}
	switch value.Str {
	case "NaN":
		return math.NaN(), nil
	case "Infinity":
		return math.Inf(1), nil
	case "-Infinity":
		return math.Inf(-1), nil
	}
	if f, ok := parseFloatText(value.Str); ok {
		return f, nil
	}
	return 0, jsonError("invalid string for f64: expected a number, NaN, Infinity, or -Infinity but got '%s'", value.Str)
}

// parseFloatText reads an optional sign, then inf, infinity or nan in any
// case, or digits with an optional fraction and exponent, at least one digit
// before the exponent. A number out of range is not an error.
func parseFloatText(text string) (float64, bool) {
	body := text
	if body != "" && (body[0] == '+' || body[0] == '-') {
		body = body[1:]
	}
	switch strings.ToLower(body) {
	case "inf", "infinity", "nan":
		f, err := strconv.ParseFloat(text, 64)
		return f, err == nil
	}
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(body), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	if !allDigits(whole) || !allDigits(fraction) || whole+fraction == "" {
		return 0, false
	}
	if hasExponent {
		if exponent != "" && (exponent[0] == '+' || exponent[0] == '-') {
			exponent = exponent[1:]
		}
		if exponent == "" || !allDigits(exponent) {
			return 0, false
		}
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return f, true
}

func allDigits(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

func jsonU64OrString(value strictjson.Value) (uint64, error) {
	switch value.Kind {
	case strictjson.U64:
		return value.U64, nil
	case strictjson.I64:
		return 0, jsonError("i64 value %d is out of range for u64", value.I64)
	case strictjson.String:
		n, err := parseIntText(value.Str, false)
		return uint64(n), err
	}
	return 0, invalidType(value, "a u64 integer or a string containing a u64 integer")
}

func jsonI64OrString(value strictjson.Value) (int64, error) {
	switch value.Kind {
	case strictjson.I64:
		return value.I64, nil
	case strictjson.U64:
		if value.U64 > math.MaxInt64 {
			return 0, jsonError("u64 value %d is out of range for i64", value.U64)
		}
		return int64(value.U64), nil
	case strictjson.String:
		n, err := parseIntText(value.Str, true)
		return int64(n), err
	}
	return 0, invalidType(value, "an i64 integer or a string containing an i64 integer")
}

// parseIntText reads a decimal u64, or an i64 when signed, with an optional
// sign. Its errors say why the text is no integer. The result is the bits of
// the value.
func parseIntText(text string, signed bool) (uint64, error) {
	invalid := errors.New("invalid digit found in string")
	if text == "" {
		return 0, errors.New("cannot parse integer from empty string")
	}
	if (text[0] == '+' || text[0] == '-') && len(text) == 1 {
		return 0, invalid
	}
	negative := false
	digits := text
	switch {
	case text[0] == '+':
		digits = text[1:]
	case text[0] == '-' && signed:
		negative, digits = true, text[1:]
	}
	limit := uint64(math.MaxUint64)
	if signed {
		limit = math.MaxInt64
		if negative {
			limit = 1 << 63
		}
	}
	var result uint64
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if c < '0' || c > '9' {
			return 0, invalid
		}
		hi, lo := bits.Mul64(result, 10)
		sum, carry := bits.Add64(lo, uint64(c-'0'), 0)
		if hi != 0 || carry != 0 || sum > limit {
			if negative {
				return 0, errors.New("number too small to fit in target type")
			}
			return 0, errors.New("number too large to fit in target type")
		}
		result = sum
	}
	if negative {
		return -result, nil
	}
	return result, nil
}

// decodeHexID reads ids given as struct arrays, with an optional 0x prefix;
// ids in objects were checked by clearInvalidIDs.
func decodeHexID(text string) ([]byte, error) {
	text = strings.TrimPrefix(text, "0x")
	if len(text)%2 != 0 {
		return nil, errors.New("odd number of digits")
	}
	out, err := hex.DecodeString(text)
	if err != nil {
		var invalid hex.InvalidByteError
		if errors.As(err, &invalid) {
			index := strings.IndexByte(text, byte(invalid))
			return nil, fmt.Errorf("invalid character %s at position %d", debugQuoteRune(rune(invalid)), index)
		}
		return nil, err
	}
	return out, nil
}

func debugQuoteRune(r rune) string {
	quoted := debugQuote(string(r))
	return "'" + strings.ReplaceAll(quoted[1:len(quoted)-1], `\"`, `"`) + "'"
}

// decodeAnyValue reads the keys in sorted order: a null
// skipped, unknown keys ignored, and the last variant wins.
func decodeAnyValue(m protoreflect.Message, members []strictjson.Member) error {
	fields := m.Descriptor().Fields()
	var chosen protoreflect.FieldDescriptor
	var chosenValue protoreflect.Value
	for _, member := range members {
		value := member.Value
		var fd protoreflect.FieldDescriptor
		var out protoreflect.Value
		switch member.Key {
		case "stringValue", "boolValue", "doubleValue", "arrayValue", "kvlistValue":
			if value.Kind == strictjson.Null {
				continue
			}
			fd = fields.ByJSONName(member.Key)
			var err error
			if out, err = decodeSingle(m, fd, value, true); err != nil {
				return err
			}
		case "intValue":
			if value.Kind == strictjson.Null {
				continue
			}
			fd = fields.ByJSONName(member.Key)
			n, err := stringOrInt(value)
			if err != nil {
				return err
			}
			out = protoreflect.ValueOfInt64(n)
		case "bytesValue":
			if value.Kind == strictjson.Null {
				continue
			}
			if value.Kind != strictjson.String {
				return invalidType(value, "a string")
			}
			decoded, err := decodeBase64Standard(value.Str)
			if err != nil {
				return err
			}
			fd, out = fields.ByJSONName(member.Key), protoreflect.ValueOfBytes(decoded)
		default:
			continue
		}
		chosen, chosenValue = fd, out
	}
	if chosen != nil {
		m.Set(chosen, chosenValue)
	}
	return nil
}

// stringOrInt reads an i64 number, or a string parsed as i64.
func stringOrInt(value strictjson.Value) (int64, error) {
	switch {
	case value.Kind == strictjson.I64:
		return value.I64, nil
	case value.Kind == strictjson.U64 && value.U64 <= math.MaxInt64:
		return int64(value.U64), nil
	case value.Kind == strictjson.String:
		n, err := parseIntText(value.Str, true)
		return int64(n), err
	}
	return 0, errors.New("data did not match any variant of untagged enum StringOrInt")
}

const base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

var base64Table = func() [256]byte {
	var table [256]byte
	for i := range table {
		table[i] = 0xFF
	}
	for i := 0; i < len(base64Alphabet); i++ {
		table[base64Alphabet[i]] = byte(i)
	}
	return table
}()

// decodeBase64Standard decodes standard base64: padding required, no trailing
// bits, and fixed error texts.
func decodeBase64Standard(text string) ([]byte, error) {
	input := []byte(text)
	invalidByte := func(index int, b byte) error {
		return fmt.Errorf("Invalid symbol %d, offset %d.", b, index)
	}
	rem := len(input) % 4
	if rem == 1 {
		last := input[len(input)-1]
		if last != '=' && base64Table[last] == 0xFF {
			return nil, invalidByte(len(input)-1, last)
		}
	}
	quads := len(input) - rem
	if rem == 0 {
		quads = max(0, quads-4)
	}
	out := make([]byte, 0, len(input)/4*3+3)
	for start := 0; start < quads; start += 4 {
		var n uint32
		for i := 0; i < 4; i++ {
			b := input[start+i]
			if base64Table[b] == 0xFF {
				return nil, invalidByte(start+i, b)
			}
			n = n<<6 | uint32(base64Table[b])
		}
		out = append(out, byte(n>>16), byte(n>>8), byte(n))
	}
	var morsels [4]byte
	count, padding, firstPadding := 0, 0, 0
	var last byte
	for i, b := range input[quads:] {
		if b == '=' {
			if i < 2 {
				return nil, invalidByte(quads+i, b)
			}
			if padding == 0 {
				firstPadding = i
			}
			padding++
			continue
		}
		if padding > 0 {
			return nil, invalidByte(quads+firstPadding, '=')
		}
		last = b
		if base64Table[b] == 0xFF {
			return nil, invalidByte(quads+i, b)
		}
		morsels[count] = base64Table[b]
		count++
	}
	if len(input) > 0 && count < 2 {
		return nil, fmt.Errorf("Invalid input length: %d", quads+count)
	}
	if (padding+count)%4 != 0 {
		return nil, errors.New("Invalid padding")
	}
	n := uint32(morsels[0])<<26 | uint32(morsels[1])<<20 | uint32(morsels[2])<<14 | uint32(morsels[3])<<8
	bytesOut := count * 6 / 8
	if mask := ^uint32(0) >> (bytesOut * 8); n&mask != 0 {
		return nil, fmt.Errorf("Invalid last symbol %d, offset %d.", last, quads+count-1)
	}
	for i := 0; i < bytesOut; i++ {
		out = append(out, byte(n>>24))
		n <<= 8
	}
	return out, nil
}
