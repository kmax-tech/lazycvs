package tui

import (
	"fmt"
)

// A start action is what `lazycvs -action <name> [path]` does right
// after the TUI is up, so a launcher (a file manager, an editor) can
// offer "update this directory" as one keypress and still leave every
// cvs decision to lazycvs:
//
//	update        what the `u` key does on a directory: dry run for the
//	              path, then the update review in the main view (see
//	              updatereview.go)
//	force-update  the force-update confirmation for the path (the `U` key)
type StartAction string

const (
	StartActionNone        StartAction = ""
	StartActionUpdate      StartAction = "update"
	StartActionForceUpdate StartAction = "force-update"
)

// ParseStartAction validates the value of the -action flag. The empty
// string is "no action". Returns an error naming the accepted values
// for anything else.
func ParseStartAction(name string) (StartAction, error) {
	switch a := StartAction(name); a {
	case StartActionNone, StartActionUpdate, StartActionForceUpdate:
		return a, nil
	}
	return StartActionNone, fmt.Errorf("unknown action %q (want %q or %q)",
		name, StartActionUpdate, StartActionForceUpdate)
}

// WithStartAction returns the app set up to run action on target once
// it starts. target is relative to the working copy; "" means the
// working copy itself.
func (m App) WithStartAction(action StartAction, target string) App {
	if target == "" {
		target = "."
	}
	m.startAction = action
	m.startTarget = target
	return m
}

// startActionMsg is sent once from Init when a start action is set.
type startActionMsg struct{}
