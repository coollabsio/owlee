package sourcemap

// This file ports the parser of swc_ecma_parser 27.0.7 (src/parser) for
// Parser::parse_module with Syntax::default(): ES module code, always strict,
// no JSX, no TypeScript, no decorators. It builds the tree of
// scopes_parse.go, just enough of swc's AST for the walk of js-source-scopes.
//
// swc stops at a syntax error (here: fail, which panics with parseFail) but
// only records a recoverable error (emit_err) and goes on. The parser keeps
// no recoverable error; emitErr only has the side effect of emit_error, which
// skips an error token. A few functions catch a syntax error and go on, as
// swc does (try).

type parseFail struct{}

// ctxFlags are the flags of Context that change what the parser accepts.
type ctxFlags uint32

const (
	cIncludeIn ctxFlags = 1 << iota
	cInAsync
	cInGenerator
	cInStaticBlock
	cInFunction
	cInParameters
	cInClassField
	cAllowDirectSuper
	cTopLevel
	cForLoopInit
	cForAwaitLoopInit
)

type parser struct {
	lx *jsLexer
	// cur, next, and prevEnd are Buffer: the current token, the peeked
	// token, and prev_span.hi.
	cur     jsToken
	next    *jsToken
	prevEnd int
	ctx     ctxFlags
	// potentialArrowStart is state.potential_arrow_start, -1 for None.
	potentialArrowStart int
}

func newParser(src string) *parser {
	p := &parser{lx: newLexer(src), potentialArrowStart: -1}
	p.cur = jsToken{kind: tEOF}
	p.bump()
	return p
}

// bump is Buffer::bump.
func (p *parser) bump() {
	var t jsToken
	switch {
	case p.next != nil:
		t = *p.next
		p.next = nil
	default:
		t = p.lx.next()
		if t.kind == tEOF {
			t = jsToken{kind: tEOF, start: p.cur.end, end: p.cur.end, nl: true}
		}
	}
	p.prevEnd = p.cur.end
	p.cur = t
}

// peek is Buffer::peek; tEOF when there is no next token.
func (p *parser) peek() *jsToken {
	if p.next == nil {
		t := p.lx.next()
		if t.kind == tEOF {
			return &jsToken{kind: tEOF, nl: true}
		}
		p.next = &t
	}
	return p.next
}

// linebreakBeforePeeked is has_linebreak_between_cur_and_peeked.
func (p *parser) linebreakBeforePeeked() bool { return p.peek().nl }

// fail is syntax_error!: it skips an error token and stops the parse.
func (p *parser) fail() {
	if p.cur.kind == tError {
		p.bump()
	}
	panic(parseFail{})
}

// emitErr is the side effect of emit_err: it skips an error token.
func (p *parser) emitErr() {
	if p.cur.kind == tError {
		p.bump()
	}
}

// try runs f and reports whether it ended in a syntax error, which it
// catches. The context is as it was before, as do_inside_of_context leaves
// it.
func (p *parser) try(f func() *node) (n *node, ok bool) {
	saved := p.ctx
	defer func() {
		if r := recover(); r != nil {
			if _, isFail := r.(parseFail); !isFail {
				panic(r)
			}
			p.ctx = saved
			n, ok = nil, false
		}
	}()
	return f(), true
}

func (p *parser) eat(k tokKind) bool {
	if p.cur.kind == k {
		p.bump()
		return true
	}
	return false
}

func (p *parser) eatKw(kw string) bool {
	if p.cur.is(kw) {
		p.bump()
		return true
	}
	return false
}

func (p *parser) expect(k tokKind) {
	if !p.eat(k) {
		p.fail()
	}
}

func (p *parser) expectKw(kw string) {
	if !p.eatKw(kw) {
		p.fail()
	}
}

// isGeneralSemi is Parser::is_general_semi.
func (p *parser) isGeneralSemi() bool {
	switch p.cur.kind {
	case tSemi, tRBrace, tEOF:
		return true
	}
	return p.cur.nl
}

// eatGeneralSemi is Parser::eat_general_semi.
func (p *parser) eatGeneralSemi() bool {
	if p.cur.kind == tSemi {
		p.bump()
		return true
	}
	return p.cur.kind == tRBrace || p.cur.nl || p.cur.kind == tEOF
}

func (p *parser) expectGeneralSemi() {
	if !p.eatGeneralSemi() {
		p.fail()
	}
}

// with runs f with the flags set added and the flags clear removed.
func (p *parser) with(set, clear ctxFlags, f func() *node) *node {
	saved := p.ctx
	p.ctx = p.ctx&^clear | set
	n := f()
	p.ctx = saved
	return n
}

func (p *parser) allowIn(f func() *node) *node { return p.with(cIncludeIn, 0, f) }

// parseModule is Parser::parse_module.
func (p *parser) parseModule() *node {
	p.ctx = cTopLevel
	if p.cur.kind == tShebang {
		p.bump()
	}
	return &node{kids: p.parseBlockBody(false, true)}
}

// --- Statements (parser/stmt.rs, parser/module_item.rs) ---

// parseBlockBody is parse_block_body: statements up to a `}` (hasEnd) or
// the end of the input. module picks the handle_import_export of
// module_item.rs over the one of stmt.rs.
func (p *parser) parseBlockBody(hasEnd, module bool) []*node {
	var stmts []*node
	for {
		if hasEnd {
			if p.cur.kind == tEOF {
				// A missing `}` at the end is a recoverable error.
				break
			}
			if p.cur.kind == tRBrace {
				break
			}
		} else if p.cur.kind == tEOF {
			break
		}
		stmts = append(stmts, p.parseStmtLike(true, module))
	}
	if p.cur.kind != tEOF && hasEnd {
		p.bump()
	}
	return stmts
}

// parseStmtLike is parse_stmt_like.
func (p *parser) parseStmtLike(includeDecl, module bool) *node {
	start := p.cur.start
	if p.cur.is("import") || p.cur.is("export") {
		if module {
			if p.cur.is("import") {
				return p.parseImport()
			}
			return p.parseExport()
		}
		// handle_import_export of stmt.rs
		if p.cur.is("import") && (p.peek().kind == tLParen || p.peek().kind == tDot) {
			e := p.parseExpr()
			p.eatGeneralSemi()
			return e
		}
		p.fail()
	}
	return p.parseStmtInternal(start, includeDecl)
}

// parseStmt is parse_stmt.
func (p *parser) parseStmt() *node { return p.parseStmtLike(false, false) }

// parseStmtInternal is parse_stmt_internal.
func (p *parser) parseStmtInternal(start int, includeDecl bool) *node {
	topLevel := p.ctx&cTopLevel != 0
	cur := &p.cur
	switch {
	case cur.is("await") && (includeDecl || topLevel):
		if p.peek().is("using") {
			awaitStart := p.cur.start
			p.bump()
			if v := p.parseUsingDecl(); v != nil {
				return v
			}
			e := p.parseAwaitExpr(awaitStart)
			e = p.allowIn(func() *node { return p.parseBinOpRecursively(e, 0) })
			p.eatGeneralSemi()
			return e
		}
	case cur.is("break") || cur.is("continue"):
		p.bump()
		if !p.eatGeneralSemi() {
			p.parseIdent(p.ctx&cInGenerator == 0, p.ctx&cInAsync == 0)
			p.expectGeneralSemi()
		}
		return &node{}
	case cur.is("debugger"):
		p.bump()
		p.expectGeneralSemi()
		return &node{}
	case cur.is("do"):
		return p.parseDoStmt()
	case cur.is("for"):
		return p.parseForStmt()
	case cur.is("function"):
		if !includeDecl {
			p.emitErr()
		}
		return p.parseFnDecl(-1)
	case cur.is("class"):
		if !includeDecl {
			p.emitErr()
		}
		return p.parseClassDecl(start)
	case cur.is("if"):
		return p.parseIfStmt()
	case cur.is("return"):
		return p.parseReturnStmt()
	case cur.is("switch"):
		return p.parseSwitchStmt()
	case cur.is("throw"):
		p.bump()
		if p.cur.nl {
			p.fail()
		}
		e := p.allowIn(p.parseExpr)
		p.expectGeneralSemi()
		return e
	case cur.is("catch"):
		// A catch or finally without try is a recoverable error, and its
		// blocks are not part of the tree.
		p.emitErr()
		p.try(p.parseCatchClause)
		p.try(p.parseFinallyBlock)
		return &node{}
	case cur.is("finally"):
		p.emitErr()
		p.try(p.parseFinallyBlock)
		return &node{}
	case cur.is("try"):
		return p.parseTryStmt()
	case cur.is("with"):
		p.bump()
		p.expect(tLParen)
		obj := p.allowIn(p.parseExpr)
		p.expect(tRParen)
		body := p.with(cInFunction, cTopLevel, p.parseStmt)
		return &node{kids: []*node{obj, body}}
	case cur.is("while"):
		p.bump()
		p.expect(tLParen)
		test := p.allowIn(p.parseExpr)
		p.expect(tRParen)
		body := p.with(0, cTopLevel, p.parseStmt)
		return &node{kids: []*node{test, body}}
	case cur.is("var") || (cur.is("const") && includeDecl):
		return p.parseVarStmt(false)
	case cur.is("let") && includeDecl:
		if p.peek().followsKeywordLet() {
			return p.parseVarStmt(false)
		}
	case cur.is("using") && includeDecl:
		if v := p.parseUsingDecl(); v != nil {
			return v
		}
	case cur.kind == tLBrace:
		return p.parseBlock()
	case cur.kind == tSemi:
		p.bump()
		return &node{}
	}
	if p.cur.is("async") && p.peek().is("function") && !p.linebreakBeforePeeked() {
		asyncStart := p.cur.start
		p.bump()
		return p.parseFnDecl(asyncStart)
	}
	e := p.allowIn(p.parseExpr)
	if e.kind == nIdent && !e.paren {
		if p.eat(tColon) {
			return p.parseLabelledStmt()
		}
		if e.sym == "interface" && p.cur.nl {
			p.eatGeneralSemi()
			return e
		}
	}
	if p.eatGeneralSemi() {
		return e
	}
	if p.cur.kind.isBinOp() {
		p.emitErr()
		return p.parseBinOpRecursively(e, 0)
	}
	p.fail()
	return nil
}

// parseLabelledStmt is parse_labelled_stmt, after the colon.
func (p *parser) parseLabelledStmt() *node {
	if p.cur.is("function") {
		f := p.parseFnDecl(-1)
		// LabelledFunctionInStrict is a recoverable error.
		p.emitErr()
		return f
	}
	return p.with(0, cTopLevel, p.parseStmt)
}

// parseBlock is parse_block.
func (p *parser) parseBlock() *node {
	p.expect(tLBrace)
	saved := p.ctx
	p.ctx &^= cTopLevel
	stmts := p.parseBlockBody(true, false)
	p.ctx = saved
	return &node{kids: stmts}
}

// parseIfStmt is parse_if_stmt. The else of a nested if binds to the nested
// if, as the IgnoreElseClause dance of swc ends up doing.
func (p *parser) parseIfStmt() *node {
	p.bump()
	p.expect(tLParen)
	test := p.allowIn(p.parseExpr)
	p.expect(tRParen)
	cons := p.with(0, cTopLevel, p.parseStmt)
	n := &node{kids: []*node{test, cons}}
	if p.eatKw("else") {
		n.kids = append(n.kids, p.with(0, cTopLevel, p.parseStmt))
	}
	return n
}

// parseReturnStmt is parse_return_stmt.
func (p *parser) parseReturnStmt() *node {
	p.bump()
	var arg *node
	if !p.isGeneralSemi() {
		arg = p.allowIn(p.parseExpr)
	}
	p.expectGeneralSemi()
	if p.ctx&cInFunction == 0 {
		// ReturnNotAllowed is a recoverable error.
		p.emitErr()
	}
	return &node{kids: []*node{arg}}
}

// parseDoStmt is parse_do_stmt.
func (p *parser) parseDoStmt() *node {
	p.bump()
	body := p.with(0, cTopLevel, p.parseStmt)
	p.expectKw("while")
	p.expect(tLParen)
	test := p.allowIn(p.parseExpr)
	p.expect(tRParen)
	p.eatGeneralSemi()
	return &node{kids: []*node{body, test}}
}

// parseTryStmt is parse_try_stmt.
func (p *parser) parseTryStmt() *node {
	p.bump()
	block := p.parseBlock()
	handler := p.parseCatchClause()
	finalizer := p.parseFinallyBlock()
	if handler == nil && finalizer == nil {
		p.emitErr()
	}
	return &node{kids: []*node{block, handler, finalizer}}
}

// parseCatchClause is parse_catch_clause with parse_catch_param.
func (p *parser) parseCatchClause() *node {
	if !p.eatKw("catch") {
		return nil
	}
	var param *node
	if p.eat(tLParen) {
		param = p.parseBindingPatOrIdent(false)
		p.expect(tRParen)
	}
	return &node{kids: []*node{param, p.parseBlock()}}
}

// parseFinallyBlock is parse_finally_block.
func (p *parser) parseFinallyBlock() *node {
	if !p.eatKw("finally") {
		return nil
	}
	return p.parseBlock()
}

// parseSwitchStmt is parse_switch_stmt.
func (p *parser) parseSwitchStmt() *node {
	p.bump()
	p.expect(tLParen)
	n := &node{kids: []*node{p.allowIn(p.parseExpr)}}
	p.expect(tRParen)
	p.expect(tLBrace)
	seenDefault := false
	for p.cur.is("case") || p.cur.is("default") {
		isCase := p.cur.is("case")
		p.bump()
		if isCase {
			n.kids = append(n.kids, p.allowIn(p.parseExpr))
		} else {
			if seenDefault {
				p.fail()
			}
			seenDefault = true
		}
		p.expect(tColon)
		for !(p.cur.is("case") || p.cur.is("default") || p.cur.kind == tRBrace) {
			n.kids = append(n.kids, p.with(0, cTopLevel, func() *node { return p.parseStmtLike(true, false) }))
		}
	}
	p.expect(tRBrace)
	return n
}

// parseVarStmt is parse_var_stmt.
func (p *parser) parseVarStmt(forLoop bool) *node {
	kind := p.cur.kw
	p.bump()
	includeIn := kind != "var" || !forLoop
	n := &node{}
	for {
		if p.cur.kind == tSemi {
			// TS1009 is a recoverable error.
			break
		}
		var d *node
		if includeIn {
			d = p.allowIn(func() *node { return p.parseVarDeclarator(forLoop, kind) })
		} else {
			d = p.parseVarDeclarator(forLoop, kind)
		}
		n.kids = append(n.kids, d)
		if !p.eat(tComma) {
			break
		}
	}
	if !forLoop && !p.eatGeneralSemi() {
		// TS1005 is a recoverable error: swc parses an expression it drops
		// and skips to the end of the statement.
		p.emitErr()
		p.try(p.parseExpr)
		for !p.eatGeneralSemi() {
			p.bump()
			if p.cur.kind == tError {
				break
			}
		}
	}
	return n
}

// parseVarDeclarator is parse_var_declarator.
func (p *parser) parseVarDeclarator(forLoop bool, kind string) *node {
	name := p.parseBindingPatOrIdent(kind != "var")
	var init *node
	if !forLoop || !(p.cur.is("in") || p.cur.is("of")) {
		switch {
		case p.eat(tEq):
			init = p.parseAssignmentExpr()
		case kind == "const" && !forLoop:
			p.emitErr()
		case name.kind != nIdent:
			p.fail()
		}
	}
	return &node{kind: nVarDeclarator, name: name, kids: []*node{name, init}}
}

// parseUsingDecl is parse_using_decl; nil when `using` is not a declaration.
func (p *parser) parseUsingDecl() *node {
	if p.linebreakBeforePeeked() || !p.peek().isIdentRef() {
		return nil
	}
	p.bump()
	n := &node{}
	for {
		if p.cur.kind == tSemi {
			break
		}
		n.kids = append(n.kids, p.parseVarDeclarator(false, "var"))
		if !p.eat(tComma) {
			break
		}
	}
	// UsingDeclNotEnabled is a recoverable error.
	p.emitErr()
	p.expectGeneralSemi()
	return n
}

// parseForStmt is parse_for_stmt with parse_for_head.
func (p *parser) parseForStmt() *node {
	p.bump()
	isAwait := p.eatKw("await")
	p.expect(tLParen)
	saved := p.ctx
	p.ctx |= cForLoopInit
	if isAwait {
		p.ctx |= cForAwaitLoopInit
	} else {
		p.ctx &^= cForAwaitLoopInit
	}
	head, form := p.parseForHead()
	p.ctx = saved
	p.expect(tRParen)
	body := p.with(0, cTopLevel, p.parseStmt)
	if isAwait && form != "of" {
		p.fail()
	}
	head.kids = append(head.kids, body)
	return head
}

// parseForHead is parse_for_head: the head and whether it is a for, for-in,
// or for-of.
func (p *parser) parseForHead() (*node, string) {
	if p.cur.is("const") || p.cur.is("var") || (p.cur.is("let") && p.peek().followsKeywordLet()) {
		decl := p.parseVarStmt(true)
		if p.cur.is("of") || p.cur.is("in") {
			return p.parseForEachHead(decl)
		}
		p.expect(tSemi)
		return p.parseNormalForHead(decl), ""
	}
	if p.eat(tSemi) {
		return p.parseNormalForHead(nil), ""
	}
	init := p.with(0, cIncludeIn, p.parseExpr)
	if p.cur.is("of") || p.cur.is("in") {
		return p.parseForEachHead(p.reparseExprAsPat(patAssign, init))
	}
	p.expect(tSemi)
	return p.parseNormalForHead(init), ""
}

// parseForEachHead is parse_for_each_head.
func (p *parser) parseForEachHead(left *node) (*node, string) {
	isOf := p.cur.is("of")
	p.bump()
	var right *node
	if isOf {
		right = p.allowIn(p.parseAssignmentExpr)
		return &node{kids: []*node{left, right}}, "of"
	}
	right = p.allowIn(p.parseExpr)
	return &node{kids: []*node{left, right}}, "in"
}

// parseNormalForHead is parse_normal_for_head.
func (p *parser) parseNormalForHead(init *node) *node {
	n := &node{kids: []*node{init}}
	if !p.eat(tSemi) {
		n.kids = append(n.kids, p.allowIn(p.parseExpr))
		p.eat(tSemi)
	}
	if p.cur.kind != tRParen {
		n.kids = append(n.kids, p.allowIn(p.parseExpr))
	}
	return n
}

// parseImport is parse_import.
func (p *parser) parseImport() *node {
	if k := p.peek().kind; k == tDot || k == tLParen {
		e := p.parseExpr()
		p.eatGeneralSemi()
		return e
	}
	p.expectKw("import")
	if p.cur.kind == tStr {
		p.bump()
		with := p.parseWithClause()
		p.eatGeneralSemi()
		return &node{kids: []*node{with}}
	}
	phase := p.parseImportDefault()
	if phase != "source" && p.eat(tAsterisk) {
		p.expectKw("as")
		p.parseImportedBinding()
	} else if phase == "" && p.eat(tLBrace) {
		for p.cur.kind != tRBrace {
			p.parseImportSpecifier()
			if p.cur.kind == tRBrace {
				break
			}
			p.expect(tComma)
		}
		p.expect(tRBrace)
	}
	p.expectKw("from")
	if p.cur.kind != tStr {
		p.fail()
	}
	p.bump()
	with := p.parseWithClause()
	p.expectGeneralSemi()
	return &node{kids: []*node{with}}
}

// parseImportDefault is the 'import_maybe_ident block of parse_import: the
// default binding and the phase, "" for an evaluation.
func (p *parser) parseImportDefault() string {
	if !p.cur.isIdentRef() {
		return ""
	}
	phase := ""
	local := p.parseImportedBinding()
	if local.sym == "source" || local.sym == "defer" {
		if p.cur.kind == tLBrace || p.cur.kind == tAsterisk {
			return local.sym
		}
		if (p.cur.isIdentRef() && !p.cur.is("from")) || p.peek().is("from") {
			if local.sym == "defer" {
				return ""
			}
			phase = local.sym
			p.parseImportedBinding()
		}
	}
	if !p.cur.is("from") {
		p.expect(tComma)
	}
	return phase
}

// parseWithClause parses the import attributes after the module name, an
// object literal.
func (p *parser) parseWithClause() *node {
	if !p.cur.nl && (p.eatKw("assert") || p.eatKw("with")) {
		return p.parseObjectExpr()
	}
	return nil
}

// parseImportedBinding is parse_imported_binding.
func (p *parser) parseImportedBinding() *node {
	return p.with(0, cInAsync|cInGenerator, func() *node { return p.parseBindingIdent(false) })
}

// parseImportSpecifier is parse_import_specifier.
func (p *parser) parseImportSpecifier() {
	switch {
	case p.cur.kind == tStr:
		p.bump()
		if !p.eatKw("as") {
			p.fail()
		}
		p.parseBindingIdent(false)
	case p.cur.kind == tWord:
		p.bump()
		if p.eatKw("as") {
			p.parseBindingIdent(false)
		}
	default:
		p.fail()
	}
}

// parseModuleExportName is parse_module_export_name.
func (p *parser) parseModuleExportName() {
	if p.cur.kind != tStr && p.cur.kind != tWord {
		p.fail()
	}
	p.bump()
}

// parseExport is parse_export.
func (p *parser) parseExport() *node {
	p.bump()
	if p.cur.kind == tEOF {
		p.fail()
	}
	if p.eatKw("default") {
		switch {
		case p.cur.is("class"):
			class, ident := p.parseClass(p.cur.start, false)
			return &node{kind: nClassExpr, name: ident, kids: []*node{class}}
		case p.cur.is("async") && p.peek().is("function") && !p.linebreakBeforePeeked():
			asyncStart := p.cur.start
			p.bump()
			ident, fn := p.parseFnInner(asyncStart, false, false)
			return &node{kind: nFnExpr, name: ident, kids: []*node{fn}}
		case p.cur.is("function"):
			ident, fn := p.parseFnInner(-1, false, false)
			return &node{kind: nFnExpr, name: ident, kids: []*node{fn}}
		}
		e := p.allowIn(p.parseAssignmentExpr)
		p.expectGeneralSemi()
		return e
	}
	switch {
	case p.cur.is("class"):
		return p.parseClassDecl(p.cur.start)
	case p.cur.is("async") && p.peek().is("function") && !p.linebreakBeforePeeked():
		asyncStart := p.cur.start
		p.bump()
		return p.parseFnDecl(asyncStart)
	case p.cur.is("function"):
		return p.parseFnDecl(-1)
	case p.cur.is("var") || p.cur.is("const") || (p.cur.is("let") && p.peek().followsKeywordLet()):
		return p.parseVarStmt(false)
	}
	if p.cur.kind == tAsterisk && !p.peek().is("as") {
		p.bump()
		return p.parseFromClauseAndSemi()
	}
	if p.cur.kind == tAsterisk {
		p.bump()
		p.expectKw("as")
		p.parseModuleExportName()
		if p.cur.is("from") {
			return p.parseFromClauseAndSemi()
		}
		p.expectKw("from")
	}
	p.expect(tLBrace)
	for p.cur.kind != tRBrace {
		p.parseModuleExportName()
		if p.eatKw("as") {
			p.parseModuleExportName()
		}
		if p.cur.kind == tRBrace {
			break
		}
		p.expect(tComma)
	}
	p.expect(tRBrace)
	if p.cur.is("from") {
		return p.parseFromClauseAndSemi()
	}
	p.eatGeneralSemi()
	return &node{}
}

// parseFromClauseAndSemi is parse_from_clause_and_semi.
func (p *parser) parseFromClauseAndSemi() *node {
	p.expectKw("from")
	if p.cur.kind != tStr {
		p.fail()
	}
	p.bump()
	with := p.parseWithClause()
	p.expectGeneralSemi()
	return &node{kids: []*node{with}}
}

// --- Functions and classes (parser/class_and_fn.rs) ---

// parseFnDecl is parse_fn_decl and parse_async_fn_decl (asyncStart is the
// start of `async`, -1 without).
func (p *parser) parseFnDecl(asyncStart int) *node {
	ident, fn := p.parseFnInner(asyncStart, false, true)
	return &node{kind: nFnDecl, name: ident, kids: []*node{fn}}
}

// parseFnExpr is parse_fn_expr and parse_async_fn_expr.
func (p *parser) parseFnExpr(asyncStart int) *node {
	ident, fn := p.parseFnInner(asyncStart, true, false)
	return &node{kind: nFnExpr, name: ident, kids: []*node{fn}}
}

// parseFnInner is parse_fn_inner, at `function`.
func (p *parser) parseFnInner(asyncStart int, isExpr, identRequired bool) (*node, *node) {
	start := p.cur.start
	isAsync := asyncStart >= 0
	if isAsync {
		start = asyncStart
	}
	p.bump()
	isGen := p.eat(tAsterisk)
	saved := p.ctx
	p.ctx &^= cAllowDirectSuper | cInClassField
	if isExpr {
		p.ctx = setFlag(p.ctx, cInGenerator, isGen)
		p.ctx = setFlag(p.ctx, cInAsync, isAsync)
	}
	ident := p.parseMaybeOptBindingIdent(identRequired, false)
	p.ctx = saved
	p.ctx &^= cAllowDirectSuper | cInClassField
	fn := p.parseFnArgsBody(start, isAsync, isGen, p.parseFormalParams)
	p.ctx = saved
	return ident, fn
}

func setFlag(c, f ctxFlags, on bool) ctxFlags {
	if on {
		return c | f
	}
	return c &^ f
}

// parseMaybeOptBindingIdent is parse_maybe_opt_binding_ident.
func (p *parser) parseMaybeOptBindingIdent(required, disallowLet bool) *node {
	if required || (p.cur.kind == tWord && !p.cur.isReserved()) {
		return p.parseBindingIdent(disallowLet)
	}
	return nil
}

// parseFnArgsBody is parse_fn_args_body: the parameters and body of a
// Function that starts at start.
func (p *parser) parseFnArgsBody(start int, isAsync, isGen bool, params func() []*node) *node {
	saved := p.ctx
	p.ctx = setFlag(setFlag(p.ctx, cInAsync, isAsync), cInGenerator, isGen)
	p.expect(tLParen)
	inner := p.ctx
	p.ctx = p.ctx&^cInFunction | cInParameters
	ps := params()
	p.ctx = inner
	p.expect(tRParen)
	body := p.parseFnBody(isAsync, isGen, func() *node { return p.allowIn(p.parseBlock) })
	p.ctx = saved
	return &node{kind: nFunction, start: start, end: p.prevEnd, kids: append(ps, body)}
}

// parseFnBody is parse_fn_body: f in the context of a function body, with a
// fresh parser state.
func (p *parser) parseFnBody(isAsync, isGen bool, f func() *node) *node {
	saved := p.ctx
	savedArrow := p.potentialArrowStart
	defer func() { p.potentialArrowStart = savedArrow }()
	p.potentialArrowStart = -1
	p.ctx = p.ctx&^(cInStaticBlock|cTopLevel) | cInFunction
	p.ctx = setFlag(setFlag(p.ctx, cInAsync, isAsync), cInGenerator, isGen)
	n := f()
	p.ctx = saved
	return n
}

// parseFnBlockOrExprBody is parse_fn_block_or_expr_body: the body of an
// arrow function.
func (p *parser) parseFnBlockOrExprBody(isAsync bool) *node {
	return p.parseFnBody(isAsync, false, func() *node {
		if p.cur.kind == tLBrace {
			b := p.parseBlock()
			b.block = true
			return b
		}
		return p.parseAssignmentExpr()
	})
}

// parseFormalParams is parse_formal_params.
func (p *parser) parseFormalParams() []*node {
	var params []*node
	rest := false
	for p.cur.kind != tRParen {
		if rest {
			p.emitErr()
		}
		var pat *node
		if p.eat(tDotDotDot) {
			arg := p.parseBindingPatOrIdent(false)
			if p.eat(tEq) {
				right := p.parseAssignmentExpr()
				p.emitErr()
				arg = &node{kind: nAssignPat, kids: []*node{arg, right}}
			}
			pat = &node{kind: nRestPat, kids: []*node{arg}}
			rest = true
		} else {
			pat = p.parseFormalParamPat()
		}
		params = append(params, pat)
		if p.cur.kind != tRParen {
			p.expect(tComma)
			if pat.kind == nRestPat && p.cur.kind == tRParen {
				p.emitErr()
			}
		}
	}
	return params
}

// parseFormalParamPat is parse_formal_param_pat. It takes a second `=
// default`, as swc does.
func (p *parser) parseFormalParamPat() *node {
	pat := p.parseBindingElement()
	if p.eat(tEq) {
		right := p.parseAssignmentExpr()
		pat = &node{kind: nAssignPat, kids: []*node{pat, right}}
	}
	return pat
}

// parseBindingElement is parse_binding_element.
func (p *parser) parseBindingElement() *node {
	left := p.parseBindingPatOrIdent(false)
	if p.eat(tEq) {
		right := p.allowIn(p.parseAssignmentExpr)
		return &node{kind: nAssignPat, kids: []*node{left, right}}
	}
	return left
}

// parseBindingPatOrIdent is parse_binding_pat_or_ident.
func (p *parser) parseBindingPatOrIdent(disallowLet bool) *node {
	switch p.cur.kind {
	case tWord:
		return p.parseBindingIdent(disallowLet)
	case tLBracket:
		return p.parseArrayBindingPat()
	case tLBrace:
		return p.parseObjectPat()
	}
	p.fail()
	return nil
}

// parseArrayBindingPat is parse_array_binding_pat.
func (p *parser) parseArrayBindingPat() *node {
	p.bump()
	n := &node{kind: nArrayPat}
	rest := false
	for p.cur.kind != tRBracket {
		if p.eat(tComma) {
			n.kids = append(n.kids, nil)
			continue
		}
		if rest {
			p.emitErr()
		}
		isRest := false
		if p.eat(tDotDotDot) {
			isRest, rest = true, true
			n.kids = append(n.kids, &node{kind: nRestPat, kids: []*node{p.parseBindingPatOrIdent(false)}})
		} else {
			n.kids = append(n.kids, p.parseBindingElement())
		}
		if p.cur.kind != tRBracket {
			p.expect(tComma)
			if isRest && p.cur.kind == tRBracket {
				p.emitErr()
			}
		}
	}
	p.expect(tRBracket)
	return n
}

// parseObjectPat is parse_object_pat: parse_object with
// parse_binding_object_prop and make_binding_object.
func (p *parser) parseObjectPat() *node {
	p.bump()
	n := &node{kind: nObjectPat}
	for !p.eat(tRBrace) {
		n.kids = append(n.kids, p.parseBindingObjectProp())
		if p.cur.kind != tRBrace {
			p.expect(tComma)
		}
	}
	for i, prop := range n.kids {
		if prop.kind != nRestPat {
			continue
		}
		if i == len(n.kids)-1 && prop.kids[0].kind != nIdent {
			// DotsWithoutIdentifier
			p.fail()
		}
	}
	return n
}

// parseBindingObjectProp is parse_binding_object_prop.
func (p *parser) parseBindingObjectProp() *node {
	if p.eat(tDotDotDot) {
		return &node{kind: nRestPat, kids: []*node{p.parseBindingPatOrIdent(false)}}
	}
	key := p.parsePropName()
	if p.eat(tColon) {
		return &node{kind: nKeyValuePatProp, key: key, kids: []*node{key.expr, p.parseBindingElement()}}
	}
	if key.kind != pkIdent {
		p.fail()
	}
	var value *node
	if p.eat(tEq) {
		value = p.allowIn(p.parseAssignmentExpr)
	}
	return &node{kind: nAssignPatProp, key: key, kids: []*node{value}}
}

// parseBindingIdent is parse_binding_ident.
func (p *parser) parseBindingIdent(disallowLet bool) *node {
	if disallowLet && p.cur.is("let") {
		p.fail()
	}
	if p.cur.kind == tWord && p.cur.kw == "" {
		id := &node{kind: nIdent, start: p.cur.start, end: p.cur.end, sym: p.cur.word}
		p.bump()
		return id
	}
	id := p.parseIdent(true, true)
	if (p.ctx&(cInAsync|cInStaticBlock) != 0 && id.sym == "await") || (p.ctx&cInGenerator != 0 && id.sym == "yield") {
		p.emitErr()
	}
	return id
}

// parseIdent is parse_ident.
func (p *parser) parseIdent(inclYield, inclAwait bool) *node {
	t := p.cur
	if t.kind != tWord {
		p.fail()
	}
	id := &node{kind: nIdent, start: t.start, end: t.end, sym: t.word}
	switch t.kw {
	case "enum":
		p.bump()
		p.emitErr()
		return id
	case "yield", "let", "static", "implements", "interface", "package", "private", "protected", "public":
		// InvalidIdentInStrict is a recoverable error.
		p.bump()
		return id
	case "await":
		// In module code, `await` is never an identifier.
		p.fail()
	case "":
		p.bump()
		return id
	}
	if t.isKnownIdent() {
		p.bump()
		return id
	}
	p.fail()
	return nil
}

// parseIdentName is parse_ident_name.
func (p *parser) parseIdentName() *node {
	if p.cur.kind != tWord {
		p.fail()
	}
	id := &node{kind: nIdent, start: p.cur.start, end: p.cur.end, sym: p.cur.word}
	p.bump()
	return id
}

// parsePrivateName is parse_private_name.
func (p *parser) parsePrivateName() *node {
	start := p.cur.start
	p.bump()
	if p.cur.start != p.prevEnd {
		// SpaceBetweenHashAndIdent
		p.fail()
	}
	id := p.parseIdentName()
	return &node{kind: nPrivateName, start: start, end: p.prevEnd, sym: id.sym}
}

// parsePropName is Parser::parse_prop_name.
func (p *parser) parsePropName() *propKey {
	t := p.cur
	switch t.kind {
	case tStr:
		p.bump()
		return &propKey{kind: pkStr, start: t.start, end: t.end, sym: t.word}
	case tNum:
		p.bump()
		return &propKey{kind: pkNum, start: t.start, end: t.end, num: t.num}
	case tBigInt:
		p.bump()
		return &propKey{kind: pkBigInt, start: t.start, end: t.end, sym: t.word}
	case tWord:
		p.bump()
		return &propKey{kind: pkIdent, start: t.start, end: t.end, sym: t.word}
	case tLBracket:
		p.bump()
		e := p.allowIn(p.parseAssignmentExpr)
		p.expect(tRBracket)
		return &propKey{kind: pkComputed, start: t.start, end: p.prevEnd, expr: e}
	}
	p.fail()
	return nil
}

// parseClassPropName is parse_class_prop_name.
func (p *parser) parseClassPropName() *propKey {
	if p.cur.kind == tHash {
		name := p.parsePrivateName()
		if name.sym == "constructor" {
			p.emitErr()
		}
		return &propKey{kind: pkPrivate, start: name.start, end: name.end, sym: name.sym}
	}
	return p.parsePropName()
}

func isConstructorKey(k *propKey) bool {
	return (k.kind == pkIdent || k.kind == pkStr) && k.sym == "constructor"
}

// parseClassDecl is parse_class_decl.
func (p *parser) parseClassDecl(classStart int) *node {
	class, ident := p.parseClass(classStart, true)
	return &node{kind: nClassDecl, name: ident, kids: []*node{class}}
}

// parseClass is parse_class with parse_class_inner, at `class`: the Class
// and its name.
func (p *parser) parseClass(classStart int, identRequired bool) (*node, *node) {
	saved := p.ctx
	p.expectKw("class")
	ident := p.parseMaybeOptBindingIdent(identRequired, true)
	class := &node{kind: nClass, start: classStart}
	if p.eatKw("extends") {
		class.kids = append(class.kids, p.parseLhsExpr())
	}
	if p.eatKw("extends") {
		// TS1172 is a recoverable error; the second superclass is dropped.
		p.emitErr()
		p.parseLhsExpr()
	}
	p.expect(tLBrace)
	for p.cur.kind != tRBrace {
		if p.eat(tSemi) {
			continue
		}
		m := p.with(cAllowDirectSuper, 0, p.parseClassMember)
		class.kids = append(class.kids, m)
	}
	p.expect(tRBrace)
	class.end = p.prevEnd
	p.ctx = saved
	if identRequired && ident == nil {
		p.fail()
	}
	return class, ident
}

// isClassProperty is is_class_property.
func (p *parser) isClassProperty(asi bool) bool {
	if p.cur.kind == tEq || p.cur.kind == tRBrace {
		return true
	}
	if asi {
		return p.isGeneralSemi()
	}
	return p.cur.kind == tSemi
}

// parseClassMember is parse_class_member.
func (p *parser) parseClassMember() *node {
	start := p.cur.start
	isStatic := false
	if p.cur.is("static") {
		staticTok := p.cur
		p.bump()
		isStatic = true
		key := &propKey{kind: pkIdent, start: staticTok.start, end: staticTok.end, sym: "static"}
		if p.cur.kind == tLParen {
			return p.makeMethod(start, key, methodKindMethod, false, false, p.parseFormalParams)
		}
		if p.isClassProperty(false) {
			return p.makeProperty(start, key)
		}
	}
	return p.parseClassMemberWithIsStatic(start, isStatic)
}

// parseClassMemberWithIsStatic is parse_class_member_with_is_static.
func (p *parser) parseClassMemberWithIsStatic(start int, isStatic bool) *node {
	if isStatic && p.cur.kind == tLBrace {
		return p.parseStaticBlock()
	}
	if p.cur.is("static") && p.peek().kind == tLBrace {
		p.bump()
		return p.parseStaticBlock()
	}
	if p.eat(tAsterisk) {
		key := p.parseClassPropName()
		if isConstructorKey(key) {
			p.emitErr()
		}
		return p.makeMethod(start, key, methodKindMethod, false, true, p.parseFormalParams)
	}
	key := p.parseClassPropName()
	if p.cur.kind == tLParen {
		if key.kind != pkPrivate && isConstructorKey(key) {
			p.expect(tLParen)
			params := p.parseFormalParams()
			p.expect(tRParen)
			body := p.parseFnBody(false, false, func() *node { return p.allowIn(p.parseBlock) })
			if isStatic {
				p.emitErr()
			}
			kids := append([]*node{key.expr}, params...)
			return &node{kind: nConstructor, start: start, end: p.prevEnd, key: key, kids: append(kids, body)}
		}
		return p.makeMethod(start, key, methodKindMethod, false, false, p.parseFormalParams)
	}
	nextLineGenerator := p.cur.nl && p.cur.kind == tAsterisk
	getterOrSetter := key.kind == pkIdent && (key.sym == "get" || key.sym == "set") && !p.isClassProperty(false) &&
		!nextLineGenerator
	if !getterOrSetter && p.isClassProperty(true) {
		return p.makeProperty(start, key)
	}
	if key.kind == pkIdent && key.sym == "async" && !p.cur.nl {
		isGen := p.eat(tAsterisk)
		key := p.parseClassPropName()
		if isConstructorKey(key) {
			p.fail()
		}
		return p.makeMethod(start, key, methodKindMethod, true, isGen, p.parseFormalParams)
	}
	if getterOrSetter {
		kind := methodKindGetter
		if key.sym == "set" {
			kind = methodKindSetter
		}
		key := p.parseClassPropName()
		if isConstructorKey(key) {
			p.emitErr()
		}
		return p.makeMethod(start, key, kind, false, false, p.parseFormalParams)
	}
	p.fail()
	return nil
}

// parseStaticBlock is parse_static_block.
func (p *parser) parseStaticBlock() *node {
	return p.with(cInStaticBlock|cInClassField, 0, p.parseBlock)
}

// makeMethod is make_method: a ClassMethod or PrivateMethod.
func (p *parser) makeMethod(start int, key *propKey, kind methodKind, isAsync, isGen bool, params func() []*node) *node {
	saved := p.ctx
	p.ctx = p.ctx&^cInClassField | cAllowDirectSuper
	fn := p.parseFnArgsBody(start, isAsync, isGen, params)
	p.ctx = saved
	if key.kind == pkPrivate {
		return &node{kind: nPrivateMethod, key: key, methodKind: kind, kids: []*node{fn}}
	}
	return &node{kind: nClassMethod, key: key, methodKind: kind, kids: []*node{key.expr, fn}}
}

// makeProperty is make_property: a ClassProp or PrivateProp.
func (p *parser) makeProperty(start int, key *propKey) *node {
	if isConstructorKey(key) && key.kind != pkPrivate {
		// PropertyNamedConstructor
		p.fail()
	}
	saved := p.ctx
	p.ctx |= cIncludeIn | cInClassField
	var value *node
	if p.eat(tEq) {
		value = p.parseAssignmentExpr()
	}
	if !p.eatGeneralSemi() {
		p.emitErr()
	}
	p.ctx = saved
	return &node{key: key, kids: []*node{key.expr, value}}
}

// --- Expressions (parser/expr.rs, parser/object.rs) ---

// parseExpr is parse_expr.
func (p *parser) parseExpr() *node {
	e := p.parseAssignmentExpr()
	if p.cur.kind != tComma {
		return e
	}
	seq := &node{kind: nSeq, start: e.start, kids: []*node{e}}
	for p.eat(tComma) {
		seq.kids = append(seq.kids, p.parseAssignmentExpr())
	}
	seq.end = p.prevEnd
	return seq
}

// parseExprOrSpread is parse_expr_or_spread.
func (p *parser) parseExprOrSpread() *node {
	start := p.cur.start
	if p.eat(tDotDotDot) {
		e := p.allowIn(p.parseAssignmentExpr)
		return &node{kind: nSpread, start: start, end: e.end, kids: []*node{e}}
	}
	return p.parseAssignmentExpr()
}

// parseAssignmentExpr is parse_assignment_expr_base.
func (p *parser) parseAssignmentExpr() *node {
	if p.ctx&cInGenerator != 0 && p.cur.is("yield") {
		return p.parseYieldExpr()
	}
	if p.cur.kind == tError {
		p.bump()
		panic(parseFail{})
	}
	if p.cur.kind == tLParen || (p.cur.kind == tWord && (p.cur.kw == "" || p.cur.kw == "yield" || p.cur.isKnownIdent())) {
		p.potentialArrowStart = p.cur.start
	} else {
		p.potentialArrowStart = -1
	}
	start := p.cur.start
	cond := p.parseCondExpr()
	switch cond.kind {
	case nArrow, nCond, nBin, nUnary, nUpdate:
		if !cond.paren {
			return cond
		}
	}
	return p.finishAssignmentExpr(start, cond)
}

// finishAssignmentExpr is finish_assignment_expr.
func (p *parser) finishAssignmentExpr(start int, cond *node) *node {
	op := p.cur.kind
	if !op.isAssignOp() {
		return cond
	}
	var left *node
	if op == tEq {
		left = p.reparseExprAsPat(patAssign, cond)
		if !isAssignTarget(left) {
			p.fail()
		}
	} else {
		if !isSimpleAssignTarget(cond) {
			p.fail()
		}
		left = cond
	}
	p.bump()
	right := p.parseAssignmentExpr()
	return &node{kind: nAssign, start: start, end: p.prevEnd, op: op, left: left, kids: []*node{left, right}}
}

// isSimpleAssignTarget is SimpleAssignTarget::try_from(Box<Expr>).
func isSimpleAssignTarget(e *node) bool {
	switch e.kind {
	case nIdent, nMember, nSuperProp, nOptChain, nParen, nInvalid:
		return true
	}
	return false
}

// isAssignTarget is AssignTarget::try_from(Pat).
func isAssignTarget(pat *node) bool {
	switch pat.kind {
	case nObjectPat, nArrayPat, nInvalid:
		return true
	}
	return isSimpleAssignTarget(pat)
}

// parseCondExpr is parse_cond_expr.
func (p *parser) parseCondExpr() *node {
	start := p.cur.start
	test := p.parseBinExpr()
	if test.kind == nArrow && !test.paren {
		return test
	}
	if !p.eat(tQuestion) {
		return test
	}
	cons := p.with(cIncludeIn, 0, p.parseAssignmentExpr)
	p.expect(tColon)
	alt := p.parseAssignmentExpr()
	return &node{kind: nCond, start: start, end: alt.end, kids: []*node{test, cons, alt}}
}

// parseBinExpr is parse_bin_expr, with its recovery from an operand that is
// not an expression but is followed by an operator.
func (p *parser) parseBinExpr() *node {
	left, ok := p.try(p.parseUnaryExpr)
	if !ok {
		switch {
		case p.cur.kind == tError:
			p.bump()
			panic(parseFail{})
		case (p.cur.is("in") && p.ctx&cIncludeIn != 0) || p.cur.is("instanceof") || p.cur.kind.isBinOp():
			p.emitErr()
			left = &node{kind: nInvalid}
		default:
			panic(parseFail{})
		}
	}
	if left.kind == nArrow && !left.paren {
		return left
	}
	return p.parseBinOpRecursively(left, 0)
}

// parseBinOpRecursively is parse_bin_op_recursively with its inner function.
func (p *parser) parseBinOpRecursively(left *node, minPrec int) *node {
	for {
		var prec int
		switch {
		case p.cur.is("in") && p.ctx&cIncludeIn != 0, p.cur.is("instanceof"):
			prec = 7
		default:
			prec = binPrec(p.cur.kind)
		}
		if prec == 0 || prec <= minPrec {
			return left
		}
		isExp := p.cur.kind == tExp
		p.bump()
		if isExp && !left.paren && (left.kind == nUnary || left.kind == nAwait) {
			p.fail()
		}
		rightPrec := prec
		if isExp {
			rightPrec--
		}
		right := p.parseBinOpRecursively(p.parseUnaryExpr(), rightPrec)
		left = &node{kind: nBin, start: left.start, end: right.end, kids: []*node{left, right}}
	}
}

// parseUnaryExpr is parse_unary_expr.
func (p *parser) parseUnaryExpr() *node {
	start := p.cur.start
	switch {
	case p.cur.kind == tPlusPlus || p.cur.kind == tMinusMinus:
		p.bump()
		arg := p.parseUnaryExpr()
		return &node{kind: nUpdate, start: start, end: arg.end, kids: []*node{arg}}
	case p.cur.is("delete") || p.cur.is("void") || p.cur.is("typeof") || p.cur.kind == tPlus ||
		p.cur.kind == tMinus || p.cur.kind == tTilde || p.cur.kind == tBang:
		p.bump()
		arg, ok := p.try(p.parseUnaryExpr)
		if !ok {
			p.emitErr()
			arg = &node{kind: nInvalid, start: start, end: start}
		}
		return &node{kind: nUnary, start: start, end: arg.end, kids: []*node{arg}}
	case p.cur.is("await"):
		return p.parseAwaitExpr(-1)
	}
	e := p.parseLhsExpr()
	if e.kind == nArrow && !e.paren {
		return e
	}
	if p.cur.nl {
		return e
	}
	if p.cur.kind == tPlusPlus || p.cur.kind == tMinusMinus {
		p.bump()
		return &node{kind: nUpdate, start: e.start, end: p.prevEnd, kids: []*node{e}}
	}
	return e
}

// parseAwaitExpr is parse_await_expr; awaitStart is the start of an `await`
// already eaten, -1 when the current token is `await`.
func (p *parser) parseAwaitExpr(awaitStart int) *node {
	start := awaitStart
	if awaitStart < 0 {
		start = p.cur.start
		p.bump()
	}
	if p.cur.kind == tAsterisk {
		p.fail()
	}
	if p.ctx&cInAsync == 0 && (p.isGeneralSemi() || p.cur.kind == tRParen || p.cur.kind == tRBracket || p.cur.kind == tComma) {
		// InvalidIdentInAsync is a recoverable error.
		end := p.prevEnd
		p.emitErr()
		return &node{kind: nIdent, start: start, end: end, sym: "await"}
	}
	if p.ctx&cInFunction != 0 && p.ctx&cInAsync == 0 {
		p.emitErr()
	}
	if p.ctx&cInParameters != 0 && p.ctx&cInFunction == 0 {
		p.emitErr()
	}
	arg := p.parseUnaryExpr()
	return &node{kind: nAwait, start: start, end: p.prevEnd, kids: []*node{arg}}
}

// parseYieldExpr is parse_yield_expr.
func (p *parser) parseYieldExpr() *node {
	start := p.cur.start
	p.bump()
	if p.ctx&cInParameters != 0 && p.ctx&cInFunction == 0 {
		p.fail()
	}
	k := p.cur.kind
	if p.isGeneralSemi() || (k != tLt && k != tAsterisk && k != tSlash && k != tDivEq && !p.cur.startsExpr()) {
		return &node{kind: nYield, start: start, end: p.prevEnd}
	}
	p.eat(tAsterisk)
	arg := p.parseAssignmentExpr()
	return &node{kind: nYield, start: start, end: p.prevEnd, kids: []*node{arg}}
}

// parseLhsExpr is parse_lhs_expr.
func (p *parser) parseLhsExpr() *node {
	start := p.cur.start
	if p.cur.is("super") {
		p.bump()
		return p.parseSuperSubscripts(start, false)
	}
	if p.cur.is("import") {
		p.bump()
		return p.parseDynamicImportOrImportMeta(start, false)
	}
	callee := p.parseMemberExprOrNewExpr(true)
	if callee.kind == nArrow && !callee.paren {
		return callee
	}
	if callee.kind == nNew && !callee.hasArgs {
		return callee
	}
	if p.cur.kind != tLParen {
		return callee
	}
	args := p.parseArgs()
	call := &node{kind: nCall, start: start, end: p.prevEnd, kids: append([]*node{callee}, args...)}
	if callee.kind == nOptChain && !callee.paren {
		call = &node{kind: nOptChain, start: start, end: p.prevEnd, kids: []*node{call}}
	}
	return p.parseSubscripts(call, false, false)
}

// parseArgs is parse_args.
func (p *parser) parseArgs() []*node {
	p.expect(tLParen)
	var args []*node
	first := true
	for p.cur.kind != tRParen {
		if first {
			first = false
		} else {
			p.expect(tComma)
			if p.cur.kind == tRParen {
				break
			}
		}
		args = append(args, p.allowIn(p.parseExprOrSpread))
	}
	p.expect(tRParen)
	return args
}

// parseSubscripts is parse_subscripts for an expression callee.
func (p *parser) parseSubscripts(e *node, noCall, noComputedMember bool) *node {
	for {
		next, more := p.parseSubscript(e.start, e, noCall, noComputedMember)
		if !more {
			return next
		}
		e = next
	}
}

func isOptChain(e *node) bool { return e.kind == nOptChain && !e.paren }

// parseSubscript is parse_subscript.
func (p *parser) parseSubscript(start int, callee *node, noCall, noComputedMember bool) (*node, bool) {
	questionDot := false
	if p.cur.kind == tQuestion && p.peek().kind == tDot {
		p.bump()
		p.bump()
		questionDot = true
	}
	wrap := func(e *node) *node {
		if isOptChain(callee) || questionDot {
			return &node{kind: nOptChain, start: start, end: p.prevEnd, optional: questionDot, kids: []*node{e}}
		}
		return e
	}
	if !noComputedMember && p.eat(tLBracket) {
		prop := p.allowIn(p.parseExpr)
		p.expect(tRBracket)
		m := &node{kind: nMember, start: callee.start, end: p.prevEnd, left: callee, prop: prop, computed: true,
			kids: []*node{callee, prop}}
		return wrap(m), true
	}
	if p.cur.kind == tLParen && (!noCall || questionDot) {
		args := p.parseArgs()
		call := &node{kind: nCall, start: start, end: p.prevEnd, kids: append([]*node{callee}, args...)}
		return wrap(call), true
	}
	if questionDot || p.eat(tDot) {
		prop := p.parseMaybePrivateName()
		m := &node{kind: nMember, start: callee.start, end: p.prevEnd, left: callee, prop: prop, kids: []*node{callee}}
		return wrap(m), true
	}
	if p.cur.kind == tTplHead || p.cur.kind == tNoSubTpl {
		return p.parseTaggedTpl(callee), true
	}
	return callee, false
}

// parseMaybePrivateName is parse_maybe_private_name.
func (p *parser) parseMaybePrivateName() *node {
	if p.cur.kind == tHash {
		return p.parsePrivateName()
	}
	return p.parseIdentName()
}

// parseSuperSubscripts is parse_subscripts for a `super` callee, with
// parse_subscript_super.
func (p *parser) parseSuperSubscripts(start int, noCall bool) *node {
	var e *node
	switch {
	case p.cur.kind == tLBracket:
		p.bump()
		prop := p.allowIn(p.parseExpr)
		p.expect(tRBracket)
		if p.ctx&cAllowDirectSuper == 0 {
			p.fail()
		}
		e = &node{kind: nSuperProp, start: start, end: p.prevEnd, kids: []*node{prop}}
	case p.cur.kind == tLParen && !noCall:
		args := p.parseArgs()
		e = &node{kind: nCall, start: start, end: p.prevEnd, kids: args}
	case p.cur.kind == tDot:
		p.bump()
		prop := p.parseMaybePrivateName()
		if p.ctx&cAllowDirectSuper == 0 || prop.kind == nPrivateName {
			p.fail()
		}
		e = &node{kind: nSuperProp, start: start, end: p.prevEnd}
	default:
		p.fail()
	}
	return p.parseSubscripts(e, noCall, false)
}

// parseDynamicImportOrImportMeta is parse_dynamic_import_or_import_meta,
// after `import`.
func (p *parser) parseDynamicImportOrImportMeta(start int, noCall bool) *node {
	if p.eat(tDot) {
		switch p.parseIdentName().sym {
		case "meta":
			return p.parseSubscripts(&node{kind: nMetaProp, start: start, end: p.prevEnd}, noCall, false)
		case "defer", "source":
		default:
			p.fail()
		}
	}
	// parse_subscript_import_call
	if p.cur.kind != tLParen {
		p.fail()
	}
	args := p.parseArgs()
	return p.parseSubscripts(&node{kind: nCall, start: start, end: p.prevEnd, kids: args}, false, false)
}

// parseMemberExprOrNewExpr is parse_member_expr_or_new_expr.
func (p *parser) parseMemberExprOrNewExpr(isNew bool) *node {
	start := p.cur.start
	if p.eatKw("new") {
		if p.eat(tDot) {
			if p.eatKw("target") {
				return p.parseSubscripts(&node{kind: nMetaProp, start: start, end: p.prevEnd}, true, false)
			}
			p.fail()
		}
		callee := p.parseMemberExprOrNewExpr(isNew)
		if callee.kind == nArrow && !callee.paren {
			return callee
		}
		if isNew && !callee.paren {
			if callee.kind == nOptChain && callee.optional {
				p.fail()
			}
			if callee.kind == nMember && callee.left.kind == nOptChain && !callee.left.paren && callee.left.optional {
				p.fail()
			}
		}
		if !isNew || p.cur.kind == tLParen {
			args := p.parseArgs()
			ne := &node{kind: nNew, start: start, end: p.prevEnd, hasArgs: true, kids: append([]*node{callee}, args...)}
			return p.parseSubscripts(ne, true, false)
		}
		return &node{kind: nNew, start: start, end: p.prevEnd, kids: []*node{callee}}
	}
	if p.eatKw("super") {
		return p.parseSuperSubscripts(start, true)
	}
	if p.eatKw("import") {
		return p.parseDynamicImportOrImportMeta(start, true)
	}
	obj := p.parsePrimaryExpr()
	if obj.kind == nArrow && !obj.paren {
		return obj
	}
	return p.parseSubscripts(obj, true, false)
}

// parsePrimaryExpr is parse_primary_expr.
func (p *parser) parsePrimaryExpr() *node {
	start := p.cur.start
	canBeArrow := p.potentialArrowStart == start
	t := &p.cur
	switch t.kind {
	case tWord:
		switch t.kw {
		case "this":
			p.bump()
			return &node{kind: nThis, start: start, end: p.prevEnd}
		case "async":
			if e := p.tryParseAsyncStart(canBeArrow); e != nil {
				return e
			}
		case "function":
			return p.parseFnExpr(-1)
		case "null", "true", "false":
			return p.parseLit()
		}
	case tLBracket:
		return p.parseArrayLit()
	case tLBrace:
		return p.parseObjectExpr()
	case tNum, tBigInt, tStr:
		return p.parseLit()
	case tSlash, tDivEq:
		if e := p.tryParseRegexp(start); e != nil {
			return e
		}
	case tLParen:
		return p.parseParenExprOrArrowFn(canBeArrow, -1)
	case tNoSubTpl:
		return p.parseNoSubTpl(false)
	case tTplHead:
		return p.parseTpl(false)
	}
	return p.parsePrimaryExprRest(start, canBeArrow)
}

// parseLit is parse_lit.
func (p *parser) parseLit() *node {
	t := p.cur
	lit := &litValue{}
	switch {
	case t.is("null"):
		lit.kind = litNull
	case t.is("true"), t.is("false"):
		lit.kind = litBool
		lit.str = t.kw
	case t.kind == tStr:
		lit.kind, lit.str = litStr, t.word
	case t.kind == tNum:
		lit.kind, lit.num = litNum, t.num
	case t.kind == tBigInt:
		lit.kind, lit.str = litBigInt, t.word
	default:
		p.fail()
	}
	p.bump()
	return &node{kind: nLit, start: t.start, end: t.end, lit: lit}
}

// tryParseRegexp is try_parse_regexp: the parser rescans a `/` or `/=` as a
// regular expression.
func (p *parser) tryParseRegexp(start int) *node {
	p.lx.nextRegexp = start
	p.next = nil
	p.bump()
	if p.cur.kind != tRegex {
		return nil
	}
	p.lx.nextRegexp = -1
	t := p.cur
	p.bump()
	// Unknown and duplicated flags are recoverable errors.
	return &node{kind: nLit, start: start, end: p.prevEnd, lit: &litValue{kind: litRegex, str: t.word, flags: t.flags}}
}

// tryParseAsyncStart is try_parse_async_start.
func (p *parser) tryParseAsyncStart(canBeArrow bool) *node {
	if p.peek().is("function") && !p.linebreakBeforePeeked() {
		asyncStart := p.cur.start
		p.bump()
		return p.parseFnExpr(asyncStart)
	}
	if canBeArrow && p.peek().kind == tLParen && !p.linebreakBeforePeeked() {
		asyncStart := p.cur.start
		p.bump()
		return p.parseParenExprOrArrowFn(canBeArrow, asyncStart)
	}
	return nil
}

// parsePrimaryExprRest is parse_primary_expr_rest.
func (p *parser) parsePrimaryExprRest(start int, canBeArrow bool) *node {
	t := p.cur
	switch {
	case t.is("class"):
		class, ident := p.parseClass(start, false)
		return &node{kind: nClassExpr, start: start, end: p.prevEnd, name: ident, kids: []*node{class}}
	case t.is("let"):
		id := p.parseIdent(p.ctx&cInGenerator == 0, p.ctx&cInAsync == 0)
		return p.tryParseArrowExpr(start, id, false, canBeArrow)
	case t.kind == tHash:
		p.bump()
		id := p.parseIdentName()
		return &node{kind: nPrivateName, start: start, end: p.prevEnd, sym: id.sym}
	case t.kind == tWord && t.kw == "":
		p.bump()
		id := &node{kind: nIdent, start: t.start, end: t.end, sym: t.word}
		return p.tryParseArrowExpr(start, id, false, canBeArrow)
	case t.isIdentRef():
		p.bump()
		id := &node{kind: nIdent, start: t.start, end: t.end, sym: t.word}
		return p.tryParseArrowExpr(start, id, t.kw == "async", canBeArrow)
	}
	p.fail()
	return nil
}

// tryParseArrowExpr is the try_parse_arrow_expr closure of
// parse_primary_expr_rest: `x => ...` and `async x => ...`.
func (p *parser) tryParseArrowExpr(start int, id *node, idIsAsync, canBeArrow bool) *node {
	if !canBeArrow || p.cur.nl {
		return id
	}
	if idIsAsync && p.cur.isIdentRef() {
		if p.ctx&cForLoopInit != 0 && p.cur.is("of") && p.peek().kind != tArrow {
			if p.ctx&cForAwaitLoopInit == 0 {
				p.emitErr()
			}
			return id
		}
		param := p.parseBindingIdent(false)
		p.expect(tArrow)
		body := p.parseFnBlockOrExprBody(true)
		return &node{kind: nArrow, start: start, end: p.prevEnd, kids: []*node{param, body}}
	}
	if p.eat(tArrow) {
		body := p.parseFnBlockOrExprBody(false)
		return &node{kind: nArrow, start: start, end: p.prevEnd, kids: []*node{id, body}}
	}
	return id
}

// parseArrayLit is parse_array_lit.
func (p *parser) parseArrayLit() *node {
	start := p.cur.start
	p.bump()
	n := &node{kind: nArray, start: start}
	for p.cur.kind != tRBracket {
		if p.cur.kind == tComma {
			p.bump()
			n.kids = append(n.kids, nil)
			continue
		}
		n.kids = append(n.kids, p.allowIn(p.parseExprOrSpread))
		if p.cur.kind != tRBracket {
			p.expect(tComma)
		}
	}
	p.expect(tRBracket)
	n.end = p.prevEnd
	return n
}

// parseObjectExpr is parse_object_expr.
func (p *parser) parseObjectExpr() *node {
	start := p.cur.start
	p.bump()
	n := &node{kind: nObject, start: start}
	for !p.eat(tRBrace) {
		n.kids = append(n.kids, p.parseExprObjectProp())
		if p.cur.kind != tRBrace {
			p.expect(tComma)
		}
	}
	n.end = p.prevEnd
	return n
}

// parseExprObjectProp is parse_expr_object_prop.
func (p *parser) parseExprObjectProp() *node {
	start := p.cur.start
	if p.eat(tDotDotDot) {
		e := p.allowIn(p.parseAssignmentExpr)
		return &node{kind: nSpread, start: start, end: e.end, kids: []*node{e}}
	}
	method := func(key *propKey, isAsync, isGen bool) *node {
		fn := p.with(cAllowDirectSuper, cInClassField, func() *node {
			return p.parseFnArgsBody(start, isAsync, isGen, p.parseFormalParams)
		})
		return &node{kind: nMethodProp, key: key, kids: []*node{key.expr, fn}}
	}
	if p.eat(tAsterisk) {
		return method(p.parsePropName(), false, true)
	}
	key := p.parsePropName()
	if p.eat(tColon) {
		v := p.allowIn(p.parseAssignmentExpr)
		return &node{kind: nKeyValueProp, key: key, kids: []*node{key.expr, v}}
	}
	if p.cur.kind == tLParen {
		return method(key, false, false)
	}
	if key.kind != pkIdent {
		p.fail()
	}
	if p.eat(tQuestion) {
		p.emitErr()
	}
	if k := p.cur.kind; k == tEq || k == tComma || k == tRBrace {
		ident := &node{kind: nIdent, start: key.start, end: key.end, sym: key.sym}
		if p.eat(tEq) {
			v := p.allowIn(p.parseAssignmentExpr)
			return &node{kind: nAssignProp, start: start, end: p.prevEnd, key: key, kids: []*node{ident, v}}
		}
		return &node{kind: nShorthandProp, key: key, kids: []*node{ident}}
	}
	switch key.sym {
	case "get", "set", "async":
	default:
		p.fail()
	}
	isGen := key.sym == "async" && p.eat(tAsterisk)
	key2 := p.parsePropName()
	if key.sym == "async" {
		return method(key2, true, isGen)
	}
	fn := p.with(cAllowDirectSuper, cInClassField, func() *node {
		return p.parseFnArgsBody(start, false, false, p.parseFormalParams)
	})
	params, body := fn.kids[:len(fn.kids)-1], fn.kids[len(fn.kids)-1]
	if key.sym == "get" {
		// GetterProp keeps no parameter.
		return &node{kind: nGetterProp, start: start, end: p.prevEnd, key: key2, kids: []*node{key2.expr, body}}
	}
	// SetterProp keeps its first two parameters as this_param and param.
	kids := []*node{key2.expr}
	switch {
	case len(params) >= 2:
		kids = append(kids, params[0], params[1])
	case len(params) == 1:
		kids = append(kids, params[0])
	default:
		p.emitErr()
	}
	return &node{kind: nSetterProp, start: start, end: p.prevEnd, key: key2, kids: append(kids, body)}
}

// parseNoSubTpl is parse_no_substitution_template_literal.
func (p *parser) parseNoSubTpl(tagged bool) *node {
	t := p.cur
	if t.badCooked && !tagged {
		p.fail()
	}
	p.bump()
	return &node{kind: nTpl, start: t.start, end: t.end}
}

// parseTpl is parse_tpl with parse_tpl_elements.
func (p *parser) parseTpl(tagged bool) *node {
	n := &node{kind: nTpl, start: p.cur.start}
	if p.cur.badCooked && !tagged {
		p.fail()
	}
	p.bump()
	for {
		n.kids = append(n.kids, p.allowIn(p.parseExpr))
		// parse_tpl_element
		if p.cur.kind == tRBrace {
			p.next = nil
			p.cur = p.lx.rescanTemplate(p.cur.start)
		}
		switch p.cur.kind {
		case tTplMiddle, tTplTail:
			t := p.cur
			p.bump()
			if t.badCooked && !tagged {
				panic(parseFail{})
			}
			if t.kind == tTplTail {
				n.end = p.prevEnd
				return n
			}
		case tError:
			p.bump()
			panic(parseFail{})
		default:
			p.fail()
		}
	}
}

// parseTaggedTpl is parse_tagged_tpl.
func (p *parser) parseTaggedTpl(tag *node) *node {
	var tpl *node
	if p.cur.kind == tNoSubTpl {
		tpl = p.parseNoSubTpl(true)
	} else {
		tpl = p.parseTpl(true)
	}
	return &node{kind: nTaggedTpl, start: tag.start, end: p.prevEnd, kids: []*node{tag, tpl}}
}

// parseParenExprOrArrowFn is parse_paren_expr_or_arrow_fn; asyncStart is the
// start of an eaten `async`, -1 without.
func (p *parser) parseParenExprOrArrowFn(canBeArrow bool, asyncStart int) *node {
	exprStart := p.cur.start
	if asyncStart >= 0 {
		exprStart = asyncStart
	}
	items := p.allowIn(func() *node { return &node{kids: p.parseArgsOrPats()} }).kids
	if p.cur.kind == tArrow {
		if p.cur.nl || !canBeArrow {
			p.fail()
		}
		p.bump()
		params := p.parseParenItemsAsParams(items)
		body := p.parseFnBlockOrExprBody(asyncStart >= 0)
		arrow := &node{kind: nArrow, start: exprStart, end: p.prevEnd, kids: append(params, body)}
		if body.block && p.cur.kind.isBinOp() {
			p.emitErr()
			e := p.parseBinOpRecursively(arrow, 0)
			if !p.isGeneralSemi() {
				p.emitErr()
			}
			return e
		}
		return arrow
	}
	for _, item := range items {
		if item.kind == nObject && !item.paren {
			for _, prop := range item.kids {
				if prop.kind == nAssignProp {
					p.emitErr()
				}
			}
		}
	}
	if asyncStart >= 0 {
		callee := &node{kind: nIdent, start: asyncStart, end: asyncStart + 5, sym: "async"}
		return &node{kind: nCall, start: asyncStart, end: p.prevEnd, kids: append([]*node{callee}, items...)}
	}
	if len(items) == 0 {
		p.fail()
	}
	for _, item := range items {
		if item.kind == nSpread {
			p.fail()
		}
	}
	var inner *node
	if len(items) == 1 {
		inner = items[0]
	} else {
		inner = &node{kind: nSeq, start: items[0].start, end: items[len(items)-1].end, kids: items}
	}
	// A ParenExpr is its expression marked paren: the tree has no node for
	// it, and the tests of swc that look through it are the ones that test
	// paren.
	return parenthesize(inner, exprStart, p.prevEnd)
}

// parseArgsOrPats is parse_args_or_pats, with its quirk: an item that is an
// identifier followed by `=>` (on a new line, so the item is not an arrow
// function already) makes an arrow function of all the items so far.
func (p *parser) parseArgsOrPats() []*node {
	p.expect(tLParen)
	var items []*node
	for p.cur.kind != tRParen {
		start := p.cur.start
		p.potentialArrowStart = start
		arg := p.allowIn(p.parseExprOrSpread)
		items = append(items, arg)
		if p.eat(tArrow) {
			first := items[0]
			if first.kind == nSpread {
				first = first.kids[0]
			}
			if first.kind == nIdent && !first.paren {
				params := p.parseParenItemsAsParams(items)
				body := p.parseFnBlockOrExprBody(false)
				items = append(items, &node{kind: nArrow, start: start, end: p.prevEnd, kids: append(params, body)})
			}
		}
		if p.cur.kind != tRParen {
			p.expect(tComma)
		}
	}
	p.expect(tRParen)
	return items
}

// parseParenItemsAsParams is parse_paren_items_as_params.
func (p *parser) parseParenItemsAsParams(items []*node) []*node {
	var params []*node
	for i, item := range items {
		last := i == len(items)-1
		if item.kind == nSpread {
			if !last {
				// TS1014 is a recoverable error that drops the item.
				p.emitErr()
				continue
			}
			params = append(params, &node{kind: nRestPat, kids: []*node{p.reparseExprAsPat(patBinding, item.kids[0])}})
			continue
		}
		params = append(params, p.reparseExprAsPat(patBinding, item))
	}
	return params
}

// --- Patterns (parser/pat.rs) ---

// patType is PatType.
type patType uint8

const (
	patBinding patType = iota
	patBindingElem
	patAssign
	patAssignElem
)

func (t patType) element() patType {
	if t == patBinding || t == patBindingElem {
		return patBindingElem
	}
	return patAssignElem
}

// invalidPat is Pat::Invalid: what swc makes of an expression that is not a
// pattern, a recoverable error. The expression leaves the tree.
func invalidPat(e *node) *node { return &node{kind: nInvalid, start: e.start, end: e.end} }

// reparseExprAsPat is reparse_expr_as_pat with reparse_expr_as_pat_inner. It
// makes new nodes for the parts that become patterns and leaves e as it is,
// as swc works on a clone where it matters.
func (p *parser) reparseExprAsPat(t patType, e *node) *node {
	if e.kind == nInvalid {
		return e
	}
	if t == patAssign && e.kind != nObject && e.kind != nArray {
		// Pat::Expr, or Pat::Ident
		return e
	}
	if t == patAssignElem {
		switch e.kind {
		case nArray, nObject, nAssign:
		case nMember, nSuperProp, nCall, nNew, nLit, nIdent, nFnExpr, nClassExpr, nParen, nTpl:
			// NotSimpleAssign is a recoverable error.
			return e
		default:
			p.emitErr()
		}
	}
	switch e.kind {
	case nParen:
		p.emitErr()
		return invalidPat(e)
	case nAssign:
		if e.op != tEq {
			p.emitErr()
			return invalidPat(e)
		}
		left := e.left
		if left.kind != nObjectPat && left.kind != nArrayPat {
			left = p.reparseExprAsPat(t, left)
		}
		return &node{kind: nAssignPat, start: e.start, end: e.end, kids: []*node{left, e.kids[1]}}
	case nObject:
		out := &node{kind: nObjectPat, start: e.start, end: e.end}
		for i, prop := range e.kids {
			switch prop.kind {
			case nShorthandProp:
				out.kids = append(out.kids, &node{kind: nAssignPatProp, key: prop.key, kids: []*node{nil}})
			case nKeyValueProp:
				v := p.reparseExprAsPat(t.element(), prop.kids[1])
				out.kids = append(out.kids, &node{kind: nKeyValuePatProp, key: prop.key, kids: []*node{prop.kids[0], v}})
			case nAssignProp:
				out.kids = append(out.kids, &node{kind: nAssignPatProp, key: prop.key, kids: []*node{prop.kids[1]}})
			case nSpread:
				if i != len(e.kids)-1 {
					p.emitErr()
				}
				arg := prop.kids[0]
				var pat *node
				if et := t.element(); et == patBindingElem {
					if arg.kind == nIdent && !arg.paren {
						pat = arg
					} else {
						p.emitErr()
						pat = invalidPat(arg)
					}
				} else {
					pat = p.reparseExprAsPat(et, arg)
				}
				if pat.kind == nAssignPat {
					p.emitErr()
				}
				out.kids = append(out.kids, &node{kind: nRestPat, kids: []*node{pat}})
			default:
				// InvalidPat on a method, getter, or setter.
				p.fail()
			}
		}
		return out
	case nIdent:
		return e
	case nArray:
		out := &node{kind: nArrayPat, start: e.start, end: e.end}
		elems := e.kids
		if len(elems) == 0 {
			return out
		}
		trailing := 0
		for i := len(elems) - 1; i >= 0 && elems[i] == nil; i-- {
			trailing++
		}
		restNotAllowed := len(elems) - 1
		if trailing != 0 {
			restNotAllowed = len(elems) - trailing
		}
		for _, el := range elems[:restNotAllowed] {
			switch {
			case el == nil:
				out.kids = append(out.kids, nil)
			case el.kind == nSpread:
				// NonLastRestParam is a recoverable error that drops the
				// element.
				p.emitErr()
			default:
				out.kids = append(out.kids, p.reparseExprAsPat(t.element(), el))
			}
		}
		if trailing == 0 {
			el := elems[len(elems)-1]
			if el.kind == nSpread {
				if el.kids[0].kind == nAssign && !el.kids[0].paren {
					p.emitErr()
				}
				out.kids = append(out.kids, &node{kind: nRestPat, kids: []*node{p.reparseExprAsPat(t.element(), el.kids[0])}})
			} else {
				out.kids = append(out.kids, p.reparseExprAsPat(t.element(), el))
			}
		}
		return out
	}
	p.emitErr()
	return invalidPat(e)
}

// rescanTemplate is rescan_template_token from the `}` at start that ends a
// substitution.
func (l *jsLexer) rescanTemplate(start int) (t jsToken) {
	l.pos = start
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(lexFail); !ok {
				panic(r)
			}
			t = jsToken{kind: tError}
		}
		t.start, t.end, t.nl = start+1, l.pos, l.hadLineBreak
	}()
	return l.scanTemplate(false)
}
