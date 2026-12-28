package acp

import (
	"slices"
	"strings"
)

// PiExtensionEnv names the entry through which a profile hands the pi provider
// an extension it has to load.
//
// Pi takes its extensions on the command line, and the ACP client is what starts
// that command, so the profile names the file in its environment and the client
// turns it into the argument. A provider that takes no extension this way never
// gains one by accident: only the pi declaration is read for it.
const PiExtensionEnv = "HONEYCOMB_PI_EXTENSION"

// piProviderID is the one agent whose command line carries extensions.
const piProviderID = "pi"

// providerArgs returns the arguments a provider process is started with: the
// arguments of its own declaration, and the extension a pi profile asks for.
//
// The declaration of every other agent is used exactly as it is written, because
// no other agent was checked to take an extension on its command line. The
// arguments of the declaration are never changed: the result is a new slice.
func providerArgs(caps ProviderCapabilities, profile AgentProfile) []string {
	args := slices.Clone(caps.Args)
	if strings.TrimSpace(caps.ID) != piProviderID {
		return args
	}
	extension := strings.TrimSpace(profile.Env[PiExtensionEnv])
	if extension == "" {
		return args
	}
	return append(args, "--extension", extension)
}
