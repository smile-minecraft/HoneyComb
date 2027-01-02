package studio

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/smile-minecraft/HoneyComb/apps/desktop/internal/daemonlink"
)

// subscriptionVendor is one entry of the subscription form's vendor list. The
// form fills the wire protocol and the default endpoint, so importing a
// subscription is one choice and one key.
type subscriptionVendor struct {
	ID           string
	Title        string
	Kind         string
	WireProtocol string
	BaseURL      string
}

// subscriptionVendors are the scheme subscription vendors the subscriptions
// form offers, in the order it lists them: the coding plans first (OpenCode
// Go, Command Code and OpenKodo), then GitHub Copilot. Every one of them is a
// plan a person pays for and authenticates with the token it issued, so each
// carries its own default endpoint.
var subscriptionVendors = []subscriptionVendor{
	{ID: "opencode-go", Title: "OpenCode Go", Kind: "opencodego", WireProtocol: "openai", BaseURL: "https://opencode.ai/inference/go/openai/v1"},
	{ID: "command-code", Title: "Command Code", Kind: "commandcode", WireProtocol: "openai", BaseURL: "https://api.commandcode.ai/provider/v1"},
	{ID: "openkodo", Title: "OpenKodo", Kind: "openkodo", WireProtocol: "openai", BaseURL: "https://api.openkodo.dev/v1"},
	{ID: "copilot", Title: "Copilot", Kind: "copilot", WireProtocol: "openai", BaseURL: ""},
}

// apiKeyVendors are the direct vendor API key providers the API keys form
// offers. Magpie sits here because it is an API gateway: the person enters the
// gateway base URL and the key it issued, which is an API key rather than a
// scheme subscription.
var apiKeyVendors = []subscriptionVendor{
	{ID: "openai", Title: "OpenAI", Kind: "openai", WireProtocol: "openai", BaseURL: "https://api.openai.com/v1"},
	{ID: "anthropic", Title: "Anthropic", Kind: "anthropic", WireProtocol: "anthropic", BaseURL: "https://api.anthropic.com"},
	{ID: "gemini", Title: "Gemini", Kind: "gemini", WireProtocol: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta"},
	{ID: "openrouter", Title: "OpenRouter", Kind: "openrouter", WireProtocol: "openai", BaseURL: "https://openrouter.ai/api/v1"},
	{ID: "deepseek", Title: "DeepSeek", Kind: "deepseek", WireProtocol: "openai", BaseURL: "https://api.deepseek.com/v1"},
	{ID: "magpie", Title: "Magpie", Kind: "magpie", WireProtocol: "openai", BaseURL: ""},
	{ID: "custom", Title: "Custom", Kind: "custom", WireProtocol: "openai", BaseURL: ""},
}

// subscriptionVendorByID reports the subscription vendor the form selected,
// falling back to the first scheme subscription (OpenCode Go) while the
// selection is still empty.
func subscriptionVendorByID(id string) subscriptionVendor {
	return vendorByID(subscriptionVendors, id, subscriptionVendors[0])
}

// apiKeyVendorByID reports the API key vendor the form selected, falling back
// to a custom endpoint while the selection is still empty.
func apiKeyVendorByID(id string) subscriptionVendor {
	return vendorByID(apiKeyVendors, id, apiKeyVendors[len(apiKeyVendors)-1])
}

func vendorByID(vendors []subscriptionVendor, id string, fallback subscriptionVendor) subscriptionVendor {
	for _, vendor := range vendors {
		if vendor.ID == id {
			return vendor
		}
	}
	return fallback
}

// registryState holds the editing state of the subscription, API key, model
// and agent panels. The subscriptions form and the API keys form keep
// independent inputs so switching pages never mixes their state. The list
// signals use NewSignalFunc because == does not compare slices.
type registryState struct {
	useAPIKey   *ui.Signal[bool]
	subVendor   *ui.Signal[string]
	subProtocol *ui.Signal[string]
	subBaseURL  *ui.Signal[string]
	subToken    *ui.Signal[string]
	document    *ui.Signal[string]
	keyVendor   *ui.Signal[string]
	keyBaseURL  *ui.Signal[string]
	apiKey      *ui.Signal[string]
	plans       *ui.Signal[[]daemonlink.SubscriptionPlan]
	models      *ui.Signal[[]daemonlink.SubscriptionModel]
	workbee     *ui.Signal[string]
	credentials *ui.Signal[daemonlink.CredentialsStatus]
	// reentryPlan is the plan whose credential the user enters again, and
	// reentry what they typed.
	reentryPlan *ui.Signal[string]
	reentry     *ui.Signal[string]
	// chosen is the agent the user picked for new conversations.
	chosen      *ui.Signal[string]
	agents      *ui.Signal[[]daemonlink.ACPAgent]
	query       *ui.Signal[string]
	results     *ui.Signal[[]daemonlink.ACPAgent]
	customID    *ui.Signal[string]
	customCMD   *ui.Signal[string]
	customArg   *ui.Signal[string]
	notice      *ui.Signal[string]
	unsupported *ui.Signal[bool]
	// magpieStatus, magpieQuotas and ccswitchSnapshot carry the plugin read
	// models of the Background and Plugins page. They hold slices, so they use
	// NewSignalFunc; a zero value reads as not checked yet.
	magpieStatus     *ui.Signal[daemonlink.MagpieStatus]
	magpieQuotas     *ui.Signal[daemonlink.MagpieQuotas]
	ccswitchDir      *ui.Signal[string]
	ccswitchSecrets  *ui.Signal[bool]
	ccswitchSnapshot *ui.Signal[daemonlink.CCSwitchSnapshot]
}

// newRegistryState seeds the panel state: the subscriptions form starts on the
// first scheme subscription and the API keys form on OpenAI, both endpoint
// fields empty until the vendor fills them.
func newRegistryState() registryState {
	return registryState{
		useAPIKey:        ui.NewSignal(false),
		subVendor:        ui.NewSignal(subscriptionVendors[0].ID),
		subProtocol:      ui.NewSignal(openKodoProtocolRecommended),
		subBaseURL:       ui.NewSignal(""),
		subToken:         ui.NewSignal(""),
		document:         ui.NewSignal(""),
		keyVendor:        ui.NewSignal(apiKeyVendors[0].ID),
		keyBaseURL:       ui.NewSignal(""),
		apiKey:           ui.NewSignal(""),
		plans:            ui.NewSignalFunc[[]daemonlink.SubscriptionPlan](nil, nil),
		models:           ui.NewSignalFunc[[]daemonlink.SubscriptionModel](nil, nil),
		workbee:          ui.NewSignal(""),
		credentials:      ui.NewSignal(daemonlink.CredentialsStatus{}),
		reentryPlan:      ui.NewSignal(""),
		reentry:          ui.NewSignal(""),
		agents:           ui.NewSignalFunc[[]daemonlink.ACPAgent](nil, nil),
		chosen:           ui.NewSignal(""),
		query:            ui.NewSignal(""),
		results:          ui.NewSignalFunc[[]daemonlink.ACPAgent](nil, nil),
		customID:         ui.NewSignal(""),
		customCMD:        ui.NewSignal(""),
		customArg:        ui.NewSignal(""),
		notice:           ui.NewSignal(""),
		unsupported:      ui.NewSignal(false),
		magpieStatus:     ui.NewSignalFunc(daemonlink.MagpieStatus{}, nil),
		magpieQuotas:     ui.NewSignalFunc(daemonlink.MagpieQuotas{}, nil),
		ccswitchDir:      ui.NewSignal(""),
		ccswitchSecrets:  ui.NewSignal(false),
		ccswitchSnapshot: ui.NewSignalFunc(daemonlink.CCSwitchSnapshot{}, nil),
	}
}

// linkContext bounds one registry call the way the shell bounds its own.
func linkContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), daemonlink.DefaultTimeout)
}

// registryLink reports the daemon link, or nil when the window runs without
// one. A nil link is not an error: the panels stay editable and say why they
// cannot reach honeycombd yet.
func (m *Model) registryLink() *daemonlink.Link {
	if m.mode != ModeLive {
		return nil
	}
	return m.live.link
}

// registryAvailable reports whether a daemon link can be used, storing the
// reason the panels are read-only when there is none.
func (m *Model) registryAvailable() *daemonlink.Link {
	link := m.registryLink()
	if link == nil {
		m.registry.notice.Set(m.t("Background service is not connected yet. Check Settings > General, then reload."))
		return nil
	}
	return link
}

// unsupportedNotice is the message the panels show when an older background
// service does not serve the registry methods.
const unsupportedNotice = "This background service version does not support subscriptions or the agent registry yet. Update the background service to use these panels."

// unsupportedError reports whether err is the method-not-found answer of an
// older daemon, recording the notice when it is.
func (m *Model) unsupportedError(err error) bool {
	if !daemonlink.IsMethodNotFound(err) {
		return false
	}
	m.registry.unsupported.Set(true)
	m.registry.notice.Set(m.t(unsupportedNotice))
	return true
}

// refreshRegistry reloads the subscriptions, the discoverable models, the
// WorkBee selection and the ACP agents from the daemon. A method the daemon
// does not serve leaves its list empty instead of failing the window.
func (m *Model) refreshRegistry() {
	link := m.registryLink()
	if link == nil {
		return
	}
	ctx, cancel := linkContext()
	defer cancel()
	unsupported := false
	// Asking makes the daemon try the keychain again, so it comes before the
	// plans. A daemon that does not know the question has nothing to report.
	credentials, err := link.CredentialsStatus(ctx)
	if err != nil {
		credentials = daemonlink.CredentialsStatus{}
	}
	m.registry.credentials.Set(credentials)
	if plans, err := link.SubscriptionsList(ctx); err == nil {
		m.registry.plans.Set(plans)
	} else if m.unsupportedError(err) {
		unsupported = true
	}
	if models, err := link.SubscriptionsModels(ctx); err == nil {
		m.registry.models.Set(models)
	} else if m.unsupportedError(err) {
		unsupported = true
	}
	if current, err := link.WorkBeeModelGet(ctx); err == nil {
		m.live.mu.Lock()
		m.live.snapshot.WorkBeeModel = current.Model
		m.live.mu.Unlock()
		m.registry.workbee.Set(current.Model)
	} else if m.unsupportedError(err) {
		unsupported = true
	}
	if agents, err := link.ACPList(ctx); err == nil {
		m.live.mu.Lock()
		m.live.snapshot.Agents = slices.Clone(agents)
		m.live.mu.Unlock()
		m.registry.agents.Set(agents)
	} else if m.unsupportedError(err) {
		unsupported = true
	}
	if unsupported {
		m.registry.unsupported.Set(true)
		return
	}
	m.registry.unsupported.Set(false)
	if m.registry.notice.Peek() == m.t(unsupportedNotice) {
		m.registry.notice.Set("")
	}
	m.refreshIntegrations(link, ctx)
	m.refreshCapabilities(link, ctx)
}

// importSubscription stores the scheme subscription the form describes, then
// asks the plan which models it serves so they can be picked for WorkBee right
// away. Every vendor but Copilot keeps the token as the plan API key; Copilot
// keeps it as the access token its endpoint expects.
func (m *Model) importSubscription() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	vendor := subscriptionVendorByID(m.registry.subVendor.Peek())
	document := strings.TrimSpace(m.registry.document.Peek())
	ctx, cancel := linkContext()
	defer cancel()
	if document != "" {
		plans, err := link.SubscriptionsImport(ctx, document)
		if err != nil {
			if !m.unsupportedError(err) {
				m.registry.notice.Set(err.Error())
			}
			return
		}
		m.registry.notice.Set(m.tf("Imported %d subscription(s).", len(plans)))
		m.registry.document.Set("")
		m.refreshRegistry()
		m.discoverModels()
		return
	}
	baseURL := strings.TrimSpace(m.registry.subBaseURL.Peek())
	if baseURL == "" {
		baseURL = vendor.BaseURL
	}
	token := strings.TrimSpace(m.registry.subToken.Peek())
	if vendor.ID != "copilot" && token == "" {
		m.registry.notice.Set(m.tf("Enter the token for %s first.", vendor.Title))
		return
	}
	protocol := vendor.WireProtocol
	if vendor.Kind == "openkodo" {
		protocol = openKodoProtocol(m.registry.subProtocol.Peek())
	}
	plan := daemonlink.SubscriptionPlan{
		ID:           vendor.ID,
		Name:         vendor.Title,
		Kind:         vendor.Kind,
		WireProtocol: protocol,
		Protocol:     protocol,
		AuthPolicy:   daemonlink.AuthPolicyDirectKey,
		AuthType:     daemonlink.AuthTypeSubscription,
		BaseURL:      baseURL,
		Enabled:      true,
	}
	if vendor.ID == "copilot" {
		plan.AccessToken = token
	} else {
		plan.APIKey = token
	}
	saved, err := link.SubscriptionsUpsert(ctx, plan)
	if err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return
	}
	m.registry.subToken.Set("")
	m.registry.notice.Set(m.tf("Saved the %s subscription. Discovering models.", vendor.Title))
	m.refreshRegistry()
	if id := saved.ID; id != "" {
		m.discoverPlan(id)
	} else {
		m.discoverModels()
	}
}

// saveAPIKey stores the direct vendor or gateway API key the API keys form
// describes, then asks the daemon to discover the models behind it. The plan
// id carries an "-api-key" suffix so an API key plan can sit beside a
// subscription plan for the same vendor instead of replacing it, which is how
// a Magpie gateway is stored as "magpie-api-key".
func (m *Model) saveAPIKey() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	vendor := apiKeyVendorByID(m.registry.keyVendor.Peek())
	ctx, cancel := linkContext()
	defer cancel()
	baseURL := strings.TrimSpace(m.registry.keyBaseURL.Peek())
	if baseURL == "" {
		baseURL = vendor.BaseURL
	}
	apiKey := strings.TrimSpace(m.registry.apiKey.Peek())
	if vendor.ID != "custom" && apiKey == "" {
		m.registry.notice.Set(m.tf("Enter the API key for %s first.", vendor.Title))
		return
	}
	// A gateway such as Magpie and a custom endpoint have no default endpoint,
	// so an empty base URL would store a plan no client could call.
	if baseURL == "" {
		m.registry.notice.Set(m.tf("Enter the base URL for %s first.", vendor.Title))
		return
	}
	plan := daemonlink.SubscriptionPlan{
		ID:           vendor.ID + "-api-key",
		Name:         vendor.Title + " API Key",
		Kind:         vendor.Kind,
		WireProtocol: vendor.WireProtocol,
		AuthType:     daemonlink.AuthTypeAPIKey,
		BaseURL:      baseURL,
		APIKey:       apiKey,
		Enabled:      true,
	}
	saved, err := link.SubscriptionsUpsert(ctx, plan)
	if err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return
	}
	m.registry.apiKey.Set("")
	m.registry.notice.Set(m.tf("Saved the %s API key. Discovering models.", vendor.Title))
	m.refreshRegistry()
	if id := saved.ID; id != "" {
		m.discoverPlan(id)
	} else {
		m.discoverModels()
	}
}

// subscriptionPlans lists the stored plans classified as subscriptions,
// including plans a daemon stored before the classification existed.
func (m *Model) subscriptionPlans() []daemonlink.SubscriptionPlan {
	return plansByAuthType(m.registry.plans.Get(), daemonlink.AuthTypeSubscription)
}

// apiKeyPlans lists the stored plans classified as direct vendor API keys,
// including plans a daemon stored before the classification existed.
func (m *Model) apiKeyPlans() []daemonlink.SubscriptionPlan {
	return plansByAuthType(m.registry.plans.Get(), daemonlink.AuthTypeAPIKey)
}

func plansByAuthType(plans []daemonlink.SubscriptionPlan, authType string) []daemonlink.SubscriptionPlan {
	out := make([]daemonlink.SubscriptionPlan, 0, len(plans))
	for _, plan := range plans {
		if plan.ResolvedAuthType() == authType {
			out = append(out, plan)
		}
	}
	return out
}

// discoverModels asks every stored plan which models it serves.
func (m *Model) discoverModels() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	plans := m.registry.plans.Peek()
	if len(plans) == 0 {
		m.registry.notice.Set(m.t("Import a subscription before discovering its models."))
		return
	}
	found := make([]daemonlink.SubscriptionModel, 0, len(plans))
	for _, plan := range plans {
		id := plan.ID
		if id == "" {
			continue
		}
		models, err := m.discoverPlan(id)
		if err != nil {
			continue
		}
		found = append(found, models...)
	}
	if len(found) == 0 {
		m.registry.notice.Set(m.t("No plan returned a model. Check the endpoint and the API key."))
		return
	}
	m.registry.models.Set(found)
	m.registry.notice.Set(m.tf("Discovered %d model(s).", len(found)))
}

// discoverPlan asks one plan which models it serves.
func (m *Model) discoverPlan(planID string) ([]daemonlink.SubscriptionModel, error) {
	link := m.registryLink()
	if link == nil {
		return nil, errors.New("background service is not connected")
	}
	ctx, cancel := linkContext()
	defer cancel()
	models, err := link.SubscriptionsDiscover(ctx, planID)
	if err != nil {
		if !m.unsupportedError(err) {
			m.registry.notice.Set(err.Error())
		}
		return nil, err
	}
	if len(models) > 0 {
		m.registry.models.Set(models)
		m.registry.notice.Set(m.tf("%d model(s) available.", len(models)))
	}
	return models, nil
}

// selectWorkBeeModel points WorkBee at the model the user picked.
func (m *Model) selectWorkBeeModel(model string) {
	link := m.registryAvailable()
	if link == nil || model == "" {
		return
	}
	m.act(func() error {
		ctx, cancel := linkContext()
		defer cancel()
		if err := link.WorkBeeModelSet(ctx, model); err != nil {
			if m.unsupportedError(err) {
				return nil
			}
			return err
		}
		m.live.mu.Lock()
		m.live.snapshot.WorkBeeModel = model
		m.live.mu.Unlock()
		m.registry.workbee.Set(model)
		m.registry.notice.Set(m.tf("WorkBee now runs %s.", model))
		return nil
	})
}

// deleteSubscription removes one stored plan and refreshes the model list.
func (m *Model) deleteSubscription(id string) {
	link := m.registryAvailable()
	if link == nil || id == "" {
		return
	}
	m.act(func() error {
		ctx, cancel := linkContext()
		defer cancel()
		if err := link.SubscriptionsDelete(ctx, id); err != nil {
			if m.unsupportedError(err) {
				return nil
			}
			return err
		}
		m.registry.notice.Set(m.tf("Removed the %s subscription.", id))
		m.refreshRegistry()
		return nil
	})
}

// searchAgents runs one ACP registry search for the wizard and settings search
// box.
func (m *Model) searchAgents() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	m.act(func() error {
		ctx, cancel := linkContext()
		defer cancel()
		results, err := link.ACPSearchRegistry(ctx, m.registry.query.Peek(), nil, "", false, aclSearchLimit)
		if err != nil {
			if m.unsupportedError(err) {
				return nil
			}
			return err
		}
		m.registry.results.Set(results)
		if len(results) == 0 {
			m.registry.notice.Set(m.t("No agent matches that search."))
		} else {
			m.registry.notice.Set(m.tf("%d agent(s) found.", len(results)))
		}
		return nil
	})
}

// aclSearchLimit caps how many registry entries one search returns.
const aclSearchLimit = 25

// registerCustomAgent adds the custom ACP agent the form describes, so any ACP
// server at all can be wired into HoneyComb.
func (m *Model) registerCustomAgent() {
	link := m.registryAvailable()
	if link == nil {
		return
	}
	id := strings.TrimSpace(m.registry.customID.Peek())
	command := strings.TrimSpace(m.registry.customCMD.Peek())
	if id == "" || command == "" {
		m.registry.notice.Set(m.t("A custom agent needs an identifier and a command."))
		return
	}
	m.act(func() error {
		ctx, cancel := linkContext()
		defer cancel()
		agent, err := link.ACPRegisterCustom(ctx, daemonlink.ACPCustomAgent{
			ID:      id,
			Command: command,
			Args:    splitCommandArgs(m.registry.customArg.Peek()),
		})
		if err != nil {
			if m.unsupportedError(err) {
				return nil
			}
			return err
		}
		m.registry.customID.Set("")
		m.registry.customCMD.Set("")
		m.registry.customArg.Set("")
		m.registry.notice.Set(m.tf("Registered the agent %s.", agent.Title()))
		m.refreshRegistry()
		return nil
	})
}

// removeCustomAgent removes one custom ACP agent from the daemon.
func (m *Model) removeCustomAgent(id string) {
	link := m.registryAvailable()
	if link == nil || id == "" {
		return
	}
	m.act(func() error {
		ctx, cancel := linkContext()
		defer cancel()
		if err := link.ACPRemoveCustom(ctx, id); err != nil {
			if m.unsupportedError(err) {
				return nil
			}
			return err
		}
		m.registry.notice.Set(m.tf("Removed the agent %s.", id))
		m.refreshRegistry()
		return nil
	})
}

// splitCommandArgs splits the argument line of a custom agent form on spaces,
// keeping quoted runs together.
func splitCommandArgs(line string) []string {
	var args []string
	var current strings.Builder
	var quote rune
	flush := func() {
		if current.Len() == 0 {
			return
		}
		args = append(args, current.String())
		current.Reset()
	}
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
				continue
			}
			current.WriteRune(r)
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t' || r == '\n':
			flush()
		default:
			current.WriteRune(r)
		}
	}
	flush()
	return args
}
