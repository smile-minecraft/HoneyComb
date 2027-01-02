package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/agentsession"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/capbroker"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/daemonlog"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/gateway"
	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/mcpstdio"
	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// capCommand turns this program into the bridge through which an agent reaches
// the MCP servers of HoneyComb. The daemon tells an agent to start it with a
// session token of its own, and the bridge passes every call on to that daemon
// over its unix socket. No port is opened for it.
const capCommand = "mcp-cap"

// capServerName is the name the agent knows the bridge by.
const capServerName = "honeycomb-cap"

// Variables the daemon gives the bridge through the agent. They are not
// arguments, which every user of the computer can read in the process list.
const (
	capTokenEnv  = "HONEYCOMB_CAP_TOKEN"
	capSocketEnv = "HONEYCOMB_CAP_SOCKET"
)

// capCallTimeout bounds one call of the bridge. A tool of an upstream server may
// work for a long time before it answers.
const capCallTimeout = 12 * time.Minute

// The methods of the local control plane the bridge speaks. They are registered
// on the trusted unix socket alone: the token in their payload is the only thing
// that says which session asks.
const (
	methodCapToolsList = "cap.tools.list"
	methodCapToolsCall = "cap.tools.call"
)

const capInstructions = `These are the tools of HoneyComb: the MCP servers and skills configured on this computer, plus HoneyComb's own tools.
The list of tools can change while you work. When HoneyComb tells you it changed, ask for it again instead of keeping the old one.
A tool whose name begins with the name of a server and two underscores belongs to that server. A tool that writes needs a session that may write: a read-only session is refused.`

// capParams is the payload of every cap method. The token is the only thing
// that says who is asking.
type capParams struct {
	Token string `json:"token"`
}

// capCallParams is the payload of cap.tools.call.
type capCallParams struct {
	Token     string          `json:"token"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// capTool is one tool of the bridge, as the agent sees it.
type capTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	ReadOnly    bool            `json:"readOnlyHint"`
}

// capToolsList is the answer of cap.tools.list.
type capToolsList struct {
	Tools []capTool `json:"tools"`
}

// capToolsCall is the answer of cap.tools.call. ListChanged tells the bridge
// that the tools the session may call are not the ones it listed before, so it
// announces the change to the agent it serves.
type capToolsCall struct {
	Content     []capbroker.ToolContent `json:"content"`
	IsError     bool                    `json:"isError,omitempty"`
	ListChanged bool                    `json:"listChanged,omitempty"`
}

// registerCapMethods installs the methods of the capability bridge on the
// trusted local socket.
func (d *Daemon) registerCapMethods() error {
	for name, handler := range map[string]gateway.RPCHandlerFunc{
		methodCapToolsList: d.handleCapToolsList,
		methodCapToolsCall: d.handleCapToolsCall,
	} {
		if err := d.local.RegisterMethod(name, handler); err != nil {
			return fmt.Errorf("honeycombd: %w", err)
		}
	}
	return nil
}

// capSession resolves the token of one bridge call to the session it serves. A
// token the firewall never issued, one that expired and one that was revoked
// are all refused the same way: the agent is told that the bridge is over.
func (d *Daemon) capSession(token string) (capbroker.SessionContext, error) {
	if d.firewall == nil {
		return capbroker.SessionContext{}, refused(errors.New("this daemon carries no capability firewall"))
	}
	if strings.TrimSpace(token) == "" {
		return capbroker.SessionContext{}, refused(errors.New("a capability session token is required"))
	}
	sess, err := d.firewall.ValidateToken(token)
	if err != nil {
		return capbroker.SessionContext{}, refused(err)
	}
	return sess, nil
}

// handleCapToolsList answers cap.tools.list with the tools one session may see,
// which is what the firewall lists for it: write tools are absent for a
// read-only role, and a deferred tool appears once a tool search unlocked it.
func (d *Daemon) handleCapToolsList(ctx context.Context, params json.RawMessage) (any, error) {
	var p capParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	sess, err := d.capSession(p.Token)
	if err != nil {
		return nil, err
	}
	tools, err := d.firewall.ListTools(ctx, sess)
	if err != nil {
		return nil, internalError(err)
	}
	out := capToolsList{Tools: make([]capTool, 0, len(tools))}
	for _, tool := range tools {
		out.Tools = append(out.Tools, capTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.InputSchema,
			ReadOnly:    tool.Annotations.ReadOnlyHint,
		})
	}
	return out, nil
}

// handleCapToolsCall answers cap.tools.call by handing the call to the firewall,
// which is the only path to a tool: the scope, read-only and context-binding
// checks of a direct call are the ones this call gets.
func (d *Daemon) handleCapToolsCall(ctx context.Context, params json.RawMessage) (any, error) {
	var p capCallParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, invalidParams("name is required")
	}
	sess, err := d.capSession(p.Token)
	if err != nil {
		return nil, err
	}
	var args map[string]any
	if len(p.Arguments) > 0 && string(p.Arguments) != "null" {
		if err := json.Unmarshal(p.Arguments, &args); err != nil {
			return nil, invalidParams("the arguments of %s are not valid: %v", name, err)
		}
	}
	unlocked := len(d.firewall.UnlockedTools(p.Token))
	result, err := d.firewall.CallTool(ctx, sess, name, args)
	if err != nil {
		var denied *capbroker.PolicyError
		switch {
		case errors.As(err, &denied):
			return nil, refused(err)
		case errors.Is(err, capbroker.ErrUnknownTool):
			return nil, notFound("%v", err)
		}
		return nil, internalError(err)
	}
	return capToolsCall{
		Content: result.Content,
		IsError: result.IsError,
		// A tool search that unlocked something is the one call that changes
		// what the session may see, so it is the one that announces a change.
		ListChanged: len(d.firewall.UnlockedTools(p.Token)) > unlocked,
	}, nil
}

// runCapServer serves the tools of the daemon on stdin and stdout until the
// agent closes them. Nothing but protocol messages goes to stdout.
func runCapServer(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	token, socket := os.Getenv(capTokenEnv), os.Getenv(capSocketEnv)
	if len(args) > 0 || token == "" || socket == "" {
		_, _ = fmt.Fprintln(stderr, "honeycombd "+capCommand+": HoneyComb gives this command to the agents it starts; it is of no use on its own")
		return 2
	}
	api, err := client.NewLocalClient(client.LocalConfig{SocketPath: socket, Timeout: capCallTimeout})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "honeycombd %s: %v\n", capCommand, err)
		return 1
	}
	defer func() { _ = api.Close() }()
	server := &mcpstdio.Server{Name: capServerName, Version: version, Instructions: capInstructions}
	// The tools of a session change while its agent works: a tool search
	// unlocks tools the broker withheld, so the list is asked for on every call
	// instead of being fixed at construction.
	server.ListTools = func(ctx context.Context) ([]mcpstdio.Tool, error) {
		answer, err := api.Call(ctx, methodCapToolsList, capParams{Token: token})
		if err != nil {
			return nil, capFailure(err)
		}
		var list capToolsList
		if err := json.Unmarshal(answer, &list); err != nil {
			return nil, fmt.Errorf("read the tools of HoneyComb: %w", err)
		}
		tools := make([]mcpstdio.Tool, 0, len(list.Tools))
		for _, tool := range list.Tools {
			tools = append(tools, mcpstdio.Tool{
				Name:        tool.Name,
				Description: tool.Description,
				InputSchema: tool.InputSchema,
				ReadOnly:    tool.ReadOnly,
			})
		}
		return tools, nil
	}
	server.CallTool = func(ctx context.Context, name string, arguments json.RawMessage) (string, error) {
		answer, err := api.Call(ctx, methodCapToolsCall, capCallParams{Token: token, Name: name, Arguments: arguments})
		if err != nil {
			return "", capFailure(err)
		}
		var result capToolsCall
		if err := json.Unmarshal(answer, &result); err != nil {
			return "", fmt.Errorf("read the answer of %s: %w", name, err)
		}
		if result.ListChanged {
			// The answer of this call is written first, so the agent learns the
			// list changed after it learned what the call did.
			server.NotifyToolsChanged()
		}
		text := capText(result.Content)
		if result.IsError {
			return "", errors.New(text)
		}
		return text, nil
	}
	if err := server.Serve(context.Background(), stdin, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "honeycombd %s: %v\n", capCommand, err)
		return 1
	}
	return 0
}

// capText is what the agent reads of a tool result: the text blocks of it, one
// below the other. Code in them stays as it is written.
func capText(content []capbroker.ToolContent) string {
	parts := make([]string, 0, len(content))
	for _, block := range content {
		if block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// capFailure words an error for the model: what the daemon said, without the
// envelope it came in.
func capFailure(err error) error {
	var refusedCall *client.RPCError
	if errors.As(err, &refusedCall) {
		return errors.New(refusedCall.Message)
	}
	if errors.Is(err, client.ErrUnauthorized) {
		return errors.New("the capability session of this agent is over; HoneyComb ended it")
	}
	return fmt.Errorf("HoneyComb could not be reached: %w", err)
}

// capStdioFallback is the bridge an agent falls back to when its handshake says
// it takes no MCP server over HTTP: the same mcp-cap bridge every session has
// always had, started the same way. It carries no token, because a fallback is
// registered once per daemon while a token belongs to one session: the bridge
// reads the token from the environment of the agent that starts it, which is the
// one the launch was given.
func (d *Daemon) capStdioFallback() protocol.MCPServerSpec {
	self, err := executablePath()
	if err != nil {
		return protocol.MCPServerSpec{}
	}
	return protocol.MCPServerSpec{Name: capServerName, Command: self, Args: []string{capCommand}}
}

// offerCapabilities adds the capability bridge to the launch of an agent, with a
// session token that ends with the process it was given to.
//
// The bridge is offered to every conversation this daemon runs, whether or not
// capabilities.json names a server: the builtin skills, the HiveWork tools and
// the GenUI tools are what a conversation has out of the box, and a person who
// configured nothing still gets them.
//
// Nothing here writes into the folders of an agent's own sign-in: the bridge is
// a server the agent is told about in session/new, so the Default sign-in of an
// agent is served as well as an added account, and neither gets a file written
// in its home folder.
//
// The revocation is chained after whatever the launch already ended with, so a
// bridge of this daemon never takes the end of another server away.
func (d *Daemon) offerCapabilities(launch *agentsession.Launch, stored agentsession.Session) {
	if d.firewall == nil || d.capabilities == nil {
		return
	}
	// A question about the options of an agent runs without a session, and a
	// token nobody would revoke is worse than no token at all.
	record, ok := d.sessions.Find(stored.ID)
	if !ok {
		return
	}
	// Every registered provider (standard, catalog, or custom) gets the
	// capability bridge on launch.MCPServers; acp.Client decides after the
	// initialize handshake whether the agent actually accepts mcpServers on
	// session/new and records actual delivery without writing an orphan config.
	if _, err := d.acp.matrix.Lookup(stored.Agent); err != nil {
		return
	}
	self, err := executablePath()
	if err != nil {
		d.logger.Warn("agent started without the capability bridge", "session", stored.ID, daemonlog.ErrorKey, err)
		return
	}
	bindings, err := d.capabilities.Resolve(PolicyScope{
		ProjectID: record.Session.ProjectID,
		AgentID:   stored.Agent,
		AccountID: stored.Account,
	})
	if err != nil {
		d.logger.Warn("agent started without the capability bridge", "session", stored.ID, daemonlog.ErrorKey, err)
		return
	}
	// The role follows the place of the conversation in the dispatch tree: the
	// conversation the user opened leads the work, and the one a lead handed
	// out works inside the scope it was given.
	role, actor, domain := protocol.RunRoleWorker, "session:"+stored.ID, ""
	if record.Session.ParentID == "" {
		role = protocol.RunRoleLead
	}
	if record.Session.IsBot() {
		// The conversation session of a native bot is the bot itself, so it
		// reaches the broker as protocol.RunRoleBot: the firewall refuses every
		// write tool for that role, which keeps the read-only promise of the bot
		// in the broker and not only in its launch. The domain of the bot is its
		// one binding; a bot that names no domain passes an empty one, which the
		// broker reads as the whole of this computer.
		bot, err := d.botStore.Get(record.Session.BotID)
		if err != nil {
			d.logger.Warn("agent started without the capability bridge", "session", stored.ID, daemonlog.ErrorKey, err)
			return
		}
		role, actor, domain = protocol.RunRoleBot, botActor(bot.ID), bot.Domain
	}
	issued, err := d.firewall.IssueSession(capbroker.SessionContext{
		Actor:        actor,
		Role:         role,
		DomainID:     domain,
		ProjectID:    record.Session.ProjectID,
		ToolExposure: bindings.ToolExposure,
	})
	if err != nil {
		d.logger.Warn("agent started without the capability bridge", "session", stored.ID, daemonlog.ErrorKey, err)
		return
	}
	// The bridge is offered in one of two forms: the loopback HTTP virtual MCP of
	// this daemon, which one shared endpoint serves for every agent of this
	// machine, or the stdio bridge mcp-cap every session has always had.
	//
	// The HTTP form is the one the resource budget prefers, and it is offered only
	// where the fallback can still start the bridge: the ACP client hands an agent
	// whose handshake says it takes no MCP server over HTTP the stdio bridge
	// registered through acp.WithMCPStdioFallback, and a fallback registered once
	// per daemon carries no token of its own. A bridge started that way reads the
	// token from the environment of the agent, so the HTTP endpoint is offered
	// exactly to the launches that hand it to them - an added account, which is
	// already pointed at the broker that way - and every other launch keeps the
	// bridge spec, with its token, that it always had.
	spec := protocol.MCPServerSpec{
		Name: capServerName, Command: self, Args: []string{capCommand},
		Env: map[string]string{capTokenEnv: issued.Token, capSocketEnv: d.SocketPath()},
	}
	if d.resourceBudget().PreferHTTPVirtualMCPEnabled() && launch.Env[capTokenEnv] != "" {
		if endpoint := d.virtualMCPEndpoint(issued.Token); endpoint != "" {
			// An empty command is what makes this an HTTP server: the agent then
			// opens the URL and starts no bridge process at all.
			spec.Command, spec.URL = "", endpoint
		}
	}
	launch.MCPServers = append(launch.MCPServers, spec)
	// The token is a secret of this launch, so the agent is never heard
	// repeating it.
	launch.Secrets = append(launch.Secrets, issued.Token)
	revoke := func() { _ = d.firewall.RevokeSession(issued.Token) }
	previous := launch.Ended
	launch.Ended = func() {
		revoke()
		if previous != nil {
			previous()
		}
	}
}
