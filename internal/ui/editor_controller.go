package ui

import (
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// EditorController is the sole authorized mutator for programmatic editor
// selections, pairing st.Select with st.Refresh (Pitfall 3 guardrail).
type EditorController struct {
	state *editor.State
}

// NewEditorController wraps st in an EditorController.
func NewEditorController(st *editor.State) *EditorController {
	return &EditorController{state: st}
}

// Bind rebinds the controller to a new *editor.State.
func (c *EditorController) Bind(st *editor.State) {
	c.state = st
}

// State returns the underlying *editor.State.
func (c *EditorController) State() *editor.State {
	return c.state
}

// SelectAndRefresh clamps [start, end] to UTF-8 rune boundaries within the
// buffer length, applies the selection via st.Select, and immediately calls
// st.Refresh() so reactive readers and LivePreview Effect listeners stay synchronized.
func (c *EditorController) SelectAndRefresh(start, end int) {
	if c == nil || c.state == nil {
		return
	}
	st := c.state
	if st.Buffer != nil {
		start = clampUTF8Offset(st.Buffer, start)
		end = clampUTF8Offset(st.Buffer, end)
	} else {
		start = max(0, start)
		end = max(0, end)
	}
	st.Select(start, end)
	st.Refresh()
}

// MoveCaretAndRefresh collapses the caret to offset and refreshes state.
func (c *EditorController) MoveCaretAndRefresh(offset int) {
	c.SelectAndRefresh(offset, offset)
}

// InsertAtSelectionAndRefresh inserts text at the active selection via st.Insert
// and refreshes editor state so reactive listeners stay synchronized.
func (c *EditorController) InsertAtSelectionAndRefresh(text string) bool {
	if c == nil || c.state == nil {
		return false
	}
	st := c.state
	buf := st.Buffer
	var beforeVer uint64
	if buf != nil {
		beforeVer = buf.Version()
	}
	if text != "" {
		st.Insert(text)
	}
	st.Refresh()
	return buf != nil && buf.Version() != beforeVer
}

// Selection returns the active selection range.
func (c *EditorController) Selection() editor.Selection {
	if c == nil || c.state == nil {
		return editor.Selection{}
	}
	return c.state.Selection()
}

// CursorPos returns the 0-based line and column of the primary caret.
func (c *EditorController) CursorPos() editor.Pos {
	if c == nil || c.state == nil {
		return editor.Pos{}
	}
	return c.state.CursorPos()
}

// SelectionLen returns the absolute byte length of the active selection.
func (c *EditorController) SelectionLen() int {
	sel := c.Selection()
	d := sel.Head - sel.Anchor
	if d < 0 {
		return -d
	}
	return d
}

// CaretRect returns the editor-local logical caret rectangle for the primary
// cursor in DIPs, or (ui.Rect{}, false) when unbound or hidden.
func (c *EditorController) CaretRect() (ui.Rect, bool) {
	if c == nil || c.state == nil {
		return ui.Rect{}, false
	}
	st := c.state
	off := st.Cursor()
	if st.Buffer != nil {
		off = clampUTF8Offset(st.Buffer, off)
	} else {
		off = max(0, off)
	}
	return st.Rect(off)
}

func clampUTF8Offset(buf *editor.Buffer, off int) int {
	if buf == nil {
		return max(0, off)
	}
	snap := buf.Snapshot()
	n := snap.Len()
	if off <= 0 {
		return 0
	}
	if off >= n {
		return n
	}
	start := max(0, off-3)
	var tmp [4]byte
	k := 0
	want := off + 1 - start
	snap.Chunks(start, off+1, func(chunk string) bool {
		k += copy(tmp[k:], chunk)
		return k < want
	})
	pos := off - start
	for pos > 0 && !utf8.RuneStart(tmp[pos]) {
		pos--
	}
	return start + pos
}

// ScrollToLine scrolls line to the top of the editor viewport and refreshes
// editor state so SetTextInput caret coordinates stay synchronized.
func (c *EditorController) ScrollToLine(line int) {
	if c == nil || c.state == nil {
		return
	}
	c.state.ScrollTo(max(0, line))
	c.state.Refresh()
}

// Refresh flushes pending editor layout/reactive state.
func (c *EditorController) Refresh() {
	if c == nil || c.state == nil {
		return
	}
	c.state.Refresh()
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
