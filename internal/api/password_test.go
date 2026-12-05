package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// eventsOfFirstSession returns the events of the newest session of the bot detail at target, and
// the raw body, so that a test can search the bytes for a password.
func eventsOfFirstSession(t *testing.T, h http.Handler, target string) (events []eventJSON, raw string) {
	t.Helper()
	rec := get(t, h, target)
	body := decodeBotDetail(t, okBody(t, rec))
	if len(body.RecentSessions) == 0 {
		t.Fatalf("bot detail has no sessions: %s", rec.Body.String())
	}
	return body.RecentSessions[0].Events, rec.Body.String()
}

func TestLoginCommandReturnsCommandNameAndNoText(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(3), stage: store.StageLogin,
		events: []fixtureEvent{
			{at: minutesBefore(3), kind: "handshake"},
			{at: minutesBefore(3), kind: "command", command: ptr("login"), text: ptr("hunter2")},
		},
	})

	events, raw := eventsOfFirstSession(t, h.h, "/v1/bots/203.0.113.7")

	var found *eventJSON
	for i := range events {
		if events[i].Command != nil && *events[i].Command == "login" {
			found = &events[i]
		}
	}
	if found == nil {
		t.Fatalf("no event with command login in %v", events)
	}
	if found.Text != nil {
		t.Errorf("text = %q, want null for a login command", *found.Text)
	}
	if strings.Contains(raw, "hunter2") {
		t.Errorf("the password appears in the response: %s", raw)
	}
}

func TestLoginEventKindReturnsNoText(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(3), stage: store.StageLogin,
		events: []fixtureEvent{{at: minutesBefore(3), kind: "login", command: ptr("login"), text: ptr("hunter2")}},
	})

	events, raw := eventsOfFirstSession(t, h.h, "/v1/bots/203.0.113.7")

	if len(events) != 1 || events[0].Event != "login" || events[0].Text != nil {
		t.Errorf("events = %+v, want one login event with null text", events)
	}
	if strings.Contains(raw, "hunter2") {
		t.Errorf("the password appears in the response: %s", raw)
	}
}

func TestPasswordCommandAliasesReturnNoText(t *testing.T) {
	cases := map[string]string{
		"l":        "l",
		"register": "register",
		"reg":      "reg",
	}
	for name, command := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			seed(t, h.mem, fixtureSession{
				n: 1, ip: "203.0.113.7", started: minutesBefore(3), stage: store.StageLogin,
				events: []fixtureEvent{{at: minutesBefore(3), kind: "command", command: ptr(command), text: ptr("secret123")}},
			})

			events, raw := eventsOfFirstSession(t, h.h, "/v1/bots/203.0.113.7")

			if len(events) != 1 || events[0].Text != nil {
				t.Errorf("events = %+v, want null text for the %s command", events, command)
			}
			if strings.Contains(raw, "secret123") {
				t.Errorf("the password appears in the response: %s", raw)
			}
		})
	}
}

func TestNonPasswordCommandKeepsItsText(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(3), stage: store.StageChatOrCommand,
		events: []fixtureEvent{{at: minutesBefore(3), kind: "command", command: ptr("say"), text: ptr("hello")}},
	})

	events, _ := eventsOfFirstSession(t, h.h, "/v1/bots/203.0.113.7")

	if len(events) != 1 || events[0].Text == nil || *events[0].Text != "hello" {
		t.Errorf("events = %+v, want the text hello kept for a non-password command", events)
	}
}

func TestBotChatTextIsReturnedAsPlainJSONString(t *testing.T) {
	h := newHarness(t)
	seed(t, h.mem, fixtureSession{
		n: 1, ip: "203.0.113.7", started: minutesBefore(3), stage: store.StageChatOrCommand,
		username: ptr("<img src=x onerror=alert(1)>"),
		events:   []fixtureEvent{{at: minutesBefore(3), kind: "chat", text: ptr("<b>hi</b>")}},
	})

	rec := get(t, h.h, "/v1/bots/203.0.113.7")

	body := decodeBotDetail(t, okBody(t, rec))
	events := body.RecentSessions[0].Events
	if len(events) != 1 || events[0].Text == nil || *events[0].Text != "<b>hi</b>" {
		t.Errorf("events = %+v, want the chat text as stored", events)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want JSON so that bot text is never rendered as HTML", got)
	}
}
