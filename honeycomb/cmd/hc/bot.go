package main

import (
	"context"
	"flag"
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

// botDeleteAnswer is the JSON document of hc bot delete --json.
type botDeleteAnswer struct {
	ID      string `json:"id"`
	Removed bool   `json:"removed"`
}

// cmdBot implements the hc bot command group: the bots stored on this
// computer, the conversation a bot runs and the escalations it raises.
//
// The daemon ships no bot of its own, so no subcommand here names a bot that
// already exists: every bot is one the person at this computer created, and a
// data directory without a bot answers an empty list. The bot methods stay on
// the generic call path of the client, so one connection serves every
// subcommand alike.
func (c *cli) cmdBot(args []string) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return c.usagef("bot needs a subcommand: list, get, create, update, delete, reset, send, escalate, escalations or decide")
	}
	switch args[0] {
	case "list":
		return c.cmdBotList(args[1:])
	case "get":
		return c.cmdBotGet(args[1:])
	case "create":
		return c.cmdBotCreate(args[1:])
	case "update":
		return c.cmdBotUpdate(args[1:])
	case "delete":
		return c.cmdBotDelete(args[1:])
	case "reset":
		return c.cmdBotReset(args[1:])
	case "send":
		return c.cmdBotSend(args[1:])
	case "escalate":
		return c.cmdBotEscalate(args[1:])
	case "escalations":
		return c.cmdBotEscalations(args[1:])
	case "decide":
		return c.cmdBotDecide(args[1:])
	default:
		return c.usagef("unknown bot subcommand %q", args[0])
	}
}

// dialBotDaemon connects to the daemon a bot command talks to and reports the
// request context together with the release function the caller defers.
func (c *cli) dialBotDaemon(socket string) (context.Context, client.HoneyCombClient, func(), error) {
	ctx, cancel := c.requestContext()
	path := c.resolveSocket(socket)
	daemon, err := c.connect(path)
	if err != nil {
		cancel()
		return nil, nil, nil, fmt.Errorf("connect to %s: %w", path, err)
	}
	return ctx, daemon, func() {
		_ = daemon.Close()
		cancel()
	}, nil
}

// cmdBotList implements hc bot list.
func (c *cli) cmdBotList(args []string) int {
	fs := flag.NewFlagSet("hc bot list", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	domain := fs.String("domain", "", "keep the bots filed under that label alone")
	kind := fs.String("kind", "", "keep the bots of one kind alone: native or adapter")
	enabled := fs.Bool("enabled", false, "keep the enabled bots alone")
	disabled := fs.Bool("disabled", false, "keep the disabled bots alone")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("bot list takes no positional argument")
	}
	filterKind := strings.ToLower(strings.TrimSpace(*kind))
	switch filterKind {
	case "", client.BotKindNative, client.BotKindAdapter:
	default:
		return c.usagef("bot list: unknown kind %q, want native or adapter", *kind)
	}
	wanted, err := botEnabledChoice(*enabled, *disabled)
	if err != nil {
		return c.usagef("bot list: %v", err)
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	var bots []client.BotInfo
	params := client.BotListParams{
		Domain:  strings.TrimSpace(*domain),
		Kind:    filterKind,
		Enabled: wanted,
	}
	if err := callResult(ctx, daemon, client.MethodBotList, params, &bots); err != nil {
		c.errorf("list the bots of this computer: %v", err)
		return exitError
	}
	if bots == nil {
		bots = []client.BotInfo{}
	}
	if *asJSON {
		if err := c.printJSON(bots); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(bots) == 0 {
		fmt.Fprintln(c.stdout, "no bots on this computer: create one with hc bot create <name>")
		return exitOK
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tNAME\tKIND\tSTATUS\tAGENT\tACCOUNT\tDOMAIN\tENABLED\tSESSION")
	for _, bot := range bots {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			bot.ID, botName(bot), orDash(bot.EffectiveKind()), orDash(bot.Status),
			orDash(bot.Agent), orDash(bot.Account), orDash(bot.Domain),
			yesNo(bot.Enabled), orDash(bot.SessionID))
	}
	if err := writer.Flush(); err != nil {
		c.errorf("write the bot table: %v", err)
		return exitError
	}
	return exitOK
}

// cmdBotGet implements hc bot get.
func (c *cli) cmdBotGet(args []string) int {
	fs := flag.NewFlagSet("hc bot get", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("bot get needs exactly one bot id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("bot get needs a bot id")
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	var bot client.BotInfo
	if err := callResult(ctx, daemon, client.MethodBotGet, map[string]string{"id": id}, &bot); err != nil {
		c.errorf("read bot %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(bot); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if err := c.writeBotDetail(bot); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdBotCreate implements hc bot create. The daemon ships no bot of its own,
// so this command is the only way a bot comes to exist: the name is required
// and every other field stays optional.
func (c *cli) cmdBotCreate(args []string) int {
	fs := flag.NewFlagSet("hc bot create", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	description := fs.String("description", "", "one sentence about what the bot is for")
	avatar := fs.String("avatar", "", "picture of the bot: an emoji, an initial or a picture id")
	domain := fs.String("domain", "", "optional label to file the bot under")
	systemPrompt := fs.String("system-prompt", "", "prompt the daemon gives the session of the bot")
	agent := fs.String("agent", "", "coding agent the bot runs")
	account := fs.String("account", "", "added account of that agent the bot runs in")
	var optionFlags repeatFlag
	fs.Var(&optionFlags, "option", "agent option as OPTION=VALUE; repeat for several")
	disabled := fs.Bool("disabled", false, "store the bot turned off")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("bot create needs exactly one bot name")
	}
	name := strings.TrimSpace(fs.Arg(0))
	if name == "" {
		return c.usagef("bot create needs a bot name")
	}
	options, err := parseKeyValues("option", optionFlags)
	if err != nil {
		return c.usagef("bot create: %v", err)
	}
	params := client.BotCreateParams{
		Name:        name,
		Description: strings.TrimSpace(*description),
		Avatar:      strings.TrimSpace(*avatar),
		Domain:      strings.TrimSpace(*domain),
		// The prompt is the prompt: the daemon stores it as it is given, so the
		// command sends it byte for byte and never trims what the person wrote.
		SystemPrompt: *systemPrompt,
		Agent:        strings.TrimSpace(*agent),
		Account:      strings.TrimSpace(*account),
		Options:      options,
	}
	if *disabled {
		off := false
		params.Enabled = &off
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	var bot client.BotInfo
	if err := callResult(ctx, daemon, client.MethodBotCreate, params, &bot); err != nil {
		c.errorf("create bot %s: %v", name, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(bot); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "created bot %s\n", botLabel(bot, name))
	if err := c.writeBotDetail(bot); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdBotUpdate implements hc bot update: the named fields replace what the
// daemon stored and every field the caller leaves out stays untouched.
func (c *cli) cmdBotUpdate(args []string) int {
	fs := flag.NewFlagSet("hc bot update", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	name := fs.String("name", "", "replace the readable name of the bot")
	description := fs.String("description", "", "replace the sentence about what the bot is for")
	avatar := fs.String("avatar", "", "replace the picture of the bot")
	domain := fs.String("domain", "", "replace the optional label; an empty value clears it")
	systemPrompt := fs.String("system-prompt", "", "replace the prompt of the bot")
	agent := fs.String("agent", "", "replace the coding agent of the bot")
	account := fs.String("account", "", "replace the added account the bot runs in")
	var optionFlags repeatFlag
	fs.Var(&optionFlags, "option", "agent option as OPTION=VALUE; repeat for several")
	enabled := fs.Bool("enabled", false, "turn the bot on")
	disabled := fs.Bool("disabled", false, "turn the bot off")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("bot update needs exactly one bot id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("bot update needs a bot id")
	}

	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	params := client.BotUpdateParams{ID: id}
	changed := false
	for _, field := range []struct {
		flag  string
		value string
		out   **string
		trim  bool
	}{
		{"name", *name, &params.Name, true},
		{"description", *description, &params.Description, true},
		{"avatar", *avatar, &params.Avatar, true},
		{"domain", *domain, &params.Domain, true},
		// The system prompt is stored exactly as it is given, so the command
		// never trims it: the daemon keeps the prompt of a bot as it was sent.
		{"system-prompt", *systemPrompt, &params.SystemPrompt, false},
		{"agent", *agent, &params.Agent, true},
		{"account", *account, &params.Account, true},
	} {
		if given[field.flag] {
			value := field.value
			if field.trim {
				value = strings.TrimSpace(value)
			}
			*field.out = botTextPointer(value)
			changed = true
		}
	}
	if given["option"] {
		options, err := parseKeyValues("option", optionFlags)
		if err != nil {
			return c.usagef("bot update: %v", err)
		}
		params.Options = options
		changed = true
	}
	toggle, err := botEnabledChoice(*enabled, *disabled)
	if err != nil {
		return c.usagef("bot update: %v", err)
	}
	if toggle != nil {
		params.Enabled = toggle
		changed = true
	}
	if !changed {
		return c.usagef("bot update needs at least one field to change")
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	var bot client.BotInfo
	if err := callResult(ctx, daemon, client.MethodBotUpdate, params, &bot); err != nil {
		c.errorf("update bot %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(bot); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "updated bot %s\n", botLabel(bot, id))
	if err := c.writeBotDetail(bot); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdBotDelete implements hc bot delete. Deleting a bot also removes the
// workspace it kept, so the command refuses to run until --yes confirms.
func (c *cli) cmdBotDelete(args []string) int {
	fs := flag.NewFlagSet("hc bot delete", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	yes := fs.Bool("yes", false, "confirm the deletion, which also removes the workspace of the bot")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("bot delete needs exactly one bot id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("bot delete needs a bot id")
	}
	if !*yes {
		return c.usagef("bot delete %s needs --yes: deleting a bot also removes the workspace it kept", id)
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	if err := callResult(ctx, daemon, client.MethodBotDelete, map[string]string{"id": id}, nil); err != nil {
		c.errorf("delete bot %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(botDeleteAnswer{ID: id, Removed: true}); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "removed bot %s\n", id)
	fmt.Fprintln(c.stdout, "the workspace the bot kept was removed with it")
	return exitOK
}

// cmdBotReset implements hc bot reset. The daemon ends the session the bot
// runs and forgets what it kept of that session, while the files in the
// workspace of the bot stay where they are.
func (c *cli) cmdBotReset(args []string) int {
	fs := flag.NewFlagSet("hc bot reset", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("bot reset needs exactly one bot id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("bot reset needs a bot id")
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	var bot client.BotInfo
	if err := callResult(ctx, daemon, client.MethodBotReset, map[string]string{"id": id}, &bot); err != nil {
		c.errorf("reset bot %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(bot); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "reset bot %s\n", botLabel(bot, id))
	fmt.Fprintln(c.stdout, "the conversation session was reopened; the workspace files of the bot are kept")
	return exitOK
}

// cmdBotSend implements hc bot send: one message to the session the bot runs.
// The bot names its own session, so the command reads the bot first and refuses
// to guess a session a bot does not hold.
func (c *cli) cmdBotSend(args []string) int {
	fs := flag.NewFlagSet("hc bot send", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() < 2 {
		return c.usagef("bot send needs a bot id and a message")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("bot send needs a bot id")
	}
	text := strings.TrimSpace(strings.Join(fs.Args()[1:], " "))
	if text == "" {
		return c.usagef("bot send needs a message")
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	var bot client.BotInfo
	if err := callResult(ctx, daemon, client.MethodBotGet, map[string]string{"id": id}, &bot); err != nil {
		c.errorf("read bot %s: %v", id, err)
		return exitError
	}
	sessionID := strings.TrimSpace(bot.SessionID)
	if sessionID == "" {
		c.errorf("bot %s holds no session yet: the daemon opens one when the bot first answers", id)
		return exitError
	}

	var message client.SessionMessage
	send := client.SessionSend{SessionID: sessionID, Text: text}
	if err := callResult(ctx, daemon, client.MethodSessionSend, send, &message); err != nil {
		c.errorf("send to bot %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(message); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "sent to bot %s\n", id)
	fmt.Fprintf(c.stdout, "session  %s\n", sessionID)
	fmt.Fprintf(c.stdout, "message  %s\n", orDash(message.ID))
	return exitOK
}

// cmdBotEscalate implements hc bot escalate: the request a bot raises when it
// needs an answer only a person may give.
func (c *cli) cmdBotEscalate(args []string) int {
	fs := flag.NewFlagSet("hc bot escalate", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	session := fs.String("session", "", "session the escalation belongs to")
	title := fs.String("title", "", "one line a person reads in the list of escalations")
	question := fs.String("question", "", "what the bot wants to know")
	context := fs.String("context", "", "what a person needs to answer, such as a command the bot stopped before running")
	project := fs.String("project", "", "project the plan of an approval goes to")
	var optionFlags repeatFlag
	fs.Var(&optionFlags, "option", "answer the bot offers; repeat for several")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 1 {
		return c.usagef("bot escalate needs exactly one bot id")
	}
	id := strings.TrimSpace(fs.Arg(0))
	if id == "" {
		return c.usagef("bot escalate needs a bot id")
	}
	if strings.TrimSpace(*title) == "" && strings.TrimSpace(*question) == "" {
		return c.usagef("bot escalate needs --title or --question")
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	params := client.BotEscalateParams{
		BotID:     id,
		SessionID: strings.TrimSpace(*session),
		Title:     strings.TrimSpace(*title),
		Question:  strings.TrimSpace(*question),
		Context:   strings.TrimSpace(*context),
		ProjectID: strings.TrimSpace(*project),
		Options:   []string(optionFlags),
	}
	var escalation client.BotEscalation
	if err := callResult(ctx, daemon, client.MethodBotEscalate, params, &escalation); err != nil {
		c.errorf("raise an escalation for bot %s: %v", id, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(escalation); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "escalation %s raised by bot %s\n", orDash(escalation.ID), id)
	if err := c.writeBotEscalationDetail(escalation); err != nil {
		c.errorf("%v", err)
		return exitError
	}
	return exitOK
}

// cmdBotEscalations implements hc bot escalations, which lists the escalations
// bots raised, newest first.
func (c *cli) cmdBotEscalations(args []string) int {
	fs := flag.NewFlagSet("hc bot escalations", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	bot := fs.String("bot", "", "keep the escalations of one bot alone")
	status := fs.String("status", "", "keep the escalations of one status alone: pending, approved or rejected")
	limit := fs.Int("limit", 0, "cap how many escalations the daemon answers with")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 0 {
		return c.usagef("bot escalations takes no positional argument")
	}
	wantStatus := strings.ToLower(strings.TrimSpace(*status))
	switch wantStatus {
	case "", client.BotEscalationPending, client.BotEscalationApproved, client.BotEscalationRejected:
	default:
		return c.usagef("bot escalations: unknown status %q, want pending, approved or rejected", *status)
	}
	if *limit < 0 {
		return c.usagef("bot escalations: --limit must not be negative")
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	var escalations []client.BotEscalation
	params := client.BotEscalationListParams{
		BotID:  strings.TrimSpace(*bot),
		Status: wantStatus,
		Limit:  *limit,
	}
	if err := callResult(ctx, daemon, client.MethodBotEscalationList, params, &escalations); err != nil {
		c.errorf("list the escalations of the bots: %v", err)
		return exitError
	}
	if escalations == nil {
		escalations = []client.BotEscalation{}
	}
	if *asJSON {
		if err := c.printJSON(escalations); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	if len(escalations) == 0 {
		fmt.Fprintln(c.stdout, "no escalations")
		return exitOK
	}
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tBOT\tSTATUS\tDECISION\tTITLE")
	for _, escalation := range escalations {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n",
			escalation.ID, orDash(escalation.BotID), orDash(escalation.Status),
			orDash(escalation.Decision), orDash(escalation.Title))
	}
	if err := writer.Flush(); err != nil {
		c.errorf("write the escalation table: %v", err)
		return exitError
	}
	return exitOK
}

// cmdBotDecide implements hc bot decide: the answer of a person to one
// escalation a bot raised. The decision is passed on as it is given, so a
// decision a later wave adds is not refused here.
func (c *cli) cmdBotDecide(args []string) int {
	fs := flag.NewFlagSet("hc bot decide", flag.ContinueOnError)
	socket := fs.String("socket", "", "daemon unix socket path")
	note := fs.String("note", "", "what the person answered beyond the decision")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if code, ok := c.parseFlags(fs, reorderArgs(fs, args)); !ok {
		return code
	}
	if fs.NArg() != 2 {
		return c.usagef("bot decide needs an escalation id and a decision, for example approve or reject")
	}
	escalationID := strings.TrimSpace(fs.Arg(0))
	if escalationID == "" {
		return c.usagef("bot decide needs an escalation id")
	}
	decision := strings.TrimSpace(fs.Arg(1))
	if decision == "" {
		return c.usagef("bot decide needs a decision, for example approve or reject")
	}

	ctx, daemon, release, err := c.dialBotDaemon(*socket)
	if err != nil {
		c.errorf("%v", err)
		return exitError
	}
	defer release()

	params := client.BotEscalationDecideParams{
		EscalationID: escalationID,
		Decision:     decision,
		Note:         strings.TrimSpace(*note),
	}
	var escalation client.BotEscalation
	if err := callResult(ctx, daemon, client.MethodBotEscalationDecide, params, &escalation); err != nil {
		c.errorf("answer escalation %s: %v", escalationID, err)
		return exitError
	}
	if *asJSON {
		if err := c.printJSON(escalation); err != nil {
			c.errorf("%v", err)
			return exitError
		}
		return exitOK
	}
	fmt.Fprintf(c.stdout, "answered escalation %s\n", escalationLabel(escalation, escalationID))
	fmt.Fprintf(c.stdout, "decision  %s\n", orDash(escalation.Decision))
	fmt.Fprintf(c.stdout, "status    %s\n", orDash(escalation.Status))
	return exitOK
}

// writeBotDetail writes one bot as aligned key and value lines.
func (c *cli) writeBotDetail(bot client.BotInfo) error {
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	rows := [][2]string{
		{"id", orDash(bot.ID)},
		{"name", botName(bot)},
		{"kind", orDash(bot.EffectiveKind())},
		{"description", orDash(bot.Description)},
		{"avatar", orDash(bot.Avatar)},
		{"domain", orDash(bot.Domain)},
		{"agent", orDash(bot.Agent)},
		{"account", orDash(bot.Account)},
		{"enabled", yesNo(bot.Enabled)},
		{"status", orDash(bot.Status)},
		{"session", orDash(bot.SessionID)},
		{"options", orDash(botOptionList(bot.Options))},
		{"created", botTime(bot.CreatedAt)},
		{"updated", botTime(bot.UpdatedAt)},
	}
	for _, row := range rows {
		fmt.Fprintf(writer, "%s\t%s\n", row[0], row[1])
	}
	if prompt := strings.TrimSpace(bot.SystemPrompt); prompt != "" {
		fmt.Fprintf(writer, "%s\t%s\n", "prompt", prompt)
	}
	return writer.Flush()
}

// writeBotEscalationDetail writes the parts of one escalation a person needs
// to answer it.
func (c *cli) writeBotEscalationDetail(escalation client.BotEscalation) error {
	writer := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	rows := [][2]string{
		{"status", orDash(escalation.Status)},
		{"decision", orDash(escalation.Decision)},
		{"title", orDash(escalation.Title)},
		{"question", orDash(escalation.Question)},
		{"context", orDash(escalation.Context)},
		{"options", orDash(strings.Join(escalation.Options, ", "))},
		{"note", orDash(escalation.Note)},
	}
	for _, row := range rows {
		fmt.Fprintf(writer, "%s\t%s\n", row[0], row[1])
	}
	return writer.Flush()
}

// botName reports the readable name of one bot. A bot an external adapter of
// an earlier release serves carries a title instead of a name.
func botName(bot client.BotInfo) string {
	if name := strings.TrimSpace(bot.Name); name != "" {
		return name
	}
	if title := strings.TrimSpace(bot.Title); title != "" {
		return title
	}
	return "-"
}

// botLabel names the bot a command acted on, falling back to the id the
// caller gave when the daemon answered no bot.
func botLabel(bot client.BotInfo, fallback string) string {
	if id := strings.TrimSpace(bot.ID); id != "" {
		return id
	}
	return fallback
}

// escalationLabel names the escalation a command acted on, falling back to the
// id the caller gave when the daemon answered none.
func escalationLabel(escalation client.BotEscalation, fallback string) string {
	if id := strings.TrimSpace(escalation.ID); id != "" {
		return id
	}
	return fallback
}

// botTime renders a timestamp of a bot, or a dash when the daemon reported none.
func botTime(when time.Time) string {
	if when.IsZero() {
		return "-"
	}
	return when.UTC().Format(time.RFC3339)
}

// botOptionList renders the agent options of one bot in a stable order.
func botOptionList(options map[string]string) string {
	if len(options) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(options))
	for key := range options {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		pairs = append(pairs, key+"="+options[key])
	}
	return strings.Join(pairs, ", ")
}

// botEnabledChoice reads the --enabled and --disabled pair. A nil result means
// the caller named neither flag, so the daemon keeps what it stored.
func botEnabledChoice(enabled, disabled bool) (*bool, error) {
	if enabled && disabled {
		return nil, fmt.Errorf("--enabled and --disabled contradict each other")
	}
	if enabled {
		value := true
		return &value, nil
	}
	if disabled {
		value := false
		return &value, nil
	}
	return nil, nil
}

// botTextPointer hands a value to a payload whose field is a pointer, so the
// daemon can tell an empty value apart from a field the caller left out.
func botTextPointer(value string) *string { return &value }
