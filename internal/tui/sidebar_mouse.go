package tui

import tea "github.com/charmbracelet/bubbletea"

// Sidebar pointer interaction.
//
// Hit testing reuses the exact frame the renderer paints: workspaceSidebarFrame
// accounts for the sidebar's column offset, header rows, reserved bottom tail,
// dynamic expansion height, and the retry glyph column. Expansion toggles use
// the row's text area; the dedicated retry glyph is a separate region, so
// reading or collapsing an item can never fire a retry.

// handleSidebarMouse routes a non-wheel pointer event that belongs to the
// sidebar. It reports whether the event was consumed and returns the command
// for a retry trigger.
func (p *Program) handleSidebarMouse(m tea.MouseMsg) (bool, tea.Cmd) {
	if !p.mouseReporting || p.wizard != nil || p.live != nil {
		return false, nil
	}
	layout := ComputeWorkspaceLayout(p.state)
	if !layout.Sidebar {
		p.setSidebarHover(0)
		return false, nil
	}
	// Hover previews disclosure only for button-less motion; a drag that
	// started in the transcript must keep its selection semantics.
	if m.Action == tea.MouseActionMotion && m.Button == tea.MouseButtonNone && p.drag == nil {
		hit, ok := sidebarHitAt(p.state, layout, m.X, m.Y)
		target := 0
		if ok {
			switch hit.Kind {
			case sidebarHitObjective, sidebarHitRetryTask:
				target = -1
			case sidebarHitItem, sidebarHitRetryItem:
				target = hit.Item + 1
			}
		}
		p.setSidebarHover(target)
		if ok || sidebarContains(layout, m.X, m.Y) {
			return true, nil
		}
		return false, nil
	}
	if !sidebarContains(layout, m.X, m.Y) {
		return false, nil
	}
	switch m.Action {
	case tea.MouseActionPress:
		if m.Button != tea.MouseButtonLeft {
			return true, nil
		}
		hit, ok := sidebarHitAt(p.state, layout, m.X, m.Y)
		if !ok {
			p.state.Selection = nil
			return true, nil
		}
		switch hit.Kind {
		case sidebarHitObjective, sidebarHitItem:
			p.state.Apply(TaskSidebarToggled{Item: hit.Item})
			return true, nil
		case sidebarHitRetryTask, sidebarHitRetryItem:
			return true, p.retryTaskFromSidebar(hit.Item)
		}
		return true, nil
	case tea.MouseActionRelease:
		return true, nil
	case tea.MouseActionMotion:
		// A drag or motion inside the rail never falls through to transcript
		// selection on the same terminal row.
		return true, nil
	}
	return true, nil
}

// sidebarContains reports whether a terminal cell falls inside the painted
// right rail body (excluding the divider and the title/separator rows).
func sidebarContains(layout Layout, x, y int) bool {
	if !layout.Sidebar {
		return false
	}
	startX := layout.MainWidth + 1
	if x < startX || x >= startX+layout.SidebarWidth {
		return false
	}
	return y >= layout.HeaderLines && y < layout.Height
}

// sidebarHitAt resolves a terminal cell to one sidebar hit region.
func sidebarHitAt(state State, layout Layout, x, y int) (sidebarHit, bool) {
	if !sidebarContains(layout, x, y) {
		return sidebarHit{}, false
	}
	frame := workspaceSidebarFrame(state, PaletteFor(state.Theme), layout)
	row := y - layout.HeaderLines
	col := x - (layout.MainWidth + 1)
	for _, hit := range frame.hits {
		if hit.Row == row && col >= hit.ColStart && col < hit.ColEnd {
			return hit, true
		}
	}
	return sidebarHit{}, false
}

// setSidebarHover updates the transient hover disclosure only when the target
// changes, so motion across a row cannot cause needless repaint churn.
func (p *Program) setSidebarHover(target int) {
	current := 0
	if p.state.TaskRailHoverObjective {
		current = -1
	} else if p.state.TaskHoverItem > 0 {
		current = p.state.TaskHoverItem
	}
	if current == target {
		return
	}
	p.state.Apply(TaskSidebarHover{Target: target})
}

// retryTaskFromSidebar triggers the existing retry path for the selected
// failed, reviewed, paused, or stalled task/todo target. The item index names
// the intended target for hit-test separation; task retry re-sends the latest
// prompt and resumes a parked task through the canonical retry semantics.
func (p *Program) retryTaskFromSidebar(_ int) tea.Cmd {
	return p.retryLast()
}
