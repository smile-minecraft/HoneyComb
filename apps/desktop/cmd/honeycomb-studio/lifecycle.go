package main

// watchLifecycle tells the model when its window leaves the screen and when it
// comes back, so a window hidden to the menu bar or minimized works in the
// background: it animates nothing, paints nothing, and keeps its timer for the
// work that still has to happen, as giving back the web view of a page nothing
// looks at any more (Model.SweepIdle).
func (w *studioWindow) watchLifecycle() {
	model := w.model
	model.SetDormant(!w.window.IsVisible() || w.window.IsMinimized())
	w.window.OnMinimize(func() { model.SetDormant(true) })
	w.window.OnRestore(func() { model.SetDormant(false) })
	w.window.OnHide(func() { model.SetDormant(true) })
	w.window.OnShow(func() { model.SetDormant(false) })
}
