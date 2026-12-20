package bot

import "errors"

// Sentinel errors returned by this package. Callers match them with errors.Is.
var (
	// ErrInvalidDomain reports a domain that is not work, life or study.
	ErrInvalidDomain = errors.New("bot: invalid domain")
	// ErrInvalidChannel reports a delivery target that names no channel.
	ErrInvalidChannel = errors.New("bot: invalid channel reference")
	// ErrInvalidMessage reports a message with an empty body.
	ErrInvalidMessage = errors.New("bot: invalid message")
	// ErrInvalidCard reports a card missing its identity or routing.
	ErrInvalidCard = errors.New("bot: invalid card")
	// ErrDomainUnmapped reports a domain the adapter has no channel for.
	ErrDomainUnmapped = errors.New("bot: domain channel is not configured")
	// ErrNoAdapter reports a publication no adapter serves.
	ErrNoAdapter = errors.New("bot: no adapter serves the domain")
	// ErrAdapterNotFound reports a requested adapter the gateway does not own.
	ErrAdapterNotFound = errors.New("bot: adapter not found")
	// ErrNotConfigured reports an adapter built without its transport.
	ErrNotConfigured = errors.New("bot: adapter transport is not configured")
	// ErrNotStarted reports a call against an adapter that is not running.
	ErrNotStarted = errors.New("bot: adapter is not started")
	// ErrAlreadyStarted reports a second Start of the same adapter.
	ErrAlreadyStarted = errors.New("bot: adapter is already started")
	// ErrNotRunning reports a Stop of an adapter that is not running.
	ErrNotRunning = errors.New("bot: adapter is not running")
	// ErrInvalidCallbackData reports button data that does not carry the
	// HoneyComb action envelope.
	ErrInvalidCallbackData = errors.New("bot: invalid callback data")
	// ErrUnknownAction reports an action that does not belong to the card.
	ErrUnknownAction = errors.New("bot: unknown button action")
	// ErrUnauthorized reports a button press from an actor that is not on the
	// allowlist of the adapter.
	ErrUnauthorized = errors.New("bot: actor is not on the allowlist")
	// ErrNoAuthorizer reports a gateway configured without an allowlist.
	ErrNoAuthorizer = errors.New("bot: authorizer is required")
	// ErrClosed reports a call on a gateway that has been stopped.
	ErrClosed = errors.New("bot: gateway is closed")
	// ErrInvalidGenUIArtifact reports a declarative artifact the bot refuses to
	// translate: an invalid tree, or one without the identity a card needs.
	ErrInvalidGenUIArtifact = errors.New("bot: invalid GenUI artifact")
	// ErrInvalidCallbackSignature reports GenUI callback data whose envelope or
	// signature does not verify.
	ErrInvalidCallbackSignature = errors.New("bot: invalid callback signature")
	// ErrCallbackExpired reports a GenUI callback whose validity window passed.
	ErrCallbackExpired = errors.New("bot: callback has expired")
	// ErrCallbackUnknown reports GenUI callback data this gateway never issued,
	// for example a button from before a restart.
	ErrCallbackUnknown = errors.New("bot: callback was not issued by this gateway")
	// ErrGenUIUnsupported reports an adapter that cannot render GenUI cards.
	ErrGenUIUnsupported = errors.New("bot: adapter cannot render GenUI cards")
)
