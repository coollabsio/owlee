package telemetry

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// prostCheck walks an OTLP protobuf body as prost 0.14 decodes it and returns
// the error prost returns: a known field with another wire type, a string
// that is not UTF-8, nesting past prost's recursion limit, or broken framing.
// A body it accepts unmarshals in Go to the same message.
func prostCheck(body []byte, md protoreflect.MessageDescriptor) error {
	w := &prostWalker{data: body}
	for w.pos < len(w.data) {
		tag, wireType, err := w.key()
		if err != nil {
			return err
		}
		if err := w.field(md, tag, wireType, prostRecursionLimit); err != nil {
			return err
		}
	}
	return nil
}

const prostRecursionLimit = 100

type prostError struct {
	stack       []string
	description string
}

func (e *prostError) Error() string {
	var out strings.Builder
	out.WriteString("failed to decode Protobuf message: ")
	for _, frame := range e.stack {
		out.WriteString(frame + ": ")
	}
	out.WriteString(e.description)
	return out.String()
}

func prostFail(format string, args ...any) error {
	return &prostError{description: fmt.Sprintf(format, args...)}
}

// prostWireTypes are the names of prost's WireType variants.
var prostWireTypes = [...]string{"Varint", "SixtyFourBit", "LengthDelimited", "StartGroup", "EndGroup", "ThirtyTwoBit"}

// prostWalker reads the whole body as prost's Buf does, so a field that runs
// past the end of its message is read and then refused by the length check.
type prostWalker struct {
	data []byte
	pos  int
}

func (w *prostWalker) remaining() int { return len(w.data) - w.pos }

func (w *prostWalker) varint() (uint64, error) {
	value, n := protowire.ConsumeVarint(w.data[w.pos:])
	if n < 0 {
		return 0, prostFail("invalid varint")
	}
	w.pos += n
	return value, nil
}

func (w *prostWalker) key() (uint32, protowire.Type, error) {
	key, err := w.varint()
	if err != nil {
		return 0, 0, err
	}
	if key > 0xFFFFFFFF {
		return 0, 0, prostFail("invalid key value: %d", key)
	}
	if key&7 > 5 {
		return 0, 0, prostFail("invalid wire type value: %d", key&7)
	}
	tag := uint32(key) >> 3
	if tag < 1 {
		return 0, 0, prostFail("invalid tag value: 0")
	}
	return tag, protowire.Type(key & 7), nil
}

func (w *prostWalker) advance(n uint64) error {
	if n > uint64(w.remaining()) {
		return prostFail("buffer underflow")
	}
	w.pos += int(n)
	return nil
}

// field is the merge_field of the prost derive, with ctx the recursion budget
// left.
func (w *prostWalker) field(md protoreflect.MessageDescriptor, tag uint32, wireType protowire.Type, ctx int) error {
	fd := md.Fields().ByNumber(protowire.Number(tag))
	if fd == nil {
		return w.skip(wireType, tag, ctx)
	}
	err := w.known(fd, wireType, ctx)
	if perr, ok := err.(*prostError); ok {
		perr.stack = append(perr.stack, string(md.Name())+"."+prostFieldName(fd))
	}
	return err
}

func prostFieldName(fd protoreflect.FieldDescriptor) string {
	if oneof := fd.ContainingOneof(); oneof != nil && !oneof.IsSynthetic() {
		return string(oneof.Name())
	}
	if fd.Name() == "type" {
		return "r#type"
	}
	return string(fd.Name())
}

func expectWireType(expected, actual protowire.Type) error {
	if expected != actual {
		return prostFail("invalid wire type: %s (expected %s)", prostWireTypes[actual], prostWireTypes[expected])
	}
	return nil
}

func wireTypeOf(kind protoreflect.Kind) protowire.Type {
	switch kind {
	case protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind, protoreflect.DoubleKind:
		return protowire.Fixed64Type
	case protoreflect.Fixed32Kind, protoreflect.Sfixed32Kind, protoreflect.FloatKind:
		return protowire.Fixed32Type
	case protoreflect.StringKind, protoreflect.BytesKind, protoreflect.MessageKind:
		return protowire.BytesType
	}
	return protowire.VarintType
}

func (w *prostWalker) known(fd protoreflect.FieldDescriptor, wireType protowire.Type, ctx int) error {
	expected := wireTypeOf(fd.Kind())
	if fd.Kind() == protoreflect.MessageKind {
		if err := expectWireType(expected, wireType); err != nil {
			return err
		}
		if ctx == 0 {
			return prostFail("recursion limit reached")
		}
		return w.delimited(func() error {
			tag, wireType, err := w.key()
			if err != nil {
				return err
			}
			return w.field(fd.Message(), tag, wireType, ctx-1)
		})
	}
	if fd.IsList() && expected != protowire.BytesType && wireType == protowire.BytesType {
		// Packed.
		return w.delimited(func() error { return w.scalar(fd.Kind(), expected) })
	}
	if err := expectWireType(expected, wireType); err != nil {
		return err
	}
	return w.scalar(fd.Kind(), expected)
}

// delimited is prost's merge_loop: a length, then items until the end.
func (w *prostWalker) delimited(item func() error) error {
	length, err := w.varint()
	if err != nil {
		return err
	}
	if length > uint64(w.remaining()) {
		return prostFail("buffer underflow")
	}
	end := w.pos + int(length)
	for w.pos < end {
		if err := item(); err != nil {
			return err
		}
	}
	if w.pos != end {
		return prostFail("delimited length exceeded")
	}
	return nil
}

func (w *prostWalker) scalar(kind protoreflect.Kind, wireType protowire.Type) error {
	switch wireType {
	case protowire.Fixed64Type:
		return w.advance(8)
	case protowire.Fixed32Type:
		return w.advance(4)
	case protowire.BytesType:
		length, err := w.varint()
		if err != nil {
			return err
		}
		start := w.pos
		if err := w.advance(length); err != nil {
			return err
		}
		if kind == protoreflect.StringKind && !utf8.Valid(w.data[start:w.pos]) {
			return prostFail("invalid string value: data is not UTF-8 encoded")
		}
		return nil
	}
	_, err := w.varint()
	return err
}

// skip is prost's skip_field for a field the message does not know.
func (w *prostWalker) skip(wireType protowire.Type, tag uint32, ctx int) error {
	if ctx == 0 {
		return prostFail("recursion limit reached")
	}
	var length uint64
	switch wireType {
	case protowire.VarintType:
		if _, err := w.varint(); err != nil {
			return err
		}
	case protowire.Fixed32Type:
		length = 4
	case protowire.Fixed64Type:
		length = 8
	case protowire.BytesType:
		var err error
		if length, err = w.varint(); err != nil {
			return err
		}
	case protowire.StartGroupType:
		for {
			innerTag, innerType, err := w.key()
			if err != nil {
				return err
			}
			if innerType == protowire.EndGroupType {
				if innerTag != tag {
					return prostFail("unexpected end group tag")
				}
				break
			}
			if err := w.skip(innerType, innerTag, ctx-1); err != nil {
				return err
			}
		}
	case protowire.EndGroupType:
		return prostFail("unexpected end group tag")
	}
	return w.advance(length)
}
