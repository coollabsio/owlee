package sourcemap

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// This file ports extract_scope_names of js-source-scopes 0.7.3 (lib.rs and
// swc.rs): it parses the source with the port of swc_ecma_parser in
// scopes_parse_parser.go and walks the tree as ScopeCollector does.

var errScopeParse = errors.New("javascript syntax error")

// extractScopeNames is js_source_scopes::extract_scope_names.
func extractScopeNames(src string) (scopes []scope, err error) {
	if uint64(len(src)) > math.MaxUint32 {
		return nil, errScopeParse
	}
	var module *node
	func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(parseFail); !ok {
					panic(r)
				}
				err = errScopeParse
			}
		}()
		module = newParser(src).parseModule()
	}()
	if err != nil {
		return nil, err
	}
	c := &scopeCollector{}
	c.visit(module)
	// lib.rs: an empty name is no name.
	for i := range c.scopes {
		if c.scopes[i].name != nil && len(c.scopes[i].name.components) == 0 {
			c.scopes[i].name = nil
		}
	}
	return c.scopes, nil
}

// nodeKind is the type of a node of swc's AST, for the types the walk tells
// apart. nGeneric stands for any other type.
type nodeKind uint8

const (
	nGeneric nodeKind = iota
	nIdent
	nThis
	nLit
	nMember
	nSuperProp
	nCall
	nNew
	nParen
	nSeq
	nAssign
	nArrow
	nFnExpr
	nClassExpr
	nObject
	nArray
	nSpread
	nTpl
	nTaggedTpl
	nUnary
	nUpdate
	nBin
	nCond
	nYield
	nAwait
	nMetaProp
	nOptChain
	nPrivateName
	nInvalid
	nFunction
	nFnDecl
	nClassDecl
	nClass
	nConstructor
	nClassMethod
	nPrivateMethod
	nKeyValueProp
	nMethodProp
	nGetterProp
	nSetterProp
	nAssignProp
	nShorthandProp
	nObjectPat
	nArrayPat
	nAssignPat
	nKeyValuePatProp
	nAssignPatProp
	nRestPat
	nVarDeclarator
)

// node is a node of the tree. kids are the child nodes in the order the
// visitor of swc_ecma_visit walks them; nil entries are absent children.
type node struct {
	kind       nodeKind
	start, end int
	kids       []*node
	// sym is the name of an Ident or PrivateName.
	sym string
	// name is the identifier of a FnDecl, FnExpr, ClassDecl, or ClassExpr,
	// and the binding of a VarDeclarator.
	name *node
	// key is the key of a property or class member.
	key        *propKey
	methodKind methodKind
	// op and left are the operator and target of an AssignExpr.
	op   tokKind
	left *node
	// prop is the property of a MemberExpr, an expression when computed.
	prop     *node
	computed bool
	// paren marks a ParenExpr, block an arrow body that is a block,
	// optional an OptChainExpr with `?.`, and hasArgs a NewExpr with
	// arguments.
	paren, block, optional, hasArgs bool
	lit                             *litValue
}

// parenthesize is ParenExpr.
func parenthesize(e *node, start, end int) *node {
	return &node{kind: nParen, start: start, end: end, paren: true, kids: []*node{e}}
}

// propKind is the variant of PropName, plus Key::Private of class members.
type propKind uint8

const (
	pkIdent propKind = iota
	pkStr
	pkNum
	pkBigInt
	pkComputed
	pkPrivate
)

// propKey is PropName (or a PrivateName for pkPrivate). sym is the name, the
// WTF-8 value of a string, or the decimal value of a BigInt; expr is the
// expression of a computed key.
type propKey struct {
	kind       propKind
	start, end int
	sym        string
	num        float64
	expr       *node
}

// methodKind is MethodKind.
type methodKind uint8

const (
	methodKindMethod methodKind = iota
	methodKindGetter
	methodKindSetter
)

type litKind uint8

const (
	litStr litKind = iota
	litNum
	litBigInt
	litBool
	litRegex
	litNull
)

// litValue is Lit: str is the WTF-8 value of a string, the decimal value of a
// BigInt, "true" or "false", or the pattern of a regex.
type litValue struct {
	kind  litKind
	str   string
	num   float64
	flags string
}

// scopeCollector is ScopeCollector.
type scopeCollector struct {
	scopes []scope
	// path is AstNodePath: the ancestors of the node being visited.
	path []*node
}

func (c *scopeCollector) visit(n *node) {
	if n == nil {
		return
	}
	switch n.kind {
	case nArrow:
		// visit_arrow_expr
		c.push(n, c.inferNameFromCtx())
	case nFunction:
		// visit_function
		c.push(n, c.nameFromIdentOrCtx(c.parentIdent()))
	case nClass:
		// visit_class
		name := c.nameFromIdentOrCtx(c.parentIdent())
		if len(name.components) > 0 {
			name.pushFront(interp("new "))
		}
		c.push(n, name)
	case nGetterProp, nSetterProp:
		// visit_getter_prop and visit_setter_prop
		name := c.inferNameFromCtx()
		if len(name.components) > 0 {
			name.pushBack(interp("."))
		}
		name.pushBack(propNameToComponent(n.key))
		if n.kind == nGetterProp {
			name.pushFront(interp("get "))
		} else {
			name.pushFront(interp("set "))
		}
		c.push(n, name)
	}
	c.path = append(c.path, n)
	for _, k := range n.kids {
		c.visit(k)
	}
	c.path = c.path[:len(c.path)-1]
}

func (c *scopeCollector) push(n *node, name *scopeName) {
	c.scopes = append(c.scopes, scope{start: uint32(n.start), end: uint32(n.end), name: name})
}

// parentIdent is the identifier of a FnDecl, FnExpr, ClassDecl, or ClassExpr
// parent, as visit_function and visit_class read it from path.last().
func (c *scopeCollector) parentIdent() *node {
	if len(c.path) == 0 {
		return nil
	}
	switch p := c.path[len(c.path)-1]; p.kind {
	case nFnDecl, nFnExpr, nClassDecl, nClassExpr:
		return p.name
	}
	return nil
}

func identComponent(id *node) nameComponent {
	return nameComponent{text: id.sym, start: uint32(id.start), end: uint32(id.end), hasRange: true}
}

// nameFromIdentOrCtx is name_from_ident_or_ctx.
func (c *scopeCollector) nameFromIdentOrCtx(ident *node) *scopeName {
	name := c.inferNameFromCtx()
	if ident != nil {
		if len(name.components) > 0 {
			name.components = name.components[:len(name.components)-1]
		}
		name.pushBack(identComponent(ident))
	}
	return name
}

// inferNameFromCtx is infer_name_from_ctx.
func (c *scopeCollector) inferNameFromCtx() *scopeName {
	name := &scopeName{}
	kind := methodKindMethod
	inObjectLit := false
	pushSep := func() {
		if len(name.components) > 0 {
			name.pushFront(interp("."))
		}
	}
	finish := func() *scopeName {
		if inObjectLit && len(name.components) > 0 {
			name.pushFront(interp("<object>."))
		}
		return prefixGettersSetters(kind, name)
	}
	for i := len(c.path) - 1; i >= 0; i-- {
		p := c.path[i]
		switch p.kind {
		case nFunction, nArrow, nConstructor:
			return finish()
		case nClassExpr:
			if p.name != nil {
				pushSep()
				name.pushFront(identComponent(p.name))
			}
		case nClassDecl:
			pushSep()
			name.pushFront(identComponent(p.name))
			return prefixGettersSetters(kind, name)
		case nMethodProp:
			pushSep()
			name.pushFront(propNameToComponent(p.key))
		case nKeyValueProp:
			if p.key.kind == pkIdent {
				pushSep()
				name.pushFront(keyComponent(p.key))
			}
		case nClassMethod:
			name.pushFront(propNameToComponent(p.key))
			kind = p.methodKind
		case nPrivateMethod:
			name.pushFront(keyComponent(p.key))
			name.pushFront(interp("#"))
		case nVarDeclarator:
			if p.name.kind == nIdent {
				pushSep()
				name.pushFront(identComponent(p.name))
				return prefixGettersSetters(kind, name)
			}
		case nAssign:
			left := p.left
			switch left.kind {
			case nIdent:
				pushSep()
				name.pushFront(identComponent(left))
				return prefixGettersSetters(kind, name)
			case nMember:
				exprName := inferNameFromExpr(left.left)
				if exprName == nil {
					break
				}
				if !left.computed && left.prop.kind == nIdent {
					name.pushFront(identComponent(left.prop))
					pushSep()
				}
				if left.computed {
					pushComputedPropName(left.prop, name)
				}
				exprName.components = append(exprName.components, name.components...)
				return prefixGettersSetters(kind, exprName)
			}
		case nObject:
			inObjectLit = true
		}
	}
	return finish()
}

// prefixGettersSetters is prefix_getters_setters.
func prefixGettersSetters(kind methodKind, name *scopeName) *scopeName {
	switch kind {
	case methodKindGetter:
		name.pushFront(interp("get "))
	case methodKindSetter:
		name.pushFront(interp("set "))
	}
	return name
}

// inferNameFromExpr is infer_name_from_expr; nil for an expression it does
// not name.
func inferNameFromExpr(e *node) *scopeName {
	name := &scopeName{}
	for {
		switch e.kind {
		case nIdent:
			name.pushFront(identComponent(e))
			return name
		case nMember:
			if !e.computed && e.prop.kind == nIdent {
				name.pushFront(identComponent(e.prop))
				name.pushFront(interp("."))
			}
			if e.computed {
				pushComputedPropName(e.prop, name)
			}
			e = e.left
		case nThis:
			name.pushFront(interp("this"))
			return name
		default:
			return nil
		}
	}
}

// pushComputedPropName is push_computed_prop_name.
func pushComputedPropName(e *node, name *scopeName) {
	switch e.kind {
	case nLit:
		name.pushFront(interp("[" + litAsString(e.lit) + "]"))
	case nIdent:
		name.pushFront(interp("]"))
		name.pushFront(identComponent(e))
		name.pushFront(interp("["))
	default:
		name.pushFront(interp("[<computed>]"))
	}
}

// litAsString is lit_as_string.
func litAsString(l *litValue) string {
	switch l.kind {
	case litStr:
		return debugWtf8(l.str)
	case litNum:
		return displayF64(l.num)
	case litBigInt:
		return l.str + "n"
	case litRegex:
		return "/" + l.str + "/" + l.flags
	case litNull:
		return "null"
	}
	return l.str
}

// keyComponent is the identifier component of an IdentName or PrivateName
// key.
func keyComponent(k *propKey) nameComponent {
	return nameComponent{text: k.sym, start: uint32(k.start), end: uint32(k.end), hasRange: true}
}

// propNameToComponent is prop_name_to_component.
func propNameToComponent(k *propKey) nameComponent {
	switch k.kind {
	case pkIdent:
		return keyComponent(k)
	case pkStr:
		return interp("<" + debugWtf8(k.sym) + ">")
	case pkNum:
		return interp("<" + displayNumber(k.num) + ">")
	case pkBigInt:
		return interp("<" + k.sym + "n>")
	}
	return interp("<computed>")
}

// displayNumber is the Display of swc's Number.
func displayNumber(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return displayF64(f)
}

// debugWtf8 is the Debug of Wtf8 in hstr: the text in quotes, unescaped,
// with each surrogate as \u{XXXX}.
func debugWtf8(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if s[i] == 0xED && i+2 < len(s) && s[i+1] >= 0xA0 {
			cp := 0xD000 | rune(s[i+1]&0x3F)<<6 | rune(s[i+2]&0x3F)
			fmt.Fprintf(&b, `\u{%X}`, cp)
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	b.WriteByte('"')
	return b.String()
}

// displayF64 is the Display of f64: the shortest digits that read back as f,
// never with an exponent. Where two such digits are as close to f, Rust takes
// the greater and strconv the even one, so the digits are rounded here.
func displayF64(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	sign := ""
	if math.Signbit(f) {
		sign, f = "-", -f
	}
	digits, exp := decimalDigits(strconv.FormatFloat(f, 'e', -1, 64))
	exact, exactExp := decimalDigits(strconv.FormatFloat(f, 'e', 800, 64))
	if up, upExp := roundHalfUp(exact, exactExp, len(digits)); up != digits {
		if g, err := strconv.ParseFloat(up[:1]+"."+up[1:]+"e"+strconv.Itoa(upExp), 64); err == nil && g == f {
			digits, exp = up, upExp
		}
	}
	// exp is the power of ten of the first digit.
	point := exp + 1
	switch {
	case point <= 0:
		return sign + "0." + strings.Repeat("0", -point) + digits
	case point >= len(digits):
		return sign + digits + strings.Repeat("0", point-len(digits))
	}
	return sign + digits[:point] + "." + digits[point:]
}

// decimalDigits splits the 'e' format of strconv into its digits, without
// trailing zeros, and its exponent.
func decimalDigits(s string) (string, int) {
	mant, e, _ := strings.Cut(s, "e")
	exp, _ := strconv.Atoi(e)
	digits := strings.TrimRight(strings.Replace(mant, ".", "", 1), "0")
	if digits == "" {
		digits = "0"
	}
	return digits, exp
}

// roundHalfUp rounds the digits to n digits, a half away from zero.
func roundHalfUp(digits string, exp, n int) (string, int) {
	if len(digits) <= n {
		return digits, exp
	}
	b := []byte(digits[:n])
	if digits[n] >= '5' {
		i := n - 1
		for ; i >= 0 && b[i] == '9'; i-- {
			b[i] = '0'
		}
		if i < 0 {
			b = append([]byte{'1'}, b[:n-1]...)
			exp++
		} else {
			b[i]++
		}
	}
	return strings.TrimRight(string(b), "0"), exp
}
