package telemetry

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// protoCheck walks an OTLP protobuf body and returns the error the API answers
// with: a known field with another wire type, a string that is not UTF-8,
// nesting past protoRecursionLimit, or broken framing. It returns
// errTooManyItems when the body holds more than maxOTLPItems log records or
// spans, and errTooManyElements when it holds more than maxOTLPElements
// messages.
// A body it accepts unmarshals in Go to the same message.
func protoCheck(body []byte, md protoreflect.MessageDescriptor) error {
	w := &protoWalker{data: body}
	for w.pos < len(w.data) {
		tag, wireType, err := w.key()
		if err != nil {
			return err
		}
		if err := w.field(md, tag, wireType, protoRecursionLimit); err != nil {
			return err
		}
	}
	return nil
}

const protoRecursionLimit = 100

type protoError struct {
	stack       []string
	description string
}

func (e *protoError) Error() string {
	var out strings.Builder
	out.WriteString("failed to decode Protobuf message: ")
	for _, frame := range e.stack {
		out.WriteString(frame + ": ")
	}
	out.WriteString(e.description)
	return out.String()
}

func protoFail(format string, args ...any) error {
	return &protoError{description: fmt.Sprintf(format, args...)}
}

// protoWireTypes are the wire type names that the errors use.
var protoWireTypes = [...]string{"Varint", "SixtyFourBit", "LengthDelimited", "StartGroup", "EndGroup", "ThirtyTwoBit"}

// protoWalker reads the whole body as one buffer, so a field that runs
// past the end of its message is read and then refused by the length check.
type protoWalker struct {
	data     []byte
	pos      int
	items    int // log records and spans read so far
	elements int // messages read so far
}

func (w *protoWalker) remaining() int { return len(w.data) - w.pos }

func (w *protoWalker) varint() (uint64, error) {
	value, n := protowire.ConsumeVarint(w.data[w.pos:])
	if n < 0 {
		return 0, protoFail("invalid varint")
	}
	w.pos += n
	return value, nil
}

func (w *protoWalker) key() (uint32, protowire.Type, error) {
	key, err := w.varint()
	if err != nil {
		return 0, 0, err
	}
	if key > 0xFFFFFFFF {
		return 0, 0, protoFail("invalid key value: %d", key)
	}
	if key&7 > 5 {
		return 0, 0, protoFail("invalid wire type value: %d", key&7)
	}
	tag := uint32(key) >> 3
	if tag < 1 {
		return 0, 0, protoFail("invalid tag value: 0")
	}
	return tag, protowire.Type(key & 7), nil
}

func (w *protoWalker) advance(n uint64) error {
	if n > uint64(w.remaining()) {
		return protoFail("buffer underflow")
	}
	w.pos += int(n)
	return nil
}

// field reads one field of md, with ctx the recursion budget left.
func (w *protoWalker) field(md protoreflect.MessageDescriptor, tag uint32, wireType protowire.Type, ctx int) error {
	fd := md.Fields().ByNumber(protowire.Number(tag))
	if fd == nil {
		return w.skip(wireType, tag, ctx)
	}
	err := w.known(fd, wireType, ctx)
	if perr, ok := err.(*protoError); ok {
		perr.stack = append(perr.stack, string(md.Name())+"."+protoFieldName(fd))
	}
	return err
}

func protoFieldName(fd protoreflect.FieldDescriptor) string {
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
		return protoFail("invalid wire type: %s (expected %s)", protoWireTypes[actual], protoWireTypes[expected])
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

func (w *protoWalker) known(fd protoreflect.FieldDescriptor, wireType protowire.Type, ctx int) error {
	expected := wireTypeOf(fd.Kind())
	if fd.Kind() == protoreflect.MessageKind {
		if err := expectWireType(expected, wireType); err != nil {
			return err
		}
		if ctx == 0 {
			return protoFail("recursion limit reached")
		}
		if w.elements++; w.elements > maxOTLPElements {
			return errTooManyElements
		}
		if otlpItem(fd.Message()) {
			if w.items++; w.items > maxOTLPItems {
				return errTooManyItems
			}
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

// delimited reads a length, then items until the end.
func (w *protoWalker) delimited(item func() error) error {
	length, err := w.varint()
	if err != nil {
		return err
	}
	if length > uint64(w.remaining()) {
		return protoFail("buffer underflow")
	}
	end := w.pos + int(length)
	for w.pos < end {
		if err := item(); err != nil {
			return err
		}
	}
	if w.pos != end {
		return protoFail("delimited length exceeded")
	}
	return nil
}

func (w *protoWalker) scalar(kind protoreflect.Kind, wireType protowire.Type) error {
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
			return protoFail("invalid string value: data is not UTF-8 encoded")
		}
		return nil
	}
	_, err := w.varint()
	return err
}

// skip passes over a field the message does not know.
func (w *protoWalker) skip(wireType protowire.Type, tag uint32, ctx int) error {
	if ctx == 0 {
		return protoFail("recursion limit reached")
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
					return protoFail("unexpected end group tag")
				}
				break
			}
			if err := w.skip(innerType, innerTag, ctx-1); err != nil {
				return err
			}
		}
	case protowire.EndGroupType:
		return protoFail("unexpected end group tag")
	}
	return w.advance(length)
}
