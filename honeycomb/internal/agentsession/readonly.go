package agentsession

import "github.com/smile-minecraft/HoneyComb/honeycomb/internal/acp"

// rememberReadOnly keeps what the launch of the live process says about
// changing anything.
func (s *session) rememberReadOnly(readOnly bool) {
	s.mu.Lock()
	s.readOnly = readOnly
	s.mu.Unlock()
}

// readOnlyLaunch reports whether the conversation that runs may not change
// anything.
func (s *session) readOnlyLaunch() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readOnly
}

// refuseReadOnly answers a permission request of a launch that may not change
// anything. The choice that turns the agent down is the only one it is given,
// so the agent knows what it was told; a request that offers no such choice is
// denied without a word, and nothing is ever approved.
func refuseReadOnly(choices []acp.PermissionChoice) acp.PermissionDecision {
	for _, choice := range choices {
		if choice.Kind == acp.PermissionKindRejectOnce || choice.Kind == acp.PermissionKindRejectAlways {
			return acp.PermissionDecision{OptionID: choice.ID}
		}
	}
	return acp.PermissionDecision{}
}
