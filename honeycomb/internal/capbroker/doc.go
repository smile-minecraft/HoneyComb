// Package capbroker implements HoneyComb's centralized MCP capability broker.
//
// The broker owns one shared connection pool to every configured upstream MCP
// server, hands each agent session its own short-lived virtual MCP endpoint,
// and enforces capability policy at the protocol layer: tools that a session
// must not see are absent from tools/list, and tools that a session must not
// run are refused in tools/call no matter what the model was told in a prompt.
//
// The package contains pure Go standard library code. It performs no subprocess
// management and no network dialing of its own: transports are injected through
// the Launcher factory and the HTTP surface is a standard http.Handler meant to
// be bound to 127.0.0.1 by the runtime layer.
package capbroker
