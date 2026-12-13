package doc

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"
)

// InlineCodeSpan describes one inline code span in AST normalized coordinates.
type InlineCodeSpan struct {
	Start int
	End   int
	Ticks int
}

func findCodeInlineInBlock(ast *parser.Document, blockIdx int, src string, byteOff int) (InlineCodeSpan, bool) {
	in := ast.Inlines(blockIdx)
	if len(in) == 0 {
		return InlineCodeSpan{}, false
	}
	var walk func(from, to int) (InlineCodeSpan, bool)
	walk = func(from, to int) (InlineCodeSpan, bool) {
		for k := from; k < to; k = in[k].Next {
			n := in[k]
			if byteOff < n.Start || byteOff > n.End {
				continue
			}
			if n.Kind == parser.Code {
				openEnd := n.Start
				for openEnd < n.End && openEnd < len(src) && src[openEnd] == '`' {
					openEnd++
				}
				ticks := openEnd - n.Start
				if ticks > 0 && n.End-ticks >= openEnd {
					return InlineCodeSpan{
						Start: n.Start,
						End:   n.End,
						Ticks: ticks,
					}, true
				}
			}
			if k+1 < n.Next {
				if hit, ok := walk(k+1, n.Next); ok {
					return hit, true
				}
			}
		}
		return InlineCodeSpan{}, false
	}
	return walk(0, len(in))
}

func findLeafInlineBlock(ast *parser.Document, parent int, byteOff int) int {
	for i := range ast.Children(parent) {
		b := ast.Block(i)
		if byteOff < b.Start || byteOff > b.End {
			continue
		}
		switch b.Kind {
		case parser.CodeBlock, parser.MathBlock, parser.HTMLBlock:
			return -1
		case parser.Paragraph, parser.Heading, parser.TableCell:
			return i
		default:
			if leaf := findLeafInlineBlock(ast, i, byteOff); leaf > 0 {
				return leaf
			}
		}
	}
	return -1
}

// InlineCodeSpanAt returns the inline code span covering byteOff (excluding fenced/raw blocks).
func InlineCodeSpanAt(sess *DocumentSession, byteOff int) (InlineCodeSpan, bool) {
	if sess == nil || sess.Buffer == nil {
		return InlineCodeSpan{}, false
	}
	sess.SyncASTIfNeeded()
	if sess.AST == nil {
		return InlineCodeSpan{}, false
	}
	src := sess.NormalizedSource()
	if byteOff < 0 {
		byteOff = 0
	}
	if byteOff > len(src) {
		byteOff = len(src)
	}

	spans := sess.BlockSpans()
	topAST := -1
	if len(spans) > 0 {
		idx := sort.Search(len(spans), func(i int) bool {
			return spans[i].End > byteOff
		})
		for j := idx; j < len(spans) && spans[j].Start <= byteOff; j++ {
			sp := spans[j]
			if sp.Kind == parser.CodeBlock || sp.Kind == parser.MathBlock || sp.Kind == parser.HTMLBlock {
				continue
			}
			if sp.Kind == parser.Paragraph || sp.Kind == parser.Heading {
				topAST = sp.ASTBlock
				break
			}
			if leaf := findLeafInlineBlock(sess.AST, sp.ASTBlock, byteOff); leaf > 0 {
				topAST = leaf
				break
			}
		}
	} else {
		topAST = findLeafInlineBlock(sess.AST, 0, byteOff)
	}
	if topAST <= 0 {
		return InlineCodeSpan{}, false
	}
	return findCodeInlineInBlock(sess.AST, topAST, src, byteOff)
}

// InsertLiteralBacktickInInlineCode upgrades a single-backtick inline code span at byteOff to a
// CommonMark double-backtick span so the inserted literal backtick does not split the span.
func InsertLiteralBacktickInInlineCode(sess *DocumentSession, byteOff int) (newCaret int, ok bool) {
	sp, found := InlineCodeSpanAt(sess, byteOff)
	if !found || sp.Ticks != 1 || byteOff < sp.Start+1 || byteOff >= sp.End-1 {
		return 0, false
	}
	src := sess.NormalizedSource()
	if sp.End > len(src) || sp.Start < 0 || sp.End-sp.Start < 2 {
		return 0, false
	}
	inner := src[sp.Start+1 : sp.End-1]
	rel := byteOff - (sp.Start + 1)
	newInner := inner[:rel] + "`" + inner[rel:]
	var repl string
	if strings.HasPrefix(newInner, "`") || strings.HasSuffix(newInner, "`") {
		repl = "`` " + newInner + " ``"
		newCaret = sp.Start + 3 + rel + 1
	} else {
		repl = "``" + newInner + "``"
		newCaret = sp.Start + 2 + rel + 1
	}
	if !sess.ApplyEdit(sp.Start, sp.End, repl) {
		return 0, false
	}
	return newCaret, true
}
