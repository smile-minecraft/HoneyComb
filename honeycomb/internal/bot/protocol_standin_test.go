package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/coder/websocket"

	"github.com/smile-minecraft/HoneyComb/honeycomb/internal/orchestrator"
)

const standInTimeout = 5 * time.Second

// waitFor polls condition until it holds or the deadline passes.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(standInTimeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// --- Discord local HTTP/WebSocket protocol stand-in ---

type discordCapturedRequest struct {
	Method string
	Path   string
	Body   string
}

type discordStandIn struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []discordCapturedRequest
	conn     *websocket.Conn
	writeMu  sync.Mutex
	seq      int
	nextMsg  int
}

func newDiscordStandIn(t *testing.T) *discordStandIn {
	t.Helper()
	standIn := &discordStandIn{}
	mux := http.NewServeMux()
	mux.HandleFunc("/gateway", standIn.handleGateway)
	mux.HandleFunc("/ws", standIn.handleWS)
	mux.HandleFunc("/ws/", standIn.handleWS)
	mux.HandleFunc("/api/v9/", standIn.handleREST)
	standIn.server = httptest.NewServer(mux)
	t.Cleanup(standIn.server.Close)
	t.Cleanup(standIn.closeWebSocket)
	return standIn
}

func (s *discordStandIn) wsURL() string {
	return "ws" + strings.TrimPrefix(s.server.URL, "http") + "/ws"
}

func (s *discordStandIn) handleGateway(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"url": s.wsURL()})
}

func (s *discordStandIn) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.conn == conn {
			s.conn = nil
		}
		s.mu.Unlock()
		_ = conn.CloseNow()
	}()

	ctx := r.Context()
	hello, _ := json.Marshal(map[string]any{"op": 10, "d": map[string]any{"heartbeat_interval": 45000}})
	if err := s.writeFrame(ctx, conn, hello); err != nil {
		return
	}
	for {
		_, payload, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var packet struct {
			Op int `json:"op"`
		}
		if json.Unmarshal(payload, &packet) != nil {
			continue
		}
		switch packet.Op {
		case 1: // heartbeat
			ack, _ := json.Marshal(map[string]any{"op": 11})
			if err := s.writeFrame(ctx, conn, ack); err != nil {
				return
			}
		case 2: // identify
			s.mu.Lock()
			s.seq++
			seq := s.seq
			s.mu.Unlock()
			ready, _ := json.Marshal(map[string]any{
				"op": 0,
				"s":  seq,
				"t":  "READY",
				"d": map[string]any{
					"v":          9,
					"session_id": "standin-gateway-session",
					"user":       map[string]any{"id": "bot-user", "username": "honeycomb", "bot": true},
					"guilds":     []any{},
				},
			})
			if err := s.writeFrame(ctx, conn, ready); err != nil {
				return
			}
		}
	}
}

func (s *discordStandIn) writeFrame(ctx context.Context, conn *websocket.Conn, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return conn.Write(ctx, websocket.MessageText, payload)
}

func (s *discordStandIn) handleREST(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	path := r.URL.Path
	s.mu.Lock()
	s.requests = append(s.requests, discordCapturedRequest{Method: r.Method, Path: path, Body: string(body)})
	s.mu.Unlock()

	trimmed := strings.TrimPrefix(path, "/api/v9/")
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && strings.HasPrefix(trimmed, "channels/") && strings.HasSuffix(trimmed, "/threads"):
		channel := strings.TrimSuffix(strings.TrimPrefix(trimmed, "channels/"), "/threads")
		var req struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(body, &req)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":        "thread-standin-1",
			"type":      11,
			"parent_id": channel,
			"name":      req.Name,
		})
	case r.Method == http.MethodPost && strings.HasPrefix(trimmed, "channels/") && strings.HasSuffix(trimmed, "/messages"):
		channel := strings.TrimSuffix(strings.TrimPrefix(trimmed, "channels/"), "/messages")
		s.mu.Lock()
		s.nextMsg++
		messageID := fmt.Sprintf("msg-standin-%d", s.nextMsg)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":         messageID,
			"channel_id": channel,
			"content":    "",
		})
	case r.Method == http.MethodPost && strings.HasPrefix(trimmed, "interactions/"):
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func (s *discordStandIn) dispatchInteraction(t *testing.T, customID string) {
	t.Helper()
	s.mu.Lock()
	conn := s.conn
	s.seq++
	seq := s.seq
	s.mu.Unlock()
	if conn == nil {
		t.Fatal("discord stand-in has no open gateway connection")
	}
	payload, _ := json.Marshal(map[string]any{
		"op": 0,
		"s":  seq,
		"t":  "INTERACTION_CREATE",
		"d": map[string]any{
			"id":             "interaction-standin-1",
			"application_id": "bot-user",
			"type":           int(discordgo.InteractionMessageComponent),
			"token":          "interaction-token-1",
			"channel_id":     "thread-standin-1",
			"message":        map[string]any{"id": "msg-standin-1", "channel_id": "thread-standin-1"},
			"member": map[string]any{
				"user": map[string]any{"id": "discord-user-1", "username": "alice"},
			},
			"data": map[string]any{"custom_id": customID, "component_type": 2},
		},
	})
	if err := s.writeFrame(context.Background(), conn, payload); err != nil {
		t.Fatalf("dispatch interaction: %v", err)
	}
}

func (s *discordStandIn) captured() []discordCapturedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]discordCapturedRequest(nil), s.requests...)
}

func (s *discordStandIn) closeWebSocket() {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn != nil {
		_ = conn.CloseNow()
	}
}

func TestDiscordAdapterRealClientAgainstLocalProtocolStandIn(t *testing.T) {
	originalAPI, originalChannels, originalGateway := discordgo.EndpointAPI, discordgo.EndpointChannels, discordgo.EndpointGateway
	t.Cleanup(func() {
		discordgo.EndpointAPI = originalAPI
		discordgo.EndpointChannels = originalChannels
		discordgo.EndpointGateway = originalGateway
	})

	standIn := newDiscordStandIn(t)
	discordgo.EndpointAPI = standIn.server.URL + "/api/v9/"
	discordgo.EndpointChannels = discordgo.EndpointAPI + "channels/"
	discordgo.EndpointGateway = standIn.server.URL + "/gateway"

	adapter, err := NewDiscordAdapter(DiscordConfig{
		Token:    "standin-discord-token",
		Channels: map[Domain]string{DomainWork: "chan-work"},
		Now:      func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatalf("NewDiscordAdapter: %v", err)
	}
	authorizer := NewAuthorizer()
	if err := authorizer.Allow(AdapterDiscord, "discord-user-1"); err != nil {
		t.Fatalf("allow discord actor: %v", err)
	}

	decisions := make(chan ActionEvent, 4)
	gateway, err := NewGateway(GatewayConfig{
		Adapters:   []BotAdapter{adapter},
		Authorizer: authorizer,
		Audit:      NewAuditLog(0),
		Now:        func() time.Time { return fixedTime },
		OnDecision: func(_ context.Context, ev ActionEvent) (string, error) {
			decisions <- ev
			return "recorded " + string(ev.Action) + " on " + ev.CardID, nil
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), standInTimeout)
	defer cancel()
	if err := gateway.Start(ctx); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	t.Cleanup(func() { _ = gateway.Stop(context.Background()) })

	// A plain message goes to the configured domain channel.
	sent, err := gateway.SendMessage(ctx, DomainWork, "", "", "", Message{Text: "hello from the gateway"})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if sent.ChannelID != "chan-work" || sent.MessageID == "" {
		t.Fatalf("unexpected message receipt: %+v", sent)
	}

	card := orchestrator.EscalationCard{
		CardID:          "esc-standin-1",
		Status:          orchestrator.EscalationPending,
		DomainID:        string(DomainWork),
		BotName:         "lead-bot",
		TargetProjectID: "project-1",
		Title:           "Approve the stand-in plan",
		Objective:       "Prove the real Discord client talks to the local protocol.",
	}
	ref, err := gateway.PublishEscalation(ctx, card)
	if err != nil {
		t.Fatalf("PublishEscalation: %v", err)
	}
	if ref.ChannelID != "thread-standin-1" || ref.Kind != CardEscalation || ref.CardID != "esc-standin-1" {
		t.Fatalf("unexpected card receipt: %+v", ref)
	}

	var cardBody string
	waitFor(t, "discord card message", func() bool {
		for _, req := range standIn.captured() {
			if strings.HasSuffix(req.Path, "/channels/thread-standin-1/messages") {
				cardBody = req.Body
				return true
			}
		}
		return false
	})
	if !strings.Contains(cardBody, EncodeActionData(CardEscalation, ActionApprove, card.CardID)) {
		t.Fatalf("card message missing approve button: %s", cardBody)
	}
	if !strings.Contains(cardBody, EncodeActionData(CardEscalation, ActionRevise, card.CardID)) {
		t.Fatalf("card message missing revise button: %s", cardBody)
	}

	// Pressing the approve button arrives as a gateway interaction event.
	standIn.dispatchInteraction(t, EncodeActionData(CardEscalation, ActionApprove, card.CardID))
	var got ActionEvent
	select {
	case got = <-decisions:
	case <-time.After(standInTimeout):
		t.Fatal("timed out waiting for discord approval action")
	}
	if got.Adapter != AdapterDiscord || got.Kind != CardEscalation || got.Action != ActionApprove ||
		got.CardID != card.CardID || got.ActorID != "discord-user-1" || got.ActorName != "alice" {
		t.Fatalf("unexpected discord action event: %+v", got)
	}

	var callbackBody string
	waitFor(t, "discord interaction callback", func() bool {
		for _, req := range standIn.captured() {
			if strings.HasSuffix(req.Path, "/interactions/interaction-standin-1/interaction-token-1/callback") {
				callbackBody = req.Body
				return true
			}
		}
		return false
	})
	var response struct {
		Type int `json:"type"`
		Data struct {
			Content string `json:"content"`
			Flags   int    `json:"flags"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(callbackBody), &response); err != nil {
		t.Fatalf("decode interaction callback: %v (%s)", err, callbackBody)
	}
	if response.Type != int(discordgo.InteractionResponseChannelMessageWithSource) {
		t.Fatalf("unexpected interaction response type: %d", response.Type)
	}
	if response.Data.Content != "recorded approve on esc-standin-1" {
		t.Fatalf("unexpected interaction acknowledgement: %q", response.Data.Content)
	}
	if response.Data.Flags != int(discordgo.MessageFlagsEphemeral) {
		t.Fatalf("expected ephemeral acknowledgement, got flags %d", response.Data.Flags)
	}
}

// --- Telegram local HTTP Bot API protocol stand-in ---

type telegramCapturedRequest struct {
	Method string
	Fields map[string]string
}

type telegramStandIn struct {
	server *httptest.Server

	mu       sync.Mutex
	requests []telegramCapturedRequest
	updates  chan map[string]any
	nextMsg  int
}

func newTelegramStandIn(t *testing.T) *telegramStandIn {
	t.Helper()
	standIn := &telegramStandIn{updates: make(chan map[string]any, 8)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", standIn.handleAPI)
	standIn.server = httptest.NewServer(mux)
	t.Cleanup(standIn.server.Close)
	return standIn
}

func (s *telegramStandIn) handleAPI(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/bot")
	trimmed = strings.TrimPrefix(trimmed, "/")
	parts := strings.SplitN(trimmed, "/", 2)
	method := ""
	if len(parts) == 2 {
		method = parts[1]
	}
	fields := map[string]string{}
	if r.Method == http.MethodPost && r.Body != nil {
		if contentType := r.Header.Get("Content-Type"); contentType != "" {
			mediaType, params, err := mime.ParseMediaType(contentType)
			if err == nil && strings.HasPrefix(mediaType, "multipart/") {
				_ = r.ParseMultipartForm(4 << 20)
				if r.MultipartForm != nil {
					for name, values := range r.MultipartForm.Value {
						if len(values) > 0 {
							fields[name] = values[0]
						}
					}
				}
			} else if err == nil && params != nil {
				// Other encodings are not used by the client, so the fetch
				// below drains the body.
			}
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	s.mu.Lock()
	s.requests = append(s.requests, telegramCapturedRequest{Method: method, Fields: fields})
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	switch strings.ToLower(method) {
	case "getme":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"result": map[string]any{
				"id":         123456,
				"is_bot":     true,
				"first_name": "HoneyComb",
				"username":   "honeycomb_standin_bot",
			},
		})
	case "getupdates":
		var result []map[string]any
		select {
		case update := <-s.updates:
			result = append(result, update)
		case <-time.After(25 * time.Millisecond):
		case <-r.Context().Done():
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	case "sendmessage":
		s.mu.Lock()
		s.nextMsg++
		messageID := 500 + s.nextMsg
		s.mu.Unlock()
		chatID, _ := strconv.ParseInt(fields["chat_id"], 10, 64)
		result := map[string]any{
			"message_id": messageID,
			"date":       1700000000,
			"chat":       map[string]any{"id": chatID, "type": "supergroup"},
			"text":       fields["text"],
		}
		if thread := fields["message_thread_id"]; thread != "" {
			if parsed, err := strconv.Atoi(thread); err == nil {
				result["message_thread_id"] = parsed
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	case "createforumtopic":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true,
			"result": map[string]any{
				"message_thread_id": 700,
				"name":              fields["name"],
				"icon_color":        7322096,
			},
		})
	case "answercallbackquery":
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 404, "description": "unknown method " + method})
	}
}

func (s *telegramStandIn) enqueueCallbackUpdate(updateID int, actorID int64, username, chatID, data string) {
	s.updates <- map[string]any{
		"update_id": updateID,
		"callback_query": map[string]any{
			"id":            "callback-standin-1",
			"from":          map[string]any{"id": actorID, "is_bot": false, "first_name": "Alice", "username": username},
			"chat_instance": "chat-instance-1",
			"data":          data,
			"message": map[string]any{
				"message_id": 88,
				"date":       1700000000,
				"chat":       map[string]any{"id": mustInt64(chatID), "type": "supergroup"},
				"text":       "escalation card",
			},
		},
	}
}

func mustInt64(value string) int64 {
	parsed, _ := strconv.ParseInt(value, 10, 64)
	return parsed
}

func (s *telegramStandIn) captured() []telegramCapturedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]telegramCapturedRequest(nil), s.requests...)
}

func TestTelegramAdapterRealClientAgainstLocalProtocolStandIn(t *testing.T) {
	standIn := newTelegramStandIn(t)

	adapter, err := NewTelegramAdapter(TelegramConfig{
		Token:     "standin-telegram-token",
		ChatID:    -1001234,
		Topics:    map[Domain]int{DomainWork: 11},
		ServerURL: standIn.server.URL,
		Now:       func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatalf("NewTelegramAdapter: %v", err)
	}
	authorizer := NewAuthorizer()
	if err := authorizer.Allow(AdapterTelegram, "555"); err != nil {
		t.Fatalf("allow telegram actor: %v", err)
	}

	decisions := make(chan ActionEvent, 4)
	gateway, err := NewGateway(GatewayConfig{
		Adapters:   []BotAdapter{adapter},
		Authorizer: authorizer,
		Audit:      NewAuditLog(0),
		Now:        func() time.Time { return fixedTime },
		OnDecision: func(_ context.Context, ev ActionEvent) (string, error) {
			decisions <- ev
			return "recorded " + string(ev.Action) + " on " + ev.CardID, nil
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), standInTimeout)
	defer cancel()
	if err := gateway.Start(ctx); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	t.Cleanup(func() { _ = gateway.Stop(context.Background()) })

	// getMe runs while the client is built, proving the real Bot API client is
	// pointed at the local stand-in.
	waitFor(t, "telegram getMe request", func() bool {
		for _, req := range standIn.captured() {
			if strings.EqualFold(req.Method, "getMe") {
				return true
			}
		}
		return false
	})

	domainChannel, err := gateway.DomainChannel(DomainWork)
	if err != nil {
		t.Fatalf("DomainChannel: %v", err)
	}
	sent, err := gateway.SendMessage(ctx, DomainWork, "", "", "", Message{Text: "hello from the gateway"})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if sent.MessageID == "" || sent.ThreadID != domainChannel.ThreadID {
		t.Fatalf("unexpected message receipt: %+v (domain channel %+v)", sent, domainChannel)
	}
	waitFor(t, "telegram sendMessage request", func() bool {
		for _, req := range standIn.captured() {
			if strings.EqualFold(req.Method, "sendMessage") && req.Fields["text"] == "hello from the gateway" {
				return true
			}
		}
		return false
	})

	card := orchestrator.EscalationCard{
		CardID:          "esc-standin-1",
		Status:          orchestrator.EscalationPending,
		DomainID:        string(DomainWork),
		BotName:         "lead-bot",
		TargetProjectID: "project-1",
		Title:           "Approve the stand-in plan",
		Objective:       "Prove the real Telegram client talks to the local protocol.",
	}
	ref, err := gateway.PublishEscalation(ctx, card)
	if err != nil {
		t.Fatalf("PublishEscalation: %v", err)
	}
	if ref.ThreadID != 700 || ref.Kind != CardEscalation || ref.CardID != "esc-standin-1" {
		t.Fatalf("unexpected card receipt: %+v", ref)
	}
	waitFor(t, "telegram topic and card message", func() bool {
		var topicCreated, cardSent bool
		for _, req := range standIn.captured() {
			if strings.EqualFold(req.Method, "createForumTopic") {
				topicCreated = true
			}
			if strings.EqualFold(req.Method, "sendMessage") && strings.Contains(req.Fields["text"], "ESCALATION:") {
				if req.Fields["message_thread_id"] == "700" &&
					strings.Contains(req.Fields["reply_markup"], EncodeActionData(CardEscalation, ActionApprove, card.CardID)) {
					cardSent = true
				}
			}
		}
		return topicCreated && cardSent
	})

	// The stand-in delivers a callback query through getUpdates; the real
	// client polls it, invokes the registered handler, and answers the query.
	standIn.enqueueCallbackUpdate(2001, 555, "alice", "-1001234", EncodeActionData(CardEscalation, ActionApprove, card.CardID))
	var got ActionEvent
	select {
	case got = <-decisions:
	case <-time.After(standInTimeout):
		t.Fatal("timed out waiting for telegram approval action")
	}
	if got.Adapter != AdapterTelegram || got.Kind != CardEscalation || got.Action != ActionApprove ||
		got.CardID != card.CardID || got.ActorID != "555" || got.ActorName != "alice" ||
		got.ChannelID != "-1001234" || got.MessageID != "88" {
		t.Fatalf("unexpected telegram action event: %+v", got)
	}
	waitFor(t, "telegram answerCallbackQuery request", func() bool {
		for _, req := range standIn.captured() {
			if strings.EqualFold(req.Method, "answerCallbackQuery") &&
				req.Fields["callback_query_id"] == "callback-standin-1" &&
				req.Fields["text"] == "recorded approve on esc-standin-1" {
				return true
			}
		}
		return false
	})
}
